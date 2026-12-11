package database

import (
	"testing"
	"time"

	"gorm.io/gorm"
	"yingce/backend/internal/kernel"
)

func openMerchantLedgerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := Open(Config{Driver: "sqlite", DSN: "file:" + kernel.NewID() + "?mode=memory&cache=shared"})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

// 全新库必须能从 0 一路跑到 140（合并 v1.9.2 后的末位版本），并且商户表与工作流迁移都落在新编号上。
// 编号沿革：定制线依次占用 75-86 → 111-124 → 127-140，本断言随之三次平移。
func TestMigrateSchemaFreshDatabaseReachesMerchantLedgerTail(t *testing.T) {
	db := openMerchantLedgerTestDB(t)
	if err := MigrateSchema(db); err != nil {
		t.Fatalf("migrate fresh database: %v", err)
	}
	status, err := ReadSchemaStatus(db)
	if err != nil || !status.Ready || status.Current != CurrentSchemaVersion {
		t.Fatalf("unexpected schema status: %+v %v", status, err)
	}
	if !db.Migrator().HasTable("merchants") && !db.Migrator().HasTable("Merchant") {
		t.Fatal("merchant base table missing after migration")
	}
	for _, want := range []struct {
		version int64
		name    string
	}{{127, "canvas_workflow_templates"}, {132, "merchant_tenancy_base"}, {138, "merchant_site_custom_domain"}} {
		var record schemaMigration
		if err := db.First(&record, "version = ?", want.version).Error; err != nil {
			t.Fatalf("read migration %d: %v", want.version, err)
		}
		if record.Name != want.name {
			t.Fatalf("migration %d name = %s, want %s", want.version, record.Name, want.name)
		}
	}
	// 新编号库不应命中旧账本归档，归档表不存在或无记录。
	if db.Migrator().HasTable("schema_migrations_legacy_merchant") {
		var count int64
		if err := db.Table("schema_migrations_legacy_merchant").Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("fresh database archived %d merchant ledger rows", count)
		}
	}
}

// 1.7.2 多商户库把 75-86 记成了商户迁移，升级时必须先归档再补跑官方 75-110。
func TestMigrateSchemaRelocatesLegacyMerchantLedger(t *testing.T) {
	db := openMerchantLedgerTestDB(t)
	if err := db.AutoMigrate(&schemaMigration{}); err != nil {
		t.Fatal(err)
	}
	appliedAt := time.Now().Add(-24 * time.Hour)
	for _, item := range legacyMerchantMigrations {
		record := schemaMigration{Version: item.version, Name: item.name, Checksum: "sha256:legacy-" + item.name, AppliedAt: appliedAt}
		if err := db.Create(&record).Error; err != nil {
			t.Fatalf("seed legacy ledger %d: %v", item.version, err)
		}
	}
	if err := MigrateSchema(db); err != nil {
		t.Fatalf("migrate legacy merchant database: %v", err)
	}
	status, err := ReadSchemaStatus(db)
	if err != nil || !status.Ready || status.Current != CurrentSchemaVersion {
		t.Fatalf("unexpected schema status: %+v %v", status, err)
	}
	var archived int64
	if err := db.Table("schema_migrations_legacy_merchant").Count(&archived).Error; err != nil {
		t.Fatal(err)
	}
	if archived != int64(len(legacyMerchantMigrations)) {
		t.Fatalf("archived %d rows, want %d", archived, len(legacyMerchantMigrations))
	}
	var official schemaMigration
	if err := db.First(&official, "version = ?", 80).Error; err != nil {
		t.Fatalf("read official migration 80: %v", err)
	}
	if official.Name != "payment_order_charge_method" {
		t.Fatalf("migration 80 name = %s, want payment_order_charge_method", official.Name)
	}
	// 重复执行必须稳定：归档不重复写入，迁移全部判定已应用。
	if err := MigrateSchema(db); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if err := db.Table("schema_migrations_legacy_merchant").Count(&archived).Error; err != nil {
		t.Fatal(err)
	}
	if archived != int64(len(legacyMerchantMigrations)) {
		t.Fatalf("archived rows changed on rerun: %d", archived)
	}
}

// 单站库（80 号是官方迁移）不能被误判成多商户旧账本。
func TestRelocateLegacyMerchantLedgerIgnoresSingleSiteDatabase(t *testing.T) {
	db := openMerchantLedgerTestDB(t)
	if err := db.AutoMigrate(&schemaMigration{}); err != nil {
		t.Fatal(err)
	}
	record := schemaMigration{Version: 80, Name: "payment_order_charge_method", Checksum: "sha256:payment-order-charge-method-v80-20261104", AppliedAt: time.Now()}
	if err := db.Create(&record).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return relocateLegacyMerchantLedger(tx) }); err != nil {
		t.Fatalf("relocate: %v", err)
	}
	var reloaded schemaMigration
	if err := db.First(&reloaded, "version = ?", 80).Error; err != nil {
		t.Fatalf("official migration 80 was removed: %v", err)
	}
	if db.Migrator().HasTable("schema_migrations_legacy_merchant") {
		var count int64
		if err := db.Table("schema_migrations_legacy_merchant").Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("single site database archived %d rows", count)
		}
	}
}
