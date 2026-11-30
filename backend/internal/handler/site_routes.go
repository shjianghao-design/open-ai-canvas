package handler

import (
	"errors"
	"net/http"

	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

// 当前站点信息。
//
// 前端需要知道「我现在在谁的站点上」：代理商子域名要显示代理品牌，
// 平台主域要显示平台品牌，未登记域名要提示。此前前端完全拿不到这个信息，
// 只能按编译期常量判断，子域名体系下必然错。
//
// 返回值刻意不含商户内部字段（ID、费率、备注），只给展示所需的最小集，
// 因为这是未登录也能调的公开接口。
func RegisterSiteRoutes(api *gin.RouterGroup, svc *service.Service) {
	g := api.Group("/site")
	g.Use(MerchantSiteMiddleware(svc))

	g.GET("/current", func(c *gin.Context) {
		site := MerchantSiteFromContext(c)
		merchant := MerchantFromContext(c)
		if merchant == nil {
			fail(c, http.StatusInternalServerError, errors.New("商户上下文缺失"))
			return
		}
		payload := gin.H{
			"host":     svc.NormalizeSiteHostPublic(c.Request.Host),
			"merchant": gin.H{"name": merchant.Name, "isAgent": merchant.IsAgent},
			// isPlatformSelf 前端据此决定是否展示「申请代理」入口：
			// 代理商自己的站点上不该再出现申请代理的入口。
			"isPlatformSelf": merchant.Kind == "platform_self",
			"fallbackReason": MerchantFallbackReasonFromContext(c),
		}
		if site != nil {
			payload["site"] = gin.H{
				"id":     site.ID,
				"domain": site.Domain,
				"brand":  site.BrandJSON,
			}
		}
		ok(c, payload)
	})
}
