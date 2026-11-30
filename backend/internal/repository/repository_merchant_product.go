package repository

import (
	"errors"
	"time"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// M3：商品授权与商户报价的仓库层。

var (
	ErrMerchantGrantNotFound  = errors.New("商品未授权给该商户")
	ErrMerchantOfferNotFound  = errors.New("商户尚未配置该商品报价")
	ErrMerchantOfferExists    = errors.New("该商品已存在报价记录")
	ErrMerchantProductMissing = errors.New("商品不存在或已下架")
)

// MerchantGrant 商户的单条授权。
func (r *Repository) MerchantGrant(merchantID string, channelModelID string) (*model.MerchantProductGrant, error) {
	var grant model.MerchantProductGrant
	if err := r.db.First(&grant, "merchant_id = ? AND channel_model_id = ?", merchantID, channelModelID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMerchantGrantNotFound
		}
		return nil, err
	}
	return &grant, nil
}

// MerchantGrants 商户的全部授权（含已禁用，管理端展示状态）。
func (r *Repository) MerchantGrants(merchantID string) ([]model.MerchantProductGrant, error) {
	var grants []model.MerchantProductGrant
	if err := r.db.Where("merchant_id = ?", merchantID).Order("created_at ASC").Find(&grants).Error; err != nil {
		return nil, err
	}
	return grants, nil
}

// UpsertMerchantGrant 授权或更新状态（幂等：同商户同商品只保留一条）。
func (r *Repository) UpsertMerchantGrant(grant *model.MerchantProductGrant) error {
	var existing model.MerchantProductGrant
	err := r.db.First(&existing, "merchant_id = ? AND channel_model_id = ?", grant.MerchantID, grant.ChannelModelID).Error
	if err == nil {
		return r.db.Model(&model.MerchantProductGrant{}).Where("id = ?", existing.ID).
			Updates(map[string]any{"status": grant.Status, "granted_by": grant.GrantedBy, "note": grant.Note, "updated_at": time.Now()}).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return r.db.Create(grant).Error
}

// MerchantOffer 商户对商品的有效报价。
func (r *Repository) MerchantOffer(merchantID string, channelModelID string) (*model.MerchantProductOffer, error) {
	var offer model.MerchantProductOffer
	if err := r.db.First(&offer, "merchant_id = ? AND channel_model_id = ?", merchantID, channelModelID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMerchantOfferNotFound
		}
		return nil, err
	}
	return &offer, nil
}

// MerchantOffers 商户全部报价。
func (r *Repository) MerchantOffers(merchantID string) ([]model.MerchantProductOffer, error) {
	var offers []model.MerchantProductOffer
	if err := r.db.Where("merchant_id = ?", merchantID).Order("created_at ASC").Find(&offers).Error; err != nil {
		return nil, err
	}
	return offers, nil
}

// DB 暴露底层连接供服务层做聚合查询（仅限同模块只读场景）。
func (r *Repository) DB() *gorm.DB {
	return r.db
}

// UpsertMerchantOffer 创建或更新报价（改价 = PriceVersion+1，旧订单快照不受影响）。
// 唯一约束冲突时转为更新。
func (r *Repository) UpsertMerchantOffer(offer *model.MerchantProductOffer) error {
	var existing model.MerchantProductOffer
	err := r.db.First(&existing, "merchant_id = ? AND channel_model_id = ?", offer.MerchantID, offer.ChannelModelID).Error
	if err == nil {
		return r.db.Model(&model.MerchantProductOffer{}).Where("id = ?", existing.ID).
			Updates(map[string]any{
				"supply_price_microcredits": offer.SupplyPriceMicrocredits,
				"sale_price_microcredits":   offer.SalePriceMicrocredits,
				"price_version":             existing.PriceVersion + 1,
				"enabled":                   offer.Enabled,
				"updated_by":                offer.UpdatedBy,
				"updated_at":                time.Now(),
			}).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	offer.PriceVersion = 1
	return r.db.Create(offer).Error
}
