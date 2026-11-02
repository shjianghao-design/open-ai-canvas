package app

import (
	"context"
	"strconv"

	"yingce/backend/internal/model"
)

// M5-④：佣金流水 CSV 导出（平台全量 / 商户自身），复用 payment_export 全套安全转义。
//
// 隔离原则：商户导出的查询条件强制锁死 merchant_id = 调用者商户，
// 不接受外部传入的商户参数；平台导出可指定商户或全量。
// 金额列一律用 paymentDecimal 从整数格式化，不经 float64。

// merchantCommissionExportHeader 佣金流水表头。
var merchantCommissionExportHeader = []string{
	"账本ID", "订单ID", "结算轮次", "商户ID", "访问商户ID", "访问站点ID", "用户ID",
	"模型", "能力", "实际消费(元)", "赠送抵扣(元)", "现金抵扣(元)",
	"供货价(元)", "售价(元)", "VIP折扣率(bps)", "佣金费率(bps)", "佣金(元)", "平台净收益(元)",
	"价格版本", "状态", "冲正原记录ID", "备注", "结算时间",
}

// AdminCommissionsCSV 平台导出佣金流水（merchantID 为空则全量）。
func (s *Service) AdminCommissionsCSV(ctx context.Context, actor *model.User, merchantID string) ([]byte, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	return s.exportCommissionsCSV(ctx, merchantID)
}

// MerchantCommissionsCSVSelf 商户导出自身佣金流水。
// merchantID 由 Host 解析得出，不接受外部覆盖——这是导出隔离的关键。
func (s *Service) MerchantCommissionsCSVSelf(ctx context.Context, actor *model.User, merchantID string) ([]byte, error) {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return nil, err
	}
	if merchantID == "" {
		return nil, ErrMerchantAccessDenied
	}
	return s.exportCommissionsCSV(ctx, merchantID)
}

func (s *Service) exportCommissionsCSV(ctx context.Context, merchantID string) ([]byte, error) {
	query := s.repo.DB().WithContext(ctx).Model(&model.MerchantCommissionLedger{})
	if merchantID != "" {
		query = query.Where("merchant_id = ?", merchantID)
	}
	// 多取一行用于判断是否超限，避免先 COUNT 再查的两次往返。
	var items []model.MerchantCommissionLedger
	if err := query.Order("settled_at DESC").Limit(paymentExportLimit + 1).Find(&items).Error; err != nil {
		return nil, err
	}
	if err := checkPaymentExportSize(len(items)); err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(items)+1)
	rows = append(rows, merchantCommissionExportHeader)
	for i := range items {
		l := &items[i]
		rows = append(rows, []string{
			paymentCSVIdentifier(l.ID),
			paymentCSVIdentifier(l.BillingOrderID),
			formatInt(l.SettlementRound),
			paymentCSVIdentifier(l.MerchantID),
			paymentCSVIdentifier(l.AccessMerchantID),
			paymentCSVIdentifier(l.AccessSiteID),
			paymentCSVIdentifier(l.UserID),
			l.Model,
			l.Capability,
			paymentDecimal(l.ActualAmountMicrocredits, 6, true),
			paymentDecimal(l.BonusCreditsUsedMicrocredits, 6, true),
			paymentDecimal(l.CashCreditsUsedMicrocredits, 6, true),
			paymentDecimal(l.SupplyPriceMicrocredits, 6, true),
			paymentDecimal(l.SalePriceMicrocredits, 6, true),
			formatInt(l.VIPBps),
			formatInt(l.CommissionBps),
			paymentDecimal(l.CommissionMicrocredits, 6, true),
			paymentDecimal(l.PlatformNetMicrocredits, 6, true),
			formatInt(l.PriceVersion),
			l.Status,
			paymentCSVIdentifier(l.ReversalOfID),
			l.Note,
			paymentCSVTime(&l.SettledAt),
		})
	}
	return paymentCSV(rows)
}

// formatInt 整数转字符串（CSV 列用）。
func formatInt(value int64) string { return strconv.FormatInt(value, 10) }
