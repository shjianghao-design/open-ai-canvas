package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"gorm.io/gorm"
)

// M3：商品授权与商户报价服务层。
//
// 定价真相在服务端（伪造前端价格无效）：客户实际计费 =
// 归属商户对商品的标准售价 × VIP 折扣率 ÷ 10000（D1：按归属商户，与访问站点无关）。
// 供货价由平台写入；售价 < 供货价拒绝（D4 未确认前不允许负收益配置）。

var (
	ErrMerchantNotActiveOffer  = BadAuthRequest("商户已停用，不能新增或修改报价")
	ErrOfferBelowSupply        = BadAuthRequest("售价不能低于供货价")
	ErrProductNotGranted       = BadAuthRequest("商品未授权给该商户")
	ErrProductDisabledForSale  = BadAuthRequest("商品已下架，不可购买")
	ErrSupplyPriceNotSet       = BadAuthRequest("平台尚未为该商品配置供货价")
)

// AdminGrantProduct 平台管理员授权商品给商户（或更新授权状态）。
func (s *Service) AdminGrantProduct(actor *model.User, merchantID string, channelModelID string, status string, note string) (*model.MerchantProductGrant, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	if _, err := s.repo.Merchant(merchantID); err != nil {
		return nil, err
	}
	if _, err := s.repo.ChannelModel(channelModelID); err != nil {
		return nil, repository.ErrMerchantProductMissing
	}
	var target model.MerchantGrantStatus
	switch status {
	case "active":
		target = model.MerchantGrantActive
	case "disabled":
		target = model.MerchantGrantDisabled
	default:
		return nil, BadAuthRequest("授权状态仅允许 active/disabled")
	}
	grant := &model.MerchantProductGrant{
		ID:             kernel.NewID(),
		MerchantID:     merchantID,
		ChannelModelID: channelModelID,
		Status:         target,
		GrantedBy:      actor.ID,
		Note:           strings.TrimSpace(note),
	}
	if err := s.repo.UpsertMerchantGrant(grant); err != nil {
		return nil, err
	}
	if err := s.appendAdminAudit(actor, "merchant.product.grant", "merchant_product_grant", merchantID+":"+channelModelID, "商户商品授权", map[string]any{"status": status}); err != nil {
		return nil, err
	}
	return s.repo.MerchantGrant(merchantID, channelModelID)
}

// AdminSetSupplyPrice 平台管理员设置商品供货价（一期所有商户统一价，写入各商户报价行）。
func (s *Service) AdminSetSupplyPrice(actor *model.User, channelModelID string, supplyPriceMicrocredits int64) error {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return err
	}
	if supplyPriceMicrocredits < 0 {
		return BadAuthRequest("供货价不能为负")
	}
	if _, err := s.repo.ChannelModel(channelModelID); err != nil {
		return repository.ErrMerchantProductMissing
	}
	var grants []model.MerchantProductGrant
	if err := s.repo.DB().Model(&model.MerchantProductGrant{}).
		Where("channel_model_id = ? AND status = ? AND deleted_at IS NULL", channelModelID, model.MerchantGrantActive).
		Find(&grants).Error; err != nil {
		return err
	}
	for _, grant := range grants {
		offer, err := s.repo.MerchantOffer(grant.MerchantID, channelModelID)
		if err != nil {
			if errors.Is(err, repository.ErrMerchantOfferNotFound) {
				// 尚无报价行：只落供货价，售价为 0 表示商户未定价（不可售）。
				offer = &model.MerchantProductOffer{
					ID:                      kernel.NewID(),
					MerchantID:              grant.MerchantID,
					ChannelModelID:          channelModelID,
					SupplyPriceMicrocredits: supplyPriceMicrocredits,
					SalePriceMicrocredits:   0,
					Enabled:                 false,
					UpdatedBy:               actor.ID,
				}
				if err := s.repo.UpsertMerchantOffer(offer); err != nil {
					return err
				}
				continue
			}
			return err
		}
		// 已有报价：若商户售价低于新供货价，报价保留但标记停售（服务层读取时校验）。
		offer.SupplyPriceMicrocredits = supplyPriceMicrocredits
		offer.UpdatedBy = actor.ID
		if err := s.repo.UpsertMerchantOffer(offer); err != nil {
			return err
		}
	}
	return s.appendAdminAudit(actor, "merchant.product.supply_price", "channel_model", channelModelID, "设置商品供货价", map[string]any{"supplyPrice": supplyPriceMicrocredits})
}

