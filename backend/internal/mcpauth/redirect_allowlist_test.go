package mcpauth

import (
	"os"
	"testing"
)

func TestIsTrustedRedirectHost(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		// --- 应通过：WorkBuddy / CodeBuddy 主域与多级子域 ---
		{"a.workbuddy.cn", true},
		{"a.b.workbuddy.cn", true}, // 多级子域名必须命中
		{"workbuddy.cn", true},     // 后缀自身
		{"A.WorkBuddy.CN", true},   // 大小写不敏感
		{"a.workbuddy.cn.", true},  // 容忍尾部根点
		{"a.codebuddy.cn", true},
		{"staging.a.codebuddy.cn", true},
		{"x.workbuddy.ai", true},
		{"copilot.tencent.com", true},
		{"staging-codebuddy.tencent.com", true},

		// --- 应拒绝：前缀拼接绕过（关键回归用例）---
		{"evilworkbuddy.cn", false},
		{"evil-codebuddy.cn", false},
		{"notworkbuddy.ai", false},
		{"workbuddy.cn.evil.com", false}, // 后缀出现在中间
		{"evil.com/workbuddy.cn", false},

		// --- 应拒绝：无关第三方 ---
		{"evil.example.com", false},
		{"tencent.com", false},           // 父域不等于 copilot.tencent.com
		{"a.copilot.tencent.com", false}, // 逐字域名不放行子域
		{"localhost", false},
		{"", false},
		{"   ", false},
	}
	for _, c := range cases {
		if got := isTrustedRedirectHost(c.host); got != c.want {
			t.Errorf("isTrustedRedirectHost(%q) = %v, want %v", c.host, got, c.want)
		}
	}
}

func TestExtraTrustedRedirectSuffixes(t *testing.T) {
	// 未设置时不应放行任何补充域名
	os.Unsetenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS")
	if isTrustedRedirectHost("claude.example.org") {
		t.Fatal("未配置环境变量时不应放行 claude.example.org")
	}

	// 配置后应放行该项及其子域，且 *. 前缀被正确剥离
	os.Setenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS", "example.org, *.cursor.sh")
	defer os.Unsetenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS")

	if !isTrustedRedirectHost("claude.example.org") {
		t.Error("配置补充白名单后应放行其子域")
	}
	if !isTrustedRedirectHost("api.cursor.sh") {
		t.Error("通配符条目应放行子域")
	}
	if isTrustedRedirectHost("evil.com") {
		t.Error("补充白名单不应放行未列出的域名")
	}
	if isTrustedRedirectHost("notexample.org") {
		t.Error("补充白名单同样不得被前缀拼接绕过")
	}
}
