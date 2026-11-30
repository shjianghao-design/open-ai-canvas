package repository

import (
	"errors"
	"strings"
	"time"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 商户自有域名（M5 追加项）仓储层。
//
// 与子域名站点的区别：
//   - 子域名由 EnsureAgentSite 直接创建为 verified，每商户可有多条；
//   - 自有域名由商户申请、管理员人工核验，每商户最多 1 条未停用记录。

// ErrMerchantSiteQuotaExceeded 自有域名配额用尽（每商户 1 条未停用记录）。
var ErrMerchantSiteQuotaExceeded = errors.New("每个商户最多绑定 1 个自有域名")

// ErrMerchantSiteNotOwned 站点不属于该商户。与「不存在」用同一出口返回，
// 避免调用方从错误类型反推他人是否登记了某个域名。
var ErrMerchantSiteNotOwned = errors.New("站点不存在或不属于当前商户")

// CustomSiteQuota 每商户自有域名配额（未停用记录上限）。
const CustomSiteQuota = 1

// CreateCustomMerchantSite 创建自有域名站点，配额校验与插入在同一事务内。
//
// 为什么必须同事务：先 COUNT 再 INSERT 分两条语句时，两个并发请求会各自
// 读到 0 条，双双插入成功，配额形同虚设。这里在事务内先对商户行加锁
// （PostgreSQL 用 SELECT ... FOR UPDATE；SQLite 由写事务串行化，跳过加锁），
// 使同商户的并发提交被串行化，第二个请求必然读到第一个已插入的记录。
func (r *Repository) CreateCustomMerchantSite(site *model.MerchantSite) error {
	err := r.db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			// 锁商户行而不是锁站点行：配额以商户为单位，锁商户才能让同商户的
			// 并发申请排队；不同商户之间互不阻塞。
			var merchant model.Merchant
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("id").
				First(&merchant, "id = ?", site.MerchantID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrMerchantNotFound
				}
				return err
			}
		}
		var used int64
		if err := tx.Model(&model.MerchantSite{}).
			Where("merchant_id = ? AND kind = ? AND status <> ?",
				site.MerchantID, string(model.MerchantSiteKindCustom), string(model.MerchantSiteDisabled)).
			Count(&used).Error; err != nil {
			return err
		}
		if used >= CustomSiteQuota {
			return ErrMerchantSiteQuotaExceeded
		}
		if err := tx.Create(site).Error; err != nil {
			if isUniqueViolation(err) {
				// 域名全局唯一索引与本配额部分唯一索引都会走 23505。
				// 用域名再查一次区分：能查到同域名记录 = 域名被占；查不到
				// = 撞的是 (merchant_id) 配额索引，即并发配额冲突。
				var sameDomain int64
				if countErr := tx.Model(&model.MerchantSite{}).
					Where("domain = ?", site.Domain).
					Count(&sameDomain).Error; countErr == nil && sameDomain == 0 {
					return ErrMerchantSiteQuotaExceeded
				}
				return ErrMerchantSiteDomainTaken
			}
			return err
		}
		return nil
	})
	return err
}

// MerchantSiteQueueRow 审核队列的一行：站点 + 商户展示字段。
type MerchantSiteQueueRow struct {
	model.MerchantSite
	MerchantName string `json:"merchantName"`
	MerchantSlug string `json:"merchantSlug"`
}

// MerchantSiteQueue 跨商户站点列表（平台审核队列）。
//
// status 为空表示不限状态；keyword 按域名模糊匹配；kind 为空表示不限类型。
// 联 merchants 取商户名/标识，避免前端逐条再查。
func (r *Repository) MerchantSiteQueue(kind string, status string, keyword string, page int, limit int) ([]MerchantSiteQueueRow, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	base := func() *gorm.DB {
		query := r.db.Table("merchant_sites AS s").
			Joins("JOIN merchants AS m ON m.id = s.merchant_id")
		if kind != "" {
			query = query.Where("s.kind = ?", kind)
		}
		if status != "" {
			query = query.Where("s.status = ?", status)
		}
		if keyword != "" {
			query = query.Where("lower(s.domain) LIKE ?", "%"+strings.ToLower(keyword)+"%")
		}
		return query
	}

	var total int64
	if err := base().Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var rows []struct {
		model.MerchantSite
		MerchantName string
		MerchantSlug string
	}
	if err := base().
		Select("s.*, m.name AS merchant_name, m.slug AS merchant_slug").
		// pending 排最前：审核队列的默认视图就是待处理，按时间正序让最早提交的先处理。
		Order("CASE WHEN s.status = 'pending' THEN 0 ELSE 1 END ASC, s.created_at DESC").
		Offset((page - 1) * limit).Limit(limit).
		Scan(&rows).Error; err != nil {
		return nil, 0, err
	}

	out := make([]MerchantSiteQueueRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, MerchantSiteQueueRow{
			MerchantSite: row.MerchantSite,
			MerchantName: row.MerchantName,
			MerchantSlug: row.MerchantSlug,
		})
	}
	return out, total, nil
}

// MerchantSiteReview 审核落库入参。
type MerchantSiteReview struct {
	SiteID     string
	Status     model.MerchantSiteStatus
	ReviewNote string
	ReviewerID string
}

// UpdateMerchantSiteReview 写审核结论：状态 + 理由 + 核验人，verified 时补核验时间。
//
// 只更新审核相关列，不碰 domain/kind/applicant_note —— 审核不该改商户的申请内容。
func (r *Repository) UpdateMerchantSiteReview(in MerchantSiteReview) error {
	now := time.Now()
	updates := map[string]any{
		"status":      in.Status,
		"review_note": in.ReviewNote,
		"verified_by": in.ReviewerID,
		"updated_at":  now,
	}
	if in.Status == model.MerchantSiteVerified {
		updates["verified_at"] = &now
	} else {
		// 驳回/停用后清空核验时间：否则前端会同时显示「已驳回」和「核验于 …」，
		// 与语义矛盾。
		updates["verified_at"] = nil
	}
	result := r.db.Model(&model.MerchantSite{}).Where("id = ?", in.SiteID).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrMerchantSiteNotFound
	}
	return nil
}

// CancelOwnMerchantSite 商户撤销自己的站点。
//
// 只允许 pending 撤销（置 disabled）。带 merchant_id 条件的 UPDATE 同时完成
// 「归属校验」与「状态校验」：RowsAffected 为 0 时不区分「不存在」「不属于你」
// 「状态不允许」，统一返回 ErrMerchantSiteNotOwned，避免泄露他人站点存在性。
func (r *Repository) CancelOwnMerchantSite(merchantID string, siteID string) error {
	result := r.db.Model(&model.MerchantSite{}).
		Where("id = ? AND merchant_id = ? AND status = ?", siteID, merchantID, string(model.MerchantSitePending)).
		Updates(map[string]any{
			"status":     string(model.MerchantSiteDisabled),
			"updated_at": time.Now(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrMerchantSiteNotOwned
	}
	return nil
}

// CountCustomSitesOfMerchant 商户当前占用的自有域名配额（未停用记录数）。
func (r *Repository) CountCustomSitesOfMerchant(merchantID string) (int64, error) {
	var used int64
	err := r.db.Model(&model.MerchantSite{}).
		Where("merchant_id = ? AND kind = ? AND status <> ?",
			merchantID, string(model.MerchantSiteKindCustom), string(model.MerchantSiteDisabled)).
		Count(&used).Error
	return used, err
}
