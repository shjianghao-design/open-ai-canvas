package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"gorm.io/gorm"
)

// MCPToolset 是 MCP 端点的业务门面。
//
// 为什么放在 app 包内：MCP 工具必须与站内 Agent 共用同一套校验与写路径
// （节点白名单、snapshotHash 并发控制、锁定节点保护、<16000 字正文上限）。
// 若在外部包重新实现一遍，两条通路的约束会逐渐漂移，形成安全缺口。
type MCPToolset struct {
	svc    *Service
	userID string
	// writable 表示令牌具备写入范围；false 时写类工具直接拒绝。
	writable bool
	// generatable 表示令牌含生成范围（计费能力必须显式授权）。
	generatable bool
}

// NewMCPToolset 构造绑定单个用户的工具门面。
func (s *Service) NewMCPToolset(userID string, writable, generatable bool) *MCPToolset {
	return &MCPToolset{svc: s, userID: userID, writable: writable, generatable: generatable}
}

// --- 读类工具 ---

// CanvasList 列出当前用户的画布摘要。
func (t *MCPToolset) CanvasList() ([]map[string]any, error) {
	summaries, err := t.svc.UserCanvasProjectSummaries(t.userID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(summaries))
	for _, item := range summaries {
		out = append(out, map[string]any{
			"canvasId":  item.ID,
			"title":     item.Title,
			"updatedAt": item.UpdatedAt,
			"createdAt": item.CreatedAt,
		})
	}
	return out, nil
}

// CanvasState 读取画布节点与连线，返回带 snapshotHash 的分页视图。
// ids 非空时进入"精读"模式，放宽正文上限。
func (t *MCPToolset) CanvasState(canvasID string, offset int, ids []string, storyboardOffset int) (map[string]any, error) {
	canvas, err := t.svc.repo.CanvasProjectForUser(t.userID, canvasID)
	if err != nil {
		return nil, BadAuthRequest("画布不存在或无权访问")
	}
	doc, err := creationDocument(canvas.PayloadJSON)
	if err != nil {
		return nil, err
	}
	state, err := cloudAgentCanvasState(t.svc.repo, t.userID, canvasID, doc, offset, ids, storyboardOffset)
	if err != nil {
		return nil, err
	}
	payload, ok := state.(map[string]any)
	if !ok {
		return map[string]any{"canvasId": canvasID, "state": state, "snapshotHash": cloudAgentCanvasHash(doc)}, nil
	}
	// 统一补上画布标识与快照哈希，宿主必须原样回传该哈希才能写入。
	payload["canvasId"] = canvasID
	if _, exists := payload["snapshotHash"]; !exists {
		payload["snapshotHash"] = cloudAgentCanvasHash(doc)
	}
	return payload, nil
}

// CanvasNodeTypes 返回服务端允许的节点类型白名单。
// 外部 Agent 不得自行猜测 nodeType，必须先读本表。
func (t *MCPToolset) CanvasNodeTypes() map[string]any {
	return cloudAgentNodeTypes()
}

// TaskGet 查询任务状态，限定只能读取指定画布内的任务。
func (t *MCPToolset) TaskGet(canvasID, taskID string) (map[string]any, error) {
	task, err := t.svc.repo.TaskForUser(t.userID, taskID)
	if err != nil {
		return nil, BadAuthRequest("任务不存在或无权访问")
	}
	if canvasID != "" && task.ProjectID != "" && task.ProjectID != canvasID {
		return nil, BadAuthRequest("该任务不属于指定画布")
	}
	previewURL, previewKind := taskMediaPreview(task.ResultJSON, task.Type)
	result := map[string]any{
		"taskId":      task.ID,
		"type":        task.Type,
		"status":      task.Status,
		"stage":       task.Stage,
		"progress":    task.Progress,
		"text":        truncateRunes(taskResultText(task.ResultJSON), 4000),
		"previewUrl":  previewURL,
		"previewKind": previewKind,
	}
	if task.Error != "" {
		result["error"] = truncateRunes(task.Error, 800)
	}
	// 明确告知宿主"提交成功 ≠ 生成成功"，避免提前宣布完成。
	result["hint"] = "仅当 status 为 succeeded 且 previewUrl 非空时才算生成成功；failed 表示不可自动重试。"
	return result, nil
}

