package app

import (
	"errors"
	"fmt"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"gorm.io/gorm"
)

// M4：佣金计算核心（纯函数，可独立测试）。
//
// 口径（用户 2026-10-30 拍板，2026-11-02 修订净收益公式）：
// - 佣金 = 现金部分 × 商户费率 ÷ 10000，向下取整，尾差归平台；
// - 赠送积分部分不计佣（D2）；
// - 平台净收益 = 实付现金 − 供货价 − 佣金（实付口径）。
//
// 为什么用实付而不是售价：VIP 折扣与代理商八五折都会让用户实付低于标准售价，
// 用售价算净收益会把平台没收到的那部分折扣当成收入，账面虚高。实付口径下
// 「用户少付 → 平台净收益同步减少」，与资金流水一致。
// 负值如实记录不抹平（D4）：售价=供货价时净收益 = −佣金。
// - 费率未配置（0）= 不计佣。

// CommissionInput 佣金计算输入（全部来自 BillingOrder 快照与商户配置）。
type CommissionInput struct {
	ActualAmountMicrocredits int64 // 实际消费总额
	BonusBalanceMicrocredits int64 // 结算时刻用户赠送余额（D2 拆分输入）
	SupplyPriceMicrocredits  int64
	SalePriceMicrocredits    int64
	VIPBps                   int64
	CommissionBps            int64 // 商户费率（0=不计佣）
	Quantity                 int64
}

// CommissionResult 佣金计算输出。
type CommissionResult struct {
	BonusUsedMicrocredits   int64
	CashUsedMicrocredits    int64
	CommissionMicrocredits  int64
	PlatformNetMicrocredits int64
}

// ComputeCommission 计算佣金与 D2 拆分。
// 溢出检查：CashUsed × CommissionBps 超过 int64 上限时拒绝（返回错误，不静默截断）。
func ComputeCommission(in CommissionInput) (*CommissionResult, error) {
	bonusUsed, cashUsed := SplitActualAmountForCommission(in.BonusBalanceMicrocredits, in.ActualAmountMicrocredits)
	commission := int64(0)
	if in.CommissionBps > 0 && cashUsed > 0 {
		// 溢出检查：cashUsed × CommissionBps 不得超 int64。
		if cashUsed > (1<<63-1)/in.CommissionBps {
			return nil, errors.New("佣金计算溢出：现金部分 × 费率超过整数上限")
		}
		// 向下取整，尾差归平台。
		commission = cashUsed * in.CommissionBps / 10_000
	}
	// 平台净收益 = 实付现金 − 供货价 − 佣金（实付口径，可负，如实记录）。
	net := cashUsed - in.SupplyPriceMicrocredits - commission
	return &CommissionResult{
		BonusUsedMicrocredits:   bonusUsed,
		CashUsedMicrocredits:    cashUsed,
		CommissionMicrocredits:  commission,
		PlatformNetMicrocredits: net,
	}, nil
}

// BuildCommissionLedger 从结算完成的订单构造佣金账本记录（不含 ID/时间，由仓库层补）。
// ownerMerchantID 为空（历史订单/平台原价订单）返回 nil —— 不计佣。
func BuildCommissionLedger(order *model.BillingOrder, merchant *model.Merchant, bonusBalance int64) (*model.MerchantCommissionLedger, error) {
	if order == nil || order.OwnerMerchantID == "" {
		return nil, nil // 平台原价订单不计佣
	}
	if merchant == nil {
		return nil, fmt.Errorf("商户不存在：%s", order.OwnerMerchantID)
	}
	result, err := ComputeCommission(CommissionInput{
		ActualAmountMicrocredits: order.ActualAmountMicrocredits,
		BonusBalanceMicrocredits: bonusBalance,
		SupplyPriceMicrocredits:  order.MerchantSupplyPriceMicrocredits,
		SalePriceMicrocredits:    order.MerchantSalePriceMicrocredits,
		VIPBps:                   order.MerchantVIPBps,
		CommissionBps:            merchant.CommissionBps,
		Quantity:                 order.Quantity,
	})
	if err != nil {
		return nil, err
	}
	ledger := &model.MerchantCommissionLedger{
		BillingOrderID:               order.ID,
		SettlementRound:              1,
		MerchantID:                   order.OwnerMerchantID,
		AccessMerchantID:             order.AccessMerchantID,
		AccessSiteID:                 order.AccessSiteID,
		UserID:                       order.UserID,
		Model:                        order.Model,
		Capability:                   order.Capability,
		ActualAmountMicrocredits:     order.ActualAmountMicrocredits,
		BonusCreditsUsedMicrocredits: result.BonusUsedMicrocredits,
		CashCreditsUsedMicrocredits:  result.CashUsedMicrocredits,
		SupplyPriceMicrocredits:      order.MerchantSupplyPriceMicrocredits,
		SalePriceMicrocredits:        order.MerchantSalePriceMicrocredits,
		VIPBps:                       order.MerchantVIPBps,
		CommissionBps:                merchant.CommissionBps,
		CommissionMicrocredits:       result.CommissionMicrocredits,
		PlatformNetMicrocredits:      result.PlatformNetMicrocredits,
		PriceVersion:                 order.PriceTierVersion,
		Status:                       model.CommissionStatusActive,
	}
	if order.SettledAt != nil {
		ledger.SettledAt = *order.SettledAt
	}
	return ledger, nil
}

