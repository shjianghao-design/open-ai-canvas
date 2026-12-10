package mcpauth

import (
	"net/url"
	"testing"
)

// TestWorkBuddyOfficialWhitelist 逐条验证开放平台规范要求的域名白名单。
//
// 规范原文（docs/connector「前置配置 · 授权白名单」）：
//
//	*.workbuddy.cn
//	*.codebuddy.cn
//	*.workbuddy.ai
//	copilot.tencent.com
//	staging-codebuddy.tencent.com
//
// 并明确：`*` 为通配符，需支持多级子域名匹配
// （`*.workbuddy.cn` 需同时匹配 a.workbuddy.cn 与 a.b.workbuddy.cn）。
func TestWorkBuddyOfficialWhitelist(t *testing.T) {
	t.Setenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS", "")

	allowed := []struct{ host, note string }{
		{"a.workbuddy.cn", "workbuddy.cn 单级子域"},
		{"www.workbuddy.cn", "workbuddy.cn 单级子域"},
		{"open.workbuddy.cn", "workbuddy.cn 单级子域（真实存在）"},
		{"a.b.workbuddy.cn", "workbuddy.cn 二级子域"},
		{"x.y.z.workbuddy.cn", "workbuddy.cn 三级子域"},
		{"workbuddy.cn", "workbuddy.cn 根域"},

		{"a.codebuddy.cn", "codebuddy.cn 单级子域"},
		{"a.b.codebuddy.cn", "codebuddy.cn 多级子域"},
		{"codebuddy.cn", "codebuddy.cn 根域"},

		{"a.workbuddy.ai", "workbuddy.ai 单级子域"},
		{"a.b.workbuddy.ai", "workbuddy.ai 多级子域"},
		{"workbuddy.ai", "workbuddy.ai 根域"},

		{"copilot.tencent.com", "固定域名"},
		{"staging-codebuddy.tencent.com", "固定域名"},
	}

	for _, c := range allowed {
		if !isTrustedRedirectHost(c.host) {
			t.Errorf("应放行但被拒绝: %-30s (%s)", c.host, c.note)
		}
	}

	denied := []struct{ host, note string }{
		{"evil.example.com", "白名单外域名"},
		{"evilworkbuddy.cn", "前缀拼接绕过后缀匹配"},
		{"workbuddy.cn.evil.com", "后缀伪装"},
		{"evil.com.workbuddy.cn.attacker.net", "中缀伪装"},
		{"fakeworkbuddy.ai", "前缀拼接"},
		{"codebuddy.cn.attacker.io", "后缀伪装"},
		{"tencent.com", "copilot 的父域不应命中"},
		{"copilot.tencent.com.evil.com", "固定域名后缀伪装"},
		{"staging-codebuddy.tencent.com.evil.io", "固定域名后缀伪装"},
		{"notworkbuddy.cn", "前缀拼接（not）"},
		{"", "空 host"},
	}

	for _, c := range denied {
		if isTrustedRedirectHost(c.host) {
			t.Errorf("应拒绝但被放行: %-38s (%s)", c.host, c.note)
		}
	}
}

// TestRegisterPathAcceptsOfficialCallback 验证规范描述的
// "系统自动生成" 形态回调地址能通过 host 校验。
func TestRegisterPathAcceptsOfficialCallback(t *testing.T) {
	t.Setenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS", "")

	callbacks := []string{
		"https://a.workbuddy.cn/oauth/callback",
		"https://a.b.workbuddy.cn/oauth/callback",
		"https://x.codebuddy.cn/oauth/callback",
		"https://q.workbuddy.ai/oauth/callback",
		"https://copilot.tencent.com/oauth/callback",
		"https://staging-codebuddy.tencent.com/oauth/callback",
		"https://a.workbuddy.cn:8443/oauth/callback?x=1",
	}

	for _, raw := range callbacks {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("解析失败 %s: %v", raw, err)
		}
		if host := u.Hostname(); !isTrustedRedirectHost(host) {
			t.Errorf("回调地址应通过: %s (host=%s)", raw, host)
		}
	}
}

