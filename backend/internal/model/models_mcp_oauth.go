package model

import "time"

// MCPOAuthClient 是 MCP 授权服务器动态注册（RFC 7591）的客户端记录。
// 一个 MCP 宿主（WorkBuddy / Claude / Cursor）首次连接时会注册一个公开客户端。
type MCPOAuthClient struct {
	ID           string    `json:"clientId" gorm:"primaryKey;size:80"`
	Name         string    `json:"clientName" gorm:"size:120"`
	RedirectURIs string    `json:"-" gorm:"type:text"` // 换行分隔，避免依赖数据库 JSON 类型
	GrantTypes   string    `json:"-" gorm:"size:160"`
	CreatedAt    time.Time `json:"createdAt"`
}

func (MCPOAuthClient) TableName() string { return "mcp_oauth_clients" }

// MCPOAuthAuthorizationCode 是授权码（短生命周期，一次性消费）。
// 只存 code 的 SHA-256，避免数据库泄露直接换取令牌。
type MCPOAuthAuthorizationCode struct {
	CodeHash            string     `json:"-" gorm:"primaryKey;size:64"`
	ClientID            string     `json:"clientId" gorm:"index;size:80"`
	UserID              string     `json:"userId" gorm:"index;size:36"`
	RedirectURI         string     `json:"-" gorm:"type:text"`
	Scope               string     `json:"scope" gorm:"size:200"`
	CodeChallenge       string     `json:"-" gorm:"size:160"`
	CodeChallengeMethod string     `json:"-" gorm:"size:16"`
	Resource            string     `json:"-" gorm:"size:300"`
	ExpiresAt           time.Time  `json:"expiresAt" gorm:"index"`
	ConsumedAt          *time.Time `json:"consumedAt"`
	CreatedAt           time.Time  `json:"createdAt"`
}

func (MCPOAuthAuthorizationCode) TableName() string { return "mcp_oauth_authorization_codes" }

// MCPOAuthToken 是 MCP 访问令牌 / 刷新令牌对。
// 二者都以 SHA-256 存储；FamilyID 用于刷新令牌轮换时整族撤销（防重放）。
type MCPOAuthToken struct {
	ID         string     `json:"id" gorm:"primaryKey;size:36"`
	TokenHash  string     `json:"-" gorm:"uniqueIndex;size:64"`
	Kind       string     `json:"kind" gorm:"index;size:16"` // access | refresh
	FamilyID   string     `json:"-" gorm:"index;size:36"`
	ClientID   string     `json:"clientId" gorm:"index;size:80"`
	UserID     string     `json:"userId" gorm:"index;size:36"`
	Scope      string     `json:"scope" gorm:"size:200"`
	Resource   string     `json:"-" gorm:"size:300"`
	ExpiresAt  time.Time  `json:"expiresAt" gorm:"index"`
	RevokedAt  *time.Time `json:"revokedAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	CreatedAt  time.Time  `json:"createdAt"`
}

func (MCPOAuthToken) TableName() string { return "mcp_oauth_tokens" }

// 令牌种类常量，避免散落字符串字面量。
const (
	MCPTokenKindAccess  = "access"
	MCPTokenKindRefresh = "refresh"
)

// MCP 支持的授权范围，与 protected-resource metadata 声明保持一致。
const (
	MCPScopeRead    = "mcp:read"
	MCPScopeCanvas  = "mcp:canvas"
	MCPScopePredict = "mcp:generate"
)

// MCPScopes 返回全部受支持范围的稳定顺序，供 metadata 与校验复用。
func MCPScopes() []string {
	return []string{MCPScopeRead, MCPScopeCanvas, MCPScopePredict}
}
