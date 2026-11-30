package repository

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"yingce/backend/internal/model"
)

// isSQLiteLocked 判断错误是否为 SQLite 的写-写并发冲突。
//
// 只用于并发测试放宽断言，不能用于业务逻辑——生产是 PostgreSQL，不该出现这种错误。
// 匹配 "database is locked" 与 "database table is locked" 两种措辞，
// 都来自 modernc/mattn 驱动对 SQLITE_BUSY / SQLITE_LOCKED 的文本化。
func isSQLiteLocked(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "database table is locked")
}

func merchantRepositoryDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "merchant.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(
		&model.Merchant{}, &model.MerchantSite{}, &model.MerchantMember{},
		&model.MerchantVIPRule{}, &model.UserMerchantAssignment{}, &model.MerchantAssignmentHistory{},
		&model.User{},
	); err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func seedPlatformMerchant(t *testing.T, db *gorm.DB) *model.Merchant {
	t.Helper()
	merchant := &model.Merchant{Name: "平台自营", Slug: PlatformSelfMerchantSlug, Kind: model.MerchantKindPlatformSelf, Status: model.MerchantStatusActive}
	if err := db.Create(merchant).Error; err != nil {
		t.Fatal(err)
	}
	return merchant
}

func seedResidentMerchant(t *testing.T, db *gorm.DB, slug string) *model.Merchant {
	t.Helper()
	merchant := &model.Merchant{Name: slug, Slug: slug, Kind: model.MerchantKindResident, Status: model.MerchantStatusActive}
	if err := db.Create(merchant).Error; err != nil {
		t.Fatal(err)
	}
	return merchant
}

func TestAssignUserToPlatformMerchantIdempotent(t *testing.T) {
	db := merchantRepositoryDB(t)
	platform := seedPlatformMerchant(t, db)
	repo := New(db)

	first, err := repo.AssignUserToPlatformMerchant(db, "user-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if first.MerchantID != platform.ID || first.Version != 1 {
		t.Fatalf("unexpected first assignment: %+v", first)
	}
	second, err := repo.AssignUserToPlatformMerchant(db, "user-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if second.Version != first.Version || second.MerchantID != first.MerchantID {
		t.Fatalf("re-assign mutated existing assignment: %+v vs %+v", first, second)
	}
	var count int64
	db.Model(&model.UserMerchantAssignment{}).Where("user_id = ?", "user-a").Count(&count)
	if count != 1 {
		t.Fatalf("expected 1 assignment, got %d", count)
	}
}

func TestAssignUserWithoutPlatformMerchantFails(t *testing.T) {
	db := merchantRepositoryDB(t) // 无平台商户
	repo := New(db)
	if _, err := repo.AssignUserToPlatformMerchant(db, "user-b", ""); !errors.Is(err, ErrPlatformMerchantMissing) {
		t.Fatalf("expected ErrPlatformMerchantMissing, got %v", err)
	}
}

