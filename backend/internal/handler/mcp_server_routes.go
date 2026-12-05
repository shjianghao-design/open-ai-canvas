package handler

import (
	"net/http"
	"net/url"
	"strings"

	"yingce/backend/internal/app"
	"yingce/backend/internal/mcpauth"
	"yingce/backend/internal/mcpserver"
	"yingce/backend/internal/model"

	"github.com/gin-gonic/gin"
)

// MCPConfig 是 MCP 接入的运行时配置，全部由环境变量驱动，
// 保证同一份镜像在不同部署下可指向不同对外域名。
type MCPConfig struct {
	// Enabled 为 false 时完全不注册端点，便于灰度与应急关闭。
	Enabled bool
	// PublicBaseURL 是站点对外根地址，例如 https://canvas.example.com
	PublicBaseURL string
	// Path 是 MCP 端点路径，默认 /mcp。
	Path string
}

// MCPPaths 汇总 MCP 相关对外路径，供 metadata 与插件清单引用。
type MCPPaths struct {
	MCP        string
	IssuerBase string
	ResourceMD string
	ASMeta     string
	Register   string
	Authorize  string
	Token      string
	Revoke     string
}

// ResolveMCPPaths 依据基址推导全部端点，避免各处硬编码路径不一致。
func ResolveMCPPaths(baseURL, mcpPath string) MCPPaths {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	path := mcpPath
	if path == "" {
		path = "/mcp"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return MCPPaths{
		MCP:        base + path,
		IssuerBase: base + "/oauth",
		// RFC 9728 允许资源元数据挂在资源路径下；同时保留根路径以兼容不同宿主。
		ResourceMD: base + "/.well-known/oauth-protected-resource" + path,
		ASMeta:     base + "/.well-known/oauth-authorization-server/oauth",
		Register:   base + "/oauth/register",
		Authorize:  base + "/oauth/authorize",
		Token:      base + "/oauth/token",
		Revoke:     base + "/oauth/revoke",
	}
}

// RegisterMCPServerRoutes 把 MCP 授权服务器与 MCP 端点挂到根路由。
//
// 注意：这里挂在 r 而不是 /api 分组，因为 OAuth 的 .well-known 与 /oauth/*
// 必须是站点根路径，宿主才能按规范发现。
func RegisterMCPServerRoutes(r *gin.Engine, svc *app.Service, cfg MCPConfig) {
	if !cfg.Enabled {
		return
	}
	paths := ResolveMCPPaths(cfg.PublicBaseURL, cfg.Path)

	store := mcpauth.NewStore(svc.DB())
	handlers := mcpauth.NewHandlers(mcpauth.Config{
		Store:         store,
		Issuer:        paths.IssuerBase,
		Resource:      paths.MCP,
		PublicBaseURL: strings.TrimRight(cfg.PublicBaseURL, "/"),
		Session:       mcpSessionResolver(svc),
		LoginURL:      mcpLoginURL,
		Consent:       nil,
	})

	// --- 授权发现 ---
	// 两个 well-known 路径都要给：不同 MCP 宿主探测顺序不一致。
	wellKnown := r.Group("/.well-known")
	wellKnown.GET("/oauth-protected-resource", gin.WrapF(handlers.ProtectedResourceMetadata))
	wellKnown.GET("/oauth-protected-resource/*rest", gin.WrapF(handlers.ProtectedResourceMetadata))
	wellKnown.GET("/oauth-authorization-server", gin.WrapF(handlers.AuthorizationServerMetadata))
	wellKnown.GET("/oauth-authorization-server/*rest", gin.WrapF(handlers.AuthorizationServerMetadata))

	// --- OAuth 端点 ---
	oauth := r.Group("/oauth")
	oauth.POST("/register", gin.WrapF(handlers.Register))
	oauth.GET("/authorize", gin.WrapF(handlers.Authorize))
	oauth.POST("/token", gin.WrapF(handlers.Token))
	oauth.POST("/revoke", gin.WrapF(handlers.Revoke))

	// --- MCP 端点 ---
	mcpHandler := mcpserver.Handler(mcpserver.Deps{
		Service:       svc,
		Auth:          store,
		Resource:      paths.MCP,
		PublicBaseURL: strings.TrimRight(cfg.PublicBaseURL, "/"),
	})
	// 强制鉴权必须在进入 MCP 协议处理之前完成：
	// 否则已撤销的令牌会被"降级为只读"而不是被拒绝，等同于越权。
	guard := mcpserver.RequireAuth(mcpserver.Deps{
		Service:       svc,
		Auth:          store,
		Resource:      paths.MCP,
		PublicBaseURL: strings.TrimRight(cfg.PublicBaseURL, "/"),
	}, paths.ResourceMD)

	endpoint := r.Group(cfg.Path)
	// 处理链顺序固定：先鉴权（guard），再交给 MCP 协议处理器。
	// GET 用于 SSE 流，POST 用于请求，DELETE 用于终止会话。
	final := gin.WrapH(guard(mcpHandler))
	endpoint.GET("", final)
	endpoint.POST("", final)
	endpoint.DELETE("", final)
}

// mcpSessionResolver 用平台会话 Cookie 还原用户，复用既有登录态。
func mcpSessionResolver(svc *app.Service) mcpauth.SessionResolver {
	return func(r *http.Request) (*model.User, error) {
		cookie, err := r.Cookie(app.SessionCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			return nil, mcpauth.ErrUnauthenticated
		}
		user, err := svc.UserFromCookie(cookie.Value)
		if err != nil {
			return nil, mcpauth.ErrUnauthenticated
		}
		return user, nil
	}
}

// mcpLoginURL 拼装登录页地址并带回跳，登录成功后回到授权端点。
func mcpLoginURL(returnTo string) string {
	return "/login?redirect=" + urlQueryEscape(returnTo)
}

// urlQueryEscape 避免在 handler 包再引一份 net/url 造成命名冲突。
func urlQueryEscape(value string) string {
	return url.QueryEscape(value)
}
