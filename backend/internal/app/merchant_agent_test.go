package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// 代理商体系测试：子域名规则 + 申请审核全链路。

func agentServiceDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "agent-svc.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(
		&model.Merchant{}, &model.MerchantSite{}, &model.MerchantMember{},
		&model.MerchantVIPRule{}, &model.UserMerchantAssignment{}, &model.MerchantAssignmentHistory{},
		&model.User{}, &model.AdminAuditEvent{},
		&model.MerchantApplication{}, &model.MerchantReservedSubdomain{}, &model.UserNotification{},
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

func seedAgentWorld(t *testing.T, db *gorm.DB) (svc *Service, admin *model.User, applicant *model.User, platform *model.Merchant) {
	t.Helper()
	platform = &model.Merchant{Name: "平台自营", Slug: "platform-self", Kind: model.MerchantKindPlatformSelf, Status: model.MerchantStatusActive}
	if err := db.Create(platform).Error; err != nil {
		t.Fatal(err)
	}
	admin = &model.User{ID: kernel.NewID(), Username: "admin", Email: "admin@example.com", Role: model.UserRoleAdmin, Status: model.UserStatusActive}
	applicant = &model.User{ID: kernel.NewID(), Username: "xiaowang", Email: "xiaowang@example.com", DisplayName: "小王", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(admin).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(applicant).Error; err != nil {
		t.Fatal(err)
	}
	return &Service{repo: repository.New(db)}, admin, applicant, platform
}

// —— 子域名纯函数规则 ——

func TestValidateSubdomainFormat(t *testing.T) {
	cases := []struct {
		sub  string
		want bool
	}{
		{"abcde", true},
		{"abcde1", true},
		{"a-b-c-d", true},
		{"ab12cd", true},
		{"abcd", false},                  // 4 位，低于下限
		{"a23456789012345678901", false}, // 21 位，超上限
		{"-abcde", false},                // 连字符开头
		{"abcde-", false},                // 连字符结尾
		{"ab--cde", false},               // 连续连字符
		{"ABCDE", false},                 // 大写（应先归一，不归一即非法）
		{"ab_cde", false},                // 下划线
		{"ab.cde", false},                // 点
		{"12345", false},                 // 纯数字
		{"abc de", false},                // 空格
	}
	for _, tc := range cases {
		err := ValidateSubdomainFormat(tc.sub)
		got := err == nil
		if got != tc.want {
			t.Errorf("ValidateSubdomainFormat(%q) = %v, want %v", tc.sub, got, tc.want)
		}
	}
}

func TestBuiltinReservedSubdomains(t *testing.T) {
	for _, word := range []string{"www", "api", "admin", "mail", "static", "pay", "root", "system"} {
		if !IsBuiltinReservedSubdomain(word) {
			t.Errorf("%q 应在内置保留词中", word)
		}
	}
	if IsBuiltinReservedSubdomain("xiaowang") {
		t.Error("普通词不应被判为保留词")
	}
}

func TestBuildAgentDomain(t *testing.T) {
	if got := BuildAgentDomain("abcde", "creart.vip"); got != "abcde.creart.vip" {
		t.Errorf("got %q", got)
	}
	// www. 前缀要剥掉，避免拼出 abcde.www.creart.vip
	if got := BuildAgentDomain("abcde", "www.creart.vip"); got != "abcde.creart.vip" {
		t.Errorf("got %q", got)
	}
	if got := BuildAgentDomain("", "creart.vip"); got != "" {
		t.Errorf("空子域名应返回空，got %q", got)
	}
}

func TestSuggestSubdomain(t *testing.T) {
	if got := SuggestSubdomain("Xiao Wang"); got != "xiao-wang" {
		t.Errorf("got %q", got)
	}
	// 太短要补足到下限
	if got := SuggestSubdomain("ab"); len(got) < SubdomainMinLen {
		t.Errorf("建议值过短：%q", got)
	}
}

// —— 子域名校验（含库内保留词与占用） ——

func TestCheckSubdomainReservedAndTaken(t *testing.T) {
	db := agentServiceDB(t)
	svc, _, _, platform := seedAgentWorld(t, db)

	// 内置保留词（用 5 位以上的词，避免先被长度规则拦下）
	for _, word := range []string{"admin", "static", "system"} {
		if err := svc.CheckSubdomain(word, "creart.vip"); !errors.Is(err, ErrSubdomainReservedWord) {
			t.Fatalf("%s 应被拒为保留词，got %v", word, err)
		}
	}

	// 库内保留词
	if err := db.Create(&model.MerchantReservedSubdomain{Word: "brandname"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckSubdomain("brandname", "creart.vip"); !errors.Is(err, ErrSubdomainReservedWord) {
		t.Fatalf("库内保留词应被拒，got %v", err)
	}

	// 已占用
	if err := db.Create(&model.MerchantSite{
		MerchantID: platform.ID, Domain: "taken.creart.vip", Status: model.MerchantSiteVerified,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckSubdomain("taken", "creart.vip"); !errors.Is(err, ErrSubdomainAlreadyUsed) {
		t.Fatalf("已占用应被拒，got %v", err)
	}

	// 可用
	if err := svc.CheckSubdomain("freshname", "creart.vip"); err != nil {
		t.Fatalf("可用子域名被拒：%v", err)
	}
}

// —— 申请 → 审核通过全链路 ——

func TestSubmitAndApproveMerchantApplication(t *testing.T) {
	db := agentServiceDB(t)
	svc, admin, applicant, _ := seedAgentWorld(t, db)
	ctx := context.Background()

	app, err := svc.SubmitMerchantApplication(ctx, applicant, MerchantApplicationInput{
		ApplicantName:      "小王",
		ContactPhone:       "13800000000",
		ContactEmail:       "xiaowang@example.com",
		Reason:             "想推广",
		RequestedSubdomain: "xiaowang",
	}, "creart.vip")
	if err != nil {
		t.Fatalf("提交申请失败：%v", err)
	}
	if app.Status != model.MerchantApplicationPending {
		t.Fatalf("状态应为 pending，got %s", app.Status)
	}

	// 重复提交被拒
	if _, err := svc.SubmitMerchantApplication(ctx, applicant, MerchantApplicationInput{
		RequestedSubdomain: "another1",
	}, "creart.vip"); !errors.Is(err, ErrAgentApplicationExists) {
		t.Fatalf("重复提交应被拒，got %v", err)
	}

	// 非管理员不能审核
	if _, err := svc.ApproveMerchantApplication(ctx, applicant, app.ID, ApproveMerchantApplicationInput{}, "creart.vip"); err == nil {
		t.Fatal("普通用户不应能审核")
	}

	approved, err := svc.ApproveMerchantApplication(ctx, admin, app.ID, ApproveMerchantApplicationInput{}, "creart.vip")
	if err != nil {
		t.Fatalf("审核通过失败：%v", err)
	}
	if approved.Status != model.MerchantApplicationApproved {
		t.Fatalf("状态应为 approved，got %s", approved.Status)
	}
	if approved.GrantedVIPLevel != AgentVIPLevel || approved.GrantedVIPBps != AgentVIPBps {
		t.Fatalf("档位错误：level=%d bps=%d", approved.GrantedVIPLevel, approved.GrantedVIPBps)
	}

	// 商户已建，且 is_agent=true
	merchant, err := svc.repo.Merchant(approved.MerchantID)
	if err != nil {
		t.Fatal(err)
	}
	if !merchant.IsAgent {
		t.Error("代理商户 is_agent 应为 true")
	}
	// 代理商走差价模式，平台不再抽成
	if merchant.CommissionBps != 0 {
		t.Errorf("代理商户平台抽成应为 0，got %d", merchant.CommissionBps)
	}

	// 成员记录（owner）
	member, err := svc.repo.MerchantMember(merchant.ID, applicant.ID)
	if err != nil {
		t.Fatalf("成员记录缺失：%v", err)
	}
	if member.Role != model.MerchantMemberOwner {
		t.Errorf("角色应为 owner，got %s", member.Role)
	}

	// 站点已登记且 verified
	site, err := svc.repo.MerchantSiteByDomain("xiaowang.creart.vip")
	if err != nil {
		t.Fatalf("站点未登记：%v", err)
	}
	if site.Status != model.MerchantSiteVerified {
		t.Errorf("站点应为 verified，got %s", site.Status)
	}

	// 站内信已写
	count, err := svc.UserUnreadNotificationCount(applicant)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("应有 1 条未读站内信，got %d", count)
	}

	// 已是代理后不能再申请
	if _, err := svc.SubmitMerchantApplication(ctx, applicant, MerchantApplicationInput{
		RequestedSubdomain: "second1",
	}, "creart.vip"); !errors.Is(err, ErrAgentAlreadyApproved) {
		t.Fatalf("已是代理应拒绝再申请，got %v", err)
	}
}

// 审核拒绝：必须写原因；被拒后可重新申请。
func TestRejectMerchantApplicationAllowsReapply(t *testing.T) {
	db := agentServiceDB(t)
	svc, admin, applicant, _ := seedAgentWorld(t, db)
	ctx := context.Background()

	app, err := svc.SubmitMerchantApplication(ctx, applicant, MerchantApplicationInput{
		RequestedSubdomain: "tryagain",
	}, "creart.vip")
	if err != nil {
		t.Fatal(err)
	}

	if err := svc.RejectMerchantApplication(ctx, admin, app.ID, "  "); !errors.Is(err, ErrAgentReviewNoteRequired) {
		t.Fatalf("空原因应被拒，got %v", err)
	}
	if err := svc.RejectMerchantApplication(ctx, admin, app.ID, "资料不全"); err != nil {
		t.Fatalf("拒绝失败：%v", err)
	}

	// 被拒后可以重新申请（部分唯一索引只约束 pending）
	app2, err := svc.SubmitMerchantApplication(ctx, applicant, MerchantApplicationInput{
		RequestedSubdomain: "tryagain",
	}, "creart.vip")
	if err != nil {
		t.Fatalf("被拒后应能重新申请：%v", err)
	}
	if app2.Status != model.MerchantApplicationPending {
		t.Fatalf("新申请应为 pending，got %s", app2.Status)
	}
}

// 撤回：只能撤自己的，撤回后可重新申请。
func TestWithdrawMerchantApplication(t *testing.T) {
	db := agentServiceDB(t)
	svc, _, applicant, _ := seedAgentWorld(t, db)
	ctx := context.Background()

	app, err := svc.SubmitMerchantApplication(ctx, applicant, MerchantApplicationInput{
		RequestedSubdomain: "withdraw1",
	}, "creart.vip")
	if err != nil {
		t.Fatal(err)
	}

	other := &model.User{ID: kernel.NewID(), Username: "other", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(other).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.WithdrawMerchantApplication(ctx, other, app.ID); !errors.Is(err, ErrAgentApplicationNotFound) {
		t.Fatalf("他人申请应视为不存在，got %v", err)
	}
	if err := svc.WithdrawMerchantApplication(ctx, applicant, app.ID); err != nil {
		t.Fatalf("撤回失败：%v", err)
	}
	if _, err := svc.SubmitMerchantApplication(ctx, applicant, MerchantApplicationInput{
		RequestedSubdomain: "withdraw1",
	}, "creart.vip"); err != nil {
		t.Fatalf("撤回后应能重新申请：%v", err)
	}
}

// 注册归属：代理子域名注册的用户归代理商户，平台主域归平台自营。
func TestSignupAssignmentFollowsSourceSite(t *testing.T) {
	db := agentServiceDB(t)
	svc, admin, applicant, platform := seedAgentWorld(t, db)
	ctx := context.Background()

	app, err := svc.SubmitMerchantApplication(ctx, applicant, MerchantApplicationInput{
		RequestedSubdomain: "agentx",
	}, "creart.vip")
	if err != nil {
		t.Fatal(err)
	}
	approved, err := svc.ApproveMerchantApplication(ctx, admin, app.ID, ApproveMerchantApplicationInput{}, "creart.vip")
	if err != nil {
		t.Fatal(err)
	}
	site, err := svc.repo.MerchantSiteByDomain("agentx.creart.vip")
	if err != nil {
		t.Fatal(err)
	}

	// 代理站点注册的新用户
	newUser := &model.User{ID: kernel.NewID(), Username: "customer1", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(newUser).Error; err != nil {
		t.Fatal(err)
	}
	assignment, err := svc.repo.AssignUserToPlatformMerchant(nil, newUser.ID, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if assignment.MerchantID != approved.MerchantID {
		t.Fatalf("代理站点注册应归代理商户 %s，got %s", approved.MerchantID, assignment.MerchantID)
	}

	// 平台主域注册的新用户
	newUser2 := &model.User{ID: kernel.NewID(), Username: "customer2", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(newUser2).Error; err != nil {
		t.Fatal(err)
	}
	assignment2, err := svc.repo.AssignUserToPlatformMerchant(nil, newUser2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if assignment2.MerchantID != platform.ID {
		t.Fatalf("平台主域注册应归平台自营，got %s", assignment2.MerchantID)
	}
}
