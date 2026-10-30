package app

import (
	"errors"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
	"gorm.io/gorm"
)

// 站点回退原因判定（M2 整改 B1 审计要求）。
// ResolveSiteByHost 对 unknown/pending/disabled 统一返回 nil，但审计需要精确原因，
// 这里用底层查询区分；域名不存在=unknown，存在但状态非 verified=pending/disabled。

// NormalizeSiteHostPublic 暴露 Host 归一化给 handler 层（与 NormalizeSiteHost 同实现）。
func (s *Service) NormalizeSiteHostPublic(host string) string {
	return NormalizeSiteHost(host)
}

// SiteFallbackReason 返回域名未命中 verified 的精确原因：
// unknown（未登记）/ pending / disabled。DB 错误原样返回。
func (s *Service) SiteFallbackReason(domain string) (string, error) {
	site, err := s.repo.MerchantSiteAnyStatus(domain)
	if err != nil {
		if errors.Is(err, repository.ErrMerchantSiteNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			return "unknown", nil
		}
		return "", err
	}
	switch site.Status {
	case model.MerchantSitePending:
		return "pending", nil
	case model.MerchantSiteDisabled:
		return "disabled", nil
	default:
		return "unknown", nil
	}
}
