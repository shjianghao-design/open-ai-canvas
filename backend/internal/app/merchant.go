package app

import (
	"errors"
	"fmt"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// 商户权限与站点识别（M2）。
// 权限模型：平台管理员 > 商户 owner/manager > 普通用户。
// 转属仅平台管理员；商户成员只能看自己商户的数据。

var (
	ErrMerchantAccessDenied = Forbidden("无商户管理权限")
	ErrMerchantMemberOnly   = Forbidden("仅商户 owner 或 manager 可执行此操作")
)

// RequireMerchantAdmin 商户管理操作权限：平台管理员，或该商户的 owner/manager。
// merchantID 为空表示"任意商户管理员身份"（用于列表类接口预检）。
func (s *Service) RequireMerchantAdmin(actor *model.User, merchantID string) (*model.MerchantMember, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	if actor.Role == model.UserRoleAdmin {
		return nil, nil // 平台管理员无需成员记录
	}
	if merchantID == "" {
		return nil, ErrMerchantAccessDenied
	}
	member, err := s.repo.MerchantMember(merchantID, actor.ID)
	if err != nil {
		if errors.Is(err, repository.ErrMerchantMemberNotFound) {
			return nil, ErrMerchantAccessDenied
		}
		return nil, err
	}
	if member.Status != model.MerchantMemberActive {
		return nil, ErrMerchantAccessDenied
	}
	if member.Role != model.MerchantMemberOwner && member.Role != model.MerchantMemberManager {
		return nil, ErrMerchantMemberOnly
	}
	return member, nil
}

// RequirePlatformAdminForMerchant 商户创建/审核/停用/转属：仅平台管理员。
func (s *Service) RequirePlatformAdminForMerchant(actor *model.User) error {
	return s.RequireAdmin(actor)
}

// NormalizeSiteHost 站点 Host 归一：小写、去端口、去空白。
func NormalizeSiteHost(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	// 去端口：IPv6 [::1]:8080 与普通 host:port
	if idx := strings.LastIndex(host, "]"); idx >= 0 {
		if len(host) > idx+1 && host[idx+1] == ':' {
			host = host[:idx+1]
		}
	} else if idx := strings.LastIndex(host, ":"); idx >= 0 && !strings.Contains(host[idx:], "]") {
		// 只有一个冒号才可能是端口分隔；多个冒号是裸 IPv6
		if strings.Count(host, ":") == 1 {
			host = host[:idx]
		}
	}
	return strings.ToLower(strings.Trim(host, "."))
}

// ResolveSiteByHost 请求 Host → 已验证站点；未命中返回 nil（调用方回退平台自营）。
// 只认 verified 状态：pending/disabled 一律不命中。
func (s *Service) ResolveSiteByHost(host string) (*model.MerchantSite, error) {
	normalized := NormalizeSiteHost(host)
	if normalized == "" {
		return nil, nil
	}
	site, err := s.repo.MerchantSiteByDomain(normalized)
	if err != nil {
		if errors.Is(err, repository.ErrMerchantSiteNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if site.Status != model.MerchantSiteVerified {
		return nil, nil
	}
	return site, nil
}

// MerchantForSite 站点对应商户；site 为 nil 时回退平台自营商户。
func (s *Service) MerchantForSite(site *model.MerchantSite) (*model.Merchant, error) {
	if site != nil {
		merchant, err := s.repo.Merchant(site.MerchantID)
		if err != nil {
			return nil, err
		}
		if merchant.Status != model.MerchantStatusActive {
			return nil, fmt.Errorf("站点对应商户已停用")
		}
		return merchant, nil
	}
	merchant, err := s.repo.PlatformSelfMerchant()
	if err != nil {
		return nil, err
	}
	return merchant, nil
}
