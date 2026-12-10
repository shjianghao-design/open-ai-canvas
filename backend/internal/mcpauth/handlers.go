package mcpauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"yingce/backend/internal/model"
)

// Handlers 暴露 MCP 授权服务器全部公开端点。
//
// 端点契约（对齐 MCP 授权规范 + RFC 9728/7591/7009/8414）：
//
//	GET  /.well-known/oauth-protected-resource[/<path>]   资源元数据
//	GET  /.well-known/oauth-authorization-server[/<issuer path>] 授权服务器元数据
//	POST /oauth/register    动态客户端注册
//	GET  /oauth/authorize   授权端点（需已登录）
//	POST /oauth/token       令牌端点
//	POST /oauth/revoke      令牌撤销
type Handlers struct {
	store *Store
	// issuer 是授权服务器标识，形如 https://host/oauth（无尾斜杠）。
	issuer string
	// resource 是 MCP 端点的规范 URI，作为令牌 audience。
	resource string
	// publicBaseURL 是站点根，用于拼装对外链接。
	publicBaseURL string
	// session 解析当前登录用户；返回 ErrUnauthenticated 时授权端点重定向到登录页。
	session SessionResolver
	// loginURL 返回带回跳参数的登录页地址。
	loginURL func(returnTo string) string
	// consent 处理"用户已登录"后的授权确认：可自动同意或渲染确认页。
	consent ConsentHandler
	now     func() time.Time
}

// SessionResolver 从请求中解析已登录用户，复用平台 Cookie 会话。
type SessionResolver func(r *http.Request) (*model.User, error)

// ErrUnauthenticated 表示请求未携带有效登录态。
var ErrUnauthenticated = errors.New("unauthenticated")

// ConsentHandler 决定是否直接放行授权请求。
// 返回 redirectURL 非空时表示已完成确认（通常是带 code 的回调地址）。
type ConsentHandler func(w http.ResponseWriter, r *http.Request, req AuthorizeParams, user *model.User) (handled bool)

// AuthorizeParams 是解析后的授权请求参数。
type AuthorizeParams struct {
	ClientID            string
	RedirectURI         string
	ResponseType        string
	Scope               string
	State               string
	CodeChallenge       string
	CodeChallengeMethod string
	Resource            string
}

// Config 是 Handlers 的构造参数。
type Config struct {
	Store         *Store
	Issuer        string
	Resource      string
	PublicBaseURL string
	Session       SessionResolver
	LoginURL      func(returnTo string) string
	Consent       ConsentHandler
	Now           func() time.Time
}

// NewHandlers 构造授权服务器处理器。
func NewHandlers(cfg Config) *Handlers {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Handlers{
		store:         cfg.Store,
		issuer:        strings.TrimRight(cfg.Issuer, "/"),
		resource:      strings.TrimSpace(cfg.Resource),
		publicBaseURL: strings.TrimRight(cfg.PublicBaseURL, "/"),
		session:       cfg.Session,
		loginURL:      cfg.LoginURL,
		consent:       cfg.Consent,
		now:           now,
	}
}

// Issuer 返回授权服务器标识。
func (h *Handlers) Issuer() string { return h.issuer }

// Resource 返回受保护资源标识。
func (h *Handlers) Resource() string { return h.resource }

// ProtectedResourceMetadata 输出 RFC 9728 资源元数据。
// WorkBuddy 等宿主先用它发现 authorization_servers，是整条链路的入口。
func (h *Handlers) ProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 h.resource,
		"authorization_servers":    []string{h.issuer},
		"scopes_supported":         model.MCPScopes(),
		"bearer_methods_supported": []string{"header"},
		"resource_documentation":   h.publicBaseURL + "/docs/mcp",
	})
}

// AuthorizationServerMetadata 输出 RFC 8414 元数据。
func (h *Handlers) AuthorizationServerMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                     h.issuer,
		"authorization_endpoint":                     h.issuer + "/authorize",
		"token_endpoint":                             h.issuer + "/token",
		"registration_endpoint":                      h.issuer + "/register",
		"revocation_endpoint":                        h.issuer + "/revoke",
		"scopes_supported":                           model.MCPScopes(),
		"response_types_supported":                   []string{"code"},
		"grant_types_supported":                      []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":           []string{"S256"},
		"token_endpoint_auth_methods_supported":      []string{"none"},
		"revocation_endpoint_auth_methods_supported": []string{"none"},
		// 便于宿主判断该服务器不需要 client_secret。
		"service_documentation": h.publicBaseURL + "/docs/mcp",
	})
}

