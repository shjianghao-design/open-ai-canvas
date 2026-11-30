package repository

import (
	"errors"
	"strings"
	"time"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

var (
	ErrMerchantApplicationNotFound = errors.New("代理申请不存在")
	ErrMerchantApplicationPending  = errors.New("你已有一条待审核的代理申请")
	ErrMerchantApplicationNotOpen  = errors.New("该申请已处理，不能重复操作")
	ErrSubdomainReserved           = errors.New("该子域名是系统保留词，请换一个")
	ErrSubdomainTaken              = errors.New("该子域名已被占用，请换一个")
	ErrAgentAlreadyExists          = errors.New("该用户已是代理商")
	ErrUserNotificationNotFound    = errors.New("站内信不存在")
)

// CreateMerchantApplication 提交代理申请。
//
// 并发安全：同一用户的 pending 唯一性由部分唯一索引
// idx_merchant_application_pending 保证，两个请求同时提交时后者拿到唯一冲突，
// 这里翻译成 ErrMerchantApplicationPending，而不是依赖先查后插（有竞态窗口）。
func (r *Repository) CreateMerchantApplication(app *model.MerchantApplication) error {
	if app.Status == "" {
		app.Status = model.MerchantApplicationPending
	}
	err := r.db.Create(app).Error
	if err != nil && isUniqueViolation(err) {
		return ErrMerchantApplicationPending
	}
	return err
}

// MerchantApplication 按 ID 查询申请单。
func (r *Repository) MerchantApplication(id string) (*model.MerchantApplication, error) {
	var app model.MerchantApplication
	if err := r.db.First(&app, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMerchantApplicationNotFound
		}
		return nil, err
	}
	return &app, nil
}

// LatestMerchantApplicationByUser 用户最近一条申请（任意状态），用于前端展示当前进度。
// 无记录返回 (nil, nil)，调用方按「未申请」处理。
func (r *Repository) LatestMerchantApplicationByUser(userID string) (*model.MerchantApplication, error) {
	var app model.MerchantApplication
	err := r.db.Where("user_id = ?", userID).
		Order("created_at DESC").
		First(&app).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &app, nil
}

