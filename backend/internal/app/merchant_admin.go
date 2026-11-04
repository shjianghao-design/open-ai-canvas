package app

import (
	"errors"
	"strings"
	"time"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// 商户管理服务（M2 最小集）：平台管理员 CRUD、站点登记、客户视图、转属。

type CreateMerchantRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
	Note string `json:"note,omitempty"`
}

type MerchantPageResult struct {
	Items []model.Merchant `json:"items"`
	Total int64            `json:"total"`
	Page  int              `json:"page"`
	Limit int              `json:"limit"`
}

func normalizeMerchantSlug(slug string) (string, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if len(slug) < 2 || len(slug) > 60 {
		return "", BadAuthRequest("商户标识长度须为 2-60 个字符")
	}
	for _, r := range slug {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return "", BadAuthRequest("商户标识仅允许小写字母、数字和中划线")
		}
	}
	return slug, nil
}

func (s *Service) AdminCreateMerchant(actor *model.User, req CreateMerchantRequest) (*model.Merchant, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 120 {
		return nil, BadAuthRequest("商户名称必填且不超过 120 字")
	}
	slug, err := normalizeMerchantSlug(req.Slug)
	if err != nil {
		return nil, err
	}
	if strings.ToLower(strings.TrimSpace(req.Slug)) == repository.PlatformSelfMerchantSlug {
		return nil, BadAuthRequest("该标识为平台自营保留")
	}
	merchant := &model.Merchant{
		ID:     kernel.NewID(),
		Name:   name,
		Slug:   slug,
		Kind:   model.MerchantKindResident,
		Status: model.MerchantStatusActive,
		Note:   strings.TrimSpace(req.Note),
	}
	if err := s.repo.CreateMerchant(merchant); err != nil {
		return nil, err
	}
	if err := s.appendAdminAudit(actor, "merchant.create", "merchant", merchant.ID, "创建入驻商户", map[string]any{"name": name, "slug": slug}); err != nil {
		return nil, err
	}
	return merchant, nil
}

func (s *Service) AdminMerchantPage(actor *model.User, page int, limit int, name string) (*MerchantPageResult, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	items, total, err := s.repo.MerchantPage(page, limit, name)
	if err != nil {
		return nil, err
	}
	return &MerchantPageResult{Items: items, Total: total, Page: page, Limit: limit}, nil
}

func (s *Service) AdminMerchantDetail(actor *model.User, merchantID string) (*model.Merchant, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	return s.repo.Merchant(merchantID)
}

func (s *Service) AdminSetMerchantStatus(actor *model.User, merchantID string, status string) error {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return err
	}
	merchant, err := s.repo.Merchant(merchantID)
	if err != nil {
		return err
	}
	if merchant.Kind == model.MerchantKindPlatformSelf {
		return BadAuthRequest("平台自营商户不能停用")
	}
	var target model.MerchantStatus
	switch status {
	case "active":
		target = model.MerchantStatusActive
	case "disabled":
		target = model.MerchantStatusDisabled
	default:
		return BadAuthRequest("状态仅允许 active/disabled")
	}
	if err := s.repo.UpdateMerchantStatus(merchantID, target); err != nil {
		return err
	}
	return s.appendAdminAudit(actor, "merchant.status", "merchant", merchantID, "变更商户状态", map[string]any{"status": status})
}

type RegisterSiteRequest struct {
	MerchantID string `json:"merchantId"`
	Domain     string `json:"domain"`
	// Kind 站点类型，默认 custom（管理员代登记的都是商户真实域名）。
	// 显式传 subdomain 时按平台自有域处理、不占自有域名配额。
	Kind string `json:"kind"`
	// Note 管理员代登记时的说明（可选）。审核理由另走审核接口。
	Note string `json:"note"`
}

