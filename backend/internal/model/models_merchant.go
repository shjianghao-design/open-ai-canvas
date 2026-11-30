package model

import (
	"time"

	"yingce/backend/internal/kernel"

	"gorm.io/gorm"
)

// merchantIDAssign 在入库前补齐空 ID；显式指定 ID（如测试种子）不受影响。
func merchantIDAssign(id *string) error {
	if *id == "" {
		*id = kernel.NewID()
	}
	return nil
}

// 商户（平台自营 + 入驻商户）。平台自营商户在迁移中固定创建，ID 由迁移回填。
type Merchant struct {
	ID           string         `json:"id" gorm:"primaryKey;size:36"`
	Name         string         `json:"name" gorm:"size:120"`
	Slug         string         `json:"slug" gorm:"size:60;uniqueIndex"`
	Kind         MerchantKind   `json:"kind" gorm:"size:16;index"` // platform_self / resident
	Status       MerchantStatus `json:"status" gorm:"size:16;index"`
	Note         string         `json:"note,omitempty" gorm:"size:500"`
	SettingsJSON string         `json:"-" gorm:"type:text"`
	// M4：佣金费率（万分比，500=5%），平台管理员按商户配置；0 = 不计佣。
	// 语义：佣金 = 客户实际支付现金部分 × CommissionBps ÷ 10000（B 方案：售价比例）。
	CommissionBps int64 `json:"commissionBps" gorm:"not null;default:0"`
	// 代理商体系：true = 由代理商申请审核通过创建；平台自营与手工创建的入驻商户为 false。
	IsAgent   bool      `json:"isAgent" gorm:"not null;default:false;index"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type MerchantKind string

const (
	MerchantKindPlatformSelf MerchantKind = "platform_self"
	MerchantKindResident     MerchantKind = "resident"
)

type MerchantStatus string

const (
	MerchantStatusActive   MerchantStatus = "active"
	MerchantStatusDisabled MerchantStatus = "disabled"
)

// 商户站点域名。Unknown/停用域名拒绝业务访问（M2 执行，M1 先建数据基础）。
//
// 域名全局唯一：一个域名只能属于一个商户。原先的 (merchant_id, domain) 复合唯一
// 允许多个商户登记同一域名，而 MerchantSiteByDomain 用 First 取第一条，
// 命中哪条取决于物理顺序，子域名体系下会导致归属随机。v67 迁移已收敛历史重复数据。
type MerchantSite struct {
	ID         string             `json:"id" gorm:"primaryKey;size:36"`
	MerchantID string             `json:"merchantId" gorm:"size:36;index"`
	Domain     string             `json:"domain" gorm:"size:200;uniqueIndex:idx_merchant_site_domain_global"` // 小写、去端口
	Status     MerchantSiteStatus `json:"status" gorm:"size:16;index"`
	// Kind 站点来源：subdomain=平台下发子域名（平台自有域，直接 verified）；
	// custom=商户自有域名（商户申请，必须管理员人工核验后才 verified）。
	Kind MerchantSiteKind `json:"kind" gorm:"size:16;not null;default:subdomain;index"`
	// VerifyToken 自有域名归属验证令牌（32 位随机 hex）。管理员线下核对
	// DNS 时对照，商户侧可读、平台审核队列可见。
	VerifyToken string `json:"verifyToken,omitempty" gorm:"size:64"`
	// ApplicantNote 商户提交申请时的用途说明。
	ApplicantNote string `json:"applicantNote,omitempty" gorm:"type:text"`
	// ReviewNote 管理员审核结论/驳回理由。通过或驳回时必填，商户侧可见。
	ReviewNote string `json:"reviewNote,omitempty" gorm:"type:text"`
	// VerifiedBy 核验人 UserID（通过/驳回动作的执行者）。
	VerifiedBy string `json:"verifiedBy,omitempty" gorm:"size:36"`
	// RequestedAt 商户提交申请时间；管理员代登记时等于创建时间。
	RequestedAt *time.Time `json:"requestedAt,omitempty"`
	VerifiedAt  *time.Time `json:"verifiedAt,omitempty"`
	BrandJSON   string     `json:"-" gorm:"type:text"` // 品牌配置（名称/logo/主题），按站点覆盖
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

type MerchantSiteStatus string

const (
	MerchantSitePending  MerchantSiteStatus = "pending"
	MerchantSiteVerified MerchantSiteStatus = "verified"
	MerchantSiteDisabled MerchantSiteStatus = "disabled"
)

type MerchantSiteKind string

const (
	// MerchantSiteKindSubdomain 平台子域名：由平台通配符证书与隧道承载，
	// 创建即 verified，不存在第三方 DNS 验证环节。
	MerchantSiteKindSubdomain MerchantSiteKind = "subdomain"
	// MerchantSiteKindCustom 商户自有域名：必须管理员人工核验后放行。
	MerchantSiteKindCustom MerchantSiteKind = "custom"
)

// IsValid 判断 Kind 是否为已知取值（迁移回填与入参校验共用）。
func (k MerchantSiteKind) IsValid() bool {
	return k == MerchantSiteKindSubdomain || k == MerchantSiteKindCustom
}

// 商户成员与权限。UserID 全局唯一，一个用户可属多个商户，角色按商户隔离。
type MerchantMember struct {
	ID         string               `json:"id" gorm:"primaryKey;size:36"`
	MerchantID string               `json:"merchantId" gorm:"uniqueIndex:idx_merchant_member_unique,priority:1;size:36"`
	UserID     string               `json:"userId" gorm:"uniqueIndex:idx_merchant_member_unique,priority:2;size:36;index"`
	Role       MerchantMemberRole   `json:"role" gorm:"size:16"` // owner / manager
	Status     MerchantMemberStatus `json:"status" gorm:"size:16;index"`
	CreatedAt  time.Time            `json:"createdAt"`
	UpdatedAt  time.Time            `json:"updatedAt"`
}

type MerchantMemberRole string

const (
	MerchantMemberOwner   MerchantMemberRole = "owner"
	MerchantMemberManager MerchantMemberRole = "manager"
)

type MerchantMemberStatus string

const (
	MerchantMemberActive   MerchantMemberStatus = "active"
	MerchantMemberDisabled MerchantMemberStatus = "disabled"
)

// VIP 规则版本。费率万分比整数存储；具体档位值由平台手工配置，不预填。
// 修改只影响生效时间后的新订单，不改历史账（快照在消费订单上）。
//
// 语义提醒：本表的 CommissionBps 实际是「相对商户标准售价的折扣率」，
// 9000 = 九折、8500 = 八五折，与 Merchant.CommissionBps（平台抽成）同名不同义。
// 历史字段名遗留，改动成本高，勿混用。
type MerchantVIPRule struct {
	ID            string    `json:"id" gorm:"primaryKey;size:36"`
	MerchantID    string    `json:"merchantId" gorm:"index;size:36"`
	Version       int64     `json:"version"`
	Level         int       `json:"level"`         // 1/2/3/4；档位含义由平台配置，4 = 代理商八五折档
	CommissionBps int64     `json:"commissionBps"` // 折扣率，万分比（8500 = 八五折）；0 表示该档未定义
	EffectiveFrom time.Time `json:"effectiveFrom"`
	CreatedBy     string    `json:"createdBy" gorm:"size:36;index"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// 客户当前商户归属。一个客户同一时刻只属一个商户；PlatformSelfID 表示平台自营。
type UserMerchantAssignment struct {
	UserID       string    `json:"userId" gorm:"primaryKey;size:36"`
	MerchantID   string    `json:"merchantId" gorm:"index;size:36"`
	SourceSiteID string    `json:"sourceSiteId,omitempty" gorm:"size:36"` // 注册来源站点
	Version      int64     `json:"version"`                               // 乐观锁：转属与下单并发校验
	AssignedAt   time.Time `json:"assignedAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// 归属历史。仅平台管理员转属；转属不改历史账，历史订单按各自快照结算。
type MerchantAssignmentHistory struct {
	ID             string    `json:"id" gorm:"primaryKey;size:36"`
	UserID         string    `json:"userId" gorm:"index:idx_merchant_assign_history_user,priority:1;size:36"`
	FromMerchantID string    `json:"fromMerchantId,omitempty" gorm:"size:36"`
	ToMerchantID   string    `json:"toMerchantId" gorm:"index;size:36"`
	ActorUserID    string    `json:"actorUserId" gorm:"size:36;index"`
	Reason         string    `json:"reason,omitempty" gorm:"size:500"`
	EffectiveAt    time.Time `json:"effectiveAt"`
	CreatedAt      time.Time `json:"createdAt"`
}

func (m *Merchant) BeforeCreate(tx *gorm.DB) error                  { return merchantIDAssign(&m.ID) }
func (s *MerchantSite) BeforeCreate(tx *gorm.DB) error              { return merchantIDAssign(&s.ID) }
func (mem *MerchantMember) BeforeCreate(tx *gorm.DB) error          { return merchantIDAssign(&mem.ID) }
func (v *MerchantVIPRule) BeforeCreate(tx *gorm.DB) error           { return merchantIDAssign(&v.ID) }
func (h *MerchantAssignmentHistory) BeforeCreate(tx *gorm.DB) error { return merchantIDAssign(&h.ID) }