// AdminMerchantOffers 平台管理员查看商户报价列表。
func (s *Service) AdminMerchantOffers(actor *model.User, merchantID string) ([]model.MerchantProductOffer, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	return s.repo.MerchantOffers(merchantID)
}

// MerchantOfferInput 商户侧报价请求。
type MerchantOfferInput struct {
	ChannelModelID         string `json:"channelModelId"`
	SalePriceMicrocredits  int64  `json:"salePriceMicrocredits"`
	Enabled                bool   `json:"enabled"`
}

// MerchantSetOffer 商户 owner/manager 设置自己商户的标准售价。
// 校验链：商户 active → 授权 active → 售价 ≥ 供货价（D4 边界）。
func (s *Service) MerchantSetOffer(actor *model.User, merchantID string, input MerchantOfferInput) (*model.MerchantProductOffer, error) {
	member, err := s.RequireMerchantAdmin(actor, merchantID)
	if err != nil {
		return nil, err
	}
	_ = member
	merchant, err := s.repo.Merchant(merchantID)
	if err != nil {
		return nil, err
	}
	if merchant.Status != model.MerchantStatusActive {
		return nil, ErrMerchantNotActiveOffer
	}
	grant, err := s.repo.MerchantGrant(merchantID, input.ChannelModelID)
	if err != nil {
		return nil, err
	}
	if grant.Status != model.MerchantGrantActive {
		return nil, ErrProductNotGranted
	}
	if input.SalePriceMicrocredits <= 0 {
		return nil, BadAuthRequest("售价必须大于 0")
	}
	// 供货价：已有报价行取已配置值；否则取平台默认（ChannelModel 用户价即供货价基准）。
	supply := int64(0)
	if existing, err := s.repo.MerchantOffer(merchantID, input.ChannelModelID); err == nil {
		supply = existing.SupplyPriceMicrocredits
	} else if errors.Is(err, repository.ErrMerchantOfferNotFound) {
		channelModel, cmErr := s.repo.ChannelModel(input.ChannelModelID)
		if cmErr != nil {
			return nil, repository.ErrMerchantProductMissing
		}
		supply = channelModel.UnitPriceMicrocredits
	} else {
		return nil, err
	}
	if supply <= 0 {
		return nil, ErrSupplyPriceNotSet
	}
	if input.SalePriceMicrocredits < supply {
		return nil, ErrOfferBelowSupply
	}
	offer := &model.MerchantProductOffer{
		ID:                      kernel.NewID(),
		MerchantID:              merchantID,
		ChannelModelID:          input.ChannelModelID,
		SupplyPriceMicrocredits: supply,
		SalePriceMicrocredits:   input.SalePriceMicrocredits,
		Enabled:                 input.Enabled,
		UpdatedBy:               actor.ID,
	}
	if err := s.repo.UpsertMerchantOffer(offer); err != nil {
		return nil, err
	}
	return s.repo.MerchantOffer(merchantID, input.ChannelModelID)
}

// MerchantOffersSelf 商户查看自己的报价列表（owner/manager）。
func (s *Service) MerchantOffersSelf(actor *model.User, merchantID string) ([]model.MerchantProductOffer, error) {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return nil, err
	}
	return s.repo.MerchantOffers(merchantID)
}

