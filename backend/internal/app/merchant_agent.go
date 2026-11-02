package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// 代理商体系：申请 → 审核 → 下发子域名 → 客户归属 → 赚差价。
//
// 盈利模型（用户确认）：平台给代理设「供货价」，代理以 VIP4 八五折对外卖，
// 差价即代理利润。所以审核通过时只确定档位（VIP4 / 8500 bps），
// 供货价留空由运营后续在商户详情里配（用户明确要求审核时留空）。

// AgentVIPLevel 代理商统一档位（一期只设一档普通代理 = 八五折）。
const AgentVIPLevel = 4

// AgentVIPBps 代理商折扣率：8500 = 八五折（相对商户标准售价）。
const AgentVIPBps int64 = 8500

var (
	ErrAgentApplicationNeedsLogin = Unauthorized("请先登录")
	ErrAgentApplicationExists     = NewAppError(409, "你已有一条待审核的代理申请，请等待审核结果")
	ErrAgentAlreadyApproved       = NewAppError(409, "你已经是代理商，无需重复申请")
	ErrAgentApplicationClosed     = NewAppError(409, "该申请已处理，不能重复操作")
	ErrAgentApplicationNotFound   = NotFound("代理申请不存在")
	ErrAgentReviewNoteRequired    = NewAppError(400, "拒绝时必须填写原因")
	ErrAgentSubdomainRequired     = NewAppError(400, "请填写想要的子域名")
	ErrAgentMerchantCreateFailed  = errors.New("创建代理商户失败")
)

// MerchantApplicationInput 申请表单输入。
type MerchantApplicationInput struct {
	ApplicantName      string `json:"applicantName"`
	ContactPhone       string `json:"contactPhone"`
	ContactEmail       string `json:"contactEmail"`
	Company            string `json:"company"`
	Reason             string `json:"reason"`
	RequestedSubdomain string `json:"requestedSubdomain"`
}

// MerchantApplicationView 申请单 + 前端需要的派生信息。
type MerchantApplicationView struct {
	Application *model.MerchantApplication `json:"application"`
	// CanApply 当前用户是否还能提交新申请（false 时 Reason 说明原因）。
	CanApply bool   `json:"canApply"`
	Reason   string `json:"reason,omitempty"`
	// AgentMerchant 已是代理时返回其商户信息。
	AgentMerchant *model.Merchant `json:"agentMerchant,omitempty"`
	// Subdomain 已是代理时返回其子域名。
	Subdomain *AgentSubdomainView `json:"subdomain,omitempty"`
	// SuggestedSubdomain 未申请时给个占位建议。
	SuggestedSubdomain string `json:"suggestedSubdomain,omitempty"`
}

// MerchantAgentStatus 用户侧查询自己的代理状态。
func (s *Service) MerchantAgentStatus(ctx context.Context, actor *model.User, baseDomain string) (*MerchantApplicationView, error) {
	if actor == nil {
		return nil, ErrAgentApplicationNeedsLogin
	}
	view := &MerchantApplicationView{}

	agent, err := s.repo.AgentMerchantByUser(actor.ID)
	if err != nil {
		return nil, err
	}
	if agent != nil {
		view.AgentMerchant = agent
		sub, err := s.AgentSubdomainOf(agent.ID, baseDomain)
		if err != nil {
			return nil, err
		}
		view.Subdomain = sub
		view.CanApply = false
		view.Reason = "你已经是代理商"
		latest, err := s.repo.LatestMerchantApplicationByUser(actor.ID)
		if err != nil {
			return nil, err
		}
		view.Application = latest
		return view, nil
	}

	latest, err := s.repo.LatestMerchantApplicationByUser(actor.ID)
	if err != nil {
		return nil, err
	}
	view.Application = latest
	switch {
	case latest == nil:
		view.CanApply = true
		view.SuggestedSubdomain = SuggestSubdomain(actor.Username)
	case latest.Status == model.MerchantApplicationPending:
		view.CanApply = false
		view.Reason = "申请审核中，请耐心等待"
	case latest.Status == model.MerchantApplicationRejected:
		view.CanApply = true
		view.SuggestedSubdomain = SuggestSubdomain(actor.Username)
	case latest.Status == model.MerchantApplicationWithdrawn:
		view.CanApply = true
		view.SuggestedSubdomain = SuggestSubdomain(actor.Username)
	default:
		view.CanApply = true
		view.SuggestedSubdomain = SuggestSubdomain(actor.Username)
	}
	return view, nil
}

