package repository

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"yingce/backend/internal/model"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 平台自营商户 slug，与 database.PlatformSelfMerchantSlug 保持一致。
// 此处独立定义避免 repository → database 循环依赖。
const PlatformSelfMerchantSlug = "platform-self"

// PlatformSelfMerchant 返回平台自营商户；不存在时返回 ErrPlatformMerchantMissing。
func (r *Repository) PlatformSelfMerchant() (*model.Merchant, error) {
	var merchant model.Merchant
	if err := r.db.First(&merchant, "slug = ?", PlatformSelfMerchantSlug).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPlatformMerchantMissing
		}
		return nil, err
	}
	return &merchant, nil
}

// ErrPlatformMerchantMissing 表示迁移未执行或平台商户被误删，注册链路必须显式失败。
var ErrPlatformMerchantMissing = errors.New("平台自营商户不存在，请先执行数据库迁移")

var (
	ErrAssignmentVersionConflict = errors.New("客户归属已被其他操作更新，请刷新后重试")
	ErrMerchantNotFound          = errors.New("目标商户不存在")
	ErrMerchantNotActive         = errors.New("目标商户已停用，不能转入")
	ErrAssignmentUnchanged       = errors.New("客户已属于该商户")
	ErrMerchantMemberNotFound    = errors.New("商户成员不存在")
	ErrMerchantSiteNotFound      = errors.New("站点域名未登记")
	ErrMerchantSlugTaken         = errors.New("商户标识已被使用")
	ErrMerchantSiteDomainTaken   = errors.New("域名已登记给其他商户")
)

// Merchant 按 ID 查询商户。
func (r *Repository) Merchant(id string) (*model.Merchant, error) {
	var merchant model.Merchant
	if err := r.db.First(&merchant, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMerchantNotFound
		}
		return nil, err
	}
	return &merchant, nil
}

// MerchantBySlug 按 slug 查询商户。
func (r *Repository) MerchantBySlug(slug string) (*model.Merchant, error) {
	var merchant model.Merchant
	if err := r.db.First(&merchant, "slug = ?", slug).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMerchantNotFound
		}
		return nil, err
	}
	return &merchant, nil
}

// MerchantPage 商户分页（新→旧），name 模糊过滤可选（lower+LIKE，跨方言）。
func (r *Repository) MerchantPage(page int, limit int, name string) ([]model.Merchant, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	query := r.db.Model(&model.Merchant{})
	if name != "" {
		query = query.Where("lower(name) LIKE ?", "%"+strings.ToLower(name)+"%")
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []model.Merchant
	if err := query.Order("created_at DESC").Offset((page - 1) * limit).Limit(limit).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// isUniqueViolation 跨方言唯一约束冲突判断（SQLite "UNIQUE constraint failed" / PG 23505）。
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "duplicate key value violates unique constraint") {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return false
}

// CreateMerchant 创建商户（slug 唯一冲突返回 ErrMerchantSlugTaken）。
func (r *Repository) CreateMerchant(merchant *model.Merchant) error {
	err := r.db.Create(merchant).Error
	if err != nil && isUniqueViolation(err) {
		return ErrMerchantSlugTaken
	}
	return err
}

// UpdateMerchantStatus 停用/启用商户。
func (r *Repository) UpdateMerchantStatus(id string, status model.MerchantStatus) error {
	result := r.db.Model(&model.Merchant{}).Where("id = ?", id).
		Updates(map[string]any{"status": status, "updated_at": time.Now()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrMerchantNotFound
	}
	return nil
}

// MerchantSiteByID 按 ID 查询站点。
func (r *Repository) MerchantSiteByID(id string) (*model.MerchantSite, error) {
	var site model.MerchantSite
	if err := r.db.First(&site, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMerchantSiteNotFound
		}
		return nil, err
	}
	return &site, nil
}

// MerchantSiteByDomain 域名 → 站点（域名已小写归一）。
func (r *Repository) MerchantSiteByDomain(domain string) (*model.MerchantSite, error) {
	var site model.MerchantSite
	if err := r.db.First(&site, "domain = ?", domain).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMerchantSiteNotFound
		}
		return nil, err
	}
	return &site, nil
}

// MerchantSites 商户的全部站点。
func (r *Repository) MerchantSites(merchantID string) ([]model.MerchantSite, error) {
	var sites []model.MerchantSite
	if err := r.db.Where("merchant_id = ?", merchantID).Order("created_at ASC").Find(&sites).Error; err != nil {
		return nil, err
	}
	return sites, nil
}

// CreateMerchantSite 登记站点域名（唯一冲突返回 ErrMerchantSiteDomainTaken）。
func (r *Repository) CreateMerchantSite(site *model.MerchantSite) error {
	err := r.db.Create(site).Error
	if err != nil && isUniqueViolation(err) {
		return ErrMerchantSiteDomainTaken
	}
	return err
}

