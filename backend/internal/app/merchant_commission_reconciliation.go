package app

import (
	"fmt"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// M4-③ 资金三件套：对账恒等式 + 四类资损告警。
//
// 对账恒等式（每单）：
//   1. BonusUsed + CashUsed = ActualAmount（D2 拆分守恒）
//   2. 佣金 ≤ CashUsed（佣金基数不超现金部分）
//   3. 佣金 = floor(CashUsed × CommissionBps ÷ 10000)（费率一致）
//   4. 快照字段与订单一致（供货价/售价/VIP bps/归属商户）
//   5. 平台净收益 = 售价 − 供货价 − 佣金
//
// 四类资损告警：
//   A. 负佣金（commission < 0 且非冲正记录）
//   B. 重复佣金（同订单同轮次多条 active 记录）
//   C. 漏记（已结算商户订单无佣金记录）
//   D. 金额回跳（同订单佣金记录金额与订单 actual 不一致）

// ReconciliationIssue 对账差异条目。
type ReconciliationIssue struct {
	BillingOrderID string `json:"billingOrderId"`
	IssueType      string `json:"issueType"`
	Detail         string `json:"detail"`
}

// RunReconciliation 对账：核验佣金账本与结算订单的恒等式。
// limit 控制单次扫描量（分批跑）；merchantID 可选过滤。
func (s *Service) RunReconciliation(merchantID string, limit int) ([]ReconciliationIssue, error) {
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}
	query := s.repo.DB().Model(&model.MerchantCommissionLedger{}).Where("status = ?", model.CommissionStatusActive)
	if merchantID != "" {
		query = query.Where("merchant_id = ?", merchantID)
	}
	var ledgers []model.MerchantCommissionLedger
	if err := query.Order("created_at DESC").Limit(limit).Find(&ledgers).Error; err != nil {
		return nil, err
	}
	var issues []ReconciliationIssue
	for i := range ledgers {
		l := &ledgers[i]
		// 冲正记录（负数金额）不参与恒等式核验，单独检查 A 类。
		isReversal := l.ReversalOfID != ""
		// 1. D2 拆分守恒。
		if !isReversal && l.BonusCreditsUsedMicrocredits+l.CashCreditsUsedMicrocredits != l.ActualAmountMicrocredits {
			issues = append(issues, ReconciliationIssue{l.BillingOrderID, "d2_split_broken", fmt.Sprintf("bonus(%d)+cash(%d)≠actual(%d)", l.BonusCreditsUsedMicrocredits, l.CashCreditsUsedMicrocredits, l.ActualAmountMicrocredits)})
		}
		// 2. 佣金 ≤ CashUsed。
		if !isReversal && l.CommissionMicrocredits > l.CashCreditsUsedMicrocredits {
			issues = append(issues, ReconciliationIssue{l.BillingOrderID, "commission_exceeds_cash", fmt.Sprintf("commission(%d)>cash(%d)", l.CommissionMicrocredits, l.CashCreditsUsedMicrocredits)})
		}
		// 3. 费率一致（重算核对）。
		if !isReversal && l.CommissionBps > 0 {
			expected := l.CashCreditsUsedMicrocredits * l.CommissionBps / 10_000
			if l.CommissionMicrocredits != expected {
				issues = append(issues, ReconciliationIssue{l.BillingOrderID, "commission_rate_mismatch", fmt.Sprintf("commission(%d)≠floor(cash(%d)×bps(%d)/10000)=%d", l.CommissionMicrocredits, l.CashCreditsUsedMicrocredits, l.CommissionBps, expected)})
			}
		}
		// 5. 平台净收益恒等式（实付口径）：net = cash − supply − commission。
		// 不能用 sale 校验：VIP 折扣与代理八五折让实付低于标准售价，
		// 用 sale 会把平台没收到的折扣算成收入。
		if !isReversal {
			expectedNet := l.CashCreditsUsedMicrocredits - l.SupplyPriceMicrocredits - l.CommissionMicrocredits
			if l.PlatformNetMicrocredits != expectedNet {
				issues = append(issues, ReconciliationIssue{l.BillingOrderID, "net_income_broken", fmt.Sprintf("net(%d)≠cash(%d)-supply(%d)-commission(%d)=%d", l.PlatformNetMicrocredits, l.CashCreditsUsedMicrocredits, l.SupplyPriceMicrocredits, l.CommissionMicrocredits, expectedNet)})
			}
		}
		// 4. 快照与订单一致（订单存在时）。
		order, err := s.repo.BillingOrder(l.BillingOrderID)
		if err != nil {
			issues = append(issues, ReconciliationIssue{l.BillingOrderID, "order_missing", fmt.Sprintf("读取订单失败：%v", err)})
			continue
		}
		if order.OwnerMerchantID != "" {
			if order.ActualAmountMicrocredits != l.ActualAmountMicrocredits {
				issues = append(issues, ReconciliationIssue{l.BillingOrderID, "amount_mismatch", fmt.Sprintf("账本 actual(%d)≠订单 actual(%d)", l.ActualAmountMicrocredits, order.ActualAmountMicrocredits)})
			}
			if order.MerchantSupplyPriceMicrocredits != l.SupplyPriceMicrocredits || order.MerchantSalePriceMicrocredits != l.SalePriceMicrocredits || order.MerchantVIPBps != l.VIPBps {
				issues = append(issues, ReconciliationIssue{l.BillingOrderID, "snapshot_mismatch", "账本快照与订单快照不一致"})
			}
		}
	}
	return issues, nil
}

