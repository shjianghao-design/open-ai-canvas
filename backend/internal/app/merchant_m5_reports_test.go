package app

import (
	"context"
	"testing"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// M5-⑤（app 层）：汇总与明细一致、转属前后报表正确、冲正后净额归零。

// seedMerchantOwner 建一个商户 owner 用户（MerchantRevenueSummarySelf 需要商户成员身份）。
func seedMerchantOwner(t *testing.T, db *gorm.DB, merchantID string, userID string) *model.User {
	t.Helper()
	// commissionDB 夹具不含 merchant_members，这里按需补建（幂等）。
	if err := db.AutoMigrate(&model.MerchantMember{}); err != nil {
		t.Fatal(err)
	}
	owner := &model.User{ID: userID, Username: userID, Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(owner).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantMember{
		ID: kernel.NewID(), MerchantID: merchantID, UserID: owner.ID,
		Role: model.MerchantMemberOwner, Status: model.MerchantMemberActive,
	}).Error; err != nil {
		t.Fatal(err)
	}
	return owner
}

// TestM5RevenueSummaryEqualsLedgerSum 汇总 = 明细累加（验收门槛原文）。
func TestM5RevenueSummaryEqualsLedgerSum(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)

	// 三笔正常订单。
	for _, spec := range []struct {
		orderID string
		actual  int64
	}{
		{"order-a", 5_000_000},
		{"order-b", 3_000_000},
		{"order-c", 8_000_000},
	} {
		order := seedSettledOrder(t, db, spec.orderID, merchant.ID, user.ID, spec.actual)
		seedValidLedger(t, db, order, merchant)
	}

	owner := seedMerchantOwner(t, db, merchant.ID, "owner-jia")
	summary, err := svc.MerchantRevenueSummarySelf(context.Background(), owner, merchant.ID)
	if err != nil {
		t.Fatalf("读取汇总失败：%v", err)
	}

	// 手工累加明细，逐字段比对。
	var ledgers []model.MerchantCommissionLedger
	if err := db.Where("merchant_id = ?", merchant.ID).Find(&ledgers).Error; err != nil {
		t.Fatal(err)
	}
	var wantSale, wantSupply, wantCommission, wantCash int64
	for i := range ledgers {
		wantSale += ledgers[i].SalePriceMicrocredits
		wantSupply += ledgers[i].SupplyPriceMicrocredits
		wantCommission += ledgers[i].CommissionMicrocredits
		wantCash += ledgers[i].CashCreditsUsedMicrocredits
	}

	if summary.OrderCount != int64(len(ledgers)) {
		t.Fatalf("汇总笔数=%d，明细条数=%d", summary.OrderCount, len(ledgers))
	}
	if summary.GrossSaleMicrocredits != wantSale {
		t.Fatalf("售价汇总=%d，明细累加=%d", summary.GrossSaleMicrocredits, wantSale)
	}
	if summary.GrossSupplyMicrocredits != wantSupply {
		t.Fatalf("供货价汇总=%d，明细累加=%d", summary.GrossSupplyMicrocredits, wantSupply)
	}
	if summary.GrossCommissionMicrocredits != wantCommission {
		t.Fatalf("佣金汇总=%d，明细累加=%d", summary.GrossCommissionMicrocredits, wantCommission)
	}
	// 净收益按实付口径（2026-11-02 修订）：实付现金 − 供货价 − 佣金。
	//
	// 不能再用「售价 − 供货价 − 佣金」：售价是报价快照，实付是用户实际扣费，
	// VIP 折扣与代理商八五折会让两者脱节（本夹具里 actual 5/3/8 元 vs 售价 100 元）。
	// 用售价会把平台没收到的折扣算成收入，账面虚高。口径变更见
	// merchant_commission.go 顶部注释与 TestSettleCommission* 的同步修订。
	//
	// wantCash 从明细独立累加，不用 summary.GrossCashMicrocredits——否则等于拿
	// 被测值验证被测值，汇总 SQL 把 cash 列算错时这个断言照样通过。
	wantNet := wantCash - wantSupply - wantCommission
	if summary.NetIncomeMicrocredits != wantNet {
		t.Fatalf("净收益=%d，期望 %d（实付现金 %d − 供货 %d − 佣金 %d）",
			summary.NetIncomeMicrocredits, wantNet,
			wantCash, wantSupply, wantCommission)
	}
}

