package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

// RegisterPortraitLibraryRoutes 注册站点模特库：登录用户浏览、预览和选用，管理员导入、同步和维护。
func RegisterPortraitLibraryRoutes(r *gin.RouterGroup, svc *service.Service) {
	r.GET("/portrait-library/portraits", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, pageSize, err := parsePaginationQuery(c, 24)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		catalog, err := svc.PortraitLibraryCatalog(user, service.PortraitLibraryCatalogQuery{
			Keyword: c.Query("keyword"), Age: c.Query("age"), Gender: c.Query("gender"), Shot: c.Query("shot"), Page: page, PageSize: pageSize,
		})
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, catalog)
	})
	r.GET("/portrait-library/items/:id/thumb", func(c *gin.Context) { servePortraitLibraryFile(c, svc, service.PortraitLibraryFileThumb) })
	r.GET("/portrait-library/items/:id/image", func(c *gin.Context) { servePortraitLibraryFile(c, svc, service.PortraitLibraryFileImage) })
	r.POST("/portrait-library/use", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		policy, available := loadRuntimePolicy(c, svc)
		if !available || !enforceRateLimit(c, "portrait-library-use:"+user.ID, policy.Request.ResourceImportPerMinute, time.Minute) {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		var req struct {
			IDs []string `json:"ids"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		items, err := svc.UsePortraitLibraryItems(user, req.IDs)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"items": items})
	})

	r.GET("/admin/portrait-library/items", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		page, pageSize, err := parsePaginationQuery(c, 50)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		result, err := svc.AdminPortraitLibraryItems(user, service.PortraitLibraryAdminQuery{
			Keyword: c.Query("keyword"), SourceKey: c.Query("source"), Age: c.Query("age"), Status: c.Query("status"), Page: page, PageSize: pageSize,
		})
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})
	r.POST("/admin/portrait-library/import", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.PortraitLibraryMaxImportBytes+(1<<20))
		defer cleanupMultipartForm(c)
		data, err := readMultipartFile(c, "file", service.PortraitLibraryMaxImportBytes)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		var ages []string
		if raw := strings.TrimSpace(c.PostForm("ages")); raw != "" {
			if err := json.Unmarshal([]byte(raw), &ages); err != nil {
				fail(c, http.StatusBadRequest, errors.New("ages 须为 JSON 字符串数组"))
				return
			}
		}
		result, err := svc.ImportPortraitLibrary(user, service.PortraitLibraryImportRequest{Data: data, BaseURL: c.PostForm("baseUrl"), Ages: ages})
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})
	r.POST("/admin/portrait-library/sync", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req service.PortraitLibrarySyncRequest
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			fail(c, http.StatusBadRequest, err)
			return
		}
		result, err := svc.SyncPortraitLibraryImages(c.Request.Context(), user, req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})
	r.POST("/admin/portrait-library/items", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.PortraitLibraryMaxImageBytes+(1<<20))
		defer cleanupMultipartForm(c)
		data, err := readMultipartFile(c, "file", service.PortraitLibraryMaxImageBytes)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		item, err := svc.CreatePortraitLibraryItem(user, service.PortraitLibraryCreateItemRequest{
			Name: c.PostForm("name"), Age: c.PostForm("age"), Gender: c.PostForm("gender"), Shot: c.PostForm("shot"), Code: c.PostForm("code"), Data: data,
		})
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"item": item})
	})
	r.PATCH("/admin/portrait-library/items/:id", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req service.PortraitLibraryUpdateItemRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		item, err := svc.UpdatePortraitLibraryItem(user, c.Param("id"), req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"item": item})
	})
	r.DELETE("/admin/portrait-library/items/:id", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		if err := svc.DeletePortraitLibraryItem(user, c.Param("id")); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"ok": true})
	})
	r.POST("/admin/portrait-library/bulk", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		var req service.PortraitLibraryBulkRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		result, err := svc.BulkPortraitLibraryItems(user, req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})

	// 能力①：图 → 文本。真实调用识图模型，单独一个限流桶。
	r.POST("/admin/portrait-library/items/:id/describe", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		policy, available := loadRuntimePolicy(c, svc)
		if !available || !enforceRateLimit(c, "portrait-library-describe:"+user.ID, policy.Request.ResourceImportPerMinute, time.Minute) {
			return
		}
		result, err := svc.PortraitLibraryDescribe(c.Request.Context(), user, c.Param("id"))
		if err != nil {
			portraitAssetFailure(c, err)
			return
		}
		ok(c, result)
	})
	// 读取已生成的变体清单：条目详情里 prompt_variants_json 不参与 JSON 序列化，必须单独取。
	r.GET("/admin/portrait-library/items/:id/variants", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		result, err := svc.PortraitLibraryListVariants(user, c.Param("id"))
		if err != nil {
			portraitAssetFailure(c, err)
			return
		}
		ok(c, result)
	})
	// 能力②：文本 → N 条变体。
	r.POST("/admin/portrait-library/items/:id/variants", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		policy, available := loadRuntimePolicy(c, svc)
		if !available || !enforceRateLimit(c, "portrait-library-variants:"+user.ID, policy.Request.ResourceImportPerMinute, time.Minute) {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		var req service.PortraitLibraryVariantsRequest
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			fail(c, http.StatusBadRequest, err)
			return
		}
		result, err := svc.PortraitLibraryVariants(c.Request.Context(), user, c.Param("id"), req)
		if err != nil {
			portraitAssetFailure(c, err)
			return
		}
		ok(c, result)
	})
	// 能力③：图 + 文本 → 图。建真实任务，产物另走 commit 收编。
	r.POST("/admin/portrait-library/items/:id/render", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		policy, available := loadRuntimePolicy(c, svc)
		if !available || !enforceRateLimit(c, "portrait-library-render:"+user.ID, policy.Request.TaskCreatePerMinute, time.Minute) {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		var req service.PortraitLibraryRenderRequest
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			fail(c, http.StatusBadRequest, err)
			return
		}
		result, err := svc.PortraitLibraryRender(c.Request.Context(), user, c.Param("id"), req)
		if err != nil {
			portraitAssetFailure(c, err)
			return
		}
		ok(c, result)
	})
	// 把已成功的出图任务收编成新的模特条目。
	r.POST("/admin/portrait-library/items/:id/render/commit", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		var req service.PortraitLibraryRenderCommitRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		item, err := svc.PortraitLibraryCommitRender(user, c.Param("id"), req)
		if err != nil {
			portraitAssetFailure(c, err)
			return
		}
		ok(c, gin.H{"item": item})
	})
}

// portraitAssetFailure 投影模特库能力层的错误。
//
// 这三条路由会返回 *app.EcommerceAgentError（UNAVAILABLE / UPSTREAM_ERROR 等），
// failService 不认识它，会把「没配模型」这类运维问题变成 500，
// 因此统一交给 ecommerceAgentFailure 映射成 503/502/400。
func portraitAssetFailure(c *gin.Context, err error) {
	ecommerceAgentFailure(c, err)
}

// servePortraitLibraryFile 直接输出本站数据目录里的模特图。URL 带 ?v=同步时间，文件更新后地址随之变化，可以放心让浏览器缓存。
func servePortraitLibraryFile(c *gin.Context, svc *service.Service, variant service.PortraitLibraryFileVariant) {
	user, err := currentUser(c, svc)
	if err != nil {
		failService(c, err)
		return
	}
	opened, err := svc.OpenPortraitLibraryFile(user, c.Param("id"), variant)
	if err != nil {
		failService(c, err)
		return
	}
	defer opened.File.Close()
	c.Header("Cache-Control", "private, max-age=604800")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Referrer-Policy", "no-referrer")
	if opened.MimeType != "" {
		c.Header("Content-Type", opened.MimeType)
	}
	http.ServeContent(c.Writer, c.Request, "", opened.Info.ModTime(), opened.File)
}