// UpdateMerchantSiteStatus 站点状态流转（pending/verified/disabled）。
func (r *Repository) UpdateMerchantSiteStatus(id string, status model.MerchantSiteStatus) error {
	updates := map[string]any{"status": status, "updated_at": time.Now()}
	if status == model.MerchantSiteVerified {
		now := time.Now()
		updates["verified_at"] = &now
	}
	result := r.db.Model(&model.MerchantSite{}).Where("id = ?", id).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrMerchantSiteNotFound
	}
	return nil
}

// MerchantMember 单条成员记录（商户+用户唯一）。
func (r *Repository) MerchantMember(merchantID string, userID string) (*model.MerchantMember, error) {
	var member model.MerchantMember
	if err := r.db.First(&member, "merchant_id = ? AND user_id = ?", merchantID, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMerchantMemberNotFound
		}
		return nil, err
	}
	return &member, nil
}

// MerchantMembers 商户成员列表（含用户基本信息联查）。
func (r *Repository) MerchantMembers(merchantID string) ([]model.MerchantMember, error) {
	var members []model.MerchantMember
	if err := r.db.Where("merchant_id = ?", merchantID).Order("created_at ASC").Find(&members).Error; err != nil {
		return nil, err
	}
	return members, nil
}

// UpsertMerchantMember 添加或恢复成员（幂等：已存在则更新角色/状态）。
func (r *Repository) UpsertMerchantMember(member *model.MerchantMember) error {
	var existing model.MerchantMember
	err := r.db.First(&existing, "merchant_id = ? AND user_id = ?", member.MerchantID, member.UserID).Error
	if err == nil {
		return r.db.Model(&model.MerchantMember{}).Where("id = ?", existing.ID).
			Updates(map[string]any{"role": member.Role, "status": member.Status, "updated_at": time.Now()}).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return r.db.Create(member).Error
}

// MerchantCustomers 归属某商户的客户分页（联 users 表取展示字段）。
func (r *Repository) MerchantCustomers(merchantID string, page int, limit int) ([]model.UserMerchantAssignment, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	var total int64
	if err := r.db.Model(&model.UserMerchantAssignment{}).Where("merchant_id = ?", merchantID).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []model.UserMerchantAssignment
	if err := r.db.Where("merchant_id = ?", merchantID).
		Order("assigned_at DESC").
		Offset((page - 1) * limit).Limit(limit).
		Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// UserMerchantAssignment 返回客户当前归属；无归属记录返回 gorm.ErrRecordNotFound。
func (r *Repository) UserMerchantAssignment(userID string) (*model.UserMerchantAssignment, error) {
	var assignment model.UserMerchantAssignment
	if err := r.db.First(&assignment, "user_id = ?", userID).Error; err != nil {
		return nil, err
	}
	return &assignment, nil
}

// AssignUserToPlatformMerchant 注册链路归属：新客户默认归平台自营商户。
// 幂等：已有归属直接返回，不覆盖（转属不由本函数处理）。
//
// sourceSiteID 非空时优先归属该站点所属商户（代理商子域名注册的用户必须归代理，
// 否则代理拉来的客户全算平台自营，代理拿不到收益）。站点不存在或所属商户已停用时
// 回退平台自营，保证注册链路不因站点数据问题中断。
func (r *Repository) AssignUserToPlatformMerchant(tx *gorm.DB, userID string, sourceSiteID string) (*model.UserMerchantAssignment, error) {
	db := tx
	if db == nil {
		db = r.db
	}
	var existing model.UserMerchantAssignment
	if err := db.First(&existing, "user_id = ?", userID).Error; err == nil {
		return &existing, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	merchant, err := resolveSignupMerchant(db, sourceSiteID)
	if err != nil {
		return nil, err
	}
	assignment := model.UserMerchantAssignment{
		UserID:       userID,
		MerchantID:   merchant.ID,
		SourceSiteID: sourceSiteID,
		Version:      1,
	}
	if err := db.Create(&assignment).Error; err != nil {
		return nil, fmt.Errorf("写入客户归属：%w", err)
	}
	// 归属到代理商户的新用户必须继承该代理的 VIP 档位，否则八五折不生效：
	// 下单定价按 users.v_ip_level 去 merchant_v_ip_rules 取折扣率，
	// v_ip_level = 0 时直接返回原价（vipBps = 10000），代理客户享受不到折扣。
	// 与归属写入同事务，避免出现「归属成功但档位没设」的半成品状态。
	if err := inheritAgentVIPLevel(db, userID, merchant); err != nil {
		return nil, err
	}
	return &assignment, nil
}

// inheritAgentVIPLevel 让归属到代理商户的用户继承该代理的 VIP 档位。
//
// 只对 is_agent 商户生效；平台自营与其他普通商户不动用户档位（平台自营的
// VIP 由运营手工指定，见 AdminSetUserVIPLevel）。
// 幂等：用户已有更高档位时不降级，避免覆盖运营手工调整。
func inheritAgentVIPLevel(db *gorm.DB, userID string, merchant *model.Merchant) error {
	if merchant == nil || !merchant.IsAgent {
		return nil
	}
	// 取该代理当前生效的最高档位规则（一期只有 VIP4 一档，取 Max 保证未来多档也对）。
	var rule model.MerchantVIPRule
	err := db.Where("merchant_id = ? AND effective_from <= ?", merchant.ID, time.Now().UTC()).
		Order("level DESC, version DESC, effective_from DESC").First(&rule).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 代理还没有配置折扣规则：不阻断注册，等运营配置后由后台补设档位。
			return nil
		}
		return fmt.Errorf("查询代理 VIP 规则：%w", err)
	}
	if rule.Level <= 0 {
		return nil
	}
	// 只在用户当前档位更低时提升，不覆盖更高档位。
	if err := db.Model(&model.User{}).
		Where("id = ? AND v_ip_level < ?", userID, rule.Level).
		Update("v_ip_level", rule.Level).Error; err != nil {
		return fmt.Errorf("设置代理客户 VIP 档位：%w", err)
	}
	return nil
}

// resolveSignupMerchant 解析注册归属商户：来源站点所属商户优先，否则平台自营。
func resolveSignupMerchant(db *gorm.DB, sourceSiteID string) (*model.Merchant, error) {
	if sourceSiteID != "" {
		var site model.MerchantSite
		if err := db.First(&site, "id = ?", sourceSiteID).Error; err == nil {
			var merchant model.Merchant
			if err := db.First(&merchant, "id = ?", site.MerchantID).Error; err == nil &&
				merchant.Status == model.MerchantStatusActive {
				return &merchant, nil
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		// 站点不存在 / 商户停用：回退平台自营，不阻断注册。
	}
	var merchant model.Merchant
	if err := db.First(&merchant, "slug = ?", PlatformSelfMerchantSlug).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPlatformMerchantMissing
		}
		return nil, err
	}
	return &merchant, nil
}

// ReassignUser 仅平台管理员转属：更新当前归属并写归属历史，事务内完成。
// expectedVersion 乐观锁校验：与读取时不一致说明有并发变更，拒绝执行。
// 转属不改历史账——历史订单按各自快照结算，此处只动归属与审计。
func (r *Repository) ReassignUser(userID string, toMerchantID string, actorUserID string, reason string, expectedVersion int64) (*model.UserMerchantAssignment, error) {
	var assignment model.UserMerchantAssignment
	err := r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&assignment, "user_id = ?", userID).Error; err != nil {
			return err
		}
		if assignment.Version != expectedVersion {
			return ErrAssignmentVersionConflict
		}
		var merchant model.Merchant
		if err := tx.First(&merchant, "id = ?", toMerchantID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrMerchantNotFound
			}
			return err
		}
		if merchant.Status != model.MerchantStatusActive {
			return ErrMerchantNotActive
		}
		from := assignment.MerchantID
		if from == toMerchantID {
			return ErrAssignmentUnchanged
		}
		result := tx.Model(&model.UserMerchantAssignment{}).
			Where("user_id = ? AND version = ?", userID, expectedVersion).
			Updates(map[string]any{
				"merchant_id": toMerchantID,
				"version":     expectedVersion + 1,
				"updated_at":  time.Now(),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrAssignmentVersionConflict
		}
		history := model.MerchantAssignmentHistory{
			UserID:         userID,
			FromMerchantID: from,
			ToMerchantID:   toMerchantID,
			ActorUserID:    actorUserID,
			Reason:         reason,
			EffectiveAt:    time.Now(),
		}
		if err := tx.Create(&history).Error; err != nil {
			return err
		}
		assignment.MerchantID = toMerchantID
		assignment.Version = expectedVersion + 1
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &assignment, nil
}

// MerchantAssignmentHistoryPage 转属审计分页（新→旧）。
func (r *Repository) MerchantAssignmentHistoryPage(userID string, page int, limit int) ([]model.MerchantAssignmentHistory, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	var total int64
	if err := r.db.Model(&model.MerchantAssignmentHistory{}).Where("user_id = ?", userID).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []model.MerchantAssignmentHistory
	if err := r.db.Where("user_id = ?", userID).
		Order("effective_at DESC, created_at DESC").
		Offset((page - 1) * limit).Limit(limit).
		Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}
