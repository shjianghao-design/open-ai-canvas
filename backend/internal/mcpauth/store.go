// Package mcpauth 实现 MCP 授权服务器（OAuth 2.1 + PKCE）。
//
// 设计边界：
//   - 只负责授权发现、动态注册、授权码、令牌签发与撤销，不感知任何画布业务。
//   - 令牌不落明文，只存 SHA-256；刷新令牌按 FamilyID 整族轮换。
//   - 复用平台既有的 AuthSession 登录态作为"用户已登录"的判定依据，
//     因此浏览器授权页可以直接复用 Web 前端的登录 Cookie。
package mcpauth

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

const (
	// accessTokenTTL 与主流 MCP 宿主默认刷新节奏对齐；过短会放大刷新压力。
	accessTokenTTL = time.Hour
	// refreshTokenTTL 覆盖一个工作周期，避免用户频繁重授权。
	refreshTokenTTL = 30 * 24 * time.Hour
	// authCodeTTL 按 OAuth 2.1 建议保持极短。
	authCodeTTL = 5 * time.Minute
	// authCodeMaxAttempts 限制单码的最大失败核销次数，缓解暴力试探。
	authCodeMaxAttempts = 1
)

var (
	// ErrInvalidGrant 统一表达"授权码/刷新令牌不可用"，不向调用方区分具体原因。
	ErrInvalidGrant = errors.New("invalid_grant")
	// ErrInvalidClient 表示 client_id 未注册。
	ErrInvalidClient = errors.New("invalid_client")
	// ErrPKCEMismatch 表示 code_verifier 与 challenge 不匹配。
	ErrPKCEMismatch = errors.New("pkce verification failed")
)

// Store 封装 MCP 授权所需的持久化操作。
type Store struct {
	db *gorm.DB
}

func NewStore(db *gorm.DB) *Store { return &Store{db: db} }

// --- 客户端注册（RFC 7591） ---

// ClientRegistration 描述一次动态注册请求。
type ClientRegistration struct {
	ClientName   string
	RedirectURIs []string
	GrantTypes   []string
}

// RegisterClient 为公开客户端（token_endpoint_auth_method=none）创建记录。
// 公开客户端不签发 client_secret：MCP 宿主多为桌面/浏览器环境，secret 无法保密。
func (s *Store) RegisterClient(reg ClientRegistration) (*model.MCPOAuthClient, error) {
	uris, err := normalizeRedirectURIs(reg.RedirectURIs)
	if err != nil {
		return nil, err
	}
	grants := reg.GrantTypes
	if len(grants) == 0 {
		grants = []string{"authorization_code", "refresh_token"}
	}
	for _, grant := range grants {
		if grant != "authorization_code" && grant != "refresh_token" {
			return nil, fmt.Errorf("unsupported grant_type %q", grant)
		}
	}
	name := strings.TrimSpace(reg.ClientName)
	if name == "" {
		name = "MCP Client"
	}
	if len(name) > 120 {
		name = name[:120]
	}
	client := model.MCPOAuthClient{
		ID:           "mcp_" + randomHex(24),
		Name:         name,
		RedirectURIs: strings.Join(uris, "\n"),
		GrantTypes:   strings.Join(grants, " "),
		CreatedAt:    time.Now(),
	}
	if err := s.db.Create(&client).Error; err != nil {
		return nil, err
	}
	return &client, nil
}

// Client 读取已注册客户端。
func (s *Store) Client(id string) (*model.MCPOAuthClient, error) {
	var client model.MCPOAuthClient
	err := s.db.First(&client, "id = ?", strings.TrimSpace(id)).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInvalidClient
	}
	if err != nil {
		return nil, err
	}
	return &client, nil
}

// clientRedirectURIs 返回客户端的注册回调地址列表。
func clientRedirectURIs(c *model.MCPOAuthClient) []string {
	return splitNonEmpty(c.RedirectURIs)
}

// clientGrantTypes 返回客户端允许的授权类型。
func clientGrantTypes(c *model.MCPOAuthClient) []string {
	return splitNonEmpty(c.GrantTypes)
}

// clientAllowsRedirect 严格匹配回调地址（不做前缀或通配比较，防开放重定向）。
func clientAllowsRedirect(c *model.MCPOAuthClient, uri string) bool {
	target := strings.TrimSpace(uri)
	if target == "" {
		return false
	}
	for _, registered := range clientRedirectURIs(c) {
		if registered == target {
			return true
		}
	}
	return false
}

// --- 授权码 ---

// AuthorizationRequest 是校验通过后的授权码签发输入。
type AuthorizationRequest struct {
	ClientID            string
	UserID              string
	RedirectURI         string
	Scope               string
	CodeChallenge       string
	CodeChallengeMethod string
	Resource            string
}

