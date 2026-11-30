package model

import (
	"time"

	"gorm.io/gorm"
)

// M5：对账与资损扫描结果落库。
//
// 定时任务每轮写一条 MerchantReconciliationRun（汇总），差异/告警逐条写
// MerchantReconciliationIssue（明细）。两者只读不写账本，纯观测：
// 发现问题由管理员人工处理（冲正/线下核对），系统不自动改账。

// 扫描轮次状态。
const (
	ReconciliationRunStatusRunning = "running"
	ReconciliationRunStatusDone    = "done"
	ReconciliationRunStatusFailed  = "failed"
)

// 问题类别：对账恒等式差异 + 四类资损告警。
const (
	ReconciliationKindIdentity           = "identity"            // 对账恒等式差异
	ReconciliationKindNegativeCommission = "negative_commission" // A 负佣金
	ReconciliationKindDuplicateRounds    = "duplicate_rounds"    // B 重复佣金
	ReconciliationKindMissingLedger      = "missing_ledger"      // C 漏记
	ReconciliationKindAmountRegression   = "amount_regression"   // D 金额回跳
)

// MerchantReconciliationRun 一次扫描轮次。
type MerchantReconciliationRun struct {
	ID string `json:"id" gorm:"primaryKey;size:36"`
	// Trigger 触发来源：scheduled（定时）/ manual（管理员手动）。
	Trigger string `json:"trigger" gorm:"size:16;index;not null"`
	// ScopeMerchantID 为空表示全平台扫描，非空表示只扫该商户。
	ScopeMerchantID string `json:"scopeMerchantId,omitempty" gorm:"size:36;index"`
	Status          string `json:"status" gorm:"size:16;index;not null"`
	// 统计计数（只记数量，明细在 Issue 表）。
	IdentityCount   int64 `json:"identityCount"`
	NegativeCount   int64 `json:"negativeCount"`
	DuplicateCount  int64 `json:"duplicateCount"`
	MissingCount    int64 `json:"missingCount"`
	RegressionCount int64 `json:"regressionCount"`
	TotalCount      int64 `json:"totalCount"`
	// ErrorMessage 扫描整体失败时的错误（单条差异不算失败）。
	ErrorMessage string     `json:"errorMessage,omitempty" gorm:"size:1000"`
	StartedAt    time.Time  `json:"startedAt" gorm:"index"`
	FinishedAt   *time.Time `json:"finishedAt"`
	CreatedAt    time.Time  `json:"createdAt" gorm:"index"`
}

func (r *MerchantReconciliationRun) BeforeCreate(tx *gorm.DB) error { return merchantIDAssign(&r.ID) }

// MerchantReconciliationIssue 单条差异/告警明细。
type MerchantReconciliationIssue struct {
	ID string `json:"id" gorm:"primaryKey;size:36"`
	// RunID 归属轮次；索引用于按轮次翻页查看。
	RunID string `json:"runId" gorm:"size:36;index;not null"`
	// Kind 见 ReconciliationKind* 常量。
	Kind           string `json:"kind" gorm:"size:32;index;not null"`
	BillingOrderID string `json:"billingOrderId,omitempty" gorm:"size:36;index"`
	MerchantID     string `json:"merchantId,omitempty" gorm:"size:36;index"`
	// IssueType 细分类（identity 类为 d2_split_broken / commission_exceeds_cash 等）。
	IssueType string    `json:"issueType,omitempty" gorm:"size:64"`
	Detail    string    `json:"detail,omitempty" gorm:"size:1000"`
	CreatedAt time.Time `json:"createdAt" gorm:"index"`
}

func (i *MerchantReconciliationIssue) BeforeCreate(tx *gorm.DB) error { return merchantIDAssign(&i.ID) }
