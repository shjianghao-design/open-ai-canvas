package handler

import (
	"fmt"

	"yingce/backend/internal/model"
	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

// Host → 站点 → 商户识别中间件（M2 整改 B2）。
// 每个业务请求：归一化 Host → 查 verified 站点 → 注入站点与商户上下文；
// 未命中（unknown/pending/disabled）回退平台自营商户，并把回退原因写入上下文
// 供审计（B1 裁决口径：回退正确，但必须留痕）。
// 识别失败（数据库错误、平台商户缺失）直接 500，不静默降级。
const (
	merchantSiteKey     = "canvas.merchant_site"
	merchantKey         = "canvas.merchant"
	merchantFallbackKey = "canvas.merchant_fallback_reason"
)

func MerchantSiteMiddleware(svc *service.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		site, err := svc.ResolveSiteByHost(c.Request.Host)
		if err != nil {
			fail(c, 500, fmt.Errorf("站点识别失败: %w", err))
			c.Abort()
			return
		}
		var merchant *model.Merchant
		if site != nil {
			merchant, err = svc.MerchantForSite(site)
		} else {
			reason := fallbackReason(c.Request.Host, svc)
			c.Set(merchantFallbackKey, reason)
			merchant, err = svc.MerchantForSite(nil)
		}
		if err != nil {
			fail(c, 500, fmt.Errorf("商户解析失败: %w", err))
			c.Abort()
			return
		}
		c.Set(merchantSiteKey, site)
		c.Set(merchantKey, merchant)
		c.Next()
	}
}

// fallbackReason 判定回退原因：unknown / pending / disabled / resolve_error。
// resolve_error 不应出现（MerchantSiteMiddleware 已先行调用 ResolveSiteByHost 处理过 DB 错误），
// 此处再查一次仅为拿到精确原因；查询失败按 unknown 兜底，不影响请求。
func fallbackReason(host string, svc *service.Service) string {
	normalized := svc.NormalizeSiteHostPublic(host)
	if normalized == "" {
		return "unknown"
	}
	site, err := svc.ResolveSiteByHost(host)
	if err != nil {
		return "resolve_error"
	}
	if site == nil {
		// ResolveSiteByHost 对 pending/disabled/unknown 都返回 nil，需要区分；
		// 用底层查询拿原始记录判断状态。
		reason, err := svc.SiteFallbackReason(normalized)
		if err != nil {
			return "unknown"
		}
		return reason
	}
	return "unknown"
}

// MerchantSiteFromContext 返回请求识别出的站点；平台自营回退时为 nil。
func MerchantSiteFromContext(c *gin.Context) *model.MerchantSite {
	if value, ok := c.Get(merchantSiteKey); ok {
		if site, ok := value.(*model.MerchantSite); ok {
			return site
		}
	}
	return nil
}

// MerchantFromContext 返回请求识别出的商户（含平台自营回退）；中间件未挂载时为 nil。
func MerchantFromContext(c *gin.Context) *model.Merchant {
	if value, ok := c.Get(merchantKey); ok {
		if merchant, ok := value.(*model.Merchant); ok {
			return merchant
		}
	}
	return nil
}

// MerchantFallbackReasonFromContext 返回回退原因；未回退时为空。
func MerchantFallbackReasonFromContext(c *gin.Context) string {
	if value, ok := c.Get(merchantFallbackKey); ok {
		if reason, ok := value.(string); ok {
			return reason
		}
	}
	return ""
}
