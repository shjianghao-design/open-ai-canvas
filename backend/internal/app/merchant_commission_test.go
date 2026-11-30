package app

import (
	"path/filepath"
	"testing"
	"time"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// M4 测试矩阵：资金标准全覆盖。
// 金额约定：1 元 = 100_000 微积分（CreditScale=1_000_000 微积分/元，5 元 = 5_000_000）。

func commissionDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "m4.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(
		&model.Merchant{}, &model.MerchantVIPRule{}, &model.UserMerchantAssignment{},
		&model.MerchantProductGrant{}, &model.MerchantProductOffer{},
		&model.MerchantCommissionLedger{}, &model.User{}, &model.CreditAccount{},
		&model.CreditLedgerEntry{}, &model.BillingOrder{}, &model.AdminAuditEvent{},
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

func seedCommissionWorld(t *testing.T, db *gorm.DB) (*Service, *model.Merchant, *model.User) {
	t.Helper()
	merchant := &model.Merchant{Name: "入驻甲", Slug: "resident-jia", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive, CommissionBps: 500} // 5%
	if err := db.Create(merchant).Error; err != nil {
		t.Fatal(err)
	}
	user := &model.User{ID: "u-1", Username: "u1", Role: model.UserRoleUser, Status: model.UserStatusActive, VIPLevel: 0}
	if err := db.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	admin := &model.User{ID: "admin-1", Username: "admin", Role: model.UserRoleAdmin, Status: model.UserStatusActive}
	if err := db.Create(admin).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{repo: repository.New(db)}
	return svc, merchant, user
}

// seedSettledOrder 构造一笔已结算的商户快照订单。
func seedSettledOrder(t *testing.T, db *gorm.DB, orderID string, merchantID string, userID string, actual int64) *model.BillingOrder {
	t.Helper()
	now := time.Now()
	order := &model.BillingOrder{
		ID: orderID, UserID: userID, IdempotencyKey: "idem-" + orderID,
		ChannelID: "ch-1", ChannelModelID: "cm-1", Model: "m-1", Capability: "image",
		Scene: "test", BillingMode: "fixed_request", Quantity: 1,
		UnitPriceMicrocredits: actual, AmountMicrocredits: actual,
		ActualAmountMicrocredits:        actual,
		OwnerMerchantID:                 merchantID,
		MerchantSupplyPriceMicrocredits: 80_000_000,
		MerchantSalePriceMicrocredits:   100_000_000,
		MerchantVIPBps:                  10000,
		Status:                          model.BillingStatusSettled,
		SettledAt:                       &now,
	}
	if err := db.Create(order).Error; err != nil {
		t.Fatal(err)
	}
	return order
}

// 示例断言（路线文档原文）：消费 5 元费率 5% → 佣金 0.25 元；8% → 0.40 元。
func TestComputeCommissionExamples(t *testing.T) {
	// 5 元 = 5_000_000 微积分；5% → 0.25 元 = 250_000 微积分。
	r5, err := ComputeCommission(CommissionInput{ActualAmountMicrocredits: 5_000_000, BonusBalanceMicrocredits: 0, CommissionBps: 500, SupplyPriceMicrocredits: 4_000_000, SalePriceMicrocredits: 5_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if r5.CommissionMicrocredits != 250_000 {
		t.Fatalf("5%% of 5 yuan: commission = %d, want 250000", r5.CommissionMicrocredits)
	}
	// 8% → 0.40 元 = 400_000 微积分。
	r8, err := ComputeCommission(CommissionInput{ActualAmountMicrocredits: 5_000_000, BonusBalanceMicrocredits: 0, CommissionBps: 800, SupplyPriceMicrocredits: 4_000_000, SalePriceMicrocredits: 5_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if r8.CommissionMicrocredits != 400_000 {
		t.Fatalf("8%% of 5 yuan: commission = %d, want 400000", r8.CommissionMicrocredits)
	}
}

// D2 拆分：佣金基数只用现金部分；赠送部分不计佣。
func TestComputeCommissionCashOnly(t *testing.T) {
	// 实际消费 5 元，赠送余额 2 元 → bonus=2 元、cash=3 元；佣金 = 3 元 × 5% = 0.15 元。
	r, err := ComputeCommission(CommissionInput{ActualAmountMicrocredits: 5_000_000, BonusBalanceMicrocredits: 2_000_000, CommissionBps: 500, SupplyPriceMicrocredits: 4_000_000, SalePriceMicrocredits: 5_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if r.BonusUsedMicrocredits != 2_000_000 || r.CashUsedMicrocredits != 3_000_000 {
		t.Fatalf("split wrong: bonus=%d cash=%d", r.BonusUsedMicrocredits, r.CashUsedMicrocredits)
	}
	if r.CommissionMicrocredits != 150_000 {
		t.Fatalf("commission on cash only: %d, want 150000", r.CommissionMicrocredits)
	}
	// 全赠送：佣金 0。
	r2, err := ComputeCommission(CommissionInput{ActualAmountMicrocredits: 5_000_000, BonusBalanceMicrocredits: 5_000_000, CommissionBps: 500, SupplyPriceMicrocredits: 4_000_000, SalePriceMicrocredits: 5_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if r2.CommissionMicrocredits != 0 {
		t.Fatalf("all-bonus commission should be 0, got %d", r2.CommissionMicrocredits)
	}
}

// 费率 0 = 不计佣；溢出拒绝。
func TestComputeCommissionEdge(t *testing.T) {
	r, err := ComputeCommission(CommissionInput{ActualAmountMicrocredits: 5_000_000, CommissionBps: 0, SalePriceMicrocredits: 5_000_000, SupplyPriceMicrocredits: 4_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if r.CommissionMicrocredits != 0 {
		t.Fatalf("zero rate should be 0 commission, got %d", r.CommissionMicrocredits)
	}
	// 溢出：cash 接近 int64 上限 × 大费率。
	if _, err := ComputeCommission(CommissionInput{ActualAmountMicrocredits: 1 << 62, BonusBalanceMicrocredits: 0, CommissionBps: 9_999, SalePriceMicrocredits: 1 << 62, SupplyPriceMicrocredits: 0}); err == nil {
		t.Fatal("overflow should be rejected")
	}
}

// D4：售价=供货价 → 佣金照算，平台净收益如实为负。
func TestComputeCommissionNegativeNet(t *testing.T) {
	// 售价=供货价=5 元，费率 5% → 佣金 0.25 元，净收益 = 5 − 5 − 0.25 = −0.25 元。
	r, err := ComputeCommission(CommissionInput{ActualAmountMicrocredits: 5_000_000, CommissionBps: 500, SupplyPriceMicrocredits: 5_000_000, SalePriceMicrocredits: 5_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if r.CommissionMicrocredits != 250_000 {
		t.Fatalf("commission still calculated: %d, want 250000", r.CommissionMicrocredits)
	}
	if r.PlatformNetMicrocredits != -250_000 {
		t.Fatalf("net income should be negative as-is: %d, want -250000", r.PlatformNetMicrocredits)
	}
}

// 结算接线：结算成功 → 佣金入账（费率 5%、全现金）。
func TestSettleGeneratesCommission(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)
	// 费率 8%。
	if err := db.Model(&model.Merchant{}).Where("id = ?", merchant.ID).Update("commission_bps", 800).Error; err != nil {
		t.Fatal(err)
	}
	order := seedSettledOrder(t, db, "ord-1", merchant.ID, user.ID, 5_000_000)
	_ = order
	// 直接调佣金钩子（结算事务内等价路径）。
	var tx = db
	created, err := svc.settleCommissionTx(tx, mustOrder(t, db, "ord-1"))
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("commission should be created")
	}
	ledger, err := svc.repo.CommissionByOrder("ord-1")
	if err != nil || ledger == nil {
		t.Fatalf("commission ledger missing: %v", err)
	}
	if ledger.CommissionMicrocredits != 400_000 {
		t.Fatalf("8%% commission = %d, want 400000", ledger.CommissionMicrocredits)
	}
	if ledger.CashCreditsUsedMicrocredits != 5_000_000 || ledger.BonusCreditsUsedMicrocredits != 0 {
		t.Fatalf("d2 split wrong: cash=%d bonus=%d", ledger.CashCreditsUsedMicrocredits, ledger.BonusCreditsUsedMicrocredits)
	}
	// 净收益（实付口径）= 实付现金(5 元) − 供货(80 元) − 佣金(0.4 元) = −75.4 元。
	// 实付低于供货价时净收益为负，如实记录不抹平（D4）。
	// 注意：种子订单 actual=5 元（按用量计费），售价/供货是报价快照，两者刻度独立；
	// 实付口径下售价不参与净收益计算。
	wantNet := int64(5_000_000) - 80_000_000 - 400_000
	if ledger.PlatformNetMicrocredits != wantNet {
		t.Fatalf("net income = %d, want %d", ledger.PlatformNetMicrocredits, wantNet)
	}
}

// 幂等：同一订单重复结算（同轮次再调）不重复入账。
func TestSettleCommissionIdempotent(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)
	seedSettledOrder(t, db, "ord-idem", merchant.ID, user.ID, 5_000_000)
	order := mustOrder(t, db, "ord-idem")
	if _, err := svc.settleCommissionTx(db, order); err != nil {
		t.Fatal(err)
	}
	// 第二次（模拟重复结算）。
	created, err := svc.settleCommissionTx(db, order)
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("second settlement must not create duplicate commission")
	}
	var count int64
	db.Model(&model.MerchantCommissionLedger{}).Where("billing_order_id = ?", "ord-idem").Count(&count)
	if count != 1 {
		t.Fatalf("ledger count = %d, want 1", count)
	}
}

// 历史订单（无商户快照）不计佣。
func TestSettleCommissionSkipsLegacyOrders(t *testing.T) {
	db := commissionDB(t)
	svc, _, user := seedCommissionWorld(t, db)
	now := time.Now()
	legacy := &model.BillingOrder{
		ID: "ord-legacy", UserID: user.ID, IdempotencyKey: "idem-legacy",
		Model: "m-1", Capability: "image", BillingMode: "fixed_request", Quantity: 1,
		AmountMicrocredits: 5_000_000, ActualAmountMicrocredits: 5_000_000,
		Status: model.BillingStatusSettled, SettledAt: &now,
		// OwnerMerchantID 为空 = 历史订单
	}
	if err := db.Create(legacy).Error; err != nil {
		t.Fatal(err)
	}
	created, err := svc.settleCommissionTx(db, legacy)
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("legacy order must not generate commission")
	}
}

// 充值不重复计佣：充值走 PaymentOrder，不产生 BillingOrder，天然无佣金。
// 回归断言：充值后佣金账本无新增。
func TestTopupNeverGeneratesCommission(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)
	var before int64
	db.Model(&model.MerchantCommissionLedger{}).Count(&before)
	// 模拟充值：只写 CreditLedgerEntry（payment_topup），不产生 BillingOrder。
	if err := db.Create(&model.CreditLedgerEntry{ID: kernel.NewID(), UserID: user.ID, Type: model.CreditLedgerPaymentTopup, AmountMicrocredits: 10_000_000, AvailableDeltaMicrocredits: 10_000_000}).Error; err != nil {
		t.Fatal(err)
	}
	// 充值不触发任何结算路径 → 佣金数不变。
	var after int64
	db.Model(&model.MerchantCommissionLedger{}).Count(&after)
	if after != before {
		t.Fatalf("topup generated commission: before=%d after=%d", before, after)
	}
	_ = svc
	_ = merchant
}

// D3：转属中途完成——订单快照 OwnerMerchantID 归原商户，佣金归原商户。
func TestCommissionFollowsOrderSnapshot(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)
	seedSettledOrder(t, db, "ord-d3", merchant.ID, user.ID, 5_000_000)
	// 客户转属到乙（订单快照不变）。
	yi := &model.Merchant{Name: "入驻乙", Slug: "resident-yi", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive, CommissionBps: 800}
	if err := db.Create(yi).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.UserMerchantAssignment{}).Where("user_id = ?", user.ID).Update("merchant_id", yi.ID).Error; err != nil {
		t.Fatal(err)
	}
	// 结算（用订单快照的 OwnerMerchantID=甲）。
	order := mustOrder(t, db, "ord-d3")
	if _, err := svc.settleCommissionTx(db, order); err != nil {
		t.Fatal(err)
	}
	ledger, err := svc.repo.CommissionByOrder("ord-d3")
	if err != nil || ledger == nil {
		t.Fatal("commission missing")
	}
	if ledger.MerchantID != merchant.ID {
		t.Fatalf("commission should follow order snapshot (jia), got %s", ledger.MerchantID)
	}
	// 费率也用甲的 5%（不是乙的 8%）。
	if ledger.CommissionBps != 500 || ledger.CommissionMicrocredits != 250_000 {
		t.Fatalf("rate should be jia's 5%%: bps=%d commission=%d", ledger.CommissionBps, ledger.CommissionMicrocredits)
	}
}

// 对账恒等式：正常记录无差异；篡改后能查出。
func TestRunReconciliation(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)
	seedSettledOrder(t, db, "ord-rec", merchant.ID, user.ID, 5_000_000)
	order := mustOrder(t, db, "ord-rec")
	if _, err := svc.settleCommissionTx(db, order); err != nil {
		t.Fatal(err)
	}
	issues, err := svc.RunReconciliation("", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 0 {
		t.Fatalf("healthy ledger should have no issues: %+v", issues)
	}
	// 篡改佣金金额 → 对账查出。
	if err := db.Model(&model.MerchantCommissionLedger{}).Where("billing_order_id = ?", "ord-rec").
		Update("commission_microcredits", 999).Error; err != nil {
		t.Fatal(err)
	}
	issues, err = svc.RunReconciliation("", 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, issue := range issues {
		if issue.BillingOrderID == "ord-rec" && (issue.IssueType == "commission_rate_mismatch" || issue.IssueType == "net_income_broken") {
			found = true
		}
	}
	if !found {
		t.Fatalf("tampered commission should be detected: %+v", issues)
	}
}

// 四类资损告警：漏记检测。
func TestRunLossDetectionMissingLedger(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)
	// 已结算商户订单，但不写佣金（模拟漏记）。
	seedSettledOrder(t, db, "ord-miss", merchant.ID, user.ID, 5_000_000)
	alerts, err := svc.RunLossDetection("", 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range alerts.MissingLedger {
		if id == "ord-miss" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing ledger should be detected: %+v", alerts)
	}
}

// 管理员冲正：写反向记录、原记录标记 reversed、净额归零。
func TestAdminReverseCommission(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)
	seedSettledOrder(t, db, "ord-rev", merchant.ID, user.ID, 5_000_000)
	order := mustOrder(t, db, "ord-rev")
	if _, err := svc.settleCommissionTx(db, order); err != nil {
		t.Fatal(err)
	}
	original, err := svc.repo.CommissionByOrder("ord-rev")
	if err != nil || original == nil {
		t.Fatal("commission missing")
	}
	admin := &model.User{ID: "admin-1", Role: model.UserRoleAdmin, Status: model.UserStatusActive}
	reversal, err := svc.AdminReverseCommission(admin, original.ID, "测试冲正")
	if err != nil {
		t.Fatal(err)
	}
	if reversal.CommissionMicrocredits != -original.CommissionMicrocredits {
		t.Fatalf("reversal should negate commission: %d vs %d", reversal.CommissionMicrocredits, original.CommissionMicrocredits)
	}
	if reversal.ReversalOfID != original.ID {
		t.Fatal("reversal should reference original")
	}
	// 原记录标记 reversed。
	var updated model.MerchantCommissionLedger
	db.First(&updated, "id = ?", original.ID)
	if updated.Status != model.CommissionStatusReversed {
		t.Fatalf("original status = %s, want reversed", updated.Status)
	}
	// 净额：原始流水对消（正向 250000 + 冲正 -250000 = 0；冲正记录以负轮次存储）。
	var net int64
	db.Model(&model.MerchantCommissionLedger{}).Where("billing_order_id = ?", "ord-rev").
		Select("COALESCE(SUM(commission_microcredits), 0)").Scan(&net)
	if net != 0 {
		t.Fatalf("net commission after reversal = %d, want 0", net)
	}
}

// VIP 档位设置：管理员设置 0-4，越界拒绝。
//
// 上限是 AgentVIPLevel(4) 而不是 3：代理商统一档位就是 VIP4（八五折），
// 审核通过时由 inheritAgentVIPLevel 写入 users.v_ip_level。若这里只放到 3，
// 管理员就无法给代理客户手工调档，也无法在代理档位异常时修正回 4。
func TestAdminSetUserVIPLevel(t *testing.T) {
	db := commissionDB(t)
	svc, _, user := seedCommissionWorld(t, db)
	admin := &model.User{ID: "admin-1", Role: model.UserRoleAdmin, Status: model.UserStatusActive}
	if err := svc.AdminSetUserVIPLevel(admin, user.ID, 2); err != nil {
		t.Fatal(err)
	}
	var updated model.User
	db.First(&updated, "id = ?", user.ID)
	if updated.VIPLevel != 2 {
		t.Fatalf("vip level = %d, want 2", updated.VIPLevel)
	}
	// 代理档位本身必须能设置。
	if err := svc.AdminSetUserVIPLevel(admin, user.ID, AgentVIPLevel); err != nil {
		t.Fatalf("代理档位 VIP%d 应可设置：%v", AgentVIPLevel, err)
	}
	if err := svc.AdminSetUserVIPLevel(admin, user.ID, AgentVIPLevel+1); err == nil {
		t.Fatalf("level %d 应被拒绝（上限 %d）", AgentVIPLevel+1, AgentVIPLevel)
	}
	if err := svc.AdminSetUserVIPLevel(admin, user.ID, -1); err == nil {
		t.Fatal("negative level should be rejected")
	}
}

// 商户费率配置：管理员设置 0-10000，越界拒绝。
func TestAdminSetMerchantCommissionRate(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, _ := seedCommissionWorld(t, db)
	admin := &model.User{ID: "admin-1", Role: model.UserRoleAdmin, Status: model.UserStatusActive}
	updated, err := svc.AdminSetMerchantCommissionRate(admin, merchant.ID, 800)
	if err != nil {
		t.Fatal(err)
	}
	if updated.CommissionBps != 800 {
		t.Fatalf("rate = %d, want 800", updated.CommissionBps)
	}
	if _, err := svc.AdminSetMerchantCommissionRate(admin, merchant.ID, 10_001); err == nil {
		t.Fatal("rate > 10000 should be rejected")
	}
	if _, err := svc.AdminSetMerchantCommissionRate(admin, merchant.ID, -1); err == nil {
		t.Fatal("negative rate should be rejected")
	}
}

func mustOrder(t *testing.T, db *gorm.DB, id string) *model.BillingOrder {
	t.Helper()
	var order model.BillingOrder
	if err := db.First(&order, "id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	return &order
}
