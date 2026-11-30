package model

import (
	"time"

	"gorm.io/gorm"
)

// 代理商申请单。
//
// 唯一性：同一用户同一时刻只允许一条 pending 申请，由部分唯一索引
// idx_merchant_application_pending 保证；被拒/撤回后可重新申请，
// 因此不能对 user_id 建全局唯一索引。
//
// 审核通过后回填 MerchantID，形成「申请 → 商户」的永久关联，便于追溯。
type MerchantApplication struct {
	ID     string                    `json:"id" gorm:"primaryKey;size:36"`
	UserID string                    `json:"userId" gorm:"size:36;index;uniqueIndex:idx_merchant_application_pending,priority:1,where:status = 'pending'"`
	Status MerchantApplicationStatus `json:"status" gorm:"size:16;index;uniqueIndex:idx_merchant_application_pending,priority:2,where:status = 'pending';default:'pending'"`

	// 申请人填写
	ApplicantName      string `json:"applicantName" gorm:"size:80"`
	ContactPhone       string `json:"contactPhone" gorm:"size:32"`
	ContactEmail       string `json:"contactEmail" gorm:"size:160"`
	Company            string `json:"company,omitempty" gorm:"size:160"`
	Reason             string `json:"reason" gorm:"size:1000"`
	RequestedSubdomain string `json:"requestedSubdomain" gorm:"size:60"`

	// 审核结果
	ReviewNote       string     `json:"reviewNote,omitempty" gorm:"size:1000"`
	ReviewedBy       string     `json:"reviewedBy,omitempty" gorm:"size:36;index"`
	ReviewedAt       *time.Time `json:"reviewedAt,omitempty"`
	MerchantID       string     `json:"merchantId,omitempty" gorm:"size:36;index"`
	GrantedSubdomain string     `json:"grantedSubdomain,omitempty" gorm:"size:60"`
	// 显式指定列名：GORM 默认命名策略会把 VIPLevel/VIPBps 映射成 v_ip_level/v_ip_bps，
	// 与业务语义列名不一致，且容易与 users.v_ip_level 混淆。
	GrantedVIPLevel int   `json:"grantedVipLevel,omitempty" gorm:"column:granted_vip_level"`
	GrantedVIPBps   int64 `json:"grantedVipBps,omitempty" gorm:"column:granted_vip_bps"`

	CreatedAt time.Time `json:"createdAt" gorm:"index"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type MerchantApplicationStatus string

const (
	MerchantApplicationPending   MerchantApplicationStatus = "pending"
	MerchantApplicationApproved  MerchantApplicationStatus = "approved"
	MerchantApplicationRejected  MerchantApplicationStatus = "rejected"
	MerchantApplicationWithdrawn MerchantApplicationStatus = "withdrawn"
)

// 子域名保留词。运营可增删；代码内另有内置兜底列表（app/merchant_agent_subdomain.go），
// 即使本表被清空，系统保留词依然生效。
type MerchantReservedSubdomain struct {
	Word      string    `json:"word" gorm:"primaryKey;size:60"`
	Note      string    `json:"note,omitempty" gorm:"size:200"`
	CreatedAt time.Time `json:"createdAt"`
}

// 用户级站内信（一对一）。
//
// 与 Announcement 语义不同：Announcement 是全局广播（无 user 过滤），
// 用于代理商审核结果这类点对点通知会误发给所有人，因此单独建表。
type UserNotification struct {
	ID        string     `json:"id" gorm:"primaryKey;size:36"`
	UserID    string     `json:"userId" gorm:"size:36;index:idx_user_notification_feed,priority:1"`
	Category  string     `json:"category" gorm:"size:32;index"` // merchant_application | system
	Title     string     `json:"title" gorm:"size:160"`
	Content   string     `json:"content" gorm:"type:text"`
	Link      string     `json:"link,omitempty" gorm:"size:300"`
	ReadAt    *time.Time `json:"readAt,omitempty" gorm:"index"`
	CreatedAt time.Time  `json:"createdAt" gorm:"index:idx_user_notification_feed,priority:2"`
}

func (a *MerchantApplication) BeforeCreate(tx *gorm.DB) error { return merchantIDAssign(&a.ID) }
func (n *UserNotification) BeforeCreate(tx *gorm.DB) error    { return merchantIDAssign(&n.ID) }
