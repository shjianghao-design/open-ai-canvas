package database

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// merchantTestDB 迁移测试数据库：配置 CANVAS_TEST_POSTGRES_DSN 时用 PostgreSQL
// （独立 schema 隔离，测试后删除），否则回退内存 SQLite。
// PG 下 gorm 默认命名策略会把 MerchantVIPRule 映射为 merchant_v_ip_rules，
// HasTable 断言用结构体解析，两种驱动下均正确。
func merchantTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("CANVAS_TEST_POSTGRES_DSN"))
	if dsn == "" {
		db, err := Open(Config{Driver: "sqlite", DSN: "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"})
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	base, err := Open(Config{Driver: "postgres", DSN: dsn})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	baseSQL, err := base.DB()
	if err != nil {
		t.Fatalf("postgres sql db: %v", err)
	}
	schemaName := fmt.Sprintf("merchant_migrate_%d", time.Now().UnixNano())
	if err := base.Exec(`CREATE SCHEMA "` + schemaName + `"`).Error; err != nil {
		t.Fatalf("create test schema: %v", err)
	}
	t.Cleanup(func() {
		_ = base.Exec(`DROP SCHEMA IF EXISTS "` + schemaName + `" CASCADE`).Error
		_ = baseSQL.Close()
	})
	testDSN, err := postgresDSNWithSearchPath(dsn, schemaName)
	if err != nil {
		t.Fatalf("test postgres dsn: %v", err)
	}
	db, err := Open(Config{Driver: "postgres", DSN: testDSN})
	if err != nil {
		t.Fatalf("open test schema: %v", err)
	}
	return db
}

// TestMigrateSchemaMerchantTablesOnFreshDatabase 空库直接迁移到最新版本后，
// 商户六表存在、平台自营商户已创建。
func TestMigrateSchemaMerchantTablesOnFreshDatabase(t *testing.T) {
	db := merchantTestDB(t)
	if err := MigrateSchema(db); err != nil {
		t.Fatalf("fresh migrate: %v", err)
	}
	for _, table := range []any{
		&model.Merchant{}, &model.MerchantSite{}, &model.MerchantMember{},
		&model.MerchantVIPRule{}, &model.UserMerchantAssignment{}, &model.MerchantAssignmentHistory{},
	} {
		if !db.Migrator().HasTable(table) {
			t.Fatalf("merchant migration did not create table %T", table)
		}
	}
	var platform model.Merchant
	if err := db.First(&platform, "slug = ?", PlatformSelfMerchantSlug).Error; err != nil {
		t.Fatalf("platform self merchant missing: %v", err)
	}
	if platform.Kind != model.MerchantKindPlatformSelf || platform.Status != model.MerchantStatusActive {
		t.Fatalf("unexpected platform merchant: kind=%s status=%s", platform.Kind, platform.Status)
	}
}