// LossAlerts 四类资损告警检查结果。
type LossAlerts struct {
	NegativeCommission []string `json:"negativeCommission"` // A：负佣金
	DuplicateRounds    []string `json:"duplicateRounds"`    // B：重复佣金
	MissingLedger      []string `json:"missingLedger"`      // C：漏记
	AmountRegression   []string `json:"amountRegression"`   // D：金额回跳
}

// RunLossDetection 四类资损告警扫描。
// A：active 记录佣金 < 0（冲正记录 ReversalOfID 非空，负数合法）。
// B：同订单多条 active 记录（幂等键失效信号）。
// C：已结算且带商户快照的订单无 active 佣金记录。
// D：账本 actual 与订单 actual 不一致（金额回跳）。
func (s *Service) RunLossDetection(merchantID string, limit int) (*LossAlerts, error) {
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}
	alerts := &LossAlerts{}

	// A：负佣金。
	negQuery := s.repo.DB().Model(&model.MerchantCommissionLedger{}).
		Where("status = ? AND commission_microcredits < 0 AND reversal_of_id = ''", model.CommissionStatusActive)
	if merchantID != "" {
		negQuery = negQuery.Where("merchant_id = ?", merchantID)
	}
	var negIDs []string
	if err := negQuery.Pluck("billing_order_id", &negIDs).Error; err != nil {
		return nil, err
	}
	alerts.NegativeCommission = negIDs

	// B：重复佣金（同订单多条 active）。
	dupQuery := `
		SELECT billing_order_id FROM merchant_commission_ledgers
		WHERE status = ? AND reversal_of_id = ''`
	args := []any{model.CommissionStatusActive}
	if merchantID != "" {
		dupQuery += " AND merchant_id = ?"
		args = append(args, merchantID)
	}
	dupQuery += " GROUP BY billing_order_id HAVING COUNT(*) > 1 LIMIT ?"
	args = append(args, limit)
	var dupIDs []string
	if err := s.repo.DB().Raw(dupQuery, args...).Pluck("billing_order_id", &dupIDs).Error; err != nil {
		return nil, err
	}
	alerts.DuplicateRounds = dupIDs

	// C：漏记（已结算商户订单无佣金记录）。
	missQuery := `
		SELECT b.id FROM billing_orders b
		WHERE b.status = ? AND b.owner_merchant_id <> ''
		AND NOT EXISTS (
			SELECT 1 FROM merchant_commission_ledgers c
			WHERE c.billing_order_id = b.id AND c.status = ?
		)`
	missArgs := []any{model.BillingStatusSettled, model.CommissionStatusActive}
	if merchantID != "" {
		missQuery += " AND b.owner_merchant_id = ?"
		missArgs = append(missArgs, merchantID)
	}
	missQuery += " LIMIT ?"
	missArgs = append(missArgs, limit)
	var missIDs []string
	if err := s.repo.DB().Raw(missQuery, missArgs...).Pluck("id", &missIDs).Error; err != nil {
		return nil, err
	}
	alerts.MissingLedger = missIDs

	// D：金额回跳（账本 actual ≠ 订单 actual）。
	regQuery := `
		SELECT c.billing_order_id FROM merchant_commission_ledgers c
		JOIN billing_orders b ON b.id = c.billing_order_id
		WHERE c.status = ? AND c.reversal_of_id = ''
		AND c.actual_amount_microcredits <> b.actual_amount_microcredits`
	regArgs := []any{model.CommissionStatusActive}
	if merchantID != "" {
		regQuery += " AND c.merchant_id = ?"
		regArgs = append(regArgs, merchantID)
	}
	regQuery += " LIMIT ?"
	regArgs = append(regArgs, limit)
	var regIDs []string
	if err := s.repo.DB().Raw(regQuery, regArgs...).Pluck("billing_order_id", &regIDs).Error; err != nil {
		return nil, err
	}
	alerts.AmountRegression = regIDs

	return alerts, nil
}

// AdminReverseCommission 管理员冲正佣金（写反向记录，不篡改原始流水）。
func (s *Service) AdminReverseCommission(actor *model.User, ledgerID string, reason string) (*model.MerchantCommissionLedger, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	var original model.MerchantCommissionLedger
	if err := s.repo.DB().First(&original, "id = ?", ledgerID).Error; err != nil {
		return nil, err
	}
	if original.Status != model.CommissionStatusActive {
		return nil, fmt.Errorf("佣金记录状态为 %s，不可冲正", original.Status)
	}
	if original.ReversalOfID != "" {
		return nil, fmt.Errorf("冲正记录不可再次冲正")
	}
	var reversal *model.MerchantCommissionLedger
	txErr := s.repo.DB().Transaction(func(tx *gorm.DB) error {
		var err error
		reversal, err = s.repo.ReverseCommission(tx, &original, actor.ID, reason)
		return err
	})
	if txErr != nil {
		return nil, txErr
	}
	if err := s.appendAdminAudit(actor, "merchant.commission.reverse", "merchant_commission_ledger", ledgerID, "冲正佣金", map[string]any{"reason": reason}); err != nil {
		return nil, err
	}
	return reversal, nil
}
