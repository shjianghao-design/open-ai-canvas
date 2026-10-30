package app

import (
	"yingce/backend/internal/model"
)

// 商户侧接口（M2 整改 B2 权限接线）：M3 商户后台的第一个真实接入点。
// MerchantSelf 供 GET /api/merchant/self 使用：owner/manager 返回本商户信息，
// 平台管理员返回 Host 识别出的商户，普通用户 403。
func (s *Service) MerchantSelf(actor *model.User, merchantID string) (*model.Merchant, error) {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return nil, err
	}
	return s.repo.Merchant(merchantID)
}