// Register 处理 RFC 7591 动态客户端注册。
func (h *Handlers) Register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "只支持 POST")
		return
	}
	// 结构体必须容纳 RFC 7591 的全部常见字段：
	// 真实宿主（WorkBuddy / Claude / Cursor 等）会同时发送 response_types、
	// scope、logo_uri 等，字段缺失会被严格解码器拒绝，导致注册直接失败。
	var body struct {
		ClientName              string   `json:"client_name"`
		ClientURI               string   `json:"client_uri"`
		LogoURI                 string   `json:"logo_uri"`
		RedirectURIs            []string `json:"redirect_uris"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
		Scope                   string   `json:"scope"`
		SoftwareID              string   `json:"software_id"`
		SoftwareVersion         string   `json:"software_version"`
	}
	if err := decodeLenientJSON(r, &body); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", err.Error())
		return
	}
	// 只接受公开客户端；要求 secret 的注册直接拒绝，避免宿主误以为可保密。
	if method := strings.TrimSpace(body.TokenEndpointAuthMethod); method != "" && method != "none" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "仅支持 token_endpoint_auth_method=none 的公开客户端")
		return
	}
	// client_name 必须命中受信名单（见 checkClientName）。
	//
	// 与回调地址白名单是两道独立的闸门：回调地址决定"授权码能被送往哪里"，
	// client_name 决定"这次注册是否来自我们认可的那个连接器"。二者叠加后，
	// 即便将来出现白名单域名的开放重定向，攻击者也拿不到一个被登记为
	// WorkBuddy Connector 的 client。
	if reason, ok := checkClientName(body.ClientName); !ok {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", reason)
		return
	}
	// 回调地址必须命中受信白名单，否则拒绝注册。
	//
	// 校验分两条路径，缺一不可：
	//
	//  1. http/https 回调：校验 host 命中开放平台域名白名单
	//     （*.workbuddy.cn / *.codebuddy.cn / *.workbuddy.ai /
	//     copilot.tencent.com / staging-codebuddy.tencent.com，通配符支持多级子域）。
	//
	//  2. 私有 scheme 回调（RFC 8252 原生客户端）：WorkBuddy 桌面端实际注册的是
	//     workbuddy://workbuddy/mcp/custom-mcp%3Aopen-ai-canvas/oauth/callback，
	//     这类 URI 没有 host 可言（驼峰方案名不能当域名），只能校验 scheme。
	//     若不给这条路径，收紧白名单会把宿主本人的注册一起拒掉，形成硬回归。
	//
	// 此处不做静默降级：静默会让宿主拿到一个永远无法完成回调的 client，
	// 表现为"授权后卡住"，排查成本远高于注册阶段直接报错。
	for _, raw := range body.RedirectURIs {
		uri := strings.TrimSpace(raw)
		if uri == "" {
			continue
		}
		parsed, parseErr := url.Parse(uri)
		if parseErr != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri 无法解析："+uri)
			return
		}
		if reason, ok := checkRedirectURI(parsed); !ok {
			writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", reason)
			return
		}
	}
	client, err := h.store.RegisterClient(ClientRegistration{
		ClientName:   body.ClientName,
		RedirectURIs: body.RedirectURIs,
		GrantTypes:   body.GrantTypes,
	})
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  client.ID,
		"client_name":                client.Name,
		"redirect_uris":              clientRedirectURIs(client),
		"grant_types":                clientGrantTypes(client),
		"token_endpoint_auth_method": "none",
		"client_id_issued_at":        client.CreatedAt.Unix(),
	})
}

// Authorize 处理授权端点：校验参数 → 确保已登录 → 交确认环节。
func (h *Handlers) Authorize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "只支持 GET")
		return
	}
	query := r.URL.Query()
	params := AuthorizeParams{
		ClientID:            strings.TrimSpace(query.Get("client_id")),
		RedirectURI:         strings.TrimSpace(query.Get("redirect_uri")),
		ResponseType:        strings.TrimSpace(query.Get("response_type")),
		Scope:               strings.TrimSpace(query.Get("scope")),
		State:               strings.TrimSpace(query.Get("state")),
		CodeChallenge:       strings.TrimSpace(query.Get("code_challenge")),
		CodeChallengeMethod: strings.TrimSpace(query.Get("code_challenge_method")),
		Resource:            strings.TrimSpace(query.Get("resource")),
	}

	// client_id 与 redirect_uri 必须先校验：否则可能把错误重定向到攻击者地址。
	if params.ClientID == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "缺少 client_id")
		return
	}
	client, err := h.store.Client(params.ClientID)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client", "client_id 未注册")
		return
	}
	if params.RedirectURI == "" || !clientAllowsRedirect(client, params.RedirectURI) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "redirect_uri 未在客户端注册")
		return
	}
	// 从这里开始错误才能安全回跳到 redirect_uri。
	if params.ResponseType != "code" {
		h.redirectError(w, r, params, "unsupported_response_type", "仅支持 response_type=code")
		return
	}
	if params.CodeChallenge == "" {
		h.redirectError(w, r, params, "invalid_request", "缺少 code_challenge（必须使用 PKCE）")
		return
	}
	if method := strings.ToUpper(params.CodeChallengeMethod); method != "S256" {
		h.redirectError(w, r, params, "invalid_request", "code_challenge_method 必须为 S256")
		return
	}
	if params.Resource != "" && h.resource != "" && params.Resource != h.resource {
		h.redirectError(w, r, params, "invalid_target", "resource 与受保护资源不匹配")
		return
	}
	params.Scope = normalizeScope(params.Scope)

	user, err := h.session(r)
	if err != nil {
		if errors.Is(err, ErrUnauthenticated) {
			// 未登录：带着原始查询回跳登录，登完再回到本端点。
			target := h.issuer + "/authorize?" + r.URL.RawQuery
			if h.loginURL != nil {
				http.Redirect(w, r, h.loginURL(target), http.StatusFound)
				return
			}
			writeOAuthError(w, http.StatusUnauthorized, "login_required", "请先登录")
			return
		}
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "读取登录状态失败")
		return
	}

	if h.consent != nil && h.consent(w, r, params, user) {
		return
	}
	// 默认行为：已登录即视为同意（无独立授权页时的最小实现）。
	h.Approve(w, r, params, user)
}

// Approve 签发授权码并重定向回客户端。
func (h *Handlers) Approve(w http.ResponseWriter, r *http.Request, params AuthorizeParams, user *model.User) {
	code, _, err := h.store.IssueAuthorizationCode(AuthorizationRequest{
		ClientID:            params.ClientID,
		UserID:              user.ID,
		RedirectURI:         params.RedirectURI,
		Scope:               params.Scope,
		CodeChallenge:       params.CodeChallenge,
		CodeChallengeMethod: params.CodeChallengeMethod,
		Resource:            firstNonEmpty(params.Resource, h.resource),
	})
	if err != nil {
		h.redirectError(w, r, params, "server_error", "签发授权码失败")
		return
	}
	target, err := url.Parse(params.RedirectURI)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "redirect_uri 无法解析")
		return
	}
	q := target.Query()
	q.Set("code", code)
	if params.State != "" {
		q.Set("state", params.State)
	}
	target.RawQuery = q.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

// Token 处理授权码换取与刷新令牌。
func (h *Handlers) Token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "只支持 POST")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "请求体无法解析")
		return
	}
	grantType := strings.TrimSpace(r.PostForm.Get("grant_type"))
	clientID := strings.TrimSpace(r.PostForm.Get("client_id"))
	if clientID == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "缺少 client_id")
		return
	}
	if _, err := h.store.Client(clientID); err != nil {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "client_id 未注册")
		return
	}

	switch grantType {
	case "authorization_code":
		h.tokenFromCode(w, r, clientID)
	case "refresh_token":
		h.tokenFromRefresh(w, r, clientID)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "仅支持 authorization_code 与 refresh_token")
	}
}

func (h *Handlers) tokenFromCode(w http.ResponseWriter, r *http.Request, clientID string) {
	code := strings.TrimSpace(r.PostForm.Get("code"))
	redirectURI := strings.TrimSpace(r.PostForm.Get("redirect_uri"))
	verifier := strings.TrimSpace(r.PostForm.Get("code_verifier"))
	if code == "" || verifier == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "缺少 code 或 code_verifier")
		return
	}
	record, err := h.store.ConsumeAuthorizationCode(code, clientID, redirectURI, verifier)
	if err != nil {
		switch {
		case errors.Is(err, ErrPKCEMismatch):
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "code_verifier 校验失败")
		default:
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "授权码无效、已使用或已过期")
		}
		return
	}
	pair, err := h.store.IssueTokenPair(clientID, record.UserID, record.Scope, record.Resource, "")
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "签发令牌失败")
		return
	}
	writeTokenResponse(w, pair)
}

func (h *Handlers) tokenFromRefresh(w http.ResponseWriter, r *http.Request, clientID string) {
	refresh := strings.TrimSpace(r.PostForm.Get("refresh_token"))
	if refresh == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "缺少 refresh_token")
		return
	}
	pair, err := h.store.RotateRefreshToken(refresh, clientID)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "刷新令牌无效或已撤销")
		return
	}
	writeTokenResponse(w, pair)
}

// Revoke 处理 RFC 7009 令牌撤销。
func (h *Handlers) Revoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "只支持 POST")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "请求体无法解析")
		return
	}
	if err := h.store.RevokeToken(r.PostForm.Get("token"), strings.TrimSpace(r.PostForm.Get("client_id"))); err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "撤销失败")
		return
	}
	// RFC 7009：成功统一 200，即使令牌不存在。
	w.WriteHeader(http.StatusOK)
}

func (h *Handlers) redirectError(w http.ResponseWriter, r *http.Request, params AuthorizeParams, code, description string) {
	target, err := url.Parse(params.RedirectURI)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, code, description)
		return
	}
	q := target.Query()
	q.Set("error", code)
	q.Set("error_description", description)
	if params.State != "" {
		q.Set("state", params.State)
	}
	target.RawQuery = q.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func writeTokenResponse(w http.ResponseWriter, pair *TokenPair) {
	payload := map[string]any{
		"access_token": pair.AccessToken,
		"token_type":   "Bearer",
		"expires_in":   pair.ExpiresIn,
	}
	if pair.RefreshToken != "" {
		payload["refresh_token"] = pair.RefreshToken
	}
	if pair.Scope != "" {
		payload["scope"] = pair.Scope
	}
	// 令牌响应必须禁缓存：中间代理缓存会造成凭据泄露。
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, payload)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]any{
		"error":             code,
		"error_description": description,
	})
}

// decodeLenientJSON 限制请求体大小，并忽略未知字段。
//
// RFC 7591 第 2 节明确要求授权服务器"必须忽略无法识别的客户端元数据字段"，
// 因为宿主会持续新增扩展字段（如 software_id、custom_*）。这里不做严格拒绝，
// 否则任一新版宿主都会注册失败——这正是实测暴露出的互操作缺口。
func decodeLenientJSON(r *http.Request, target any) error {
	const maxBody = 64 << 10
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody))
	if err := dec.Decode(target); err != nil {
		return fmt.Errorf("请求体格式不正确：%w", err)
	}
	return nil
}

func normalizeScope(raw string) string {
	requested := strings.Fields(raw)
	if len(requested) == 0 {
		return strings.Join(defaultScope(), " ")
	}
	allowed := map[string]bool{}
	for _, s := range model.MCPScopes() {
		allowed[s] = true
	}
	out := make([]string, 0, len(requested))
	seen := map[string]bool{}
	for _, s := range requested {
		if allowed[s] && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return strings.Join(defaultScope(), " ")
	}
	return strings.Join(out, " ")
}

// defaultScope 在客户端未声明 scope 时给出最小可用集：只读 + 画布操作。
// 生成类权限必须显式申请，避免隐式授予计费能力。
func defaultScope() []string {
	return []string{model.MCPScopeRead, model.MCPScopeCanvas}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// --- 客户端名称白名单 ---
//
// 开放平台规范（docs/connector「前置配置 · 授权白名单」）要求授权服务端把
// client_name 与域名一并加白，取值仅两个：
//
//	WorkBuddy Connector   —— WorkBuddy 云端动态注册时使用
//	CodeBuddy             —— CodeBuddy 侧注册时使用
//
// 生产库实证（2026-12-10）：全部 7 条历史 client 恰好只有这两个名字，
// 收紧不会误伤任何存量连接。

// trustedClientNames 是允许注册的 client_name，大小写不敏感。
var trustedClientNames = map[string]struct{}{
	"workbuddy connector": {},
	"codebuddy":           {},
}

// checkClientName 判定注册请求的 client_name 是否受信，返回拒绝原因。
//
// 规范未把 client_name 列为可省略字段，故这里不接受空值：放行空名会让
// 任意脚本以默认名完成注册，白名单形同虚设。
//
// 匹配前做归一化：去首尾空白、折叠内部连续空白、转小写。这样
// "WorkBuddy  Connector"（多空格）与 " workbuddy connector "（大小写/空白）
// 都能命中，同时不允许任何前缀/后缀扩展——"WorkBuddy Connector 2" 会被拒。
func checkClientName(raw string) (string, bool) {
	name := normalizeClientName(raw)
	if name == "" {
		return "client_name 不能为空，应为 WorkBuddy Connector 或 CodeBuddy", false
	}
	if _, ok := trustedClientNames[name]; ok {
		return "", true
	}
	for _, extra := range extraTrustedClientNames() {
		if name == extra {
			return "", true
		}
	}
	// 只回显截断后的名字，避免把超长输入整段写进响应。
	shown := raw
	if len(shown) > 64 {
		shown = shown[:64] + "…"
	}
	return "client_name 不在受信白名单内：" + strings.TrimSpace(shown) +
		"（应为 WorkBuddy Connector 或 CodeBuddy）", false
}

// extraTrustedClientNames 解析 MCP_OAUTH_ALLOWED_CLIENT_NAMES 补充名单，
// 逗号分隔（每项按 normalizeClientName 归一化）。
//
// 与 host/scheme 的补充白名单同理：将来若需要在同一 /mcp 端点接入
// Claude Desktop、Cursor 等宿主，运维加一条环境变量即可放行，
// 不必改代码发版；默认仍只认规范指定的两个名字。
func extraTrustedClientNames() []string {
	raw := strings.TrimSpace(os.Getenv("MCP_OAUTH_ALLOWED_CLIENT_NAMES"))
	if raw == "" {
		return nil
	}
	out := make([]string, 0, 4)
	for _, item := range strings.Split(raw, ",") {
		if v := normalizeClientName(item); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// normalizeClientName 归一化名称用于白名单比对：折叠空白 + 转小写。
func normalizeClientName(raw string) string {
	return strings.ToLower(strings.Join(strings.Fields(raw), " "))
}

// --- 回调地址白名单 ---
//
// 动态注册（RFC 7591）若不校验 redirect_uris 就形成开放重定向漏洞：
// 攻击者注册一个 callback 指向自己站点的 client，诱导用户完成授权，
// 即可用回调中的授权码换 token 读取受害者的画布数据。
// 因此必须在注册阶段限定 host 白名单；authorize 阶段再逐字比对已登记地址
// （clientAllowsRedirect 已实现后者），两层叠加才闭合该攻击面。

// trustedRedirectSuffixes 是允许作为回调域名的后缀，
// 匹配后缀自身与其任意层级子域名。
var trustedRedirectSuffixes = []string{
	"workbuddy.cn",
	"codebuddy.cn",
	"workbuddy.ai",
}

// trustedRedirectHosts 是无法用后缀表达、需要逐字匹配的回调域名。
var trustedRedirectHosts = map[string]struct{}{
	"copilot.tencent.com":           {},
	"staging-codebuddy.tencent.com": {},
}

// isTrustedRedirectHost 判断回调域名是否在白名单内。
//
// 匹配规则（大小写不敏感，容忍尾部根点）：
//   - 逐字命中 trustedRedirectHosts
//   - 等于某个后缀，或是其后接 "." 的子域名（多级同样命中）
//   - 命中 MCP_OAUTH_ALLOWED_REDIRECT_HOSTS 补充项
//
// 边界要严格：evilworkbuddy.cn 不得命中 workbuddy.cn，
// 否则"前缀拼接"可绕过后缀匹配。
func isTrustedRedirectHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return false
	}
	if _, ok := trustedRedirectHosts[h]; ok {
		return true
	}
	for _, suffix := range trustedRedirectSuffixes {
		if h == suffix || strings.HasSuffix(h, "."+suffix) {
			return true
		}
	}
	for _, suffix := range extraTrustedRedirectSuffixes() {
		if h == suffix || strings.HasSuffix(h, "."+suffix) {
			return true
		}
	}
	return false
}

// trustedRedirectSchemes 是允许的私有 URI scheme（RFC 8252 原生客户端回调）。
//
// WorkBuddy 桌面端真实的注册请求是
// workbuddy://workbuddy/mcp/custom-mcp%3Aopen-ai-canvas/oauth/callback，
// 这类地址没有 host 语义：url.Parse 得到的 Hostname() 是 "workbuddy"，
// 而它既非域名也无法用域名后缀匹配。必须单独按 scheme 放行，
// 否则收紧域名白名单会把宿主自己的注册一并拒绝——那是比漏洞更严重的回归。
var trustedRedirectSchemes = []string{
	"workbuddy",
	"codebuddy",
}

// checkRedirectURI 判定单个回调地址是否受信，返回拒绝原因便于定位。
//
// http/https 走域名白名单；私有 scheme 走 scheme 白名单；其余协议一律拒绝。
func checkRedirectURI(u *url.URL) (string, bool) {
	if u == nil {
		return "redirect_uri 为空", false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case "http", "https":
		host := u.Hostname()
		if host == "" {
			return "redirect_uri 缺少 host：" + u.String(), false
		}
		if !isTrustedRedirectHost(host) {
			return "redirect_uri 域名不在受信白名单内：" + host, false
		}
		return "", true
	case "":
		return "redirect_uri 缺少 scheme：" + u.String(), false
	default:
		// 私有 scheme：WorkBuddy / CodeBuddy 桌面端原生回调
		for _, s := range trustedRedirectSchemes {
			if scheme == s {
				return "", true
			}
		}
		for _, s := range extraTrustedRedirectSchemes() {
			if scheme == s {
				return "", true
			}
		}
		return "redirect_uri scheme 不在受信白名单内：" + scheme, false
	}
}

// extraTrustedRedirectSchemes 解析 MCP_OAUTH_ALLOWED_REDIRECT_SCHEMES 补充 scheme，
// 逗号分隔。用于放行非 WorkBuddy 宿主的私有回调（如 claude、cursor）。
func extraTrustedRedirectSchemes() []string {
	raw := strings.TrimSpace(os.Getenv("MCP_OAUTH_ALLOWED_REDIRECT_SCHEMES"))
	if raw == "" {
		return nil
	}
	out := make([]string, 0, 4)
	for _, item := range strings.Split(raw, ",") {
		v := strings.ToLower(strings.TrimSpace(item))
		v = strings.TrimSuffix(v, "://")
		v = strings.TrimSuffix(v, ":")
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// extraTrustedRedirectSuffixes 解析 MCP_OAUTH_ALLOWED_REDIRECT_HOSTS 补充白名单，
// 逗号分隔，每项可写 "example.com" 或 "*.example.com"（二者等价）。
//
// 存在的理由：同一 /mcp 端点也服务 Claude Desktop、Cursor 等非 WorkBuddy 宿主，
// 若把白名单写死为 WorkBuddy 域名，会让这些合法客户端注册失败、形成回归。
// 用环境变量放行，运维无需改代码发版即可扩展，同时仍拒绝任意第三方域名。
func extraTrustedRedirectSuffixes() []string {
	raw := strings.TrimSpace(os.Getenv("MCP_OAUTH_ALLOWED_REDIRECT_HOSTS"))
	if raw == "" {
		return nil
	}
	out := make([]string, 0, 4)
	for _, item := range strings.Split(raw, ",") {
		v := strings.ToLower(strings.TrimSpace(item))
		v = strings.TrimPrefix(v, "*.")
		v = strings.TrimSuffix(v, ".")
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
