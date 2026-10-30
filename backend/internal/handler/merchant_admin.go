package handler

import (
	"net/http"
	"strconv"

	"yingce/backend/internal/app"
	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

// 商户管理 API（M2 最小集）。全部挂认证路由；权限在服务层判定。
func RegisterMerchantAdminRoutes(r *gin.RouterGroup, svc *service.Service) {
	g := r.Group("/admin/merchants")

	g.GET("", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		result, err := svc.AdminMerchantPage(user, page, limit, c.Query("name"))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})

	g.POST("", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req app.CreateMerchantRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		merchant, err := svc.AdminCreateMerchant(user, req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, merchant)
	})

	g.GET("/:id", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		merchant, err := svc.AdminMerchantDetail(user, c.Param("id"))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, merchant)
	})

	g.POST("/:id/status", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			Status string `json:"status"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		if err := svc.AdminSetMerchantStatus(user, c.Param("id"), req.Status); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"status": req.Status})
	})

	g.GET("/:id/sites", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		sites, err := svc.AdminSites(user, c.Param("id"))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, sites)
	})

	g.POST("/sites", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req app.RegisterSiteRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		site, err := svc.AdminRegisterSite(user, req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, site)
	})

	g.POST("/sites/:id/status", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			Status string `json:"status"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		site, err := svc.AdminSetSiteStatus(user, c.Param("id"), req.Status)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, site)
	})

	g.GET("/:id/members", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		members, err := svc.AdminMembers(user, c.Param("id"))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, members)
	})

	g.GET("/:id/customers", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		result, err := svc.AdminMerchantCustomers(user, c.Param("id"), page, limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})

	g.POST("/reassign", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req app.ReassignCustomerRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		assignment, err := svc.AdminReassignCustomer(user, req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, assignment)
	})

	g.GET("/reassign-history/:userId", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		items, total, err := svc.AdminAssignmentHistory(user, c.Param("userId"), page, limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total})
	})

	// M3：商品授权与报价管理（平台管理员）。
	g.POST("/products/grants", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			MerchantID     string `json:"merchantId"`
			ChannelModelID string `json:"channelModelId"`
			Status         string `json:"status"`
			Note           string `json:"note"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		grant, err := svc.AdminGrantProduct(user, req.MerchantID, req.ChannelModelID, req.Status, req.Note)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, grant)
	})

	g.GET("/:id/products/offers", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		offers, err := svc.AdminMerchantOffers(user, c.Param("id"))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, offers)
	})

	g.POST("/products/supply-price", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			ChannelModelID          string `json:"channelModelId"`
			SupplyPriceMicrocredits int64  `json:"supplyPriceMicrocredits"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		if err := svc.AdminSetSupplyPrice(user, req.ChannelModelID, req.SupplyPriceMicrocredits); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"channelModelId": req.ChannelModelID, "supplyPriceMicrocredits": req.SupplyPriceMicrocredits})
	})

	// M4：佣金费率配置 / 全量佣金流水 / 用户 VIP 档位（平台管理员）。
	g.POST("/:id/commission-rate", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			CommissionBps int64 `json:"commissionBps"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		merchant, err := svc.AdminSetMerchantCommissionRate(user, c.Param("id"), req.CommissionBps)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"merchantId": merchant.ID, "commissionBps": merchant.CommissionBps})
	})

	g.GET("/commissions", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		if page < 1 {
			page = 1
		}
		items, total, err := svc.AdminCommissions(user, c.Query("merchantId"), limit, (page-1)*limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total})
	})

	g.POST("/users/:userId/vip-level", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			Level int `json:"level"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		if err := svc.AdminSetUserVIPLevel(user, c.Param("userId"), req.Level); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"userId": c.Param("userId"), "vipLevel": req.Level})
	})
}
