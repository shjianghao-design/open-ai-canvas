package database

import (
	"fmt"
	"testing"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// TestMigrateSchemaV86AddsSiteKindColumns v86 迁移后 MerchantSite 具备
// 自定义域名所需的 6 个新列，且 Domain 全局唯一索引未被破坏。
func TestMigrateSchemaV86AddsSiteKindColumns(t *testing.T) {
	db := merchantTestDB(t)
	if err := MigrateSchema(db); err != nil {
		t.Fatalf("fresh migrate: %v", err)
	}
	for _, column := range []string{
		"Kind", "VerifyToken", "ApplicantNote", "ReviewNote", "VerifiedBy", "RequestedAt",
	} {
		if !db.Migrator().HasColumn(&model.MerchantSite{}, column) {
			t.Fatalf("v86 did not add column merchant_sites.%s", column)
		}
	}
	// 既有全局唯一索引必须保留（v85 建立，v86 不得删或建错名）。
	if !db.Migrator().HasIndex(&model.MerchantSite{}, "idx_merchant_site_domain_global") {
		t.Fatal("v86 dropped the global domain unique index")
	}
}

// TestMigrateSchemaV86BackfillsLegacyKind 老库升级时按基域回填 Kind：
// 平台自有域 → subdomain，第三方域名 → custom，基域不可得 → 全部 subdomain。
func TestMigrateSchemaV86BackfillsLegacyKind(t *testing.T) {
	t.Run("base-domain-configured", func(t *testing.T) {
		t.Setenv("CANVAS_AGENT_BASE_DOMAIN", "creart.vip")
		t.Setenv("CANVAS_PUBLIC_BASE_URL", "")
		db := merchantTestDB(t)
		if err := MigrateSchema(db); err != nil {
			t.Fatalf("fresh migrate: %v", err)
		}
		seedLegacySites(t, db, "legacybase", []string{
			"legacybase.shop-1.creart.vip",
			"legacybase.creart.vip",
			"legacybase.shop-1.example.com",
			// 「基域是字符串后缀但不是域名边界」必须判 custom，不能被 HasSuffix 误伤。
			"legacybase.fakecreart.vip",
		})

		if err := migrateMerchantSiteCustomDomain(db); err != nil {
			t.Fatalf("re-apply v86: %v", err)
		}
		assertSiteKind(t, db, "legacybase.shop-1.creart.vip", model.MerchantSiteKindSubdomain)
		assertSiteKind(t, db, "legacybase.creart.vip", model.MerchantSiteKindSubdomain)
		assertSiteKind(t, db, "legacybase.shop-1.example.com", model.MerchantSiteKindCustom)
		assertSiteKind(t, db, "legacybase.fakecreart.vip", model.MerchantSiteKindCustom)
	})

	t.Run("base-domain-missing-defaults-subdomain", func(t *testing.T) {
		t.Setenv("CANVAS_AGENT_BASE_DOMAIN", "")
		t.Setenv("CANVAS_PUBLIC_BASE_URL", "")
		db := merchantTestDB(t)
		if err := MigrateSchema(db); err != nil {
			t.Fatalf("fresh migrate: %v", err)
		}
		seedLegacySites(t, db, "legacynobase", []string{"legacynobase.shop-1.example.com"})

		if err := migrateMerchantSiteCustomDomain(db); err != nil {
			t.Fatalf("re-apply v86: %v", err)
		}
		// 无法判定时统一 subdomain：误判成 custom 会让商户永远申请不了自有域名。
		assertSiteKind(t, db, "legacynobase.shop-1.example.com", model.MerchantSiteKindSubdomain)
	})

	t.Run("public-base-url-host-used", func(t *testing.T) {
		t.Setenv("CANVAS_AGENT_BASE_DOMAIN", "")
		t.Setenv("CANVAS_PUBLIC_BASE_URL", "https://www.other.example.net/app")
		db := merchantTestDB(t)
		if err := MigrateSchema(db); err != nil {
			t.Fatalf("fresh migrate: %v", err)
		}
		seedLegacySites(t, db, "legacypub", []string{
			"legacypub.a.other.example.net",
			"legacypub.a.example.com",
		})

		if err := migrateMerchantSiteCustomDomain(db); err != nil {
			t.Fatalf("re-apply v86: %v", err)
		}
		assertSiteKind(t, db, "legacypub.a.other.example.net", model.MerchantSiteKindSubdomain)
		assertSiteKind(t, db, "legacypub.a.example.com", model.MerchantSiteKindCustom)
	})
}

// TestMigrateSchemaV86Idempotent 迁移可重入：连续执行两次不改动数据、不报错。
func TestMigrateSchemaV86Idempotent(t *testing.T) {
	t.Setenv("CANVAS_AGENT_BASE_DOMAIN", "creart.vip")
	t.Setenv("CANVAS_PUBLIC_BASE_URL", "")
	db := merchantTestDB(t)
	if err := MigrateSchema(db); err != nil {
		t.Fatalf("fresh migrate: %v", err)
	}
	seedLegacySites(t, db, "idemv86", []string{
		"idemv86.a.creart.vip",
		"idemv86.a.example.com",
	})

	for i := 0; i < 2; i++ {
		if err := migrateMerchantSiteCustomDomain(db); err != nil {
			t.Fatalf("re-apply #%d: %v", i+1, err)
		}
	}
	assertSiteKind(t, db, "idemv86.a.creart.vip", model.MerchantSiteKindSubdomain)
	assertSiteKind(t, db, "idemv86.a.example.com", model.MerchantSiteKindCustom)

	var total int64
	if err := db.Model(&model.MerchantSite{}).Count(&total).Error; err != nil {
		t.Fatal(err)
	}
	if total != 2 {
		t.Fatalf("v86 re-run created rows: total=%d", total)
	}
}

// seedLegacySites 造 v85 形态的站点记录：无任何申请元数据，Kind 为默认值，
// 等价于本次迁移之前的历史行。
//
// 每条记录独立挂一个商户：真实存量库里同一商户若有多条第三方域名，v86 的
// 配额收敛会保留一条、其余置 disabled（见 dedupeCustomSiteQuota）；本测试只
// 验证 Kind 回填，用独立商户避免被收敛逻辑干扰。
func seedLegacySites(t *testing.T, db *gorm.DB, prefix string, domains []string) {
	t.Helper()
	platform := platformMerchantForTest(t, db)
	for index, domain := range domains {
		merchantID := fmt.Sprintf("%s-merchant-%d", prefix, index)
		if err := db.Create(&model.Merchant{
			ID:     merchantID,
			Name:   fmt.Sprintf("%s 商户 %d", prefix, index),
			Slug:   fmt.Sprintf("%s-%d", prefix, index),
			Kind:   model.MerchantKindResident,
			Status: model.MerchantStatusActive,
		}).Error; err != nil {
			t.Fatalf("seed merchant %s: %v", merchantID, err)
		}
		site := model.MerchantSite{
			ID:         fmt.Sprintf("%s-site-%d", prefix, index),
			MerchantID: merchantID,
			Domain:     domain,
			Status:     model.MerchantSiteVerified,
		}
		if err := db.Create(&site).Error; err != nil {
			t.Fatalf("seed site %s: %v", domain, err)
		}
	}
	_ = platform
}

// platformMerchantForTest 取迁移建好的平台自营商户。
func platformMerchantForTest(t *testing.T, db *gorm.DB) model.Merchant {
	t.Helper()
	var merchant model.Merchant
	if err := db.First(&merchant, "slug = ?", PlatformSelfMerchantSlug).Error; err != nil {
		t.Fatalf("platform merchant missing: %v", err)
	}
	return merchant
}

// assertSiteKind 断言指定域名的 Kind。
func assertSiteKind(t *testing.T, db *gorm.DB, domain string, want model.MerchantSiteKind) {
	t.Helper()
	var site model.MerchantSite
	if err := db.First(&site, "domain = ?", domain).Error; err != nil {
		t.Fatalf("query site %s: %v", domain, err)
	}
	if site.Kind != want {
		t.Fatalf("site %s kind=%q, want %q", domain, site.Kind, want)
	}
}
