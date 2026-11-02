package model

import (
	"time"

	"gorm.io/gorm"
)

// M4：消费佣金与可追溯账本。
//
// MerchantCommissionLedger 是佣金唯一真相：结算成功时在结算事务内生成一条，
// 幂等键（BillingOrderID + SettlementRound）防重复入账；快照字段全部从
// BillingOrder 复制，订单后续变化不影响已入账佣金。
// 平台净收益 = MerchantSalePrice − MerchantSupplyPrice − Commission（可负，如实记录）。

type MerchantCommissionLedger struct {
	ID               string `json:"id" gorm:"primaryKey;size:36"`
	BillingOrderID   string `json:"billingOrderId" gorm:"uniqueIndex:idx_merchant_commission_idem,priority:1;size:36;index"`
	SettlementRound  int64  `json:"settlementRound" gorm:"uniqueIndex:idx_merchant_commission_idem,priority:2;not null;default:1"`
	MerchantID       string `json:"merchantId" gorm:"index;size:36"`
	AccessMerchantID string `json:"accessMerchantId,omitempty" gorm:"size:36"`
	AccessSiteID     string `json:"accessSiteId,omitempty" gorm:"size:36"`
	UserID           string `json:"userId" gorm:"index;size:36"`
	Model            string `json:"model" gorm:"size:120;index"`
	Capability       string `json:"capability" gorm:"size:32"`
	// 金额快照（微积分，与 BillingOrder 同刻度）。
	ActualAmountMicrocredits     int64 `json:"actualAmountMicrocredits"`     // 实际消费总额
	BonusCreditsUsedMicrocredits int64 `json:"bonusCreditsUsedMicrocredits"` // 赠送部分（不计佣）
	CashCreditsUsedMicrocredits  int64 `json:"cashCreditsUsedMicrocredits"`  // 现金部分（佣金基数）
	SupplyPriceMicrocredits      int64 `json:"supplyPriceMicrocredits"`
	SalePriceMicrocredits        int64 `json:"salePriceMicrocredits"`
	VIPBps                       int64 `json:"vipBps"`
	CommissionBps                int64 `json:"commissionBps"`           // 平台配置费率（万分比，按商户）
	CommissionMicrocredits       int64 `json:"commissionMicrocredits"`  // 佣金 = Cash × CommissionBps ÷ 10000（向下取整）
	PlatformNetMicrocredits      int64 `json:"platformNetMicrocredits"` // 平台净收益 = Cash − Supply − Commission（实付口径，可负）
	PriceVersion                 int64 `json:"priceVersion"`
	// 状态：正常入账 / 管理员冲正（冲正写反向记录，不篡改原始流水）。
	Status       string         `json:"status" gorm:"size:16;index;not null;default:'active'"`
	ReversalOfID string         `json:"reversalOfId,omitempty" gorm:"size:36;index"`
	Note         string         `json:"note,omitempty" gorm:"size:500"`
	SettledAt    time.Time      `json:"settledAt"`
	CreatedAt    time.Time      `json:"createdAt"`
	UpdatedAt    time.Time      `json:"updatedAt"`
	DeletedAt    gorm.DeletedAt `json:"-" gorm:"index"`
}

const (
	CommissionStatusActive   = "active"
	CommissionStatusReversed = "reversed"
)

func (l *MerchantCommissionLedger) BeforeCreate(tx *gorm.DB) error { return merchantIDAssign(&l.ID) }
