package repository

// M4 佣金修复回归测试：token / 音频时长 / 固定请求三个结算分支都必须
// 在结算事务内生成恰好 1 条佣金账本，且金额按实际结算额（差额退回不计佣）。
//
// 用真实 repository 入口（SettleBillingOrder*）+ 真实注入钩子（非 mock），
// 防「某个分支漏调钩子」这类缺陷再次出现——M4 验收时 token/音频两条路径
// 漏佣（ledger count = 0, want 1），根因就是这两处 return nil 前没调钩子。

import (
	"fmt"
	"testing"

	"yingce/backend/internal/model"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// newCommissionTestDB 建内存库并注入一个复刻 app 层 settleCommissionTx 口径的
// 钩子：按实际结算额 × 商户费率计算佣金、写账本（含 D2 拆分），幂等走
// CreateCommission（billing_order_id + settlement_round 唯一）。repository 包内
// 无法 import app（循环依赖），这里注入真实 repository 写库逻辑而非空 mock——
// 若某分支没调用钩子，本测试的账本断言必然失败。
func newCommissionTestDB(t *testing.T, name string) (*gorm.DB, *Repository) {
	t.Helper()
	// 用独立命名内存库（非共享默认库），避免用例间串数据。
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(
		&model.CreditAccount{}, &model.BillingOrder{}, &model.CreditLedgerEntry{},
		&model.Merchant{}, &model.MerchantCommissionLedger{}, &model.ApiCallLog{},
	); err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	SetSettleCommissionHook(func(tx *gorm.DB, order *model.BillingOrder) (bool, error) {
		if order == nil || order.OwnerMerchantID == "" {
			return false, nil
		}
		var merchant model.Merchant
		if err := tx.First(&merchant, "id = ?", order.OwnerMerchantID).Error; err != nil {
			return false, fmt.Errorf("查询归属商户失败：%w", err)
		}
		if merchant.CommissionBps <= 0 {
			return false, nil
		}
		// 金额口径：order.ActualAmountMicrocredits 在调用钩子前已被各分支
		// Updates 为实测结算额（token=实测用量金额、音频=实测时长金额），
		// 差额退回部分不在 ActualAmount 里，自然不产生佣金。
		actual := order.ActualAmountMicrocredits
		commission := actual * merchant.CommissionBps / 10_000
		return repo.CreateCommission(tx, &model.MerchantCommissionLedger{
			BillingOrderID:              order.ID,
			SettlementRound:             1,
			MerchantID:                  order.OwnerMerchantID,
			AccessMerchantID:            order.AccessMerchantID,
			UserID:                      order.UserID,
			Model:                       order.Model,
			Capability:                  order.Capability,
			ActualAmountMicrocredits:    actual,
			CashCreditsUsedMicrocredits: actual,
			SupplyPriceMicrocredits:     order.MerchantSupplyPriceMicrocredits,
			SalePriceMicrocredits:       order.MerchantSalePriceMicrocredits,
			CommissionBps:               merchant.CommissionBps,
			CommissionMicrocredits:      commission,
			PlatformNetMicrocredits:     actual - order.MerchantSupplyPriceMicrocredits - commission,
			Status:                      model.CommissionStatusActive,
		})
	})
	t.Cleanup(func() { SetSettleCommissionHook(nil) })
	return db, repo
}

// seedMerchant 建一个费率 1500bps（15%）的商户。
func seedMerchantForCommission(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	if err := db.Create(&model.Merchant{
		ID: id, Name: "测试商户", Slug: id, Kind: model.MerchantKindResident,
		Status: model.MerchantStatusActive, CommissionBps: 1500,
	}).Error; err != nil {
		t.Fatal(err)
	}
}

// countCommissions 返回某订单的佣金账本行数。
func countCommissions(t *testing.T, db *gorm.DB, orderID string) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&model.MerchantCommissionLedger{}).Where("billing_order_id = ?", orderID).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAcceptanceTokenSettlementGeneratesCommission 门槛：token 实测分支结算后
// 恰好 1 条佣金账本，金额按实测结算额（预留 8000000、实测 5000000、退回 3000000
// 不产生佣金），佣金 = 5000000 × 15% = 750000。
func TestAcceptanceTokenSettlementGeneratesCommission(t *testing.T) {
	db, repo := newCommissionTestDB(t, "m4-commission-token")
	seedMerchantForCommission(t, db, "m-token")

	const reserved = int64(8_000_000)
	if err := db.Create(&model.CreditAccount{UserID: "u-token", ReservedMicrocredits: reserved}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.BillingOrder{
		ID: "order-token", UserID: "u-token", IdempotencyKey: "task:token-1",
		Capability: "chat", BillingMode: "token",
		AmountMicrocredits: reserved, ReservedAmountMicrocredits: reserved,
		InputTokenPriceMicrocredits: 1_000, OutputTokenPriceMicrocredits: 2_000, CachedTokenPriceMicrocredits: 500,
		MultiplierBasisPoints: 10_000, Status: model.BillingStatusRunning,
		OwnerMerchantID:                 "m-token",
		MerchantSupplyPriceMicrocredits: 2_000_000,
		MerchantSalePriceMicrocredits:   reserved,
	}).Error; err != nil {
		t.Fatal(err)
	}
	// 金额口径：tokens × 单价 ÷ 1_000_000（单价为每百万 token 的微积分）。
	// 目标实测额 5_000_000：input 1_000_000_000×1000÷1e6=1_000_000，
	// output 2_000_000_000×2000÷1e6=4_000_000，合计 5_000_000。
	if err := db.Create(&model.ApiCallLog{
		ID: "log-token-1", BillingOrderID: "order-token", RequestKind: "chat", Billable: true,
		Status: model.ApiCallStatusSucceeded, UsageAvailable: true,
		InputTokens: 1_000_000_000, OutputTokens: 2_000_000_000,
	}).Error; err != nil {
		t.Fatal(err)
	}

	if err := repo.SettleBillingOrder("order-token", ""); err != nil {
		t.Fatalf("SettleBillingOrder() error = %v", err)
	}
	var order model.BillingOrder
	if err := db.First(&order, "id = ?", "order-token").Error; err != nil {
		t.Fatal(err)
	}
	if order.Status != model.BillingStatusSettled {
		t.Fatalf("order status = %v, want settled", order.Status)
	}
	if order.ActualAmountMicrocredits != 5_000_000 {
		t.Fatalf("actual = %d, want 5000000", order.ActualAmountMicrocredits)
	}
	if order.RefundedAmountMicrocredits != 3_000_000 {
		t.Fatalf("refund = %d, want 3000000（差额退回）", order.RefundedAmountMicrocredits)
	}
	if n := countCommissions(t, db, "order-token"); n != 1 {
		t.Fatalf("ledger count = %d, want 1", n)
	}
	var ledger model.MerchantCommissionLedger
	if err := db.First(&ledger, "billing_order_id = ?", "order-token").Error; err != nil {
		t.Fatal(err)
	}
	if ledger.ActualAmountMicrocredits != 5_000_000 {
		t.Fatalf("ledger actual = %d, want 5000000（实测结算额，退回部分不计佣）", ledger.ActualAmountMicrocredits)
	}
	if ledger.CommissionMicrocredits != 750_000 {
		t.Fatalf("commission = %d, want 750000（5000000×15%%）", ledger.CommissionMicrocredits)
	}
}

