package app

import (
	"errors"
	"path/filepath"
	"testing"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func merchantServiceDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "merchant-svc.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(
		&model.Merchant{}, &model.MerchantSite{}, &model.MerchantMember{},
		&model.MerchantVIPRule{}, &model.UserMerchantAssignment{}, &model.MerchantAssignmentHistory{},
		&model.User{}, &model.AdminAuditEvent{},
	); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func seedMerchantWorld(t *testing.T, db *gorm.DB) (svc *Service, platform *model.Merchant, resident *model.Merchant, admin *model.User) {
	t.Helper()
	platform = &model.Merchant{Name: "平台自营", Slug: "platform-self", Kind: model.MerchantKindPlatformSelf, Status: model.MerchantStatusActive}
	if err := db.Create(platform).Error; err != nil {
		t.Fatal(err)
	}
	resident = &model.Merchant{Name: "入驻甲", Slug: "resident-jia", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive}
	if err := db.Create(resident).Error; err != nil {
		t.Fatal(err)
	}
	admin = &model.User{ID: kernel.NewID(), Username: "admin", Role: model.UserRoleAdmin, Status: model.UserStatusActive}
	if err := db.Create(admin).Error; err != nil {
		t.Fatal(err)
	}
	plain := &model.User{ID: kernel.NewID(), Username: "plain", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(plain).Error; err != nil {
		t.Fatal(err)
	}
	svc = &Service{repo: repository.New(db)}
	return svc, platform, resident, admin
}

// --- 权限判定 ---

func TestRequireMerchantAdminPlatformAdminPasses(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, resident, admin := seedMerchantWorld(t, db)
	member, err := svc.RequireMerchantAdmin(admin, resident.ID)
	if err != nil {
		t.Fatal(err)
	}
	if member != nil {
		t.Fatalf("platform admin should not need member record, got %+v", member)
	}
}

func TestRequireMerchantAdminNonMemberDenied(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, resident, _ := seedMerchantWorld(t, db)
	plain := &model.User{ID: "plain-u", Username: "plain-u", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if _, err := svc.RequireMerchantAdmin(plain, resident.ID); !errors.Is(err, ErrMerchantAccessDenied) {
		t.Fatalf("expected ErrMerchantAccessDenied, got %v", err)
	}
}

func TestRequireMerchantAdminOwnerAndManagerPass(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, resident, _ := seedMerchantWorld(t, db)
	owner := &model.User{ID: "owner-u", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(owner).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantMember{ID: kernel.NewID(), MerchantID: resident.ID, UserID: owner.ID, Role: model.MerchantMemberOwner, Status: model.MerchantMemberActive}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RequireMerchantAdmin(owner, resident.ID); err != nil {
		t.Fatalf("owner should pass: %v", err)
	}
	manager := &model.User{ID: "manager-u", Username: "manager-u", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(manager).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantMember{ID: kernel.NewID(), MerchantID: resident.ID, UserID: manager.ID, Role: model.MerchantMemberManager, Status: model.MerchantMemberActive}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RequireMerchantAdmin(manager, resident.ID); err != nil {
		t.Fatalf("manager should pass: %v", err)
	}
}

func TestRequireMerchantAdminDisabledMemberDenied(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, resident, _ := seedMerchantWorld(t, db)
	owner := &model.User{ID: "owner-x", Username: "owner-x", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(owner).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantMember{ID: kernel.NewID(), MerchantID: resident.ID, UserID: owner.ID, Role: model.MerchantMemberOwner, Status: model.MerchantMemberDisabled}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RequireMerchantAdmin(owner, resident.ID); !errors.Is(err, ErrMerchantAccessDenied) {
		t.Fatalf("disabled member should be denied, got %v", err)
	}
}

func TestRequireMerchantAdminCrossMerchantDenied(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, resident, _ := seedMerchantWorld(t, db)
	other := &model.Merchant{Name: "入驻乙", Slug: "resident-yi", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive}
	if err := db.Create(other).Error; err != nil {
		t.Fatal(err)
	}
	owner := &model.User{ID: "owner-y", Username: "owner-y", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(owner).Error; err != nil {
		t.Fatal(err)
	}
	// owner 属于 resident，访问 other 商户必须被拒。
	if err := db.Create(&model.MerchantMember{ID: kernel.NewID(), MerchantID: resident.ID, UserID: owner.ID, Role: model.MerchantMemberOwner, Status: model.MerchantMemberActive}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RequireMerchantAdmin(owner, other.ID); !errors.Is(err, ErrMerchantAccessDenied) {
		t.Fatalf("cross-merchant access should be denied, got %v", err)
	}
}

// --- Host 识别 ---

func TestNormalizeSiteHost(t *testing.T) {
	cases := map[string]string{
		"a.example.com:8443":  "a.example.com",
		"  B.Example.COM  ":   "b.example.com",
		"[::1]:8080":          "[::1]",
		"::1":                 "::1", // 裸 IPv6 不误去
		"shop.example.com.":   "shop.example.com",
		"":                    "",
	}
	for input, want := range cases {
		if got := NormalizeSiteHost(input); got != want {
			t.Fatalf("NormalizeSiteHost(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestResolveSiteByHostVerifiedHit(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, resident, _ := seedMerchantWorld(t, db)
	if err := db.Create(&model.MerchantSite{ID: kernel.NewID(), MerchantID: resident.ID, Domain: "shop.jia.com", Status: model.MerchantSiteVerified}).Error; err != nil {
		t.Fatal(err)
	}
	site, err := svc.ResolveSiteByHost("Shop.Jia.com:443")
	if err != nil {
		t.Fatal(err)
	}
	if site == nil || site.MerchantID != resident.ID {
		t.Fatalf("expected verified site hit, got %+v", site)
	}
}

func TestResolveSiteByHostPendingAndDisabledMiss(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, resident, _ := seedMerchantWorld(t, db)
	if err := db.Create(&model.MerchantSite{ID: kernel.NewID(), MerchantID: resident.ID, Domain: "pending.jia.com", Status: model.MerchantSitePending}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantSite{ID: kernel.NewID(), MerchantID: resident.ID, Domain: "off.jia.com", Status: model.MerchantSiteDisabled}).Error; err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"pending.jia.com", "off.jia.com"} {
		site, err := svc.ResolveSiteByHost(host)
		if err != nil {
			t.Fatal(err)
		}
		if site != nil {
			t.Fatalf("host %q should not resolve, got %+v", host, site)
		}
	}
}

func TestResolveSiteByHostUnknownFallsBack(t *testing.T) {
	db := merchantServiceDB(t)
	svc, platform, _, _ := seedMerchantWorld(t, db)
	site, err := svc.ResolveSiteByHost("unknown.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if site != nil {
		t.Fatal("unknown host should not resolve to a site")
	}
	// 回退路径：MerchantForSite(nil) → 平台自营。
	merchant, err := svc.MerchantForSite(nil)
	if err != nil {
		t.Fatal(err)
	}
	if merchant.ID != platform.ID {
		t.Fatalf("fallback expected platform merchant, got %s", merchant.ID)
	}
}

// --- 转属全链路（服务层：审计 + 乐观锁错误） ---

func TestAdminReassignCustomerFullFlow(t *testing.T) {
	db := merchantServiceDB(t)
	svc, platform, resident, admin := seedMerchantWorld(t, db)
	customer := &model.User{ID: "cust-1", Username: "cust1", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(customer).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.repo.AssignUserToPlatformMerchant(db, customer.ID, ""); err != nil {
		t.Fatal(err)
	}

	// 陈旧版本 → 明确错误。
	_, err := svc.AdminReassignCustomer(admin, ReassignCustomerRequest{UserID: customer.ID, ToMerchantID: resident.ID, Reason: "stale", ExpectedVersion: 99})
	if !errors.Is(err, repository.ErrAssignmentVersionConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}
	// 正确版本 → 成功 + 审计落库。
	assignment, err := svc.AdminReassignCustomer(admin, ReassignCustomerRequest{UserID: customer.ID, ToMerchantID: resident.ID, Reason: "商户承接", ExpectedVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	if assignment.MerchantID != resident.ID || assignment.Version != 2 {
		t.Fatalf("unexpected assignment: %+v", assignment)
	}
	var historyCount int64
	db.Model(&model.MerchantAssignmentHistory{}).Where("user_id = ?", customer.ID).Count(&historyCount)
	if historyCount != 1 {
		t.Fatalf("expected 1 history row, got %d", historyCount)
	}
	var auditCount int64
	db.Model(&model.AdminAuditEvent{}).Where("action = ? AND target_id = ?", "merchant.reassign", customer.ID).Count(&auditCount)
	if auditCount != 1 {
		t.Fatalf("expected 1 audit event, got %d", auditCount)
	}
	// 非管理员被拒。
	plain := &model.User{ID: "plain-z", Username: "plain-z", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if _, err := svc.AdminReassignCustomer(plain, ReassignCustomerRequest{UserID: customer.ID, ToMerchantID: platform.ID, Reason: "x", ExpectedVersion: 2}); err == nil {
		t.Fatal("non-admin reassign should be denied")
	}
}

func TestAdminReassignCustomerRequiresReason(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, resident, admin := seedMerchantWorld(t, db)
	customer := &model.User{ID: "cust-2", Username: "cust2", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(customer).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.repo.AssignUserToPlatformMerchant(db, customer.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AdminReassignCustomer(admin, ReassignCustomerRequest{UserID: customer.ID, ToMerchantID: resident.ID, Reason: "  ", ExpectedVersion: 1}); err == nil {
		t.Fatal("empty reason should be rejected")
	}
}

func TestAdminCreateMerchantValidatesSlug(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, _, admin := seedMerchantWorld(t, db)
	if _, err := svc.AdminCreateMerchant(admin, CreateMerchantRequest{Name: "坏标识", Slug: "Bad_Slug"}); err == nil {
		t.Fatal("invalid slug should be rejected")
	}
	if _, err := svc.AdminCreateMerchant(admin, CreateMerchantRequest{Name: "保留名", Slug: "platform-self"}); err == nil {
		t.Fatal("platform-self slug should be reserved")
	}
	merchant, err := svc.AdminCreateMerchant(admin, CreateMerchantRequest{Name: "入驻丙", Slug: "resident-bing"})
	if err != nil {
		t.Fatal(err)
	}
	if merchant.Kind != model.MerchantKindResident || merchant.Status != model.MerchantStatusActive {
		t.Fatalf("unexpected merchant: %+v", merchant)
	}
	// slug 重复被拒。
	if _, err := svc.AdminCreateMerchant(admin, CreateMerchantRequest{Name: "重复", Slug: "resident-bing"}); !errors.Is(err, repository.ErrMerchantSlugTaken) {
		t.Fatalf("expected ErrMerchantSlugTaken, got %v", err)
	}
}

func TestAdminCreateMerchantRequiresAdmin(t *testing.T) {
	db := merchantServiceDB(t)
	svc, _, _, _ := seedMerchantWorld(t, db)
	plain := &model.User{ID: "plain-w", Username: "plain-w", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if _, err := svc.AdminCreateMerchant(plain, CreateMerchantRequest{Name: "越权", Slug: "hacker"}); err == nil {
		t.Fatal("non-admin create merchant should be denied")
	}
}
