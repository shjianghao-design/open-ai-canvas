package handler

import (
	"errors"
	"net/http"
	"strconv"

	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

// 商户侧路由（M2 整改 B2）：商户后台接口前缀 /api/merchant。
// 全部经过 MerchantSiteMiddleware（Host 识别）+ RequireMerchantAdmin（成员权限）。
func RegisterMerchantRoutes(r *gin.RouterGroup, svc *service.Service) {
	g := r.Group("/merchant")
	g.Use(MerchantSiteMiddleware(svc))

	g.GET("/self", func(c *gin.Context) {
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
		result, err := svc.MerchantSelf(user, merchant.ID)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})

	// M3：商户对授权商品配置标准售价（owner/manager）。
	g.POST("/offers", func(c *gin.Context) {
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
		var req service.MerchantOfferInput
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		offer, err := svc.MerchantSetOffer(user, merchant.ID, req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, offer)
	})

	g.GET("/offers", func(c *gin.Context) {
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
		offers, err := svc.MerchantOffersSelf(user, merchant.ID)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, offers)
	})

	// M4：商户查自己佣金流水（分页）。
	g.GET("/commissions", func(c *gin.Context) {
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
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		if page < 1 {
			page = 1
		}
		items, total, err := svc.MerchantCommissionsSelf(user, merchant.ID, limit, (page-1)*limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total})
	})
}
