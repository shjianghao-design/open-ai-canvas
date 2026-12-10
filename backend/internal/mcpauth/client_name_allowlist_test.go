package mcpauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestTrustedClientNames 逐条验证规范要求的 client_name 白名单。
//
// 规范原文（docs/connector「前置配置 · 授权白名单」）：
//
//	client_name：`WorkBuddy Connector` 和 `CodeBuddy`
//
// 并明确该白名单与域名白名单同等必要，「否则无法完成客户端注册和授权回调」。
func TestTrustedClientNames(t *testing.T) {
	t.Setenv("MCP_OAUTH_ALLOWED_CLIENT_NAMES", "")

	allowed := []struct{ name, note string }{
		{"WorkBuddy Connector", "规范值（WorkBuddy 云端实际发送）"},
		{"workbuddy connector", "全小写"},
		{"WORKBUDDY CONNECTOR", "全大写"},
		{"  WorkBuddy Connector  ", "首尾空白"},
		{"WorkBuddy  Connector", "内部连续空格"},
		{"WorkBuddy\tConnector", "内部制表符"},
		{"CodeBuddy", "规范值"},
		{"codebuddy", "全小写"},
		{"  CodeBuddy ", "首尾空白"},
	}

	for _, c := range allowed {
		if reason, ok := checkClientName(c.name); !ok {
			t.Errorf("应放行但被拒绝: %q (%s) → %s", c.name, c.note, reason)
		}
	}

	denied := []struct{ name, note string }{
		{"", "空名（规范未列为可省略）"},
		{"   ", "全空白"},
		{"\t\n", "控制字符"},
		{"WorkBuddy Connector 2", "后缀扩展"},
		{"WorkBuddy Connector (evil)", "后缀追加"},
		{"Fake WorkBuddy Connector", "前缀拼接"},
		{"WorkBuddy-Connector", "连字符伪替换"},
		{"WorkBuddyConnector", "缺失空格"},
		{"CodeBuddy Client", "后缀扩展"},
		{"Code Buddy", "插空格"},
		{"codebuddy-cn", "后缀扩展"},
		{"Claude", "其他宿主（未通过环境变量放行）"},
		{"Cursor", "其他宿主（未通过环境变量放行）"},
		{"MCP Client", "store 的默认名，不应被白名单接受"},
	}

	for _, c := range denied {
		if reason, ok := checkClientName(c.name); ok {
			t.Errorf("应拒绝但被放行: %q (%s)", c.name, c.note)
		} else if reason == "" {
			t.Errorf("拒绝时未给出原因: %q", c.name)
		}
	}
}

// TestClientNameEnvExtension 验证 MCP_OAUTH_ALLOWED_CLIENT_NAMES 可扩展白名单，
// 且扩展项同样走归一化比对，不会因为大小写/空格差异而失效。
func TestClientNameEnvExtension(t *testing.T) {
	t.Setenv("MCP_OAUTH_ALLOWED_CLIENT_NAMES", " Claude Desktop ,  cursor ")

	for _, name := range []string{"Claude Desktop", "claude  desktop", "CURSOR", " cursor "} {
		if reason, ok := checkClientName(name); !ok {
			t.Errorf("扩展名单应放行: %q → %s", name, reason)
		}
	}

	// 扩展生效不得削弱规范外的其他名字。
	if _, ok := checkClientName("Claude Desktop Evil"); ok {
		t.Error("前缀拼接不应命中扩展项")
	}
	if _, ok := checkClientName("NotCursor"); ok {
		t.Error("前缀拼接不应命中扩展项")
	}

	// 空环境变量时扩展名单为空，Claude 仍被拒。
	t.Setenv("MCP_OAUTH_ALLOWED_CLIENT_NAMES", "")
	if _, ok := checkClientName("Claude Desktop"); ok {
		t.Error("未配置扩展名单时不应放行 Claude Desktop")
	}
}

// TestRegisterRejectsUntrustedClientName 走完整 Register 处理器，
// 确认非法 client_name 在注册阶段即被 400 拒绝，且不会落库。
//
// 时序要求：client_name 校验必须在 redirect_uri 之前或之后都无所谓，
// 但必须在 store.RegisterClient 之前——否则库里会留下无法使用的记录。
func TestRegisterRejectsUntrustedClientName(t *testing.T) {
	t.Setenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS", "")
	t.Setenv("MCP_OAUTH_ALLOWED_CLIENT_NAMES", "")

	h := NewHandlers(Config{})

	post := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.Register(rec, req)
		return rec
	}

	cases := []struct {
		name       string
		payload    string
		wantStatus int
		wantCode   string
	}{
		{
			name: "非法 client_name + 合法回调",
			payload: `{"client_name":"Evil Client",
				"redirect_uris":["https://a.workbuddy.cn/cb"]}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_client_metadata",
		},
		{
			name:       "缺失 client_name",
			payload:    `{"redirect_uris":["https://a.workbuddy.cn/cb"]}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_client_metadata",
		},
		{
			name: "client_name 合法但回调域名越界",
			payload: `{"client_name":"WorkBuddy Connector",
				"redirect_uris":["https://evil.example.com/cb"]}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_redirect_uri",
		},
	}

	for _, c := range cases {
		rec := post(c.payload)
		if rec.Code != c.wantStatus {
			t.Errorf("%s: 状态码 = %d, 期望 %d, body=%s", c.name, rec.Code, c.wantStatus, rec.Body.String())
			continue
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Errorf("%s: 响应不是合法 JSON: %v", c.name, err)
			continue
		}
		if got, _ := body["error"].(string); got != c.wantCode {
			t.Errorf("%s: error = %q, 期望 %q", c.name, got, c.wantCode)
		}
	}
}