// TestAcceptanceAudioSettlementGeneratesCommission 门槛：音频按秒结算分支，
// 实测 2100ms→3 秒，佣金按实测时长金额（而非预授权）。
func TestAcceptanceAudioSettlementGeneratesCommission(t *testing.T) {
	db, repo := newCommissionTestDB(t, "m4-commission-audio")
	seedMerchantForCommission(t, db, "m-audio")

	if err := db.Create(&model.CreditAccount{UserID: "u-audio", AvailableMicrocredits: 1_000, ReservedMicrocredits: 1_000_000}).Error; err != nil {
		t.Fatal(err)
	}
	// 预授权按 10 秒 × 100000 = 1_000_000；实测 2100ms → 3 秒 × 100000 = 300_000。
	if err := db.Create(&model.BillingOrder{
		ID: "order-audio", UserID: "u-audio", IdempotencyKey: "task:audio-1",
		Capability: "audio", BillingMode: "per_second",
		UnitPriceMicrocredits: 100_000, MultiplierBasisPoints: 10_000, Quantity: 10, AmountMicrocredits: 1_000_000,
		ReservedAmountMicrocredits: 1_000_000, Status: model.BillingStatusRunning,
		BillingCostSnapshot:             model.BillingCostSnapshot{CostBillingMode: "per_second", CostQuantity: 10},
		OwnerMerchantID:                 "m-audio",
		MerchantSupplyPriceMicrocredits: 100_000,
		MerchantSalePriceMicrocredits:   1_000_000,
	}).Error; err != nil {
		t.Fatal(err)
	}

	if err := repo.SettleBillingOrderWithAudioDuration("order-audio", "", 2_100); err != nil {
		t.Fatalf("SettleBillingOrderWithAudioDuration() error = %v", err)
	}
	var order model.BillingOrder
	if err := db.First(&order, "id = ?", "order-audio").Error; err != nil {
		t.Fatal(err)
	}
	if order.Status != model.BillingStatusSettled || order.Quantity != 3 || order.ActualAmountMicrocredits != 300_000 {
		t.Fatalf("audio order = %#v, want settled qty=3 actual=300000", order)
	}
	if n := countCommissions(t, db, "order-audio"); n != 1 {
		t.Fatalf("ledger count = %d, want 1", n)
	}
	var ledger model.MerchantCommissionLedger
	if err := db.First(&ledger, "billing_order_id = ?", "order-audio").Error; err != nil {
		t.Fatal(err)
	}
	if ledger.ActualAmountMicrocredits != 300_000 {
		t.Fatalf("ledger actual = %d, want 300000（实测时长结算额）", ledger.ActualAmountMicrocredits)
	}
	if ledger.CommissionMicrocredits != 45_000 {
		t.Fatalf("commission = %d, want 45000（300000×15%%）", ledger.CommissionMicrocredits)
	}
}

