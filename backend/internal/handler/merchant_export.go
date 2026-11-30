package handler

import (
	"errors"
	"net/http"
	"time"

	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

// M5：佣金流水 CSV 导出路由。
// 与 payment_export.go 同一套响应约定（no-store / nosniff / attachment）。
// 隔离：商户侧导出的商户 ID 只来自 Host 解析结果，不接受 query 覆盖。

func writeCSVAttachment(c *gin.Context, name string, data []byte) {
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Disposition", "attachment; filename="+name+"-"+time.Now().UTC().Format("20060102-150405")+".csv")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/csv; charset=utf-8", data)
}

// registerMerchantAdminExportRoutes 平台侧导出（挂在 /admin/merchants 组下）。
func registerMerchantAdminExportRoutes(g *gin.RouterGroup, svc *service.Service) {
	// 全量佣金流水导出，可选 ?merchantId= 过滤。
	g.GET("/commissions/export.csv", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		data, err := svc.AdminCommissionsCSV(c.Request.Context(), user, c.Query("merchantId"))
		if err != nil {
			failService(c, err)
			return
		}
		writeCSVAttachment(c, "merchant-commissions", data)
	})
}

// registerMerchantSelfExportRoutes 商户侧导出（挂在 /merchant 组下，已过站点中间件）。
func registerMerchantSelfExportRoutes(g *gin.RouterGroup, svc *service.Service) {
	g.GET("/commissions/export.csv", func(c *gin.Context) {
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
		// 只传 Host 解析出的 merchant.ID，忽略任何 query 参数。
		data, err := svc.MerchantCommissionsCSVSelf(c.Request.Context(), user, merchant.ID)
		if err != nil {
			failService(c, err)
			return
		}
		writeCSVAttachment(c, "my-commissions", data)
	})
}