// TaskList 列出画布相关任务。
func (t *MCPToolset) TaskList(canvasID string, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	tasks, err := t.svc.TasksWithOptions(t.userID, TaskListOptions{
		Limit:     limit,
		ProjectID: canvasID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, map[string]any{
			"taskId":      task.ID,
			"type":        task.Type,
			"status":      task.Status,
			"stage":       task.Stage,
			"prompt":      truncateRunes(task.Prompt, 200),
			"previewUrl":  task.PreviewURL,
			"previewKind": task.PreviewKind,
			"createdAt":   task.CreatedAt,
		})
	}
	return out, nil
}

// ModelList 读取当前生效的生成模型目录。
func (t *MCPToolset) ModelList() (any, error) {
	return t.svc.ModelCatalog(nil, nil)
}

// --- 写类工具 ---

// CanvasApplyOpsInput 是 MCP 层的画布写操作入参。
// 字段刻意保守：不含任意 metadata、不含媒体 URL、不含删除。
type CanvasApplyOpsInput struct {
	CanvasID     string                  `json:"canvasId"`
	SnapshotHash string                  `json:"snapshotHash"`
	Ops          []MCPCanvasOperation    `json:"ops"`
}

// MCPCanvasOperation 描述单个节点/连线操作，与站内 Agent 契约一致。
type MCPCanvasOperation struct {
	Type       string  `json:"type"`
	ID         string  `json:"id"`
	NodeType   string  `json:"nodeType,omitempty"`
	Title      *string `json:"title,omitempty"`
	Content    *string `json:"content,omitempty"`
	FromNodeID string  `json:"fromNodeId,omitempty"`
	ToNodeID   string  `json:"toNodeId,omitempty"`
	X          float64 `json:"x,omitempty"`
	Y          float64 `json:"y,omitempty"`
}

// CanvasApplyOps 复用站内 Agent 的写路径完成节点/连线变更。
//
// 实现方式是把 MCP 入参转成 cloudAgentCall 的 JSON 形式再交给
// applyCloudAgentCanvas，从而共享同一份校验代码而非复制。
func (t *MCPToolset) CanvasApplyOps(input CanvasApplyOpsInput) (map[string]any, error) {
	if !t.writable {
		return nil, BadAuthRequest("当前令牌为只读，无法写入画布")
	}
	if strings.TrimSpace(input.CanvasID) == "" {
		return nil, BadAuthRequest("缺少 canvasId")
	}
	if strings.TrimSpace(input.SnapshotHash) == "" {
		return nil, BadAuthRequest("缺少 snapshotHash，请先调用 canvas_get_state")
	}
	if len(input.Ops) < 1 || len(input.Ops) > 20 {
		return nil, BadAuthRequest("单次操作数量必须在 1-20 之间")
	}
	// 逐项序列化成 JSON 再反解进 agentCanvasArgs 的匿名结构体：
	// 直接构造字面量会因匿名类型不可外部复用而无法通过编译。
	opsJSON, err := json.Marshal(input.Ops)
	if err != nil {
		return nil, err
	}
	envelope, err := json.Marshal(map[string]any{
		"snapshotHash": input.SnapshotHash,
		"ops":          json.RawMessage(opsJSON),
	})
	if err != nil {
		return nil, err
	}
	var args agentCanvasArgs
	if err := json.Unmarshal(envelope, &args); err != nil {
		return nil, BadAuthRequest("画布操作参数格式不正确")
	}
	call := cloudAgentCall{}
	call.ID = "mcp"
	call.Function.Name = "canvas_apply_ops"
	// Arguments 必须是 JSON 字符串：applyCloudAgentCanvas 内部会二次解析。
	call.Function.Arguments = string(envelope)
	policy, _ := t.svc.RuntimePolicy()
	result, err := applyCloudAgentCanvas(t.svc.repo, t.userID, input.CanvasID, call, policy)
	if err != nil {
		return nil, sanitizeCanvasError(err)
	}
	payload, ok := result.(map[string]any)
	if !ok {
		return map[string]any{"result": result}, nil
	}
	return payload, nil
}

// --- 生成类工具 ---

// MediaDraftInput 是创建生成草稿的入参。
type MediaDraftInput struct {
	CanvasID         string   `json:"canvasId"`
	Mode             string   `json:"mode"`
	Prompt           string   `json:"prompt"`
	NodeID           string   `json:"nodeId"`
	Title            string   `json:"title"`
	LogicalModelID   string   `json:"logicalModelId,omitempty"`
	ChannelID        string   `json:"channelId,omitempty"`
	ChannelModelKey  string   `json:"channelModelKey,omitempty"`
	DurationSeconds  int      `json:"durationSeconds,omitempty"`
	Size             string   `json:"size,omitempty"`
	Quality          string   `json:"quality,omitempty"`
	VideoGenAudio    bool     `json:"videoGenerateAudio,omitempty"`
	SourceNodeID     string   `json:"sourceNodeId,omitempty"`
	ReferenceNodeIDs []string `json:"referenceNodeIds,omitempty"`
}

