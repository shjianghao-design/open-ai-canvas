package database

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// legacyMerchantMigrations 是 1.7.2 多商户分支写入 schema_migrations 的 75-86 账本。
//
// 合并上游 1.8.7.2 后，75-86 被官方迁移占用（user_groups_pricing_currency … ark_asset_groups），
// 商户迁移整体顺延到 111-122。旧库若不先归档清理这批记录，MigrateSchema 走到 75 号时
// 会因为「名称不一致」直接报错拒绝启动，后面的官方迁移也永远补不上。
var legacyMerchantMigrations = []struct {
	version int64
	name    string
}{
	{75, "canvas_workflow_templates"},
	{76, "canvas_workflow_versioning"},
	{77, "canvas_workflow_catalog_metadata"},
	{78, "resource_cold_backup"},
	{79, "canvas_workflow_sample_assets_webp"},
	{80, "merchant_tenancy_base"},
	{81, "merchant_product_offering"},
	{82, "merchant_commission_ledger"},
	{83, "merchant_reconciliation_result"},
	{84, "merchant_agent_program"},
	{85, "merchant_site_domain_global"},
	{86, "merchant_site_custom_domain"},
}

// legacySchemaMigration 归档旧多商户账本，保留版本号、名称、校验和与原始应用时间以便追溯。
type legacySchemaMigration struct {
	Version   int64     `gorm:"primaryKey;column:version"`
	Name      string    `gorm:"column:name"`
	Checksum  string    `gorm:"column:checksum"`
	AppliedAt time.Time `gorm:"column:applied_at"`
}

func (legacySchemaMigration) TableName() string { return "schema_migrations_legacy_merchant" }

// relocateLegacyMerchantLedger 把 1.7.2 多商户账本的 75-86 记录搬到归档表并从 schema_migrations 删除。
//
// 判定只认「完整的多商户账本」：80 号必须是 merchant_tenancy_base。单租户库、以及已经是
// 新编号（111-122）的库都不会命中，因此可以重复执行。
func relocateLegacyMerchantLedger(tx *gorm.DB) error {
	var probe schemaMigration
	err := tx.First(&probe, "version = ?", 80).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取数据库迁移 80：%w", err)
	}
	if probe.Name != "merchant_tenancy_base" {
		return nil
	}
	if err := tx.AutoMigrate(&legacySchemaMigration{}); err != nil {
		return fmt.Errorf("初始化多商户旧账本归档表：%w", err)
	}
	for _, item := range legacyMerchantMigrations {
		var record schemaMigration
		err := tx.First(&record, "version = ?", item.version).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("读取数据库迁移 %d：%w", item.version, err)
		}
		if record.Name != item.name {
			return fmt.Errorf("多商户旧账本 %d 名称异常：记录为 %s，期望 %s", item.version, record.Name, item.name)
		}
		archived := legacySchemaMigration{Version: record.Version, Name: record.Name, Checksum: record.Checksum, AppliedAt: record.AppliedAt}
		if err := tx.Save(&archived).Error; err != nil {
			return fmt.Errorf("归档数据库迁移 %d：%w", item.version, err)
		}
		if err := tx.Delete(&schemaMigration{}, "version = ?", item.version).Error; err != nil {
			return fmt.Errorf("清理旧账本迁移 %d：%w", item.version, err)
		}
	}
	return nil
}
