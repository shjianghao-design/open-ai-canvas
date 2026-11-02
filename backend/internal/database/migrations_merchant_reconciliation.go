package database

import (
	"fmt"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// migrateMerchantReconciliation M5：对账与资损扫描结果落库。
// 只建观测表，不改任何账本/订单表；历史数据无需回填。
func migrateMerchantReconciliation(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&model.MerchantReconciliationRun{},
		&model.MerchantReconciliationIssue{},
	); err != nil {
		return fmt.Errorf("创建对账扫描结果表：%w", err)
	}
	return nil
}