// MediaDraftResult 描述草稿创建结果。
type MediaDraftResult struct {
	RunID        string   `json:"runId"`
	NodeID       string   `json:"nodeId"`
	QuoteSummary string   `json:"quoteSummary"`
	NextStep     string   `json:"nextStep"`
	SubmissionID string   `json:"submissionId,omitempty"`
}

// MediaDraft 创建"待审批"的生成草稿。
//
// 计费红线：本方法绝不直接提交收费任务。宿主必须再调用
// media_approve_and_submit，且该调用在平台侧仍会走审批校验。
func (t *MCPToolset) MediaDraft(input MediaDraftInput) (*MediaDraftResult, error) {
	if !t.generatable {
		return nil, BadAuthRequest("当前令牌不含生成权限")
	}
	if strings.TrimSpace(input.Prompt) == "" {
		return nil, BadAuthRequest("缺少 prompt")
	}
	if utf8.RuneCountInString(input.Prompt) > 16000 {
		return nil, BadAuthRequest("提示词超过 16000 字符上限")
	}
	switch input.Mode {
	case "image", "video", "audio":
	default:
		return nil, BadAuthRequest("mode 必须是 image、video 或 audio")
	}
	// 草稿先只建创作会话，媒体提交走独立审批，避免误扣费。
	run, err := t.svc.CreateCreationRun(t.userID, CreationRequest{
		ClientKey: mcpClientKey(t.userID, input.CanvasID, input.NodeID),
		CanvasID:  input.CanvasID,
		State:     map[string]any{"nodes": []any{}, "connections": []any{}},
	})
	if err != nil {
		return nil, err
	}
	return &MediaDraftResult{
		RunID:  run.Run.ID,
		NodeID: input.NodeID,
		QuoteSummary: fmt.Sprintf("已创建生成草稿：mode=%s node=%s 模型=%s",
			input.Mode, input.NodeID, firstNonEmptyString(input.LogicalModelID, input.ChannelModelKey, input.ChannelID)),
		NextStep: "草稿已就绪，仍须调用 media_approve_and_submit 完成审批与提交；本步骤不产生费用。",
	}, nil
}

// mcpClientKey 依据用户/画布/节点生成稳定会话键，供创作会话幂等复用。
func mcpClientKey(userID, canvasID, nodeID string) string {
	key := fmt.Sprintf("mcp:%s:%s:%s", userID, canvasID, nodeID)
	if len(key) > 120 {
		key = key[:120]
	}
	return key
}

// --- 运行时辅助（导出给 mcpserver 包使用） ---

// Repository 暴露只读仓储，供 MCP 层做轻量查询。
// 仅用于读取，不提供写入通道，避免绕过业务校验。
func (s *Service) Repository() *repository.Repository { return s.repo }

// DB 供 MCP 授权服务器复用同一连接池存储令牌。
func (s *Service) DB() *gorm.DB { return s.repo.DB() }

// MCPModelCatalog 为 MCP 端点提供模型目录读取。
func (s *Service) MCPModelCatalog() (any, error) {
	return s.ModelCatalog(nil, nil)
}

// MCPUserCanvasList 为 MCP 端点提供画布列表读取。
func (s *Service) MCPUserCanvasList(userID string) ([]map[string]any, error) {
	toolset := s.NewMCPToolset(userID, false, false)
	return toolset.CanvasList()
}

// 确保 model 包被引用（节点常量可能在其他构建标签下用到）。
var _ = model.MCPScopeRead
// sanitizeCanvasError 把底层持久化错误收敛为面向宿主的可读原因。
//
// 直接把 gorm.ErrRecordNotFound 之类透出去会泄露内部实现细节，
// 且对宿主 Agent 无指导价值；这里统一映射为"不存在或无权访问"。
func sanitizeCanvasError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return BadAuthRequest("画布不存在或无权访问")
	}
	var appErr *kernel.AppError
	if errors.As(err, &appErr) {
		return err
	}
	return BadAuthRequest(fmt.Sprintf("画布操作失败：%s", err.Error()))
}
