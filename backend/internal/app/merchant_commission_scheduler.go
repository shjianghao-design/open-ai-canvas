package app

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"yingce/backend/internal/model"
)

// M5：对账与资损扫描定时调度（M4 挂账项）。
//
// 每轮扫描把结果落库（MerchantReconciliationRun + Issue），管理员在后台
// 查看历史轮次。扫描只读账本，发现问题由人工处理，系统不自动改账。
//
// 频率配置：CANVAS_MERCHANT_RECONCILE_INTERVAL（Go duration，如 30m / 2h），
// 默认 1h；非法值或 <=0 回退默认并打日志，不阻断启动。

const (
	// merchantReconcileIntervalEnv 扫描间隔环境变量名。
	merchantReconcileIntervalEnv = "CANVAS_MERCHANT_RECONCILE_INTERVAL"
	// merchantReconcileDefaultInterval 默认每小时（与 billing_review 既有范式一致）。
	merchantReconcileDefaultInterval = time.Hour
	// merchantReconcileScanLimit 单轮单类扫描上限，防大表全扫。
	merchantReconcileScanLimit = 1000
)

// MerchantReconcileInterval 返回生效的扫描间隔（供测试与证据核验）。
func MerchantReconcileInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv(merchantReconcileIntervalEnv))
	if raw == "" {
		return merchantReconcileDefaultInterval
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		log.Printf("merchant reconcile interval invalid: env=%s value=%q fallback=%s", merchantReconcileIntervalEnv, raw, merchantReconcileDefaultInterval)
		return merchantReconcileDefaultInterval
	}
	return parsed
}

// RunReconciliationScan 执行一轮完整扫描并落库。
// scopeMerchantID 为空表示全平台；trigger 区分 scheduled / manual。
// 返回本轮记录（含统计计数），供调用方记录日志或接口返回。
func (s *Service) RunReconciliationScan(trigger string, scopeMerchantID string) (*model.MerchantReconciliationRun, error) {
	if trigger == "" {
		trigger = "scheduled"
	}
	run := &model.MerchantReconciliationRun{
		Trigger:         trigger,
		ScopeMerchantID: scopeMerchantID,
		Status:          model.ReconciliationRunStatusRunning,
		StartedAt:       time.Now().UTC(),
	}
	if err := s.repo.DB().Create(run).Error; err != nil {
		return nil, err
	}

	issues, scanErr := s.collectReconciliationIssues(scopeMerchantID)
	finished := time.Now().UTC()
	run.FinishedAt = &finished
	if scanErr != nil {
		run.Status = model.ReconciliationRunStatusFailed
		run.ErrorMessage = truncateForColumn(scanErr.Error(), 1000)
		if err := s.repo.DB().Model(run).Updates(map[string]any{
			"status":        run.Status,
			"error_message": run.ErrorMessage,
			"finished_at":   finished,
		}).Error; err != nil {
			return run, err
		}
		return run, scanErr
	}

	// 明细批量写入；单条差异不算失败。
	if len(issues) > 0 {
		for i := range issues {
			issues[i].RunID = run.ID
		}
		if err := s.repo.DB().CreateInBatches(issues, 200).Error; err != nil {
			run.Status = model.ReconciliationRunStatusFailed
			run.ErrorMessage = truncateForColumn(err.Error(), 1000)
			_ = s.repo.DB().Model(run).Updates(map[string]any{
				"status":        run.Status,
				"error_message": run.ErrorMessage,
				"finished_at":   finished,
			}).Error
			return run, err
		}
	}

	for i := range issues {
		switch issues[i].Kind {
		case model.ReconciliationKindIdentity:
			run.IdentityCount++
		case model.ReconciliationKindNegativeCommission:
			run.NegativeCount++
		case model.ReconciliationKindDuplicateRounds:
			run.DuplicateCount++
		case model.ReconciliationKindMissingLedger:
			run.MissingCount++
		case model.ReconciliationKindAmountRegression:
			run.RegressionCount++
		}
	}
	run.TotalCount = int64(len(issues))
	run.Status = model.ReconciliationRunStatusDone
	if err := s.repo.DB().Model(run).Updates(map[string]any{
		"status":           run.Status,
		"identity_count":   run.IdentityCount,
		"negative_count":   run.NegativeCount,
		"duplicate_count":  run.DuplicateCount,
		"missing_count":    run.MissingCount,
		"regression_count": run.RegressionCount,
		"total_count":      run.TotalCount,
		"finished_at":      finished,
	}).Error; err != nil {
		return run, err
	}
	return run, nil
}