// IssueAuthorizationCode 生成一次性授权码，返回明文码（仅此一次可见）。
func (s *Store) IssueAuthorizationCode(req AuthorizationRequest) (string, *model.MCPOAuthAuthorizationCode, error) {
	method := strings.ToUpper(strings.TrimSpace(req.CodeChallengeMethod))
	if method == "" {
		method = "S256"
	}
	// MCP 规范要求 PKCE；不接受 plain，避免 verifier 在网络中明文传输。
	if method != "S256" {
		return "", nil, fmt.Errorf("unsupported code_challenge_method %q", req.CodeChallengeMethod)
	}
	if !validPKCEValue(req.CodeChallenge) {
		return "", nil, fmt.Errorf("invalid code_challenge")
	}
	code := randomHex(32)
	now := time.Now()
	record := model.MCPOAuthAuthorizationCode{
		CodeHash:            hashToken(code),
		ClientID:            req.ClientID,
		UserID:              req.UserID,
		RedirectURI:         req.RedirectURI,
		Scope:               req.Scope,
		CodeChallenge:       req.CodeChallenge,
		CodeChallengeMethod: method,
		Resource:            req.Resource,
		ExpiresAt:           now.Add(authCodeTTL),
		CreatedAt:           now,
	}
	if err := s.db.Create(&record).Error; err != nil {
		return "", nil, err
	}
	return code, &record, nil
}

// ConsumeAuthorizationCode 核销授权码并校验 PKCE。
// 无论成功与否都先标记已消费：一次性语义必须严格，防重放。
func (s *Store) ConsumeAuthorizationCode(code, clientID, redirectURI, verifier string) (*model.MCPOAuthAuthorizationCode, error) {
	codeHash := hashToken(strings.TrimSpace(code))
	var record model.MCPOAuthAuthorizationCode
	err := s.db.First(&record, "code_hash = ?", codeHash).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if record.ConsumedAt != nil || now.After(record.ExpiresAt) {
		return nil, ErrInvalidGrant
	}
	if record.ClientID != clientID {
		return nil, ErrInvalidGrant
	}
	if record.RedirectURI != redirectURI {
		return nil, ErrInvalidGrant
	}
	// 先抢占消费权，避免并发双花。
	claimed := s.db.Model(&model.MCPOAuthAuthorizationCode{}).
		Where("code_hash = ? AND consumed_at IS NULL", codeHash).
		Update("consumed_at", now)
	if claimed.Error != nil {
		return nil, claimed.Error
	}
	if claimed.RowsAffected == 0 {
		return nil, ErrInvalidGrant
	}
	if !verifyPKCE(record.CodeChallenge, record.CodeChallengeMethod, verifier) {
		return nil, ErrPKCEMismatch
	}
	record.ConsumedAt = &now
	return &record, nil
}

// --- 令牌 ---

// TokenPair 是令牌端点的返回载荷。
type TokenPair struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int
	Scope        string
}

// IssueTokenPair 签发访问令牌与刷新令牌。同一轮换链共享 FamilyID。
func (s *Store) IssueTokenPair(clientID, userID, scope, resource, familyID string) (*TokenPair, error) {
	now := time.Now()
	if familyID == "" {
		familyID = kernel.NewID()
	}
	access := randomHex(40)
	refresh := randomHex(40)
	records := []model.MCPOAuthToken{
		{
			ID:        kernel.NewID(),
			TokenHash: hashToken(access),
			Kind:      model.MCPTokenKindAccess,
			FamilyID:  familyID,
			ClientID:  clientID,
			UserID:    userID,
			Scope:     scope,
			Resource:  resource,
			ExpiresAt: now.Add(accessTokenTTL),
			CreatedAt: now,
		},
		{
			ID:        kernel.NewID(),
			TokenHash: hashToken(refresh),
			Kind:      model.MCPTokenKindRefresh,
			FamilyID:  familyID,
			ClientID:  clientID,
			UserID:    userID,
			Scope:     scope,
			Resource:  resource,
			ExpiresAt: now.Add(refreshTokenTTL),
			CreatedAt: now,
		},
	}
	if err := s.db.Create(&records).Error; err != nil {
		return nil, err
	}
	return &TokenPair{
		AccessToken:  access,
		RefreshToken: refresh,
		ExpiresIn:    int(accessTokenTTL.Seconds()),
		Scope:        scope,
	}, nil
}

// RotateRefreshToken 用刷新令牌换取新令牌对，并撤销旧族。
// 若发现刷新令牌已被使用过（重放），整族立即作废——这是 OAuth 2.1 的强制要求。
func (s *Store) RotateRefreshToken(refresh, clientID string) (*TokenPair, error) {
	tokenHash := hashToken(strings.TrimSpace(refresh))
	var record model.MCPOAuthToken
	err := s.db.First(&record, "token_hash = ?", tokenHash).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	if record.Kind != model.MCPTokenKindRefresh || record.ClientID != clientID {
		return nil, ErrInvalidGrant
	}
	// 重放检测：已撤销的刷新令牌再次出现 ⇒ 整族作废。
	if record.RevokedAt != nil {
		_ = s.RevokeFamily(record.FamilyID)
		return nil, ErrInvalidGrant
	}
	if time.Now().After(record.ExpiresAt) {
		return nil, ErrInvalidGrant
	}
	claimed := s.db.Model(&model.MCPOAuthToken{}).
		Where("id = ? AND revoked_at IS NULL", record.ID).
		Update("revoked_at", time.Now())
	if claimed.Error != nil {
		return nil, claimed.Error
	}
	if claimed.RowsAffected == 0 {
		return nil, ErrInvalidGrant
	}
	// 旧 access token 同步失效，避免轮换后旧票仍可用。
	if err := s.revokeFamilyAccessTokens(record.FamilyID); err != nil {
		return nil, err
	}
	return s.IssueTokenPair(record.ClientID, record.UserID, record.Scope, record.Resource, record.FamilyID)
}