// settleCommissionTx 佣金生成的事务实现（注入 repository 钩子）。
// 事务内完成：查商户费率 → 查用户赠送余额（D2 拆分）→ 计算 → 写账本。
// 费率 0 或无商户快照：跳过（created=false，非错误）。
func (s *Service) settleCommissionTx(tx *gorm.DB, order *model.BillingOrder) (bool, error) {
	if order == nil || order.OwnerMerchantID == "" {
		return false, nil
	}
	var merchant model.Merchant
	if err := tx.First(&merchant, "id = ?", order.OwnerMerchantID).Error; err != nil {
		return false, fmt.Errorf("佣金生成：查询归属商户失败：%w", err)
	}
	if merchant.CommissionBps <= 0 {
		return false, nil // 未配置费率 = 不计佣
	}
	bonusBalance, err := s.bonusBalanceAtSettlement(tx, order.UserID, order.ID)
	if err != nil {
		return false, fmt.Errorf("佣金生成：查询赠送余额失败：%w", err)
	}
	ledger, err := BuildCommissionLedger(order, &merchant, bonusBalance)
	if err != nil {
		return false, err
	}
	if ledger == nil {
		return false, nil
	}
	return s.repo.CreateCommission(tx, ledger)
}

// bonusBalanceAtSettlement 计算结算时刻用户的赠送余额（D2 拆分输入）。
// 口径：收入类 Ledger 累计（signup_bonus + checkin_bonus = 赠送）；
// 简化实现：全史累计 − 该订单之前的消费按 FIFO 比例摊——一期取
// 「收入类累计 − 全部已结算订单的 bonusUsed 累计」作为当前可用赠送余额。
func (s *Service) bonusBalanceAtSettlement(tx *gorm.DB, userID string, excludeOrderID string) (int64, error) {
	// 累计赠送收入
	var bonusIncome int64
	if err := tx.Model(&model.CreditLedgerEntry{}).
		Where("user_id = ? AND type IN ?", userID, []model.CreditLedgerType{model.CreditLedgerSignupBonus, model.CreditLedgerCheckinBonus}).
		Select("COALESCE(SUM(amount_microcredits), 0)").Scan(&bonusIncome).Error; err != nil {
		return 0, err
	}
	// 累计已用赠送（其他订单的佣金账本 bonusUsed；排除本单防重复扣减）
	var bonusUsed int64
	if err := tx.Model(&model.MerchantCommissionLedger{}).
		Where("user_id = ? AND billing_order_id <> ? AND status = ?", userID, excludeOrderID, model.CommissionStatusActive).
		Select("COALESCE(SUM(bonus_credits_used_microcredits), 0)").Scan(&bonusUsed).Error; err != nil {
		return 0, err
	}
	balance := bonusIncome - bonusUsed
	if balance < 0 {
		balance = 0
	}
	return balance, nil
}

// InitCommissionHook 把佣金生成钩子注入 repository（Service 启动时调用）。
func (s *Service) InitCommissionHook() {
	repository.SetSettleCommissionHook(s.settleCommissionTx)
}