func (s *Service) AdminRegisterSite(actor *model.User, req RegisterSiteRequest) (*model.MerchantSite, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	if _, err := s.repo.Merchant(req.MerchantID); err != nil {
		return nil, err
	}
	domain := NormalizeSiteHost(req.Domain)
	if domain == "" || !strings.Contains(domain, ".") {
		return nil, BadAuthRequest("请提供有效域名")
	}
	kind := model.MerchantSiteKind(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = model.MerchantSiteKindCustom
	}
	if !kind.IsValid() {
		return nil, BadAuthRequest("站点类型仅允许 subdomain/custom")
	}
	// 配额与商户自助申请同口径：管理员代登记不能成为绕过 1 个上限的口子。
	if kind == model.MerchantSiteKindCustom {
		if err := s.adminRegisterSiteQuotaCheck(req.MerchantID); err != nil {
			return nil, err
		}
	}
	site := &model.MerchantSite{
		ID:            kernel.NewID(),
		MerchantID:    req.MerchantID,
		Domain:        domain,
		Kind:          kind,
		Status:        model.MerchantSitePending,
		ApplicantNote: truncateRunes(strings.TrimSpace(req.Note), 500),
	}
	if kind == model.MerchantSiteKindCustom {
		now := time.Now()
		site.RequestedAt = &now
	}
	// 自有域名走事务内配额复核（防并发），子域名走普通插入（无配额）。
	var err error
	if kind == model.MerchantSiteKindCustom {
		err = s.repo.CreateCustomMerchantSite(site)
	} else {
		err = s.repo.CreateMerchantSite(site)
	}
	if err != nil {
		if errors.Is(err, repository.ErrMerchantSiteQuotaExceeded) {
			return nil, ErrCustomDomainQuota
		}
		return nil, err
	}
	if err := s.appendAdminAudit(actor, "merchant.site.register", "merchant_site", site.ID, "登记站点域名", map[string]any{
		"domain": domain, "merchantId": req.MerchantID, "kind": string(kind),
	}); err != nil {
		return nil, err
	}
	return site, nil
}

type ReassignCustomerRequest struct {
	UserID          string `json:"userId"`
	ToMerchantID    string `json:"toMerchantId"`
	Reason          string `json:"reason"`
	ExpectedVersion int64  `json:"expectedVersion"`
}

func (s *Service) AdminReassignCustomer(actor *model.User, req ReassignCustomerRequest) (*model.UserMerchantAssignment, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Reason) == "" {
		return nil, BadAuthRequest("请填写转属原因")
	}
	assignment, err := s.repo.ReassignUser(req.UserID, req.ToMerchantID, actor.ID, strings.TrimSpace(req.Reason), req.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	if err := s.appendAdminAudit(actor, "merchant.reassign", "user", req.UserID, "客户商户转属", map[string]any{
		"toMerchantId": req.ToMerchantID, "reason": strings.TrimSpace(req.Reason), "expectedVersion": req.ExpectedVersion,
	}); err != nil {
		return nil, err
	}
	return assignment, nil
}

type CustomerPageResult struct {
	Items []model.UserMerchantAssignment `json:"items"`
	Total int64                          `json:"total"`
	Page  int                            `json:"page"`
	Limit int                            `json:"limit"`
}

// AdminMerchantCustomers 平台管理员查看商户客户归属列表。
func (s *Service) AdminMerchantCustomers(actor *model.User, merchantID string, page int, limit int) (*CustomerPageResult, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	if _, err := s.repo.Merchant(merchantID); err != nil {
		return nil, err
	}
	items, total, err := s.repo.MerchantCustomers(merchantID, page, limit)
	if err != nil {
		return nil, err
	}
	return &CustomerPageResult{Items: items, Total: total, Page: page, Limit: limit}, nil
}

// AdminAssignmentHistory 转属审计分页。
func (s *Service) AdminAssignmentHistory(actor *model.User, userID string, page int, limit int) ([]model.MerchantAssignmentHistory, int64, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, 0, err
	}
	return s.repo.MerchantAssignmentHistoryPage(userID, page, limit)
}

// AdminSites 商户站点列表。
func (s *Service) AdminSites(actor *model.User, merchantID string) ([]model.MerchantSite, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	return s.repo.MerchantSites(merchantID)
}

// AdminMembers 商户成员列表。
func (s *Service) AdminMembers(actor *model.User, merchantID string) ([]model.MerchantMember, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	return s.repo.MerchantMembers(merchantID)
}
