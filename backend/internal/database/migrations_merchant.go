package database

import (
	"fmt"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// PlatformSelfMerchantSlug 平台自营商户的固定标识。
// 旧客户统一归入该商户；历史订单不补造商户分佣，不自动追发佣金。
const PlatformSelfMerchantSlug = "platform-self"

// migrateMerchantTenancyBase 建立多商户数据基础（M1）：
// 1. 建商户、站点域名、成员、VIP 规则、客户归属、归属历史表；
// 2. 创建平台自营商户（幂等）；
// 3. 旧客户回填归属到平台自营（不改动任何用户身份或资产数据）。
func migrateMerchantTenancyBase(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&model.Merchant{},
		&model.MerchantSite{},
		&model.MerchantMember{},
		&model.MerchantVIPRule{},
		&model.UserMerchantAssignment{},
		&model.MerchantAssignmentHistory{},
	); err != nil {
		return fmt.Errorf("创建商户表：%w", err)
	}

	var platform model.Merchant
	err := db.First(&platform, "slug = ?", PlatformSelfMerchantSlug).Error
	if err != nil {
		if err != gorm.ErrRecordNotFound {
			return fmt.Errorf("查询平台自营商户：%w", err)
		}
		platform = model.Merchant{
			Name:   "平台自营",
			Slug:   PlatformSelfMerchantSlug,
			Kind:   model.MerchantKindPlatformSelf,
			Status: model.MerchantStatusActive,
			Note:   "迁移 v62 创建：承载升级前全部存量客户归属",
		}
		if err := db.Create(&platform).Error; err != nil {
			return fmt.Errorf("创建平台自营商户：%w", err)
		}
	}
	if platform.Kind != model.MerchantKindPlatformSelf || platform.Status != model.MerchantStatusActive {
		return fmt.Errorf("平台自营商户状态异常：slug=%s kind=%s status=%s", platform.Slug, platform.Kind, platform.Status)
	}

	// 部分迁移升级用例只建了目标版本所需的表（没有 users），此时无可回填对象，
	// 跳过即可；真实库走到这一步 users 一定存在（由 1 号迁移建立）。
	if !db.Migrator().HasTable("users") {
		return nil
	}
	// 旧客户归属回填：只补缺失，不覆盖既有归属（幂等，可重复执行）。
	// 历史订单不回填商户快照——升级前订单保持原值，不补造历史分佣。
	//
	// assigned_at 优先沿用 users.created_at（保留客户注册时间语义），但列不一定存在：
	// 真实库由 1 号迁移建表必然有该列；而部分升级用例的历史库快照只建了 users(id, user_group)。
	// 迁移不能因此硬失败，缺失时退回 CURRENT_TIMESTAMP。
	assignedAt := "CURRENT_TIMESTAMP"
	if db.Migrator().HasColumn("users", "created_at") {
		assignedAt = "COALESCE(u.created_at, CURRENT_TIMESTAMP)"
	}
	backfill := fmt.Sprintf(`INSERT INTO user_merchant_assignments (user_id, merchant_id, version, assigned_at, updated_at)
		SELECT u.id, ?, 1, %s, CURRENT_TIMESTAMP
		FROM users u
		WHERE NOT EXISTS (SELECT 1 FROM user_merchant_assignments a WHERE a.user_id = u.id)`, assignedAt)
	if err := db.Exec(backfill, platform.ID).Error; err != nil {
		return fmt.Errorf("回填旧客户归属：%w", err)
	}
	return nil
}
