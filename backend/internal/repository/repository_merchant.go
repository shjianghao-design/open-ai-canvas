package repository

import (
	"errors"
	"fmt"
	"time"

	"yingce/backend/internal/model"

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
)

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
	var merchant model.Merchant
	if err := db.First(&merchant, "slug = ?", PlatformSelfMerchantSlug).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPlatformMerchantMissing
		}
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
	return &assignment, nil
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