// MerchantQuoteForOrder 下单预占时的商户报价解析（D1 口径）。
// 返回：归属商户报价行、VIP 折扣率快照、实际计费单价。
// 任何校验失败（未授权/下架/停用/未定价/低于供货价残留）都拒绝下单。
func (s *Service) MerchantQuoteForOrder(ownerMerchantID string, accessMerchantID string, accessSiteID string, channelModelID string, vipLevel int) (*MerchantQuoteSnapshot, error) {
	merchant, err := s.repo.Merchant(ownerMerchantID)
	if err != nil {
		return nil, err
	}
	if merchant.Status != model.MerchantStatusActive {
		return nil, BadAuthRequest("客户归属商户已停用，暂不能下单")
	}
	grant, err := s.repo.MerchantGrant(ownerMerchantID, channelModelID)
	if err != nil {
		return nil, ErrProductNotGranted
	}
	if grant.Status != model.MerchantGrantActive {
		return nil, ErrProductDisabledForSale
	}
	offer, err := s.repo.MerchantOffer(ownerMerchantID, channelModelID)
	if err != nil {
		return nil, err
	}
	if !offer.Enabled {
		return nil, ErrProductDisabledForSale
	}
	if offer.SalePriceMicrocredits <= 0 || offer.SalePriceMicrocredits < offer.SupplyPriceMicrocredits {
		return nil, BadAuthRequest("商户报价未生效（未定价或低于供货价），暂不能下单")
	}
	vipBps := int64(10000)
	if vipLevel > 0 {
		rule, err := s.activeVIPRule(ownerMerchantID, vipLevel)
		if err != nil {
			return nil, err
		}
		if rule != nil && rule.CommissionBps > 0 {
			vipBps = rule.CommissionBps
		}
	}
	return &MerchantQuoteSnapshot{
		OwnerMerchantID:  ownerMerchantID,
		AccessMerchantID: accessMerchantID,
		AccessSiteID:     accessSiteID,
		SupplyPrice:      offer.SupplyPriceMicrocredits,
		SalePrice:        offer.SalePriceMicrocredits,
		VIPBps:           vipBps,
		PriceVersion:     offer.PriceVersion,
	}, nil
}

// activeVIPRule 取商户当前生效的 VIP 规则（EffectiveFrom ≤ now 的最新版本）。
func (s *Service) activeVIPRule(merchantID string, level int) (*model.MerchantVIPRule, error) {
	var rule model.MerchantVIPRule
	err := s.repo.DB().Where("merchant_id = ? AND level = ? AND effective_from <= ?", merchantID, level, time.Now().UTC()).
		Order("version DESC, effective_from DESC").First(&rule).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil // 无 VIP 规则 = 无折扣
		}
		return nil, err
	}
	return &rule, nil
}

// MerchantQuoteSnapshot 下单预占时写入 BillingOrder 的商户报价快照。
type MerchantQuoteSnapshot struct {
	OwnerMerchantID  string
	AccessMerchantID string
	AccessSiteID     string
	SupplyPrice      int64
	SalePrice        int64
	VIPBps           int64
	PriceVersion     int64
}

// ApplyMerchantQuote 把快照写入账单订单（预占时调用）。
// 实际计费单价 = 标准售价 × VIPBps ÷ 10000（整数向上取整，与 creditAmount 同规则）。
func ApplyMerchantQuote(order *model.BillingOrder, quote *MerchantQuoteSnapshot) error {
	if order == nil || quote == nil {
		return errors.New("商户报价快照参数无效")
	}
	if quote.SalePrice <= 0 || quote.VIPBps <= 0 {
		return fmt.Errorf("商户报价快照数值无效：sale=%d bps=%d", quote.SalePrice, quote.VIPBps)
	}
	order.OwnerMerchantID = quote.OwnerMerchantID
	order.AccessMerchantID = quote.AccessMerchantID
	order.AccessSiteID = quote.AccessSiteID
	order.MerchantSupplyPriceMicrocredits = quote.SupplyPrice
	order.MerchantSalePriceMicrocredits = quote.SalePrice
	order.MerchantVIPBps = quote.VIPBps
	// 折扣后单价（向上取整）：sale × bps ÷ 10000
	discounted := (quote.SalePrice*quote.VIPBps + 9_999) / 10_000
	if discounted < quote.SalePrice {
		order.UnitPriceMicrocredits = discounted
	} else {
		order.UnitPriceMicrocredits = quote.SalePrice
	}
	// 金额按折扣后单价重算（与既有 creditAmount 逻辑一致：unit × quantity × multiplier）
	base := order.UnitPriceMicrocredits * max64(order.Quantity, 1)
	order.AmountMicrocredits = (base*order.MultiplierBasisPoints + 9_999) / 10_000
	order.ReservedAmountMicrocredits = order.AmountMicrocredits
	return nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