// SubmitMerchantApplication 提交代理申请。
//
// 校验顺序：登录 → 是否已是代理 → 子域名格式/保留词/占用 → 是否已有 pending。
// 子域名先校验再落库，避免占着 pending 名额却填了个不可用的域名。
func (s *Service) SubmitMerchantApplication(ctx context.Context, actor *model.User, in MerchantApplicationInput, baseDomain string) (*model.MerchantApplication, error) {
	if actor == nil {
		return nil, ErrAgentApplicationNeedsLogin
	}
	agent, err := s.repo.AgentMerchantByUser(actor.ID)
	if err != nil {
		return nil, err
	}
	if agent != nil {
		return nil, ErrAgentAlreadyApproved
	}

	sub := NormalizeSubdomain(in.RequestedSubdomain)
	if sub == "" {
		return nil, ErrAgentSubdomainRequired
	}
	if err := s.CheckSubdomain(sub, baseDomain); err != nil {
		return nil, mapSubdomainError(err)
	}

	name := strings.TrimSpace(in.ApplicantName)
	if name == "" {
		name = actor.DisplayName
	}
	if name == "" {
		name = actor.Username
	}
	email := strings.TrimSpace(in.ContactEmail)
	if email == "" {
		email = actor.Email
	}

	app := &model.MerchantApplication{
		UserID:             actor.ID,
		Status:             model.MerchantApplicationPending,
		ApplicantName:      name,
		ContactPhone:       strings.TrimSpace(in.ContactPhone),
		ContactEmail:       email,
		Company:            strings.TrimSpace(in.Company),
		Reason:             strings.TrimSpace(in.Reason),
		RequestedSubdomain: sub,
	}
	if err := s.repo.CreateMerchantApplication(app); err != nil {
		if errors.Is(err, repository.ErrMerchantApplicationPending) {
			return nil, ErrAgentApplicationExists
		}
		return nil, err
	}
	return app, nil
}

// WithdrawMerchantApplication 申请人撤回自己的待审申请。
func (s *Service) WithdrawMerchantApplication(ctx context.Context, actor *model.User, id string) error {
	if actor == nil {
		return ErrAgentApplicationNeedsLogin
	}
	app, err := s.repo.MerchantApplication(id)
	if err != nil {
		if errors.Is(err, repository.ErrMerchantApplicationNotFound) {
			return ErrAgentApplicationNotFound
		}
		return err
	}
	if app.UserID != actor.ID {
		// 不暴露「这条申请属于别人」，统一按不存在处理。
		return ErrAgentApplicationNotFound
	}
	if err := s.repo.WithdrawMerchantApplication(id, actor.ID); err != nil {
		if errors.Is(err, repository.ErrMerchantApplicationNotOpen) {
			return ErrAgentApplicationClosed
		}
		return err
	}
	return nil
}

// ApproveMerchantApplicationInput 审核通过输入。
type ApproveMerchantApplicationInput struct {
	// Subdomain 实际下发的子域名；为空则沿用申请人填写的。
	Subdomain string `json:"subdomain"`
	// ReviewNote 审核备注。
	ReviewNote string `json:"reviewNote"`
}

