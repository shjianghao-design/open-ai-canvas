package database

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// legacyCustomMigrations 是定制线在「第二轮撞号」之前写入 schema_migrations 的 111-124 账本。
//
// 编号沿革：
//   - 第一轮：多商户栈最初占用 75-86，与上游 v1.8.7.2 撞号 → 顺延到 111-122（见 migrations_merchant_ledger.go）。
//   - 第二轮：上游 v1.9.2 新增的官方迁移正好又是 111-126，与定制线 111-124 二次撞号
//     → 定制线再顺延到 127-140。
//
// 生产库（open_ai_canvas_mc）的账本里 111-124 记的是下面这批定制线名称，若不先归档，
// 官方 111（redeem_batch_limits_and_capability_pools）会因为「名称不一致」直接让 MigrateSchema
// 报错回滚；反之若放过名称校验，官方迁移会被判定「已应用」而静默跳过，capability pools
// 等列永远补不上，直到业务命中才炸。
var legacyCustomMigrations = []struct {
	version int64
	name    string
}{
	{111, "canvas_workflow_templates"},
	{112, "canvas_workflow_versioning"},
	{113, "canvas_workflow_catalog_metadata"},
	{114, "resource_cold_backup"},
	{115, "canvas_workflow_sample_assets_webp"},
	{116, "merchant_tenancy_base"},
	{117, "merchant_product_offering"},
	{118, "merchant_commission_ledger"},
	{119, "merchant_reconciliation_result"},
	{120, "merchant_agent_program"},
	{121, "merchant_site_domain_global"},
	{122, "merchant_site_custom_domain"},
	{123, "portrait_library"},
	{124, "portrait_library_assets"},
}

// legacyCustomSchemaMigration 归档旧定制线账本，保留版本号、名称、校验和与原始应用时间以便追溯。
type legacyCustomSchemaMigration struct {
	Version   int64     `gorm:"primaryKey;column:version"`
	Name      string    `gorm:"column:name"`
	Checksum  string    `gorm:"column:checksum"`
	AppliedAt time.Time `gorm:"column:applied_at"`
}

func (legacyCustomSchemaMigration) TableName() string { return "schema_migrations_legacy_custom" }

// relocateLegacyCustomLedger 把定制线 111-124 的旧账本搬进归档表并从 schema_migrations 删除。
//
// 判定只认「完整的定制线旧账本」：111 号必须是 canvas_workflow_templates。三种库都不会命中：
//   - 全新库（没有任何记录）；
//   - 未升级过的单租户库（111 是官方 redeem_batch_limits_and_capability_pools，或压根没到 111）；
//   - 已经归档过一次并重跑到 127-140 的库（111 已是官方名称）。
//
// 因此可以重复执行。逐条比对名称，一旦发现 111 命中但后续某条对不上，说明账本被手工改过，
// 直接报错而不是猜——静默吞掉会导致后续迁移计划整体错位。
func relocateLegacyCustomLedger(tx *gorm.DB) error {
	var probe schemaMigration
	err := tx.First(&probe, "version = ?", 111).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取数据库迁移 111：%w", err)
	}
	if probe.Name != "canvas_workflow_templates" {
		return nil
	}
	if err := tx.AutoMigrate(&legacyCustomSchemaMigration{}); err != nil {
		return fmt.Errorf("初始化定制线旧账本归档表：%w", err)
	}
	for _, item := range legacyCustomMigrations {
		var record schemaMigration
		err := tx.First(&record, "version = ?", item.version).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("读取数据库迁移 %d：%w", item.version, err)
		}
		if record.Name != item.name {
			return fmt.Errorf("定制线旧账本 %d 名称异常：记录为 %s，期望 %s", item.version, record.Name, item.name)
		}
		archived := legacyCustomSchemaMigration{Version: record.Version, Name: record.Name, Checksum: record.Checksum, AppliedAt: record.AppliedAt}
		if err := tx.Save(&archived).Error; err != nil {
			return fmt.Errorf("归档数据库迁移 %d：%w", item.version, err)
		}
		if err := tx.Delete(&schemaMigration{}, "version = ?", item.version).Error; err != nil {
			return fmt.Errorf("清理旧账本迁移 %d：%w", item.version, err)
		}
	}
	return nil
}
