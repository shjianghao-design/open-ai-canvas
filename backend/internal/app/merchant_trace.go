package app

import (
	"context"
	"errors"
	"fmt"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// M5-③：订单全链路追踪 + 审计轨迹查询。
//
// 一条消费订单的完整链条（路线文档 §M5「订单→扣款→佣金→调整可追溯」）：
//   BillingOrder（预占/结算快照）
//     → CreditLedgerEntry（扣款流水，按 billing_order_id 关联）
//     → MerchantCommissionLedger（佣金入账，按 billing_order_id 关联）
//     → 冲正记录（同表，reversal_of_id 指向原记录，settlement_round 为负）
//     → AdminAuditEvent（管理员操作，按 target_type/target_id 关联）
//
// 只读聚合，不写任何表。

// MerchantOrderTrace 一笔订单的完整链路。
type MerchantOrderTrace struct {
	Order *model.BillingOrder `json:"order"`
	// CreditEntries 扣款/退款流水（按时间正序）。
	CreditEntries []model.CreditLedgerEntry `json:"creditEntries"`
	// Commissions 佣金记录（含冲正记录，按轮次正序：1 在前，-1 在后）。
	Commissions []model.MerchantCommissionLedger `json:"commissions"`
	// AuditEvents 该订单相关审计事件（佣金冲正等）。
	AuditEvents []model.AdminAuditEvent `json:"auditEvents"`
	// ChainComplete 链条是否闭合：有订单 + 有扣款流水 + 有佣金记录（或明确无需计佣）。
	ChainComplete bool `json:"chainComplete"`
	// ChainNotes 链条完整性说明（缺失环节的人话描述）。
	ChainNotes []string `json:"chainNotes"`
}

// AdminOrderTrace 平台管理员按订单号查全链路。
func (s *Service) AdminOrderTrace(ctx context.Context, actor *model.User, billingOrderID string) (*MerchantOrderTrace, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	return s.buildOrderTrace(ctx, billingOrderID)
}

// MerchantOrderTraceSelf 商户按订单号查全链路。
// 越权防护：订单归属商户必须是调用者所在商户，否则一律 403（不区分「不存在」与「不属于你」，
// 避免通过状态码差异探测他人订单是否存在）。
func (s *Service) MerchantOrderTraceSelf(ctx context.Context, actor *model.User, merchantID string, billingOrderID string) (*MerchantOrderTrace, error) {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return nil, err
	}
	trace, err := s.buildOrderTrace(ctx, billingOrderID)
	if err != nil {
		return nil, err
	}
	if trace.Order == nil || trace.Order.OwnerMerchantID != merchantID {
		return nil, ErrMerchantAccessDenied
	}
	return trace, nil
}

func (s *Service) buildOrderTrace(ctx context.Context, billingOrderID string) (*MerchantOrderTrace, error) {
	db := s.repo.DB().WithContext(ctx)
	trace := &MerchantOrderTrace{}

	var order model.BillingOrder
	if err := db.First(&order, "id = ?", billingOrderID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("订单不存在：%s", billingOrderID)
		}
		return nil, err
	}
	trace.Order = &order

	// 扣款流水：按订单号关联，时间正序还原扣款顺序。
	if err := db.Where("billing_order_id = ?", billingOrderID).
		Order("created_at ASC").Find(&trace.CreditEntries).Error; err != nil {
		return nil, err
	}

	// 佣金记录：含冲正（settlement_round 为负），按轮次升序让原记录在前。
	if err := db.Where("billing_order_id = ?", billingOrderID).
		Order("settlement_round ASC").Find(&trace.Commissions).Error; err != nil {
		return nil, err
	}

	// 审计事件：佣金冲正的 target_type 是 merchant_commission_ledger / target_id 是账本 ID。
	if len(trace.Commissions) > 0 {
		ledgerIDs := make([]string, 0, len(trace.Commissions))
		for i := range trace.Commissions {
			ledgerIDs = append(ledgerIDs, trace.Commissions[i].ID)
		}
		if err := db.Where("target_type = ? AND target_id IN ?", "merchant_commission_ledger", ledgerIDs).
			Order("created_at ASC").Find(&trace.AuditEvents).Error; err != nil {
			return nil, err
		}
	}

	trace.ChainComplete, trace.ChainNotes = assessOrderChain(&order, trace.CreditEntries, trace.Commissions)
	return trace, nil
}

// assessOrderChain 判定链条是否闭合，并给出缺失环节说明。
func assessOrderChain(order *model.BillingOrder, credits []model.CreditLedgerEntry, commissions []model.MerchantCommissionLedger) (bool, []string) {
	var notes []string
	complete := true

	if len(credits) == 0 {
		complete = false
		notes = append(notes, "缺少扣款流水（credit_ledger_entries 无该订单记录）")
	}

	// 商户订单且已结算，应有佣金记录；平台原价订单（无商户快照）不要求。
	needsCommission := order.OwnerMerchantID != "" && order.Status == model.BillingStatusSettled
	if needsCommission && len(commissions) == 0 {
		complete = false
		notes = append(notes, "已结算商户订单缺少佣金记录（可能费率未配置或漏记）")
	}
	if !needsCommission && len(commissions) == 0 {
		notes = append(notes, "该订单无需计佣（平台原价订单或未结算）")
	}

	// 冲正记录必须能对应到原记录。
	ids := map[string]bool{}
	for i := range commissions {
		ids[commissions[i].ID] = true
	}
	for i := range commissions {
		if ref := commissions[i].ReversalOfID; ref != "" && !ids[ref] {
			complete = false
			notes = append(notes, fmt.Sprintf("冲正记录 %s 找不到原记录 %s", commissions[i].ID, ref))
		}
	}
	return complete, notes
}

// AdminMerchantAuditEvents 平台查看某商户相关审计事件（分页）。
// target_type 支持 merchant / merchant_site / user / merchant_commission_ledger。
func (s *Service) AdminMerchantAuditEvents(actor *model.User, merchantID string, page int, limit int) (*AdminAuditPage, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	page, limit = normalizeAdminPage(page, limit)
	events, total, err := s.repo.AdminAuditEvents("merchant", merchantID, limit, (page-1)*limit)
	if err != nil {
		return nil, err
	}
	return &AdminAuditPage{Events: events, Total: total, Page: page, Limit: limit}, nil
}
