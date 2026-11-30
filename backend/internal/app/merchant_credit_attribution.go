package app

import (
	"yingce/backend/internal/model"
)

// M3-D2 归因设计（扣款顺序：先赠送后现金；佣金只算现金部分）。
//
// 现状：CreditAccount 是单池（available/reserved 不区分来源），赠送与现金
// 混在同一余额里；来源只能从 CreditLedgerEntry.Type 追溯（signup_bonus /
// checkin_bonus / admin_grant = 赠送类，redeem / payment_topup = 现金类）。
//
// M3 落库设计：BillingOrder 新增 BonusCreditsUsedMicrocredits /
// CashCreditsUsedMicrocredits 两列（v63 已建），约束：
//
//	BonusCreditsUsed + CashCreditsUsed = ActualAmountMicrocredits（结算回填）
//
// M4 结算时的拆分算法（本节点只设计不实现，结算仍走既有单池逻辑）：
//  1. 取用户 CreditLedger 中「收入类」条目按时间累计，得到结算时刻的
//     赠送余额 B（signup_bonus + checkin_bonus + admin_grant 中标记为赠送的部分）
//     与现金余额 C（redeem + payment_topup + 现金类 admin_grant）；
//  2. 实际扣费 A = ActualAmountMicrocredits；
//     BonusUsed = min(A, B)；CashUsed = A − BonusUsed；
//  3. 佣金基数 = CashUsed（赠送部分不计佣）。
//
// 该设计不需要迁移既有单池账户，也不改变预占/结算路径的扣款行为，
// 只要求结算事务内多读一次收入类 Ledger 聚合（M4 实现并补并发断言）。

// BonusLedgerTypes 赠送类 Ledger 类型（M4 拆分算法的输入之一，先固化口径）。
var BonusLedgerTypes = []model.CreditLedgerType{
	model.CreditLedgerSignupBonus,
	model.CreditLedgerCheckinBonus,
}

// CashLedgerTypes 现金类 Ledger 类型（充值与兑换；admin_grant 按单条 Note 区分，不算默认现金）。
var CashLedgerTypes = []model.CreditLedgerType{
	model.CreditLedgerRedeem,
	model.CreditLedgerPaymentTopup,
}

// SplitActualAmountForCommission 按 D2 口径拆分实际扣费（纯函数，M4 结算调用）。
// bonusBalance：结算时刻用户赠送余额；actual：本单实际扣费。
// 返回 (bonusUsed, cashUsed)，恒有 bonusUsed + cashUsed = actual。
func SplitActualAmountForCommission(bonusBalance int64, actual int64) (int64, int64) {
	if actual <= 0 {
		return 0, 0
	}
	if bonusBalance < 0 {
		bonusBalance = 0
	}
	if bonusBalance >= actual {
		return actual, 0
	}
	return bonusBalance, actual - bonusBalance
}