// ApproveMerchantApplication 平台管理员审核通过。
//
// 步骤：
//  1. 校验管理员身份与申请状态；
//  2. 校验子域名（可改用运营指定的）；
//  3. 事务内建商户 + 成员 + 回填申请单；
//  4. 事务外登记站点（唯一索引冲突要能单独回滚，不牵连商户创建）；
//  5. 写站内信 + 发邮件通知。
//
// 第 4 步失败不会回滚第 3 步：商户已建但站点没建成，运营可在商户详情里补登，
// 比「整个审核失败、申请人白等」更可接受。此时申请单 granted_subdomain 留空，
// 前端会显示「子域名待配置」。
func (s *Service) ApproveMerchantApplication(ctx context.Context, actor *model.User, id string, in ApproveMerchantApplicationInput, baseDomain string) (*model.MerchantApplication, error) {
	if err := s.RequireAdmin(actor); err != nil {
		return nil, err
	}
	app, err := s.repo.MerchantApplication(id)
	if err != nil {
		if errors.Is(err, repository.ErrMerchantApplicationNotFound) {
			return nil, ErrAgentApplicationNotFound
		}
		return nil, err
	}
	if app.Status != model.MerchantApplicationPending {
		return nil, ErrAgentApplicationClosed
	}

	sub := NormalizeSubdomain(in.Subdomain)
	if sub == "" {
		sub = app.RequestedSubdomain
	}
	if err := s.CheckSubdomain(sub, baseDomain); err != nil {
		return nil, mapSubdomainError(err)
	}

	app.ReviewNote = strings.TrimSpace(in.ReviewNote)
	app.GrantedVIPLevel = AgentVIPLevel
	app.GrantedVIPBps = AgentVIPBps

	merchant := &model.Merchant{
		Name:     app.ApplicantName,
		Slug:     s.uniqueAgentSlug(sub),
		Kind:     model.MerchantKindResident,
		Status:   model.MerchantStatusActive,
		IsAgent:  true,
		Note:     fmt.Sprintf("代理商申请 %s 审核通过", app.ID),
		// 平台抽成：代理商走差价模式，平台不再从代理的订单里抽成（抽成会让
		// 代理利润被二次切分，与「赚差价」的约定冲突）。供货价才是平台收入来源。
		CommissionBps: 0,
	}
	if err := s.repo.ApproveMerchantApplication(app, merchant, actor.ID); err != nil {
		if errors.Is(err, repository.ErrMerchantApplicationNotOpen) {
			return nil, ErrAgentApplicationClosed
		}
		if errors.Is(err, repository.ErrMerchantSlugTaken) {
			return nil, NewAppError(409, "代理商户标识冲突，请重试")
		}
		return nil, err
	}

	// 站点登记（失败不回滚商户，见函数注释）。
	if site, err := s.EnsureAgentSite(merchant.ID, sub, baseDomain); err == nil && site != nil {
		_ = s.repo.SetApplicationGrantedSubdomain(app.ID, sub)
		app.GrantedSubdomain = sub
	}

	app.MerchantID = merchant.ID
	app.Status = model.MerchantApplicationApproved
	app.ReviewedBy = actor.ID

	s.notifyAgentApproved(ctx, app, merchant, baseDomain)
	return app, nil
}

// RejectMerchantApplication 平台管理员审核拒绝（必须写原因）。
func (s *Service) RejectMerchantApplication(ctx context.Context, actor *model.User, id string, note string) error {
	if err := s.RequireAdmin(actor); err != nil {
		return err
	}
	note = strings.TrimSpace(note)
	if note == "" {
		return ErrAgentReviewNoteRequired
	}
	app, err := s.repo.MerchantApplication(id)
	if err != nil {
		if errors.Is(err, repository.ErrMerchantApplicationNotFound) {
			return ErrAgentApplicationNotFound
		}
		return err
	}
	if err := s.repo.RejectMerchantApplication(id, note, actor.ID); err != nil {
		if errors.Is(err, repository.ErrMerchantApplicationNotOpen) {
			return ErrAgentApplicationClosed
		}
		return err
	}
	app.Status = model.MerchantApplicationRejected
	app.ReviewNote = note
	s.notifyAgentRejected(ctx, app)
	return nil
}

// MerchantApplicationPage 平台管理员申请单分页。
func (s *Service) MerchantApplicationPage(actor *model.User, status string, page int, limit int) ([]model.MerchantApplication, int64, error) {
	if err := s.RequireAdmin(actor); err != nil {
		return nil, 0, err
	}
	return s.repo.MerchantApplicationPage(status, page, limit)
}

// uniqueAgentSlug 生成代理商户 slug。
//
// slug 有全局唯一索引，而子域名可能刚被别人抢注（并发审核），
// 因此撞了就加数字后缀重试，最多 20 次；仍失败则退回随机后缀，保证一定成功。
func (s *Service) uniqueAgentSlug(sub string) string {
	base := "agent-" + sub
	if len(base) > 60 {
		base = base[:60]
	}
	for i := 0; i < 20; i++ {
		candidate := base
		if i > 0 {
			candidate = fmt.Sprintf("%s-%d", base, i+1)
		}
		if _, err := s.repo.MerchantBySlug(candidate); err != nil {
			if errors.Is(err, repository.ErrMerchantNotFound) {
				return candidate
			}
			return candidate
		}
	}
	return fmt.Sprintf("%s-%d", base[:min(len(base), 50)], time.Now().UnixNano()%100000)
}

// mapSubdomainError 把子域名规则错误翻译成带 HTTP 语义的业务错误。
func mapSubdomainError(err error) error {
	switch {
	case errors.Is(err, ErrSubdomainInvalidFormat):
		return NewAppError(400, err.Error())
	case errors.Is(err, ErrSubdomainReservedWord):
		return NewAppError(400, err.Error())
	case errors.Is(err, ErrSubdomainAlreadyUsed):
		return NewAppError(409, err.Error())
	case errors.Is(err, ErrSubdomainSameAsBase):
		return NewAppError(400, err.Error())
	default:
		return err
	}
}