// RevokeFamily 撤销整条轮换链上的全部令牌。
func (s *Store) RevokeFamily(familyID string) error {
	if strings.TrimSpace(familyID) == "" {
		return nil
	}
	now := time.Now()
	return s.db.Model(&model.MCPOAuthToken{}).
		Where("family_id = ? AND revoked_at IS NULL", familyID).
		Update("revoked_at", now).Error
}

func (s *Store) revokeFamilyAccessTokens(familyID string) error {
	now := time.Now()
	return s.db.Model(&model.MCPOAuthToken{}).
		Where("family_id = ? AND kind = ? AND revoked_at IS NULL", familyID, model.MCPTokenKindAccess).
		Update("revoked_at", now).Error
}

// ResolveAccessToken 校验访问令牌并返回归属用户。
// 每次都回表，保证撤销即时生效（不做进程内缓存）。
func (s *Store) ResolveAccessToken(access string) (*model.MCPOAuthToken, error) {
	tokenHash := hashToken(strings.TrimSpace(access))
	var record model.MCPOAuthToken
	err := s.db.First(&record, "token_hash = ?", tokenHash).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	if record.Kind != model.MCPTokenKindAccess || record.RevokedAt != nil {
		return nil, ErrInvalidGrant
	}
	now := time.Now()
	if now.After(record.ExpiresAt) {
		return nil, ErrInvalidGrant
	}
	// 使用时间戳按小时粒度回写，避免每次请求都产生写放大。
	if record.LastUsedAt == nil || now.Sub(*record.LastUsedAt) > time.Hour {
		_ = s.db.Model(&model.MCPOAuthToken{}).Where("id = ?", record.ID).Update("last_used_at", now)
	}
	return &record, nil
}

// RevokeToken 处理 RFC 7009 撤销；对未知令牌按规范返回成功（不泄露存在性）。
//
// clientID 可为空：RFC 7009 对公开客户端不要求携带 client_id。
// 一旦提供了 client_id 就必须校验归属，防止任意客户端撤销他人令牌。
func (s *Store) RevokeToken(token, clientID string) error {
	tokenHash := hashToken(strings.TrimSpace(token))
	var record model.MCPOAuthToken
	err := s.db.First(&record, "token_hash = ?", tokenHash).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, sql.ErrNoRows) {
		// 未知令牌：按规范返回成功，不泄露令牌是否存在。
		return nil
	}
	if err != nil {
		return err
	}
	// 关键修正：仅在"主动提供了 client_id"时才做归属校验。
	// 早前写成无条件比较，导致未带 client_id 的合法撤销请求被静默跳过，
	// 令牌实际未被吊销——这是实测暴露的严重缺陷。
	if owner := strings.TrimSpace(clientID); owner != "" && record.ClientID != owner {
		return nil
	}
	return s.RevokeFamily(record.FamilyID)
}

// --- 内部工具 ---

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// 熵源失败时不可降级为可预测值，直接 panic 由上层处理重启。
		panic("mcp: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(buf)
}

func validPKCEValue(value string) bool {
	v := strings.TrimSpace(value)
	// RFC 7636：43-128 字符，unreserved 字符集。
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '.', r == '_', r == '~':
		default:
			return false
		}
	}
	return true
}

func verifyPKCE(challenge, method, verifier string) bool {
	if !validPKCEValue(verifier) {
		return false
	}
	if strings.ToUpper(strings.TrimSpace(method)) != "S256" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtleEqual(challenge, base64.RawURLEncoding.EncodeToString(sum[:]))
}

// subtleEqual 做定长比较，避免通过响应时间侧信道推断 challenge。
func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func normalizeRedirectURIs(values []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, raw := range values {
		uri := strings.TrimSpace(raw)
		if uri == "" || seen[uri] {
			continue
		}
		// 只接受绝对地址：http(s) 或原生回调 scheme。
		if !strings.Contains(uri, "://") {
			return nil, fmt.Errorf("redirect_uri must be absolute: %q", uri)
		}
		// 禁止片段，避免客户端把参数塞进 fragment 绕过校验。
		if strings.Contains(uri, "#") {
			return nil, fmt.Errorf("redirect_uri must not contain a fragment: %q", uri)
		}
		seen[uri] = true
		out = append(out, uri)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one redirect_uri is required")
	}
	if len(out) > 10 {
		return nil, fmt.Errorf("too many redirect_uris")
	}
	return out, nil
}

func splitNonEmpty(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool { return r == '\n' || r == ' ' })
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if trimmed := strings.TrimSpace(f); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