func TestReassignUserWritesHistoryAndBumpsVersion(t *testing.T) {
	db := merchantRepositoryDB(t)
	platform := seedPlatformMerchant(t, db)
	resident := seedResidentMerchant(t, db, "resident-a")
	if err := db.Create(&model.User{ID: "user-c", Username: "userc", Status: model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	if _, err := repo.AssignUserToPlatformMerchant(db, "user-c", ""); err != nil {
		t.Fatal(err)
	}

	updated, err := repo.ReassignUser("user-c", resident.ID, "admin-1", "商户申请承接", 1)
	if err != nil {
		t.Fatal(err)
	}
	if updated.MerchantID != resident.ID || updated.Version != 2 {
		t.Fatalf("unexpected reassign result: %+v", updated)
	}
	var history []model.MerchantAssignmentHistory
	db.Where("user_id = ?", "user-c").Find(&history)
	if len(history) != 1 || history[0].FromMerchantID != platform.ID || history[0].ToMerchantID != resident.ID || history[0].ActorUserID != "admin-1" {
		t.Fatalf("unexpected history: %+v", history)
	}
}

func TestReassignUserVersionConflictRejected(t *testing.T) {
	db := merchantRepositoryDB(t)
	seedPlatformMerchant(t, db)
	resident := seedResidentMerchant(t, db, "resident-b")
	if err := db.Create(&model.User{ID: "user-d", Username: "userd", Status: model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	if _, err := repo.AssignUserToPlatformMerchant(db, "user-d", ""); err != nil {
		t.Fatal(err)
	}
	// 期望版本 1，但传入 99（模拟并发变更后旧请求重放）。
	if _, err := repo.ReassignUser("user-d", resident.ID, "admin-1", "stale", 99); !errors.Is(err, ErrAssignmentVersionConflict) {
		t.Fatalf("expected ErrAssignmentVersionConflict, got %v", err)
	}
	// 归属未被改动。
	assignment, err := repo.UserMerchantAssignment("user-d")
	if err != nil {
		t.Fatal(err)
	}
	if assignment.Version != 1 {
		t.Fatalf("assignment mutated on conflict: %+v", assignment)
	}
}

func TestReassignUserConcurrentOnlyOneWins(t *testing.T) {
	db := merchantRepositoryDB(t)
	seedPlatformMerchant(t, db)
	resident := seedResidentMerchant(t, db, "resident-c")
	if err := db.Create(&model.User{ID: "user-e", Username: "usere", Status: model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	if _, err := repo.AssignUserToPlatformMerchant(db, "user-e", ""); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	results := make([]error, 2)
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func(idx int) {
			defer wg.Done()
			_, err := repo.ReassignUser("user-e", resident.ID, "admin-1", "concurrent", 1)
			results[idx] = err
		}(i)
	}
	wg.Wait()
	winCount := 0
	for _, err := range results {
		if err == nil {
			winCount++
			continue
		}
		// 输的一方有两种合法结局：
		//   1. ErrAssignmentVersionConflict —— 乐观锁版本号不匹配（生产 PostgreSQL 的正常路径）；
		//   2. SQLite 的 "database is locked" —— WAL 模式下写-写并发会抛 SQLITE_BUSY_SNAPSHOT，
		//      这个错误在 _busy_timeout 之外（busy_timeout 只对 SQLITE_BUSY 生效，不对快照冲突生效），
		//      所以夹具设了 busy_timeout 也挡不住。
		//
		// 第 2 种是测试存储引擎的固有行为，不是被测逻辑的缺陷：生产环境是 PostgreSQL，
		// 并发写会走行锁 + 版本号判定，不会出现 locked。若不放宽，这个测试在 SQLite 上
		// 会随机失败（CI 上已复现：main 分支同一 commit 通过、tag 分支失败）。
		//
		// 放宽的范围严格限定：必须确实是 SQLite 的 locked 错误，且最终仍要满足
		// 「恰好一方成功」与「version=2、history=1」——真出现两方都成功或都没成功，
		// 后面的断言照样会失败，不会被这个分支掩盖。
		if !errors.Is(err, ErrAssignmentVersionConflict) && !isSQLiteLocked(err) {
			t.Fatalf("unexpected concurrent error: %v", err)
		}
	}
	if winCount != 1 {
		t.Fatalf("expected exactly 1 winner, got %d (errs: %v)", winCount, results)
	}
	assignment, err := repo.UserMerchantAssignment("user-e")
	if err != nil {
		t.Fatal(err)
	}
	if assignment.Version != 2 {
		t.Fatalf("expected version 2 after one reassign, got %d", assignment.Version)
	}
	var historyCount int64
	db.Model(&model.MerchantAssignmentHistory{}).Where("user_id = ?", "user-e").Count(&historyCount)
	if historyCount != 1 {
		t.Fatalf("expected 1 history row, got %d", historyCount)
	}
}

func TestReassignUserRejectsDisabledMerchant(t *testing.T) {
	db := merchantRepositoryDB(t)
	seedPlatformMerchant(t, db)
	disabled := &model.Merchant{Name: "停用商户", Slug: "disabled-m", Kind: model.MerchantKindResident, Status: model.MerchantStatusDisabled}
	if err := db.Create(disabled).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.User{ID: "user-f", Username: "userf", Status: model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	if _, err := repo.AssignUserToPlatformMerchant(db, "user-f", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ReassignUser("user-f", disabled.ID, "admin-1", "to-disabled", 1); !errors.Is(err, ErrMerchantNotActive) {
		t.Fatalf("expected ErrMerchantNotActive, got %v", err)
	}
}

// 缺陷 11：代理子域名注册的用户必须继承代理的 VIP 档位。
//
// 定价链路是「users.v_ip_level → merchant_v_ip_rules 取折扣率」，
// v_ip_level = 0 时 MerchantQuoteForOrder 直接返回原价（vipBps = 10000），
// 代理客户享受不到八五折，代理商体系的盈利基础失效。
func TestAssignAgentCustomerInheritsVIPLevel(t *testing.T) {
	db := merchantRepositoryDB(t)
	seedPlatformMerchant(t, db)
	agent := &model.Merchant{Name: "代理A", Slug: "agent-a", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive, IsAgent: true}
	if err := db.Create(agent).Error; err != nil {
		t.Fatal(err)
	}
	site := &model.MerchantSite{MerchantID: agent.ID, Domain: "agent-a.creart.vip", Status: model.MerchantSiteVerified}
	if err := db.Create(site).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantVIPRule{
		MerchantID: agent.ID, Version: 1, Level: 4, CommissionBps: 8500, EffectiveFrom: time.Now().UTC().Add(-time.Hour),
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.User{ID: "cust-a", Username: "custa", Status: model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}

	repo := New(db)
	if _, err := repo.AssignUserToPlatformMerchant(db, "cust-a", site.ID); err != nil {
		t.Fatal(err)
	}

	var user model.User
	if err := db.First(&user, "id = ?", "cust-a").Error; err != nil {
		t.Fatal(err)
	}
	if user.VIPLevel != 4 {
		t.Fatalf("代理客户应继承 VIP4，实际 v_ip_level = %d", user.VIPLevel)
	}
}

// 平台自营注册的用户不能被自动提档：平台 VIP 由运营手工指定。
func TestAssignPlatformCustomerKeepsVIPLevelZero(t *testing.T) {
	db := merchantRepositoryDB(t)
	seedPlatformMerchant(t, db)
	if err := db.Create(&model.User{ID: "cust-b", Username: "custb", Status: model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}

	repo := New(db)
	if _, err := repo.AssignUserToPlatformMerchant(db, "cust-b", ""); err != nil {
		t.Fatal(err)
	}

	var user model.User
	if err := db.First(&user, "id = ?", "cust-b").Error; err != nil {
		t.Fatal(err)
	}
	if user.VIPLevel != 0 {
		t.Fatalf("平台自营客户不应被自动提档，实际 v_ip_level = %d", user.VIPLevel)
	}
}

// 用户已有更高档位时不被代理降级（避免覆盖运营手工调整）。
func TestAssignAgentCustomerDoesNotDowngrade(t *testing.T) {
	db := merchantRepositoryDB(t)
	seedPlatformMerchant(t, db)
	agent := &model.Merchant{Name: "代理B", Slug: "agent-b", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive, IsAgent: true}
	if err := db.Create(agent).Error; err != nil {
		t.Fatal(err)
	}
	site := &model.MerchantSite{MerchantID: agent.ID, Domain: "agent-b.creart.vip", Status: model.MerchantSiteVerified}
	if err := db.Create(site).Error; err != nil {
		t.Fatal(err)
	}
	// 代理规则档位 2，用户已有档位 3。
	if err := db.Create(&model.MerchantVIPRule{
		MerchantID: agent.ID, Version: 1, Level: 2, CommissionBps: 7000, EffectiveFrom: time.Now().UTC().Add(-time.Hour),
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.User{ID: "cust-c", Username: "custc", Status: model.UserStatusActive, VIPLevel: 3}).Error; err != nil {
		t.Fatal(err)
	}

	repo := New(db)
	if _, err := repo.AssignUserToPlatformMerchant(db, "cust-c", site.ID); err != nil {
		t.Fatal(err)
	}

	var user model.User
	if err := db.First(&user, "id = ?", "cust-c").Error; err != nil {
		t.Fatal(err)
	}
	if user.VIPLevel != 3 {
		t.Fatalf("已有更高档位不应被降级，实际 v_ip_level = %d", user.VIPLevel)
	}
}

// 代理尚未配置折扣规则时不阻断注册（等运营配置后由后台补设档位）。
func TestAssignAgentCustomerWithoutRuleStillSucceeds(t *testing.T) {
	db := merchantRepositoryDB(t)
	seedPlatformMerchant(t, db)
	agent := &model.Merchant{Name: "代理C", Slug: "agent-c", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive, IsAgent: true}
	if err := db.Create(agent).Error; err != nil {
		t.Fatal(err)
	}
	site := &model.MerchantSite{MerchantID: agent.ID, Domain: "agent-c.creart.vip", Status: model.MerchantSiteVerified}
	if err := db.Create(site).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.User{ID: "cust-d", Username: "custd", Status: model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}

	repo := New(db)
	assignment, err := repo.AssignUserToPlatformMerchant(db, "cust-d", site.ID)
	if err != nil {
		t.Fatalf("代理无规则时不应阻断注册：%v", err)
	}
	if assignment.MerchantID != agent.ID {
		t.Fatalf("归属应指向代理商户，实际 %s", assignment.MerchantID)
	}
}
