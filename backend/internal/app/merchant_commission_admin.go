package app

import (
	"fmt"

	"yingce/backend/internal/model"
)

// M4-④：费率配置、VIP 档位设置、佣金流水查询（服务层）。

// AdminSetMerchantCommissionRate 平台管理员设置商户佣金费率（万分比）。
// 0 = 不计佣；上限校验 10000（100%，超过即配置错误）。
func (s *Service) AdminSetMerchantCommissionRate(actor *model.User, merchantID string, commissionBps int64) (*model.Merchant, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	if commissionBps < 0 || commissionBps > 10_000 {
		return nil, fmt.Errorf("佣金费率必须在 0-10000 万分比之间，收到 %d", commissionBps)
	}
	merchant, err := s.repo.Merchant(merchantID)
	if err != nil {
		return nil, err
	}
	_ = merchant // 存在性校验已通过；更新走字段级 UPDATE 避免覆盖并发修改
	if err := s.repo.DB().Model(&model.Merchant{}).Where("id = ?", merchantID).
		Update("commission_bps", commissionBps).Error; err != nil {
		return nil, err
	}
	if err := s.appendAdminAudit(actor, "merchant.commission_rate.update", "merchant", merchantID, "设置商户佣金费率", map[string]any{"commissionBps": commissionBps}); err != nil {
		return nil, err
	}
	return s.repo.Merchant(merchantID)
}

// AdminSetUserVIPLevel 平台管理员设置用户 VIP 档位（0-4；一期手工指定）。
//
// 上限必须是 4：代理商档位就是 VIP4（AgentVIPLevel），若这里只放到 3，
// 运营无法给代理客户补设档位，代理折扣只能依赖注册时自动继承，一旦漏设就没有补救手段。
func (s *Service) AdminSetUserVIPLevel(actor *model.User, userID string, level int) error {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return err
	}
	if level < 0 || level > AgentVIPLevel {
		return fmt.Errorf("VIP 档位仅允许 0-%d，收到 %d", AgentVIPLevel, level)
	}
	var user model.User
	if err := s.repo.DB().First(&user, "id = ?", userID).Error; err != nil {
		return err
	}
	// gorm 命名策略把 VIPLevel 映射为 v_ip_level（与 merchant_v_ip_rules 同理）。
	if err := s.repo.DB().Model(&model.User{}).Where("id = ?", userID).
		Update("v_ip_level", level).Error; err != nil {
		return err
	}
	return s.appendAdminAudit(actor, "user.vip_level.update", "user", userID, "设置用户 VIP 档位", map[string]any{"level": level})
}

// AdminCommissions 平台管理员查全部佣金流水（可按商户过滤，分页）。
func (s *Service) AdminCommissions(actor *model.User, merchantID string, limit int, offset int) ([]model.MerchantCommissionLedger, int64, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	return s.repo.AllCommissions(merchantID, limit, offset)
}

// MerchantCommissionsSelf 商户查自己佣金流水（owner/manager，分页）。
func (s *Service) MerchantCommissionsSelf(actor *model.User, merchantID string, limit int, offset int) ([]model.MerchantCommissionLedger, int64, error) {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	return s.repo.MerchantCommissions(merchantID, limit, offset)
}
