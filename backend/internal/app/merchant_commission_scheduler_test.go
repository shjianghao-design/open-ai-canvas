package app

import (
	"testing"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// M5-①：对账与资损扫描定时调度。
// 覆盖：扫描落库（轮次+明细）、计数分类、频率配置解析、空库无差异。

// seedValidLedger 用生产同款 BuildCommissionLedger 生成合法佣金记录（避免手写字段与恒等式冲突）。
func seedValidLedger(t *testing.T, db *gorm.DB, order *model.BillingOrder, merchant *model.Merchant) {
	t.Helper()
	ledger, err := BuildCommissionLedger(order, merchant, 0)
	if err != nil {
		t.Fatalf("构建佣金账本失败：%v", err)
	}
	if ledger == nil {
		t.Fatal("佣金账本为空：订单缺少商户快照或商户费率为 0")
	}
	if err := db.Create(ledger).Error; err != nil {
		t.Fatal(err)
	}
}

func TestMerchantReconcileScanPersistsRunAndIssues(t *testing.T) {
	db := commissionDB(t)
	if err := db.AutoMigrate(&model.MerchantReconciliationRun{}, &model.MerchantReconciliationIssue{}); err != nil {
		t.Fatal(err)
	}
	svc, merchant, user := seedCommissionWorld(t, db)

	// 一单正常入账（无差异），一单漏记（已结算无佣金 → C 类告警）。
	okOrder := seedSettledOrder(t, db, "order-ok", merchant.ID, user.ID, 5_000_000)
	seedValidLedger(t, db, okOrder, merchant)
	seedSettledOrder(t, db, "order-missing", merchant.ID, user.ID, 3_000_000)

	run, err := svc.RunReconciliationScan("manual", "")
	if err != nil {
		t.Fatalf("扫描失败：%v", err)
	}
	if run.Status != model.ReconciliationRunStatusDone {
		t.Fatalf("轮次状态=%s，期望 done", run.Status)
	}
	if run.Trigger != "manual" {
		t.Fatalf("触发来源=%s，期望 manual", run.Trigger)
	}
	if run.TotalCount < 1 {
		t.Fatalf("应至少检出 1 条漏记告警，实际 total=%d", run.TotalCount)
	}
	if run.MissingCount < 1 {
		t.Fatalf("漏记计数=%d，期望 >=1", run.MissingCount)
	}

	// 明细落库且能按轮次查回。
	var issues []model.MerchantReconciliationIssue
	if err := db.Where("run_id = ?", run.ID).Find(&issues).Error; err != nil {
		t.Fatal(err)
	}
	if int64(len(issues)) != run.TotalCount {
		t.Fatalf("明细条数=%d，轮次 total=%d，应一致", len(issues), run.TotalCount)
	}
	foundMissing := false
	for _, item := range issues {
		if item.Kind == model.ReconciliationKindMissingLedger && item.BillingOrderID == "order-missing" {
			foundMissing = true
		}
	}
	if !foundMissing {
		t.Fatalf("未找到 order-missing 的漏记明细：%+v", issues)
	}
}

func TestMerchantReconcileScanCleanBooksNoIssues(t *testing.T) {
	db := commissionDB(t)
	if err := db.AutoMigrate(&model.MerchantReconciliationRun{}, &model.MerchantReconciliationIssue{}); err != nil {
		t.Fatal(err)
	}
	svc, merchant, user := seedCommissionWorld(t, db)
	cleanOrder := seedSettledOrder(t, db, "order-clean", merchant.ID, user.ID, 5_000_000)
	seedValidLedger(t, db, cleanOrder, merchant)

	run, err := svc.RunReconciliationScan("scheduled", merchant.ID)
	if err != nil {
		t.Fatalf("扫描失败：%v", err)
	}
	if run.TotalCount != 0 {
		t.Fatalf("干净账本不应有差异，实际 total=%d issues=%+v", run.TotalCount, run)
	}
	if run.ScopeMerchantID != merchant.ID {
		t.Fatalf("作用域=%s，期望 %s", run.ScopeMerchantID, merchant.ID)
	}
}

// 频率可配置：环境变量合法则生效，非法/空则回退默认 1h。
func TestMerchantReconcileIntervalConfigurable(t *testing.T) {
	cases := []struct {
		env      string
		expected string
	}{
		{"", "1h0m0s"},        // 未配置 → 默认
		{"30m", "30m0s"},      // 合法
		{"2h", "2h0m0s"},      // 合法
		{"0s", "1h0m0s"},      // 非正数 → 回退
		{"-5m", "1h0m0s"},     // 负数 → 回退
		{"garbage", "1h0m0s"}, // 非法 → 回退
	}
	for _, tc := range cases {
		t.Run("env="+tc.env, func(t *testing.T) {
			t.Setenv(merchantReconcileIntervalEnv, tc.env)
			got := MerchantReconcileInterval().String()
			if got != tc.expected {
				t.Fatalf("env=%q 解析结果=%s，期望 %s", tc.env, got, tc.expected)
			}
		})
	}
}

// 恒等式差异（D2 拆分破坏）应归入 identity 类。
func TestMerchantReconcileScanClassifiesIdentityIssue(t *testing.T) {
	db := commissionDB(t)
	if err := db.AutoMigrate(&model.MerchantReconciliationRun{}, &model.MerchantReconciliationIssue{}); err != nil {
		t.Fatal(err)
	}
	svc, merchant, user := seedCommissionWorld(t, db)
	seedSettledOrder(t, db, "order-broken", merchant.ID, user.ID, 5_000_000)
	// 故意破坏 D2 拆分：bonus+cash ≠ actual。
	if err := db.Create(&model.MerchantCommissionLedger{
		BillingOrderID: "order-broken", SettlementRound: 1, MerchantID: merchant.ID, UserID: user.ID,
		ActualAmountMicrocredits: 5_000_000, BonusCreditsUsedMicrocredits: 1_000_000, CashCreditsUsedMicrocredits: 1_000_000,
		SupplyPriceMicrocredits: 80_000_000, SalePriceMicrocredits: 100_000_000, VIPBps: 10000,
		CommissionBps: 500, CommissionMicrocredits: 50_000, PlatformNetMicrocredits: 19_950_000,
		Status: model.CommissionStatusActive,
	}).Error; err != nil {
		t.Fatal(err)
	}

	run, err := svc.RunReconciliationScan("manual", merchant.ID)
	if err != nil {
		t.Fatalf("扫描失败：%v", err)
	}
	if run.IdentityCount < 1 {
		t.Fatalf("应检出恒等式差异，实际 identity=%d total=%d", run.IdentityCount, run.TotalCount)
	}
	var issues []model.MerchantReconciliationIssue
	if err := db.Where("run_id = ? AND kind = ?", run.ID, model.ReconciliationKindIdentity).Find(&issues).Error; err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range issues {
		if item.IssueType == "d2_split_broken" {
			found = true
		}
	}
	if !found {
		t.Fatalf("未找到 d2_split_broken 明细：%+v", issues)
	}
}