// TestAcceptanceFixedSettlementGeneratesCommission 门槛：固定请求分支（原有正确路径）
// 仍恰好 1 条佣金账本，防本次改动破坏既有行为。
func TestAcceptanceFixedSettlementGeneratesCommission(t *testing.T) {
	db, repo := newCommissionTestDB(t, "m4-commission-fixed")
	seedMerchantForCommission(t, db, "m-fixed")

	const amount = int64(4_000_000)
	if err := db.Create(&model.CreditAccount{UserID: "u-fixed", ReservedMicrocredits: amount}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.BillingOrder{
		ID: "order-fixed", UserID: "u-fixed", IdempotencyKey: "task:fixed-1",
		Capability: "image", BillingMode: "fixed",
		AmountMicrocredits: amount, ReservedAmountMicrocredits: amount,
		MultiplierBasisPoints: 10_000, Status: model.BillingStatusRunning,
		OwnerMerchantID:                 "m-fixed",
		MerchantSupplyPriceMicrocredits: 1_000_000,
		MerchantSalePriceMicrocredits:   amount,
	}).Error; err != nil {
		t.Fatal(err)
	}

	if err := repo.SettleBillingOrder("order-fixed", ""); err != nil {
		t.Fatalf("SettleBillingOrder() error = %v", err)
	}
	var order model.BillingOrder
	if err := db.First(&order, "id = ?", "order-fixed").Error; err != nil {
		t.Fatal(err)
	}
	if order.Status != model.BillingStatusSettled {
		t.Fatalf("order status = %v, want settled", order.Status)
	}
	if n := countCommissions(t, db, "order-fixed"); n != 1 {
		t.Fatalf("ledger count = %d, want 1", n)
	}
	var ledger model.MerchantCommissionLedger
	if err := db.First(&ledger, "billing_order_id = ?", "order-fixed").Error; err != nil {
		t.Fatal(err)
	}
	if ledger.CommissionMicrocredits != 600_000 {
		t.Fatalf("commission = %d, want 600000（4000000×15%%）", ledger.CommissionMicrocredits)
	}
}

// TestAcceptanceSettlementCommissionIdempotent 重复结算幂等：二次结算不产生第二条佣金。
func TestAcceptanceSettlementCommissionIdempotent(t *testing.T) {
	db, repo := newCommissionTestDB(t, "m4-commission-idem")
	seedMerchantForCommission(t, db, "m-idem")

	const amount = int64(2_000_000)
	if err := db.Create(&model.CreditAccount{UserID: "u-idem", ReservedMicrocredits: amount}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.BillingOrder{
		ID: "order-idem", UserID: "u-idem", IdempotencyKey: "task:idem-1",
		Capability: "image", BillingMode: "fixed",
		AmountMicrocredits: amount, ReservedAmountMicrocredits: amount,
		MultiplierBasisPoints: 10_000, Status: model.BillingStatusRunning,
		OwnerMerchantID: "m-idem",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SettleBillingOrder("order-idem", ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.SettleBillingOrder("order-idem", ""); err != nil {
		t.Fatal(err) // 二次结算应安全跳过，不报错
	}
	if n := countCommissions(t, db, "order-idem"); n != 1 {
		t.Fatalf("ledger count = %d, want 1（重复结算幂等）", n)
	}
}
