package model

import "time"

type User struct {
	ID              string     `json:"id" gorm:"primaryKey;size:36"`
	Username        string     `json:"username" gorm:"uniqueIndex;size:80"`
	Email           string     `json:"email,omitempty" gorm:"size:160"`
	Phone           string     `json:"phone,omitempty" gorm:"size:24"`
	EmailVerifiedAt *time.Time `json:"emailVerifiedAt,omitempty"`
	PhoneVerifiedAt *time.Time `json:"phoneVerifiedAt,omitempty"`
	DisplayName     string     `json:"displayName" gorm:"size:80"`
	AvatarMode      string     `json:"avatarMode" gorm:"size:16"`
	AvatarPreset    string     `json:"avatarPreset,omitempty" gorm:"size:16"`
	AvatarVersion   string     `json:"-" gorm:"size:36"`
	Role            UserRole   `json:"role" gorm:"index;size:24"`
	Status          UserStatus `json:"status" gorm:"index;size:24"`
	IsPromoter      bool       `json:"isPromoter" gorm:"not null;default:false;index"`
	// UserGroup 是用户分组编码；空串归入 default 分组。
	UserGroup string `json:"userGroup" gorm:"size:40;not null;default:'';index"`
	// M4：VIP 档位（0=无档位无折扣，1/2/3 按归属商户 MerchantVIPRule 取折扣）。
	// 一期仅平台管理员手工指定，不做自动升级。
	// 注意：GORM 默认命名策略把 VIPLevel 映射成 v_ip_level，生产库列名就是 v_ip_level，
	// finance.go / merchant_commission_admin.go 都按这个列名直接写 SQL，不能改成 vip_level。
	VIPLevel int `json:"vipLevel" gorm:"not null;default:0"`
	// 仅会员支付事务更新。普通资料保存不能用旧快照覆盖已购买的期限。
	MembershipUntil *time.Time `json:"-" gorm:"<-:create"`
	PasswordHash    string     `json:"-"`
	LastLoginAt     *time.Time `json:"lastLoginAt"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

type AuthSession struct {
	ReauthenticatedAt *time.Time `json:"-"`
	ID                string     `json:"id" gorm:"primaryKey;size:36"`
	UserID            string     `json:"userId" gorm:"index;size:36"`
	TokenHash         string     `json:"-"`
	ExpiresAt         time.Time  `json:"expiresAt" gorm:"index"`
	CreatedAt         time.Time  `json:"createdAt"`
	UpdatedAt         time.Time  `json:"updatedAt"`
}

type UserIdentity struct {
	ID               string    `json:"id" gorm:"primaryKey;size:36"`
	UserID           string    `json:"userId" gorm:"index;size:36"`
	Provider         string    `json:"provider" gorm:"size:32;uniqueIndex:idx_user_identity_provider_subject,priority:1"`
	Subject          string    `json:"subject" gorm:"size:160;uniqueIndex:idx_user_identity_provider_subject,priority:2"`
	ProviderUsername string    `json:"providerUsername" gorm:"size:160"`
	AvatarURL        string    `json:"avatarUrl"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type OAuthState struct {
	Purpose         string     `json:"-" gorm:"size:16"`
	ClientID        string     `json:"-" gorm:"size:80"`
	ProfileJSON     string     `json:"-"`
	ReauthUserID    string     `json:"-" gorm:"size:36"`
	ReauthSessionID string     `json:"-" gorm:"size:36"`
	ID              string     `json:"id" gorm:"primaryKey;size:36"`
	Provider        string     `json:"provider" gorm:"index;size:32"`
	StateHash       string     `json:"-" gorm:"uniqueIndex;size:64"`
	CodeVerifier    string     `json:"-" gorm:"size:160"`
	NextPath        string     `json:"nextPath"`
	AcceptedTerms   bool       `json:"acceptedTerms" gorm:"not null;default:false"`
	ExpiresAt       time.Time  `json:"expiresAt" gorm:"index"`
	UsedAt          *time.Time `json:"usedAt" gorm:"index"`
	CreatedAt       time.Time  `json:"createdAt"`
	// 代理商体系：发起 OAuth 时命中的商户站点。回调建号时据此把新用户
	// 归属到该站点所属商户（而不是无条件 platform-self）。
	// 为空表示从平台主域发起，按原逻辑归属平台自营。
	SourceSiteID string `json:"sourceSiteId,omitempty" gorm:"size:36;index"`
}

type EmailVerificationCode struct {
	Attempts  int        `json:"-"`
	ID        string     `json:"id" gorm:"primaryKey;size:36"`
	Email     string     `json:"email" gorm:"index;size:160"`
	CodeHash  string     `json:"-" gorm:"size:64"`
	Purpose   string     `json:"purpose" gorm:"index;size:32"`
	ExpiresAt time.Time  `json:"expiresAt" gorm:"index"`
	UsedAt    *time.Time `json:"usedAt" gorm:"index"`
	CreatedAt time.Time  `json:"createdAt" gorm:"index"`
}