// TestM5RevenueSummaryAfterReversal 冲正后汇总自动抵减，且计入待人工处理。
func TestM5RevenueSummaryAfterReversal(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)
	var admin model.User
	if err := db.First(&admin, "id = ?", "admin-1").Error; err != nil {
		t.Fatal(err)
	}

	order := seedSettledOrder(t, db, "order-rev", merchant.ID, user.ID, 5_000_000)
	seedValidLedger(t, db, order, merchant)

	owner := seedMerchantOwner(t, db, merchant.ID, "owner-jia")
	before, err := svc.MerchantRevenueSummarySelf(context.Background(), owner, merchant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before.GrossCommissionMicrocredits <= 0 {
		t.Fatalf("冲正前佣金应 > 0，实际 %d", before.GrossCommissionMicrocredits)
	}

	// 冲正该笔佣金。
	var ledger model.MerchantCommissionLedger
	if err := db.First(&ledger, "billing_order_id = ?", "order-rev").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AdminReverseCommission(&admin, ledger.ID, "测试冲正"); err != nil {
		t.Fatalf("冲正失败：%v", err)
	}

	after, err := svc.MerchantRevenueSummarySelf(context.Background(), owner, merchant.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 冲正写负记录，佣金净额应回到 0。
	if after.GrossCommissionMicrocredits != 0 {
		t.Fatalf("冲正后佣金净额应为 0，实际 %d", after.GrossCommissionMicrocredits)
	}
	if after.PendingManualHandling != 1 {
		t.Fatalf("待人工处理笔数应为 1，实际 %d", after.PendingManualHandling)
	}
	if after.ReversedCount != 1 {
		t.Fatalf("已冲正记录数应为 1，实际 %d", after.ReversedCount)
	}
	// 原始流水未被篡改：原记录仍在，只是状态变 reversed。
	var original model.MerchantCommissionLedger
	if err := db.First(&original, "id = ?", ledger.ID).Error; err != nil {
		t.Fatal(err)
	}
	if original.Status != model.CommissionStatusReversed {
		t.Fatalf("原记录状态=%s，期望 reversed", original.Status)
	}
	if original.CommissionMicrocredits != ledger.CommissionMicrocredits {
		t.Fatalf("原记录金额被篡改：%d → %d", ledger.CommissionMicrocredits, original.CommissionMicrocredits)
	}
}

// TestM5RevenueSummaryIsolatedByMerchant 汇总按商户隔离，不串数据。
func TestM5RevenueSummaryIsolatedByMerchant(t *testing.T) {
	db := commissionDB(t)
	svc, jia, user := seedCommissionWorld(t, db)
	yi := &model.Merchant{Name: "入驻乙", Slug: "resident-yi", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive, CommissionBps: 800}
	if err := db.Create(yi).Error; err != nil {
		t.Fatal(err)
	}

	jiaOrder := seedSettledOrder(t, db, "order-jia", jia.ID, user.ID, 5_000_000)
	seedValidLedger(t, db, jiaOrder, jia)
	yiOrder := seedSettledOrder(t, db, "order-yi", yi.ID, user.ID, 9_000_000)
	seedValidLedger(t, db, yiOrder, yi)

	jiaOwner := seedMerchantOwner(t, db, jia.ID, "owner-jia")
	yiOwner := seedMerchantOwner(t, db, yi.ID, "owner-yi")
	jiaSummary, err := svc.MerchantRevenueSummarySelf(context.Background(), jiaOwner, jia.ID)
	if err != nil {
		t.Fatal(err)
	}
	yiSummary, err := svc.MerchantRevenueSummarySelf(context.Background(), yiOwner, yi.ID)
	if err != nil {
		t.Fatal(err)
	}

	if jiaSummary.OrderCount != 1 || yiSummary.OrderCount != 1 {
		t.Fatalf("各商户应各有 1 条明细，实际 甲=%d 乙=%d", jiaSummary.OrderCount, yiSummary.OrderCount)
	}
	if jiaSummary.MerchantID != jia.ID || yiSummary.MerchantID != yi.ID {
		t.Fatalf("汇总商户 ID 错配")
	}
	// 费率不同（5% vs 8%），佣金必然不同，确认没串。
	if jiaSummary.GrossCommissionMicrocredits == yiSummary.GrossCommissionMicrocredits {
		t.Fatalf("不同费率下佣金相同（%d），疑似串数据", jiaSummary.GrossCommissionMicrocredits)
	}
}

// TestM5OrderTraceChainComplete 全链路追踪：订单→扣款→佣金→冲正→审计 五环齐全。
func TestM5OrderTraceChainComplete(t *testing.T) {
	db := commissionDB(t)
	svc, merchant, user := seedCommissionWorld(t, db)
	var admin model.User
	if err := db.First(&admin, "id = ?", "admin-1").Error; err != nil {
		t.Fatal(err)
	}

	order := seedSettledOrder(t, db, "order-chain", merchant.ID, user.ID, 5_000_000)
	seedValidLedger(t, db, order, merchant)
	// 扣款流水。
	if err := db.Create(&model.CreditLedgerEntry{
		ID: "entry-chain", UserID: user.ID, Type: model.CreditLedgerConsume,
		AmountMicrocredits: -5_000_000, BillingOrderID: order.ID,
	}).Error; err != nil {
		t.Fatal(err)
	}

	var ledger model.MerchantCommissionLedger
	if err := db.First(&ledger, "billing_order_id = ?", "order-chain").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AdminReverseCommission(&admin, ledger.ID, "链路测试冲正"); err != nil {
		t.Fatal(err)
	}

	trace, err := svc.AdminOrderTrace(context.Background(), &admin, "order-chain")
	if err != nil {
		t.Fatalf("追踪失败：%v", err)
	}
	if trace.Order == nil || trace.Order.ID != "order-chain" {
		t.Fatalf("订单缺失")
	}
	if len(trace.CreditEntries) != 1 {
		t.Fatalf("扣款流水应为 1 条，实际 %d", len(trace.CreditEntries))
	}
	// 原记录 + 冲正记录 = 2 条。
	if len(trace.Commissions) != 2 {
		t.Fatalf("佣金记录应为 2 条（原+冲正），实际 %d", len(trace.Commissions))
	}
	if len(trace.AuditEvents) != 1 {
		t.Fatalf("审计事件应为 1 条（冲正），实际 %d", len(trace.AuditEvents))
	}
	if trace.AuditEvents[0].Action != "merchant.commission.reverse" {
		t.Fatalf("审计动作=%s，期望 merchant.commission.reverse", trace.AuditEvents[0].Action)
	}
	if trace.AuditEvents[0].ActorUserID != admin.ID {
		t.Fatalf("审计主体=%s，期望 %s", trace.AuditEvents[0].ActorUserID, admin.ID)
	}
	if !trace.ChainComplete {
		t.Fatalf("链条应完整，notes=%v", trace.ChainNotes)
	}
}
