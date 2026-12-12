package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 端到端验证：模拟真实客户端请求，确认 426 协商在生产形态下的行为。
// 与单元测试的区别：这里把中间件挂在真实的 gin 路由上，走完整的
// 「路由匹配 → 中间件链 → 处理器」流程，而不是直接调用中间件函数。
func TestDesktopVersionGateEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)

	build := func(min string) *gin.Engine {
		SetDesktopMinimumVersion(min)
		router := gin.New()
		api := router.Group("/api")
		api.Use(DesktopVersionGateForAPI())
		api.GET("/session", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"code": "ok", "data": gin.H{"user": gin.H{"id": "u1"}}})
		})
		api.POST("/tasks", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"code": "ok"})
		})
		// 静态资源用于验证「不拦静态」这条约束。
		router.GET("/assets/*filepath", func(c *gin.Context) {
			c.String(http.StatusOK, "static")
		})
		return router
	}

	type probe struct {
		name       string
		method     string
		path       string
		version    string
		wantStatus int
		comment    string
	}

	cases := []probe{
		{"新客户端读会话", http.MethodGet, "/api/session", "1.0.0", 200, "正常放行"},
		{"老客户端读会话", http.MethodGet, "/api/session", "0.9.0", 426, "必须拦截"},
		{"老客户端提交任务", http.MethodPost, "/api/tasks", "0.9.0", 426, "写接口同样要拦"},
		{"旧客户端访问静态资源", http.MethodGet, "/assets/app.js", "", 200, "静态资源不拦，否则看不到升级页"},
		{"网页访问接口", http.MethodGet, "/api/session", "", 200, "不带版本头视为网页，行为不变"},
		{"刚好等于下限", http.MethodGet, "/api/session", "1.0.0", 200, "等于下限应放行"},
	}

	for _, testCase := range cases {
		router := build("1.0.0")
		request := httptest.NewRequest(testCase.method, testCase.path, nil)
		if testCase.version != "" {
			request.Header.Set(DesktopVersionHeader, testCase.version)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != testCase.wantStatus {
			t.Fatalf("%s：status=%d want=%d（%s）",
				testCase.name, recorder.Code, testCase.wantStatus, testCase.comment)
		}
		// 拦截时必须带上限版本头，客户端要靠它生成可见的提示文案。
		if recorder.Code == http.StatusUpgradeRequired {
			if got := recorder.Header().Get(DesktopMinimumVersionHeader); got != "1.0.0" {
				t.Fatalf("%s：min version header=%q want=1.0.0", testCase.name, got)
			}
			if !strings.Contains(recorder.Body.String(), "desktop_upgrade_required") {
				t.Fatalf("%s：响应体缺少业务码，客户端无法识别。body=%s",
					testCase.name, recorder.Body.String())
			}
		}
	}
	SetDesktopMinimumVersion("")
}

// 关闭开关（下限为空）时，任何老客户端都不应被拦。
// 这是上线初期的默认状态，必须保证它确实完全不生效。
func TestDesktopVersionGateDisabledByDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	SetDesktopMinimumVersion("")

	router := gin.New()
	api := router.Group("/api")
	api.Use(DesktopVersionGateForAPI())
	api.GET("/session", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"code": "ok"}) })

	request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	request.Header.Set(DesktopVersionHeader, "0.0.1")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("下限为空时不应拦截，status=%d", recorder.Code)
	}
}