// MerchantApplicationPage 申请单分页，status 为空表示全部（新→旧）。
func (r *Repository) MerchantApplicationPage(status string, page int, limit int) ([]model.MerchantApplication, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	query := r.db.Model(&model.MerchantApplication{})
	if status != "" {
		query = query.Where("status = ?", status)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []model.MerchantApplication
	if err := query.Order("created_at DESC").
		Offset((page - 1) * limit).Limit(limit).
		Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// ApproveMerchantApplication 审核通过：同一事务内
//  1. 用带状态条件的 UPDATE 抢占申请单（防重复审核，RowsAffected != 1 即视为已处理）；
//  2. 建代理商户（IsAgent=true, kind=resident, status=active）；
//  3. 把申请人加成该商户 owner 成员；
//  4. 回填申请单的审核结果字段。
//
// 子域名站点由服务层在事务外单独创建（需先做保留词/占用校验），
// 因此这里只负责商户与成员，避免仓储层依赖子域名规则。
func (r *Repository) ApproveMerchantApplication(app *model.MerchantApplication, merchant *model.Merchant, reviewerID string) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		result := tx.Model(&model.MerchantApplication{}).
			Where("id = ? AND status = ?", app.ID, model.MerchantApplicationPending).
			Updates(map[string]any{
				"status":      model.MerchantApplicationApproved,
				"review_note": app.ReviewNote,
				"reviewed_by": reviewerID,
				"reviewed_at": now,
				"updated_at":  now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrMerchantApplicationNotOpen
		}

		merchant.IsAgent = true
		merchant.Kind = model.MerchantKindResident
		merchant.Status = model.MerchantStatusActive
		if err := tx.Create(merchant).Error; err != nil {
			if isUniqueViolation(err) {
				return ErrMerchantSlugTaken
			}
			return err
		}

		member := model.MerchantMember{
			MerchantID: merchant.ID,
			UserID:     app.UserID,
			Role:       model.MerchantMemberOwner,
			Status:     model.MerchantMemberActive,
		}
		if err := tx.Create(&member).Error; err != nil {
			return err
		}

		// 代理商折扣必须落到 merchant_v_ip_rules，否则该子域名的用户下单时
		// 查不到 VIP4 档位，八五折不生效（申请单上的 granted_vip_bps 只是审核留痕）。
		// 与 v66 的 seedAgentVIPRule 保持同一幂等口径：同商户同档位已存在则不覆盖，
		// 避免把运营手工调过的折扣冲掉。
		if app.GrantedVIPLevel > 0 && app.GrantedVIPBps > 0 {
			var ruleCount int64
			if err := tx.Model(&model.MerchantVIPRule{}).
				Where("merchant_id = ? AND level = ?", merchant.ID, app.GrantedVIPLevel).
				Count(&ruleCount).Error; err != nil {
				return err
			}
			if ruleCount == 0 {
				rule := model.MerchantVIPRule{
					MerchantID:    merchant.ID,
					Version:       1,
					Level:         app.GrantedVIPLevel,
					CommissionBps: app.GrantedVIPBps,
					EffectiveFrom: now,
					CreatedBy:     reviewerID,
				}
				if err := tx.Create(&rule).Error; err != nil {
					return err
				}
			}
		}

		if err := tx.Model(&model.MerchantApplication{}).
			Where("id = ?", app.ID).
			Updates(map[string]any{
				"merchant_id":       merchant.ID,
				"granted_vip_level": app.GrantedVIPLevel,
				"granted_vip_bps":   app.GrantedVIPBps,
				"updated_at":        now,
			}).Error; err != nil {
			return err
		}

		app.Status = model.MerchantApplicationApproved
		app.MerchantID = merchant.ID
		app.ReviewedBy = reviewerID
		app.ReviewedAt = &now
		return nil
	})
}