// TestExtraEnvDoesNotOverrideCoreWhitelist 确认环境变量补充项
// 不破坏核心白名单，且不放行任意域名。
func TestExtraEnvDoesNotOverrideCoreWhitelist(t *testing.T) {
	t.Setenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS", "claude.ai, *.cursor.sh")

	if !isTrustedRedirectHost("a.workbuddy.cn") {
		t.Error("补充白名单不应影响核心白名单")
	}
	if !isTrustedRedirectHost("x.claude.ai") {
		t.Error("环境变量补充项应生效")
	}
	if isTrustedRedirectHost("evil.example.com") {
		t.Error("环境变量不应放行任意域名")
	}
}

// TestPrivateSchemeCallback 覆盖 RFC 8252 原生客户端回调。
//
// 这是最容易踩的回归点：WorkBuddy 桌面端真实注册的是
// workbuddy://workbuddy/mcp/custom-mcp%3Aopen-ai-canvas/oauth/callback，
// 该 URI 的 Hostname() 是 "workbuddy"，不匹配任何域名后缀，
// 若只做域名校验会拒掉宿主本人的注册。
func TestPrivateSchemeCallback(t *testing.T) {
	t.Setenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS", "")
	t.Setenv("MCP_OAUTH_ALLOWED_REDIRECT_SCHEMES", "")

	t.Run("WorkBuddy 桌面端真实回调应放行", func(t *testing.T) {
		raw := "workbuddy://workbuddy/mcp/custom-mcp%3Aopen-ai-canvas/oauth/callback"
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if _, ok := checkRedirectURI(u); !ok {
			t.Errorf("应放行但被拒绝: %s", raw)
		}
	})

	t.Run("CodeBuddy 私有 scheme 应放行", func(t *testing.T) {
		u, _ := url.Parse("codebuddy://codebuddy/mcp/callback")
		if _, ok := checkRedirectURI(u); !ok {
			t.Error("codebuddy scheme 应放行")
		}
	})

	t.Run("连接自测地址应放行", func(t *testing.T) {
		u, _ := url.Parse("https://open.workbuddy.cn/oauth/callback/connectivity")
		if _, ok := checkRedirectURI(u); !ok {
			t.Error("连接自测回调应放行")
		}
	})

	deniedSchemes := []string{
		"myapp://callback",    // 未登记的第三方私有 scheme
		"evil://evil/cb",      // 任意 scheme
		"file:///etc/passwd",  // 本地文件协议
		"javascript:alert(1)", // 危险协议
		"data:text/html,<script>x</script>",
		"ftp://example.com/cb",
	}
	for _, raw := range deniedSchemes {
		u, err := url.Parse(raw)
		if err != nil {
			continue // 本身无法解析，等同于拒绝
		}
		if _, ok := checkRedirectURI(u); ok {
			t.Errorf("应拒绝但被放行: %s", raw)
		}
	}
}

// TestExtraSchemeEnv 确认补充 scheme 环境变量生效且不放行任意 scheme。
func TestExtraSchemeEnv(t *testing.T) {
	t.Setenv("MCP_OAUTH_ALLOWED_REDIRECT_SCHEMES", "claude, cursor")
	t.Setenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS", "")

	for _, raw := range []string{"claude://auth/cb", "cursor://callback"} {
		u, _ := url.Parse(raw)
		if _, ok := checkRedirectURI(u); !ok {
			t.Errorf("补充 scheme 应放行: %s", raw)
		}
	}
	// 核心 scheme 不受环境影响
	u, _ := url.Parse("workbuddy://workbuddy/mcp/cb")
	if _, ok := checkRedirectURI(u); !ok {
		t.Error("核心 scheme 仍应放行")
	}
	u2, _ := url.Parse("evil://cb")
	if _, ok := checkRedirectURI(u2); ok {
		t.Error("未登记 scheme 仍应拒绝")
	}
}
