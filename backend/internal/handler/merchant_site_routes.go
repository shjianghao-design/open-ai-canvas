package handler

import (
	"errors"
	"net/http"
	"strconv"

	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

// 商户自有域名路由（M5 追加项）。
//
// 商户侧挂在 /api/merchant，与既有商户接口同一中间件链：
// MerchantSiteMiddleware 解析 Host → RequireMerchantAdmin 校验成员身份。
// 商户 ID 一律取自上下文，不接受客户端传 merchantId（传了也不用）。
//
// 平台侧审核队列挂在 /api/admin/merchant-sites（与 /api/admin/merchants/:id/sites
// 区分：后者是「某商户的站点」，前者是「跨商户待审队列」）。

// registerMerchantSiteRoutes 商户侧站点接口。
func registerMerchantSiteRoutes(g *gin.RouterGroup, svc *service.Service) {
	// GET /api/merchant/sites 本商户全部站点（子域名 + 自有域名）。
	g.GET("/sites", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		merchant := MerchantFromContext(c)
		if merchant == nil {
			fail(c, http.StatusInternalServerError, errors.New("商户上下文缺失"))
			return
		}
		sites, err := svc.MerchantSitesSelf(user, merchant.ID, agentBaseDomain(c, svc))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, sites)
	})

	// POST /api/merchant/sites/custom 提交自有域名申请。
	g.POST("/sites/custom", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		merchant := MerchantFromContext(c)
		if merchant == nil {
			fail(c, http.StatusInternalServerError, errors.New("商户上下文缺失"))
			return
		}
		var req struct {
			Domain string `json:"domain"`
			// ApplicantNote 用途说明（可选，最长 500 字）。
			ApplicantNote string `json:"applicantNote"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		result, err := svc.MerchantSubmitCustomDomain(user, merchant.ID, req.Domain, req.ApplicantNote, agentBaseDomain(c, svc))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})

	// DELETE /api/merchant/sites/:id 撤销自有域名申请（仅 pending）。
	g.DELETE("/sites/:id", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		merchant := MerchantFromContext(c)
		if merchant == nil {
			fail(c, http.StatusInternalServerError, errors.New("商户上下文缺失"))
			return
		}
		if err := svc.MerchantCancelSite(user, merchant.ID, c.Param("id")); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"cancelled": true})
	})
}

// registerMerchantSiteAdminQueueRoutes 平台侧跨商户站点审核队列。
func registerMerchantSiteAdminQueueRoutes(r *gin.RouterGroup, svc *service.Service) {
	g := r.Group("/admin/merchant-sites")

	// GET /api/admin/merchant-sites?status=pending&kind=custom&keyword=&page=&limit=
	g.GET("", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		items, total, err := svc.AdminMerchantSiteQueue(user, c.Query("kind"), c.Query("status"), c.Query("keyword"), page, limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total, "page": page, "limit": limit})
	})
}
