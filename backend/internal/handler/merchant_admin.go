package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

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
			// Note 审核理由：verified/disabled 时必填（会展示给商户）。
			Note string `json:"note"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		site, err := svc.AdminReviewSite(user, c.Param("id"), req.Status, req.Note)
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

	// M5：订单全链路追踪（订单→扣款→佣金→调整）。
	g.GET("/orders/:orderId/trace", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		trace, err := svc.AdminOrderTrace(c.Request.Context(), user, c.Param("orderId"))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, trace)
	})

	// M5：商户收益汇总（平台视角，与商户自助同口径）。
	g.GET("/:id/revenue-summary", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		summary, err := svc.AdminMerchantRevenueSummary(c.Request.Context(), user, c.Param("id"))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, summary)
	})

	// M5：商户审计轨迹（操作主体/时间/理由）。
	g.GET("/:id/audit-events", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		result, err := svc.AdminMerchantAuditEvents(user, c.Param("id"), page, limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})

	// M5：对账/资损扫描轮次历史（定时任务落库结果）。
	g.GET("/reconciliation-runs", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		result, err := svc.AdminReconciliationRuns(user, page, limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})

	// M5：某轮扫描的差异明细。
	g.GET("/reconciliation-runs/:runId/issues", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		result, err := svc.AdminReconciliationIssues(user, c.Param("runId"), page, limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})

	// M5：手动触发一轮扫描（运维排障用，与定时任务同实现）。
	g.POST("/reconciliation-runs", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			MerchantID string `json:"merchantId"`
		}
		_ = c.ShouldBindJSON(&req)
		run, err := svc.AdminTriggerReconciliation(user, req.MerchantID)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, run)
	})

	// M5：平台导出佣金流水（全量或按商户过滤）。
	registerMerchantAdminExportRoutes(g, svc)

	// M5：管理员冲正佣金（写反向记录，不篡改原始流水）。
	g.POST("/commissions/:ledgerId/reverse", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			Reason string `json:"reason"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(req.Reason) == "" {
			fail(c, http.StatusBadRequest, errors.New("冲正理由必填"))
			return
		}
		reversal, err := svc.AdminReverseCommission(user, c.Param("ledgerId"), req.Reason)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, reversal)
	})
}