// RejectMerchantApplication 审核拒绝。带状态条件更新，重复审核返回 ErrMerchantApplicationNotOpen。
func (r *Repository) RejectMerchantApplication(id string, note string, reviewerID string) error {
	now := time.Now()
	result := r.db.Model(&model.MerchantApplication{}).
		Where("id = ? AND status = ?", id, model.MerchantApplicationPending).
		Updates(map[string]any{
			"status":      model.MerchantApplicationRejected,
			"review_note": note,
			"reviewed_by": reviewerID,
			"reviewed_at": now,
			"updated_at":  now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrMerchantApplicationNotOpen
	}
	return nil
}

// WithdrawMerchantApplication 申请人撤回自己的 pending 申请。
func (r *Repository) WithdrawMerchantApplication(id string, userID string) error {
	result := r.db.Model(&model.MerchantApplication{}).
		Where("id = ? AND user_id = ? AND status = ?", id, userID, model.MerchantApplicationPending).
		Updates(map[string]any{
			"status":     model.MerchantApplicationWithdrawn,
			"updated_at": time.Now(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrMerchantApplicationNotOpen
	}
	return nil
}

// SetApplicationGrantedSubdomain 审核通过后回填实际下发的子域名（站点创建成功后调用）。
func (r *Repository) SetApplicationGrantedSubdomain(id string, subdomain string) error {
	return r.db.Model(&model.MerchantApplication{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"granted_subdomain": subdomain,
			"updated_at":        time.Now(),
		}).Error
}

// AgentMerchantByUser 用户作为 owner 的代理商户；无则返回 (nil, nil)。
func (r *Repository) AgentMerchantByUser(userID string) (*model.Merchant, error) {
	var merchant model.Merchant
	err := r.db.Model(&model.Merchant{}).
		Joins("JOIN merchant_members ON merchant_members.merchant_id = merchants.id").
		Where("merchant_members.user_id = ? AND merchant_members.role = ? AND merchant_members.status = ? AND merchants.is_agent = ?",
			userID, model.MerchantMemberOwner, model.MerchantMemberActive, true).
		First(&merchant).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &merchant, nil
}

// CreateAgentMerchantSite 为代理商户登记子域名站点（唯一冲突返回 ErrMerchantSiteDomainTaken）。
func (r *Repository) CreateAgentMerchantSite(site *model.MerchantSite) error {
	err := r.db.Create(site).Error
	if err != nil && isUniqueViolation(err) {
		return ErrMerchantSiteDomainTaken
	}
	return err
}

// MerchantSiteDomainExists 域名是否已被任何商户登记（含停用记录，避免与历史数据撞车）。
func (r *Repository) MerchantSiteDomainExists(domain string) (bool, error) {
	var count int64
	if err := r.db.Model(&model.MerchantSite{}).Where("domain = ?", domain).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// ReservedSubdomainExists 保留词命中判断（小写精确匹配）。
func (r *Repository) ReservedSubdomainExists(word string) (bool, error) {
	var count int64
	if err := r.db.Model(&model.MerchantReservedSubdomain{}).
		Where("word = ?", strings.ToLower(word)).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// ReservedSubdomains 全部保留词（按字母序）。
func (r *Repository) ReservedSubdomains() ([]model.MerchantReservedSubdomain, error) {
	var items []model.MerchantReservedSubdomain
	if err := r.db.Order("word ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// AddReservedSubdomain 新增保留词（已存在视为成功，幂等）。
func (r *Repository) AddReservedSubdomain(word string, note string) error {
	item := model.MerchantReservedSubdomain{
		Word: strings.ToLower(strings.TrimSpace(word)),
		Note: note,
	}
	err := r.db.Create(&item).Error
	if err != nil && isUniqueViolation(err) {
		return nil
	}
	return err
}

// RemoveReservedSubdomain 删除保留词（内置兜底列表仍生效，不会因此放开系统词）。
func (r *Repository) RemoveReservedSubdomain(word string) error {
	return r.db.Where("word = ?", strings.ToLower(word)).
		Delete(&model.MerchantReservedSubdomain{}).Error
}

// CreateUserNotification 写入一条站内信。
func (r *Repository) CreateUserNotification(n *model.UserNotification) error {
	return r.db.Create(n).Error
}

// UserNotificationPage 用户站内信分页（新→旧），unreadOnly 只取未读。
func (r *Repository) UserNotificationPage(userID string, unreadOnly bool, page int, limit int) ([]model.UserNotification, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 20
	}
	query := r.db.Model(&model.UserNotification{}).Where("user_id = ?", userID)
	if unreadOnly {
		query = query.Where("read_at IS NULL")
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []model.UserNotification
	if err := query.Order("created_at DESC").
		Offset((page - 1) * limit).Limit(limit).
		Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// UserUnreadNotificationCount 未读数（前端铃铛红点）。
func (r *Repository) UserUnreadNotificationCount(userID string) (int64, error) {
	var count int64
	if err := r.db.Model(&model.UserNotification{}).
		Where("user_id = ? AND read_at IS NULL", userID).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// MarkUserNotificationRead 标记单条已读（限定 user_id，防越权读别人的信）。
func (r *Repository) MarkUserNotificationRead(id string, userID string) error {
	now := time.Now()
	result := r.db.Model(&model.UserNotification{}).
		Where("id = ? AND user_id = ? AND read_at IS NULL", id, userID).
		Updates(map[string]any{"read_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		// 已读或不存在，都按幂等成功处理；只有真正不属于该用户时才报错。
		var count int64
		if err := r.db.Model(&model.UserNotification{}).
			Where("id = ? AND user_id = ?", id, userID).
			Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return ErrUserNotificationNotFound
		}
	}
	return nil
}

// MarkAllUserNotificationsRead 全部标记已读，返回受影响条数。
func (r *Repository) MarkAllUserNotificationsRead(userID string) (int64, error) {
	now := time.Now()
	result := r.db.Model(&model.UserNotification{}).
		Where("user_id = ? AND read_at IS NULL", userID).
		Updates(map[string]any{"read_at": now})
	if result.Error != nil {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}
