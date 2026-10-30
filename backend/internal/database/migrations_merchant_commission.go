package database

import (
	"fmt"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// migrateMerchantCommissionLedger M4：消费佣金与可追溯账本。
// 1. 建佣金账本表（幂等键：billing_order_id + settlement_round 唯一）；
// 2. Merchant 补 commission_bps 列（默认 0 = 不计佣）；
// 3. users 补 vip_level 列（默认 0 = 无档位无折扣）。
// 历史订单（无商户快照）不补造佣金记录，保持原值。
func migrateMerchantCommissionLedger(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&model.MerchantCommissionLedger{},
		&model.Merchant{},
		&model.User{},
	); err != nil {
		return fmt.Errorf("创建佣金账本：%w", err)
	}
	return nil
}
