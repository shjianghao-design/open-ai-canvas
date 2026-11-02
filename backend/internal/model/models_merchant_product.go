package model

import (
	"time"

	"gorm.io/gorm"
)

// M3：商品授权与商户报价。
//
// 商品目录沿用 ChannelModel（平台唯一商品源），不另起炉灶：
// 平台管理员把 ChannelModel 授权给商户，商户对授权商品维护自己的标准售价。
// 供货价 = 平台给该商户的结算底价（一期平台统一价，字段留商户维度便于 M4+ 差异化）。
// 售价 = 商户标准售价（X），客户实际计费 = 售价 × VIP 折扣率（无 VIP 档位 = 10000）。

// MerchantProductGrant 平台对商户的商品授权。删除授权即下架：商户不可新增报价与新订单，
// 已生成的报价快照订单不受影响（结算按快照）。
type MerchantProductGrant struct {
	ID             string              `json:"id" gorm:"primaryKey;size:36"`
	MerchantID     string              `json:"merchantId" gorm:"uniqueIndex:idx_merchant_product_grant,priority:1;size:36;index"`
	ChannelModelID string              `json:"channelModelId" gorm:"uniqueIndex:idx_merchant_product_grant,priority:2;size:36;index"`
	Status         MerchantGrantStatus `json:"status" gorm:"size:16;index"`
	GrantedBy      string              `json:"grantedBy" gorm:"size:36"`
	Note           string              `json:"note,omitempty" gorm:"size:500"`
	CreatedAt      time.Time           `json:"createdAt"`
	UpdatedAt      time.Time           `json:"updatedAt"`
	DeletedAt      gorm.DeletedAt      `json:"-" gorm:"index"`
}

type MerchantGrantStatus string

const (
	MerchantGrantActive   MerchantGrantStatus = "active"
	MerchantGrantDisabled MerchantGrantStatus = "disabled"
)

// MerchantProductOffer 商户对授权商品的标准售价（X）。
// 供货价由平台写入（一期所有商户同价）；售价 ≥ 供货价校验在服务层（D4 未确认前不允许负收益配置）。
// 同一商户同一商品只有一条有效报价（改价 = 更新 PriceVersion+1，旧订单快照不受影响）。
type MerchantProductOffer struct {
	ID                      string         `json:"id" gorm:"primaryKey;size:36"`
	MerchantID              string         `json:"merchantId" gorm:"uniqueIndex:idx_merchant_offer_active,priority:1,where:deleted_at IS NULL;size:36;index"`
	ChannelModelID          string         `json:"channelModelId" gorm:"uniqueIndex:idx_merchant_offer_active,priority:2,where:deleted_at IS NULL;size:36;index"`
	SupplyPriceMicrocredits int64          `json:"supplyPriceMicrocredits"` // 供货价（平台定，万分比微积分同 CreditScale）
	SalePriceMicrocredits   int64          `json:"salePriceMicrocredits"`   // 标准售价 X（商户定，≥供货价）
	PriceVersion            int64          `json:"priceVersion"`
	Enabled                 bool           `json:"enabled" gorm:"index"`
	UpdatedBy               string         `json:"updatedBy" gorm:"size:36"`
	CreatedAt               time.Time      `json:"createdAt"`
	UpdatedAt               time.Time      `json:"updatedAt"`
	DeletedAt               gorm.DeletedAt `json:"-" gorm:"index"`
}

func (g *MerchantProductGrant) BeforeCreate(tx *gorm.DB) error { return merchantIDAssign(&g.ID) }
func (o *MerchantProductOffer) BeforeCreate(tx *gorm.DB) error { return merchantIDAssign(&o.ID) }
