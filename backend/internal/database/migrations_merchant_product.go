package database

import (
	"fmt"
	"time"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// migrateMerchantProductOffering M3：商品授权与商户报价。
//  1. 建商户商品授权、商户报价表；
//  2. BillingOrder 补商户报价快照与 D2 归因列（AutoMigrate 只加列，历史订单保持零值）；
//  3. 平台自营与既有入驻商户的 VIP1/2/3 规则初始化：0.9X/0.8X/0.7X → 9000/8000/7000 万分比
//     （CommissionBps 语义 = 相对商户标准售价的折扣率；实际消费金额 = 标准售价 × bps ÷ 10000）。
func migrateMerchantProductOffering(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&model.MerchantProductGrant{},
		&model.MerchantProductOffer{},
		&model.BillingOrder{},
	); err != nil {
		return fmt.Errorf("创建商户商品表：%w", err)
	}

	// VIP 档位初始化：只补缺失（按 merchant+level 幂等），不覆盖平台手工配置。
	// EffectiveFrom = 迁移时刻，历史订单按各自快照结算不受影响。
	now := time.Now().UTC()
	var merchants []model.Merchant
	if err := db.Find(&merchants).Error; err != nil {
		return fmt.Errorf("查询商户：%w", err)
	}
	vipBps := map[int]int64{1: 9000, 2: 8000, 3: 7000}
	for _, merchant := range merchants {
		for level, bps := range vipBps {
			var count int64
			if err := db.Model(&model.MerchantVIPRule{}).
				Where("merchant_id = ? AND level = ?", merchant.ID, level).
				Count(&count).Error; err != nil {
				return fmt.Errorf("查询 VIP 规则：%w", err)
			}
			if count > 0 {
				continue
			}
			rule := model.MerchantVIPRule{
				MerchantID:    merchant.ID,
				Version:       1,
				Level:         level,
				CommissionBps: bps,
				EffectiveFrom: now,
				CreatedBy:     "",
			}
			if err := db.Create(&rule).Error; err != nil {
				return fmt.Errorf("初始化 VIP%d 规则：%w", level, err)
			}
		}
	}
	return nil
}