// collectReconciliationIssues 汇总一轮扫描的全部差异（恒等式 + 四类资损）。
func (s *Service) collectReconciliationIssues(scopeMerchantID string) ([]model.MerchantReconciliationIssue, error) {
	var out []model.MerchantReconciliationIssue

	identity, err := s.RunReconciliation(scopeMerchantID, merchantReconcileScanLimit)
	if err != nil {
		return nil, err
	}
	for _, item := range identity {
		out = append(out, model.MerchantReconciliationIssue{
			Kind:           model.ReconciliationKindIdentity,
			BillingOrderID: item.BillingOrderID,
			MerchantID:     scopeMerchantID,
			IssueType:      item.IssueType,
			Detail:         truncateForColumn(item.Detail, 1000),
		})
	}

	alerts, err := s.RunLossDetection(scopeMerchantID, merchantReconcileScanLimit)
	if err != nil {
		return nil, err
	}
	appendIDs := func(kind string, ids []string) {
		for _, id := range ids {
			out = append(out, model.MerchantReconciliationIssue{
				Kind:           kind,
				BillingOrderID: id,
				MerchantID:     scopeMerchantID,
			})
		}
	}
	appendIDs(model.ReconciliationKindNegativeCommission, alerts.NegativeCommission)
	appendIDs(model.ReconciliationKindDuplicateRounds, alerts.DuplicateRounds)
	appendIDs(model.ReconciliationKindMissingLedger, alerts.MissingLedger)
	appendIDs(model.ReconciliationKindAmountRegression, alerts.AmountRegression)
	return out, nil
}

// startMerchantReconciliation 注册定时扫描（由 taskWorkerCoordinator.start 调用）。
func (s *Service) startMerchantReconciliation(ctx context.Context) {
	interval := MerchantReconcileInterval()
	scan := func() {
		if s.IsDraining() {
			return
		}
		run, err := s.RunReconciliationScan("scheduled", "")
		if err != nil {
			log.Printf("merchant reconcile scan failed: %v", err)
			return
		}
		if run.TotalCount > 0 {
			log.Printf("merchant reconcile scan issues run=%s total=%d identity=%d negative=%d duplicate=%d missing=%d regression=%d",
				run.ID, run.TotalCount, run.IdentityCount, run.NegativeCount, run.DuplicateCount, run.MissingCount, run.RegressionCount)
		}
	}
	s.runWorkerLoop(func(ctx context.Context) {
		scan()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				scan()
			}
		}
	})
}

// ReconciliationRunPage 扫描轮次分页结果。
type ReconciliationRunPage struct {
	Items []model.MerchantReconciliationRun `json:"items"`
	Total int64                             `json:"total"`
	Page  int                               `json:"page"`
	Limit int                               `json:"limit"`
}

// ReconciliationIssuePage 差异明细分页结果。
type ReconciliationIssuePage struct {
	Items []model.MerchantReconciliationIssue `json:"items"`
	Total int64                               `json:"total"`
	Page  int                                 `json:"page"`
	Limit int                                 `json:"limit"`
}

// AdminReconciliationRuns 平台查看扫描轮次历史（倒序）。
func (s *Service) AdminReconciliationRuns(actor *model.User, page int, limit int) (*ReconciliationRunPage, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	page, limit = normalizeAdminPage(page, limit)
	db := s.repo.DB().Model(&model.MerchantReconciliationRun{})
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, err
	}
	var items []model.MerchantReconciliationRun
	if err := db.Order("started_at DESC").Limit(limit).Offset((page - 1) * limit).Find(&items).Error; err != nil {
		return nil, err
	}
	return &ReconciliationRunPage{Items: items, Total: total, Page: page, Limit: limit}, nil
}

// AdminReconciliationIssues 平台查看某轮扫描的差异明细。
func (s *Service) AdminReconciliationIssues(actor *model.User, runID string, page int, limit int) (*ReconciliationIssuePage, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	if runID == "" {
		return nil, fmt.Errorf("缺少扫描轮次 ID")
	}
	page, limit = normalizeAdminPage(page, limit)
	db := s.repo.DB().Model(&model.MerchantReconciliationIssue{}).Where("run_id = ?", runID)
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, err
	}
	var items []model.MerchantReconciliationIssue
	if err := db.Order("kind ASC, created_at ASC").Limit(limit).Offset((page - 1) * limit).Find(&items).Error; err != nil {
		return nil, err
	}
	return &ReconciliationIssuePage{Items: items, Total: total, Page: page, Limit: limit}, nil
}

// AdminTriggerReconciliation 管理员手动触发一轮扫描（与定时任务同实现）。
// 手动触发同样落库并写审计，便于追溯「谁在什么时候跑了一次对账」。
func (s *Service) AdminTriggerReconciliation(actor *model.User, scopeMerchantID string) (*model.MerchantReconciliationRun, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	run, err := s.RunReconciliationScan("manual", scopeMerchantID)
	if err != nil {
		return nil, err
	}
	if auditErr := s.appendAdminAudit(actor, "merchant.reconciliation.run", "merchant_reconciliation_run", run.ID,
		"手动触发对账扫描", map[string]any{"scopeMerchantId": scopeMerchantID, "total": run.TotalCount}); auditErr != nil {
		return run, auditErr
	}
	return run, nil
}

// truncateForColumn 按字节截断到列宽（UTF-8 安全：退到合法边界）。
func truncateForColumn(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !isUTF8StartByte(value[cut]) {
		cut--
	}
	return value[:cut]
}

func isUTF8StartByte(b byte) bool { return b&0xC0 != 0x80 }
