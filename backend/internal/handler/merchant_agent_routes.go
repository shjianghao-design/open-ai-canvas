package handler

import (
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

// 代理商体系路由。
//
// 用户侧前缀 /api/agent（需登录）：
//   GET    /agent/status          我的代理状态（申请进度 / 已是代理 / 可申请）
//   POST   /agent/applications    提交代理申请
//   DELETE /agent/applications/:id 撤回待审申请
//   GET    /agent/subdomain/check 子域名可用性预检
//
// 平台管理侧前缀 /api/admin/merchant-applications（需平台管理员）：
//   GET  /                      申请单分页
//   POST /:id/approve           审核通过
//   POST /:id/reject            审核拒绝
//   GET  /reserved-subdomains   保留词列表
//   POST /reserved-subdomains   新增保留词
//   DELETE /reserved-subdomains/:word 删除保留词
//
// 站内信前缀 /api/notifications（需登录）：
//   GET  /                分页
//   GET  /unread-count    未读数
//   POST /:id/read        单条已读
//   POST /read-all        全部已读
func RegisterMerchantAgentRoutes(api *gin.RouterGroup, svc *service.Service) {
	// —— 用户侧 ——
	agent := api.Group("/agent")
	agent.Use(MerchantSiteMiddleware(svc))

	agent.GET("/status", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		view, err := svc.MerchantAgentStatus(c.Request.Context(), user, agentBaseDomain(c, svc))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, view)
	})

	agent.POST("/applications", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req service.MerchantApplicationInput
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		app, err := svc.SubmitMerchantApplication(c.Request.Context(), user, req, agentBaseDomain(c, svc))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, app)
	})

	agent.DELETE("/applications/:id", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		if err := svc.WithdrawMerchantApplication(c.Request.Context(), user, c.Param("id")); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"withdrawn": true})
	})

	agent.GET("/subdomain/check", func(c *gin.Context) {
		sub := c.Query("subdomain")
		base := agentBaseDomain(c, svc)
		if err := svc.CheckSubdomainPublic(sub, base); err != nil {
			// 预检接口：不可用是正常结果，返回 200 + available=false，不当作错误。
			ok(c, gin.H{"available": false, "subdomain": sub, "reason": err.Error()})
			return
		}
		ok(c, gin.H{"available": true, "subdomain": sub, "domain": svc.BuildAgentDomainPublic(sub, base)})
	})

	// —— 平台管理侧 ——
	admin := api.Group("/admin/merchant-applications")

	admin.GET("", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		items, total, err := svc.MerchantApplicationPage(user, c.Query("status"), page, limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total, "page": page, "limit": limit})
	})

	admin.POST("/:id/approve", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req service.ApproveMerchantApplicationInput
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, http.ErrBodyNotAllowed) {
			// 允许空 body（沿用申请人填的子域名）。
			if c.Request.ContentLength > 0 {
				fail(c, http.StatusBadRequest, err)
				return
			}
		}
		app, err := svc.ApproveMerchantApplication(c.Request.Context(), user, c.Param("id"), req, agentBaseDomain(c, svc))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, app)
	})

	admin.POST("/:id/reject", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			ReviewNote string `json:"reviewNote"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		if err := svc.RejectMerchantApplication(c.Request.Context(), user, c.Param("id"), req.ReviewNote); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"rejected": true})
	})

	admin.GET("/reserved-subdomains", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		items, err := svc.ReservedSubdomains(user)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"items": items})
	})

	admin.POST("/reserved-subdomains", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req struct {
			Word string `json:"word"`
			Note string `json:"note"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		if err := svc.AddReservedSubdomain(user, req.Word, req.Note); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"added": true})
	})

	admin.DELETE("/reserved-subdomains/:word", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		if err := svc.RemoveReservedSubdomain(user, c.Param("word")); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"removed": true})
	})

	// —— 站内信 ——
	notif := api.Group("/notifications")

	notif.GET("", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		unreadOnly := c.Query("unread") == "true"
		items, total, err := svc.UserNotificationPage(user, unreadOnly, page, limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"items": items, "total": total, "page": page, "limit": limit})
	})

	notif.GET("/unread-count", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		count, err := svc.UserUnreadNotificationCount(user)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"count": count})
	})

	notif.POST("/:id/read", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		if err := svc.MarkUserNotificationRead(user, c.Param("id")); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"read": true})
	})

	notif.POST("/read-all", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		n, err := svc.MarkAllUserNotificationsRead(user)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"updated": n})
	})
}

// agentBaseDomain 代理子域名的基域。
//
// 优先取请求 Host 去掉 www. 前缀：这样在 creart.vip 上申请就下发
// xxx.creart.vip，在测试域上申请就下发 xxx.<测试域>，不需要额外配置。
// 请求 Host 是 IP 或 localhost（本地开发）时退回环境变量 CANVAS_AGENT_BASE_DOMAIN。
func agentBaseDomain(c *gin.Context, svc *service.Service) string {
	base := strings.TrimPrefix(svc.NormalizeSiteHostPublic(c.Request.Host), "www.")
	if base == "" || isIPOrLocalhost(base) {
		return strings.TrimPrefix(strings.TrimSpace(os.Getenv("CANVAS_AGENT_BASE_DOMAIN")), "www.")
	}
	return base
}

// isIPOrLocalhost 判断基域是否不可用于拼子域名。
func isIPOrLocalhost(host string) bool {
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return true
	}
	// 无点号的单段主机名（容器内 service name）也不能拼子域名。
	return !strings.Contains(host, ".")
}