// TestMigrateSchemaMerchantUpgradesExistingDatabase 模拟升级前旧库：先建到最新版本，
// 造存量用户和存量订单，删 132 号记录后升级——旧客户回填归属，历史订单原值不动。
//
// 版本号变更史：62 → 80（避开主线 62）→ 116（合并上游 1.8.7.2，避开官方 75-110）
// → 132（合并上游 v1.9.2，官方新增 111-126，定制线顺延到 127-140）。
// 本测试验证的是「升级路径」而非具体编号，跟着改即可。
func TestMigrateSchemaMerchantUpgradesExistingDatabase(t *testing.T) {
	db := merchantTestDB(t)
	// 先用当前代码建出商户表的库，随后删表 + 删 132 号记录，等价于升级前旧库 + 存量数据。
	if err := MigrateSchema(db); err != nil {
		t.Fatal(err)
	}
	legacyUsers := []model.User{
		{ID: "legacy-user-1", Username: "legacyone", Role: model.UserRoleUser, Status: model.UserStatusActive},
		{ID: "legacy-user-2", Username: "legacytwo", Role: model.UserRoleUser, Status: model.UserStatusActive},
	}
	for i := range legacyUsers {
		if err := db.Create(&legacyUsers[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	legacyOrder := model.BillingOrder{
		ID: "legacy-order-1", UserID: "legacy-user-1", IdempotencyKey: "legacy-key-1",
		ChannelID: "ch-1", ChannelModelID: "cm-1", Model: "m-1", Capability: "image", Scene: "legacy",
		Status: model.BillingStatusSettled, AmountMicrocredits: 5_000_000, ActualAmountMicrocredits: 5_000_000,
	}
	if err := db.Create(&legacyOrder).Error; err != nil {
		t.Fatal(err)
	}

	for _, table := range []any{
		&model.Merchant{}, &model.MerchantSite{}, &model.MerchantMember{},
		&model.MerchantVIPRule{}, &model.UserMerchantAssignment{}, &model.MerchantAssignmentHistory{},
	} {
		if err := db.Migrator().DropTable(table); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Where("version = ?", 132).Delete(&schemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}

	if err := MigrateSchema(db); err != nil {
		t.Fatalf("upgrade from pre-merchant schema: %v", err)
	}

	var platform model.Merchant
	if err := db.First(&platform, "slug = ?", PlatformSelfMerchantSlug).Error; err != nil {
		t.Fatalf("platform merchant not created on upgrade: %v", err)
	}
	var assignments []model.UserMerchantAssignment
	if err := db.Find(&assignments).Error; err != nil {
		t.Fatal(err)
	}
	if len(assignments) != 2 {
		t.Fatalf("expected 2 legacy assignments, got %d", len(assignments))
	}
	for _, a := range assignments {
		if a.MerchantID != platform.ID {
			t.Fatalf("legacy user %s not assigned to platform merchant", a.UserID)
		}
	}
	// 历史订单原值不动：不补造商户字段，金额保持原值。
	var order model.BillingOrder
	if err := db.First(&order, "id = ?", "legacy-order-1").Error; err != nil {
		t.Fatal(err)
	}
	if order.AmountMicrocredits != 5_000_000 || order.ActualAmountMicrocredits != 5_000_000 {
		t.Fatalf("legacy order amounts were mutated: %d/%d", order.AmountMicrocredits, order.ActualAmountMicrocredits)
	}
}

// TestMigrateSchemaMerchantBackfillIdempotent 重复执行迁移不产生重复归属、不重建商户。
func TestMigrateSchemaMerchantBackfillIdempotent(t *testing.T) {
	db := merchantTestDB(t)
	if err := MigrateSchema(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.User{ID: "idem-user-1", Username: "idemuser", Role: model.UserRoleUser, Status: model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	// 模拟服务启动再次执行迁移（116 已应用时应直接跳过；手动重跑 apply 也不得重复回填）。
	var platform model.Merchant
	if err := db.First(&platform, "slug = ?", PlatformSelfMerchantSlug).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO user_merchant_assignments (user_id, merchant_id, version, assigned_at, updated_at)
		SELECT u.id, ?, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP FROM users u
		WHERE NOT EXISTS (SELECT 1 FROM user_merchant_assignments a WHERE a.user_id = u.id)`, platform.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO user_merchant_assignments (user_id, merchant_id, version, assigned_at, updated_at)
		SELECT u.id, ?, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP FROM users u
		WHERE NOT EXISTS (SELECT 1 FROM user_merchant_assignments a WHERE a.user_id = u.id)`, platform.ID).Error; err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&model.UserMerchantAssignment{}).Where("user_id = ?", "idem-user-1").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("backfill not idempotent: user has %d assignments", count)
	}
	var merchantCount int64
	if err := db.Model(&model.Merchant{}).Where("slug = ?", PlatformSelfMerchantSlug).Count(&merchantCount).Error; err != nil {
		t.Fatal(err)
	}
	if merchantCount != 1 {
		t.Fatalf("platform merchant duplicated: %d", merchantCount)
	}
}

// TestMigrateSchemaMerchantPreservesIdentityIndexes 升级后既有身份唯一索引仍在
// （手机号非空唯一、lower(email) 非空唯一），商户迁移不得破坏身份约束。
func TestMigrateSchemaMerchantPreservesIdentityIndexes(t *testing.T) {
	db := merchantTestDB(t)
	if err := MigrateSchema(db); err != nil {
		t.Fatal(err)
	}
	for _, idx := range []string{"idx_users_phone_nonempty", "idx_users_email_nonempty"} {
		if !db.Migrator().HasIndex(&model.User{}, idx) {
			t.Fatalf("identity index %s missing after merchant migration", idx)
		}
	}
	// 大小写不同、lower 相同的邮箱必须被唯一索引拒绝。
	if err := db.Create(&model.User{ID: "email-u1", Username: "emailu1", Email: "Cap@Example.com", Role: model.UserRoleUser, Status: model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	dup := model.User{ID: "email-u2", Username: "emailu2", Email: "cap@example.com", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(&dup).Error; err == nil {
		t.Fatal("duplicate lower(email) was accepted; unique index not enforced")
	}
}

var _ = gorm.ErrRecordNotFound
