package handler

import (
	"log"
	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

func loginRequestContext(c *gin.Context) service.LoginContext {
	return service.LoginContext{
		IP:           c.ClientIP(),
		UserAgent:    c.Request.UserAgent(),
		SourceSiteID: requestSourceSiteID(c),
	}
}

// requestSourceSiteID 当前请求命中的商户站点 ID；平台主域（含回退）返回空串。
//
// 只认 verified 站点：MerchantSiteMiddleware 已做状态过滤，未命中时上下文里是 nil。
// 注册链路据此把新用户归属到代理商户，而不是无条件归平台自营。
func requestSourceSiteID(c *gin.Context) string {
	if site := MerchantSiteFromContext(c); site != nil {
		return site.ID
	}
	return ""
}

// 补充 JSON 校验和频控等在认证域调用之前被拒绝的请求；不读取或保存原始请求正文。
func rejectedLoginAudit(svc *service.Service, method string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if c.Writer.Status() < 400 || c.GetBool("login_audit_handled") {
			return
		}
		if err := svc.RecordRejectedLogin(method, loginRequestContext(c), c.Writer.Status()); err != nil {
			log.Printf("rejected login audit write failed: method=%s status=%d error=%v", method, c.Writer.Status(), err)
		}
	}
}

func registerAdminLoginLogRoutes(r *gin.RouterGroup, svc *service.Service) {
	r.GET("/admin/login-logs", func(c *gin.Context) {
		actor, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		if err := svc.RequireAdmin(actor); err != nil {
			failService(c, err)
			return
		}
		page, limit, err := parsePaginationQuery(c, 20)
		if err != nil {
			fail(c, 400, err)
			return
		}
		query := service.LoginLogQuery{Keyword: c.Query("keyword"), Event: c.Query("event"), Method: c.Query("method"), Result: c.Query("result"), IP: c.Query("ip"), From: c.Query("from"), To: c.Query("to")}
		result, err := svc.AdminLoginLogs(actor, query, page, limit)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})
	r.GET("/admin/login-logs/:id", func(c *gin.Context) {
		actor, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		event, err := svc.AdminLoginLog(actor, c.Param("id"))
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"log": event})
	})
}
