package handler

import (
	"errors"
	"io"
	"net/http"
	"time"

	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

// RegisterPortraitStudioRoutes 注册模特衍生工作区：独立加工页的后端。
//
// 页面流程：上传/选择原图 → ① 反推描述 → ② 相似提示词 → ③ 出图 →
// 产物「下载 / 存为临时资产 / 存为模特资产」。
// ①②③复用模特库能力路由（/admin/portrait-library/items/:id/describe|variants|render），
// 对工作区条目同样成立；这里只注册工作区自身的四个入口。
// 临时资产图片预览复用 /portrait-library/items/:id/thumb|image（管理员可见停用条目）。
func RegisterPortraitStudioRoutes(r *gin.RouterGroup, svc *service.Service) {
	// 工作区临时资产列表。
	r.GET("/admin/portrait-studio/items", func(c *gin.Context) {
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
		result, err := svc.PortraitStudioList(user, page, pageSize)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, result)
	})
	// 上传原图进工作区（加工起点）。
	r.POST("/admin/portrait-studio/items", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		policy, available := loadRuntimePolicy(c, svc)
		if !available || !enforceRateLimit(c, "portrait-studio-upload:"+user.ID, policy.Request.ResourceImportPerMinute, time.Minute) {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.PortraitLibraryMaxImageBytes+(1<<20))
		defer cleanupMultipartForm(c)
		data, err := readMultipartFile(c, "file", service.PortraitLibraryMaxImageBytes)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		item, err := svc.PortraitStudioUpload(user, service.PortraitStudioUploadRequest{
			Name: c.PostForm("name"), Age: c.PostForm("age"), Gender: c.PostForm("gender"), Shot: c.PostForm("shot"), Data: data,
		})
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"item": item})
	})
	// 删除一张临时资产。
	r.DELETE("/admin/portrait-studio/items/:id", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		if err := svc.PortraitStudioDelete(user, c.Param("id")); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"ok": true})
	})
	// 转正：临时资产 → 模特资产（进模特库）。
	r.POST("/admin/portrait-studio/items/:id/promote", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		var req service.PortraitStudioPromoteRequest
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			fail(c, http.StatusBadRequest, err)
			return
		}
		item, err := svc.PortraitStudioPromote(user, c.Param("id"), req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"item": item})
	})
	// 收编一次已完成出图任务的产物：存为临时资产或直接转正。
	r.POST("/admin/portrait-studio/save-task", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		policy, available := loadRuntimePolicy(c, svc)
		if !available || !enforceRateLimit(c, "portrait-studio-save:"+user.ID, policy.Request.ResourceImportPerMinute, time.Minute) {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		var req service.PortraitStudioSaveTaskAssetRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		item, err := svc.PortraitStudioSaveTaskAsset(c.Request.Context(), user, req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"item": item})
	})
}
