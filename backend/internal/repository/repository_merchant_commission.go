package repository

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// M4：佣金账本仓库层。
//
// 佣金生成与结算同事务（settleBillingOrder 的 tx 传入），保证：
// 订单状态置 settled 与佣金入账原子完成，无无持久记录的异步回调。
// 幂等：uniqueIndex(billing_order_id, settlement_round)，重复插入冲突即跳过。

// merchantCommissionLedgerTableName 幂等检查用的表名。
const merchantCommissionLedgerTableName = "merchant_commission_ledgers"

// CommissionExists 幂等检查：该订单该轮次是否已有佣金记录。
func (r *Repository) CommissionExists(tx *gorm.DB, billingOrderID string, round int64) (bool, error) {
	var count int64
	if err := tx.Model(&model.MerchantCommissionLedger{}).
		Where("billing_order_id = ? AND settlement_round = ?", billingOrderID, round).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// CreateCommission 在结算事务内生成佣金记录。
// 幂等冲突（同订单同轮次已存在）返回 created=false 不视为错误——重复结算安全跳过。
func (r *Repository) CreateCommission(tx *gorm.DB, ledger *model.MerchantCommissionLedger) (bool, error) {
	if ledger.SettlementRound <= 0 {
		ledger.SettlementRound = 1
	}
	exists, err := r.CommissionExists(tx, ledger.BillingOrderID, ledger.SettlementRound)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	if err := tx.Create(ledger).Error; err != nil {
		// 并发下唯一索引兜底：冲突视为已存在。
		if isDuplicateKeyError(err) {
			return false, nil
		}
		return false, fmt.Errorf("写入佣金账本：%w", err)
	}
	return true, nil
}

// MerchantCommissions 商户佣金流水分页。
func (r *Repository) MerchantCommissions(merchantID string, limit int, offset int) ([]model.MerchantCommissionLedger, int64, error) {
	var items []model.MerchantCommissionLedger
	var total int64
	if err := r.db.Model(&model.MerchantCommissionLedger{}).
		Where("merchant_id = ?", merchantID).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := r.db.Where("merchant_id = ?", merchantID).
		Order("created_at DESC").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// AllCommissions 平台管理员全量流水分页（可按商户过滤）。
func (r *Repository) AllCommissions(merchantID string, limit int, offset int) ([]model.MerchantCommissionLedger, int64, error) {
	var items []model.MerchantCommissionLedger
	var total int64
	query := r.db.Model(&model.MerchantCommissionLedger{})
	if merchantID != "" {
		query = query.Where("merchant_id = ?", merchantID)
	}
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	listQuery := r.db
	if merchantID != "" {
		listQuery = listQuery.Where("merchant_id = ?", merchantID)
	}
	if err := listQuery.Order("created_at DESC").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// CommissionByOrder 按订单查佣金（对账用）。
func (r *Repository) CommissionByOrder(billingOrderID string) (*model.MerchantCommissionLedger, error) {
	var ledger model.MerchantCommissionLedger
	if err := r.db.First(&ledger, "billing_order_id = ?", billingOrderID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &ledger, nil
}

// ReverseCommission 管理员冲正：写反向记录并标记原记录 reversed，不篡改原始流水。
// 反向记录的幂等键复用 (order_id, round)，与原记录唯一索引冲突——冲正记录
// 用独立标识：BillingOrderID 不变但 SettlementRound 取负值（-round）避开唯一索引，
// 同时天然表达"这一轮的反向"。
func (r *Repository) ReverseCommission(tx *gorm.DB, original *model.MerchantCommissionLedger, actorID string, reason string) (*model.MerchantCommissionLedger, error) {
	now := time.Now()
	if err := tx.Model(&model.MerchantCommissionLedger{}).Where("id = ?", original.ID).
		Updates(map[string]any{"status": model.CommissionStatusReversed, "updated_at": now}).Error; err != nil {
		return nil, err
	}
	reversal := &model.MerchantCommissionLedger{
		ID:                           newRepositoryID(),
		BillingOrderID:               original.BillingOrderID,
		SettlementRound:              -original.SettlementRound, // 负轮次 = 冲正记录
		MerchantID:                   original.MerchantID,
		AccessMerchantID:             original.AccessMerchantID,
		AccessSiteID:                 original.AccessSiteID,
		UserID:                       original.UserID,
		Model:                        original.Model,
		Capability:                   original.Capability,
		ActualAmountMicrocredits:     -original.ActualAmountMicrocredits,
		BonusCreditsUsedMicrocredits: -original.BonusCreditsUsedMicrocredits,
		CashCreditsUsedMicrocredits:  -original.CashCreditsUsedMicrocredits,
		SupplyPriceMicrocredits:      original.SupplyPriceMicrocredits,
		SalePriceMicrocredits:        original.SalePriceMicrocredits,
		VIPBps:                       original.VIPBps,
		CommissionBps:                original.CommissionBps,
		CommissionMicrocredits:       -original.CommissionMicrocredits,
		PlatformNetMicrocredits:      -original.PlatformNetMicrocredits,
		PriceVersion:                 original.PriceVersion,
		Status:                       model.CommissionStatusActive,
		ReversalOfID:                 original.ID,
		Note:                         "管理员冲正：" + reason,
		SettledAt:                    original.SettledAt,
		CreatedAt:                    now,
		UpdatedAt:                    now,
	}
	if err := tx.Create(reversal).Error; err != nil {
		return nil, err
	}
	return reversal, nil
}

// isDuplicateKeyError SQLite/PG 的唯一约束冲突判定。
func isDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, sub := range []string{"UNIQUE constraint failed", "duplicate key value violates unique constraint", "Duplicate entry"} {
		if strings.Contains(msg, sub) {
			return true
		}
	}
	return false
}
