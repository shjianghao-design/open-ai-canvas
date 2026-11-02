package app

import (
	"context"

	"yingce/backend/internal/model"
)

// M5-②：商户后台自助查询（客户列表 + 收益汇总）。
//
// 与平台侧的差别只在权限判定：这里要求调用者是该商户的 owner/manager
// （RequireMerchantAdmin），数据范围强制锁死在 merchantID 上，
// 不接受外部传入的商户参数，从接口层面杜绝越权。

// MerchantCustomerPage 商户自助客户分页结果。
type MerchantCustomerPage struct {
	Items []model.UserMerchantAssignment `json:"items"`
	Total int64                          `json:"total"`
	Page  int                            `json:"page"`
	Limit int                            `json:"limit"`
}

// MerchantRevenueSummary 商户收益汇总。
//
// 口径（与 M4 账本一致，全部为微积分整数，不做 float 换算）：
//   - GrossSale：明细售价累加（含冲正记录，冲正为负故自动抵减）
//   - GrossSupply：明细供货价累加
//   - GrossCommission：明细佣金累加（冲正为负自动抵减）
//   - NetIncome：GrossSale − GrossSupply − GrossCommission
//   - PendingManualHandling：已冲正但需线下人工处理的笔数（路线文档 §M5）
//
// 汇总直接由明细聚合，保证「汇总 = 明细累加」恒等。
type MerchantRevenueSummary struct {
	MerchantID string `json:"merchantId"`
	// OrderCount 参与统计的明细条数（含冲正记录）。
	OrderCount int64 `json:"orderCount"`
	// ActiveCount / ReversedCount 按状态拆分。
	ActiveCount   int64 `json:"activeCount"`
	ReversedCount int64 `json:"reversedCount"`
	// 金额（微积分）。
	// GrossSale 保留标准售价合计，仅作参考展示（不参与净收益）。
	GrossSaleMicrocredits       int64 `json:"grossSaleMicrocredits"`
	GrossCashMicrocredits       int64 `json:"grossCashMicrocredits"`
	GrossSupplyMicrocredits     int64 `json:"grossSupplyMicrocredits"`
	GrossCommissionMicrocredits int64 `json:"grossCommissionMicrocredits"`
	// NetIncome = GrossCash − GrossSupply − GrossCommission（实付口径）。
	NetIncomeMicrocredits int64 `json:"netIncomeMicrocredits"`
	// PendingManualHandling 已冲正、需人工线下处理的笔数。
	PendingManualHandling int64 `json:"pendingManualHandling"`
}

// MerchantCustomersSelf 商户查看自身客户归属列表。
func (s *Service) MerchantCustomersSelf(actor *model.User, merchantID string, page int, limit int) (*MerchantCustomerPage, error) {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return nil, err
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	items, total, err := s.repo.MerchantCustomers(merchantID, page, limit)
	if err != nil {
		return nil, err
	}
	return &MerchantCustomerPage{Items: items, Total: total, Page: page, Limit: limit}, nil
}

// MerchantRevenueSummarySelf 商户查看自身收益汇总。
// 汇总与明细同源（都查 merchant_commission_ledgers 按 merchant_id 过滤），
// 因此「汇总 = 明细累加」是结构性保证，不依赖两套 SQL 口径对齐。
func (s *Service) MerchantRevenueSummarySelf(ctx context.Context, actor *model.User, merchantID string) (*MerchantRevenueSummary, error) {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return nil, err
	}
	return s.merchantRevenueSummary(ctx, merchantID)
}

// AdminMerchantRevenueSummary 平台查看指定商户收益汇总（同一口径）。
func (s *Service) AdminMerchantRevenueSummary(ctx context.Context, actor *model.User, merchantID string) (*MerchantRevenueSummary, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	return s.merchantRevenueSummary(ctx, merchantID)
}

// merchantRevenueSummary 汇总实现：单条聚合 SQL，避免把全表捞到内存累加。
func (s *Service) merchantRevenueSummary(ctx context.Context, merchantID string) (*MerchantRevenueSummary, error) {
	type aggregate struct {
		OrderCount      int64
		ActiveCount     int64
		ReversedCount   int64
		GrossSale       int64
		GrossCash       int64
		GrossSupply     int64
		GrossCommission int64
		PendingManual   int64
	}
	var row aggregate
	err := s.repo.DB().WithContext(ctx).Model(&model.MerchantCommissionLedger{}).
		Select(`COUNT(*) AS order_count,
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS active_count,
			COALESCE(SUM(CASE WHEN status = ? THEN 1 ELSE 0 END), 0) AS reversed_count,
			COALESCE(SUM(sale_price_microcredits), 0) AS gross_sale,
			COALESCE(SUM(cash_credits_used_microcredits), 0) AS gross_cash,
			COALESCE(SUM(supply_price_microcredits), 0) AS gross_supply,
			COALESCE(SUM(commission_microcredits), 0) AS gross_commission,
			COALESCE(SUM(CASE WHEN reversal_of_id <> '' THEN 1 ELSE 0 END), 0) AS pending_manual`,
			model.CommissionStatusActive, model.CommissionStatusReversed).
		Where("merchant_id = ?", merchantID).
		Scan(&row).Error
	if err != nil {
		return nil, err
	}
	summary := &MerchantRevenueSummary{
		MerchantID:                  merchantID,
		OrderCount:                  row.OrderCount,
		ActiveCount:                 row.ActiveCount,
		ReversedCount:               row.ReversedCount,
		GrossSaleMicrocredits:       row.GrossSale,
		GrossCashMicrocredits:       row.GrossCash,
		GrossSupplyMicrocredits:     row.GrossSupply,
		GrossCommissionMicrocredits: row.GrossCommission,
		PendingManualHandling:       row.PendingManual,
	}
	// 实付口径：用现金合计而非标准售价合计，与佣金账本单条口径保持一致。
	summary.NetIncomeMicrocredits = summary.GrossCashMicrocredits - summary.GrossSupplyMicrocredits - summary.GrossCommissionMicrocredits
	return summary, nil
}
