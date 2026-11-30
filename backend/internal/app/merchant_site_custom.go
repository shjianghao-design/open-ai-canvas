package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// 商户自有域名申请与人工审核（M5 追加项）。
//
// 三条已拍板的业务口径（不得自行放宽）：
//  1. 审核方式 = 管理员人工确认后放行，一期不做 DNS 自动验证；
//  2. 配额 = 每商户 1 个自有域名（未停用记录）；
//  3. 归属商户一律取自请求上下文（Host 解析 + 成员身份），不接受客户端传 merchantId。
//
// 与子域名的边界：`Kind=subdomain` 是平台自有域，由通配符证书承载、创建即生效，
// 不占自有域名配额、不进审核队列；`Kind=custom` 必须经本文件的申请/审核链路。

var (
	ErrCustomDomainQuota         = BadAuthRequest("每个商户最多绑定 1 个自有域名，如需更换请先解绑")
	ErrCustomDomainFormat        = BadAuthRequest("请填写有效域名，例如 shop.example.com（不含 http:// 与路径）")
	ErrCustomDomainPlatformOwned = BadAuthRequest("平台子域名请用子域名设置，不走自有域名申请")
	ErrCustomDomainTaken         = BadAuthRequest("该域名已被占用")
	ErrCustomDomainAlreadyMine   = BadAuthRequest("已申请过该域名")
	ErrCustomDomainReviewNote    = BadAuthRequest("通过或驳回时必须填写审核理由")
	ErrCustomSiteStatusInvalid   = BadAuthRequest("站点状态仅允许 pending/verified/disabled")
	ErrCustomSiteNotCancelable   = BadAuthRequest("该站点当前状态不支持撤销，请联系平台管理员")
	// ErrCustomSiteNotFound 「不存在」与「不属于本商户」共用：避免通过错误
	// 差异探测他人是否登记了某个站点 ID。
	ErrCustomSiteNotFound = Forbidden("站点不存在或不属于当前商户")
)

// verifyTokenBytes 验证令牌随机字节数（32 位 hex = 16 字节）。
const verifyTokenBytes = 16

// MerchantSiteView 商户侧站点视图。
//
// 有意不返回 MerchantID：商户侧只可能是自己的记录，回传 ID 没有用途，
// 少一个字段就少一处被前端误用的可能。
type MerchantSiteView struct {
	ID            string     `json:"id"`
	Kind          string     `json:"kind"`
	Domain        string     `json:"domain"`
	Status        string     `json:"status"`
	VerifyToken   string     `json:"verifyToken,omitempty"`
	CNAMETarget   string     `json:"cnameTarget,omitempty"`
	ApplicantNote string     `json:"applicantNote,omitempty"`
	ReviewNote    string     `json:"reviewNote,omitempty"`
	RequestedAt   *time.Time `json:"requestedAt,omitempty"`
	VerifiedAt    *time.Time `json:"verifiedAt,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
}

// CustomDomainSubmitResult 申请提交结果：含 CNAME 指引，供商户配置 DNS。
type CustomDomainSubmitResult struct {
	Site        MerchantSiteView `json:"site"`
	CNAMETarget string           `json:"cnameTarget"`
	VerifyToken string           `json:"verifyToken"`
	// CertStatus 如实告知证书未签发：证书与 CF 路由由运维平台侧处理，
	// 系统不假装已签发（见指令文档 4.4 节）。
	CertStatus string `json:"certStatus"`
}

// MerchantSitesSelf 本商户全部站点（子域名 + 自有域名）。数据范围锁死在入参 merchantID。
func (s *Service) MerchantSitesSelf(actor *model.User, merchantID string, cnameTarget string) ([]MerchantSiteView, error) {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return nil, err
	}
	sites, err := s.repo.MerchantSites(merchantID)
	if err != nil {
		return nil, err
	}
	out := make([]MerchantSiteView, 0, len(sites))
	for _, site := range sites {
		out = append(out, s.toMerchantSiteView(site, cnameTarget))
	}
	return out, nil
}

// MerchantSubmitCustomDomain 商户提交自有域名申请。
//
// 校验链顺序固定（错误可读且不泄露他人信息）：
//  1. 归一化 + 格式校验；
//  2. 平台自有域拦截；
//  3. 全局唯一（他人占用 / 本商户重复，两种情况文案不同，但都不透露对方身份）；
//  4. 配额 1 个（未停用记录）——仓储层事务内二次校验，防并发绕过；
//  5. 建记录 + 令牌（同一事务）。
func (s *Service) MerchantSubmitCustomDomain(actor *model.User, merchantID string, domain string, applicantNote string, baseDomain string) (*CustomDomainSubmitResult, error) {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return nil, err
	}
	target := s.normalizeCustomDomain(domain)
	// 1. 格式
	if !isValidCustomDomain(target) {
		return nil, ErrCustomDomainFormat
	}
	// 2. 平台自有域
	if isPlatformOwnedCustomDomain(target, baseDomain) {
		return nil, ErrCustomDomainPlatformOwned
	}
	// 3. 全局唯一
	existing, err := s.repo.MerchantSiteByDomain(target)
	if err == nil {
		if existing.MerchantID == merchantID {
			return nil, ErrCustomDomainAlreadyMine
		}
		return nil, ErrCustomDomainTaken
	}
	if !errors.Is(err, repository.ErrMerchantSiteNotFound) {
		return nil, err
	}
	// 4 + 5. 配额与插入同事务（仓储层内完成，并发下只会有 1 条成功）
	token, err := newVerifyToken()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	site := &model.MerchantSite{
		ID:            newID(),
		MerchantID:    merchantID,
		Domain:        target,
		Kind:          model.MerchantSiteKindCustom,
		Status:        model.MerchantSitePending,
		VerifyToken:   token,
		ApplicantNote: truncateRunes(strings.TrimSpace(applicantNote), 500),
		RequestedAt:   &now,
	}
	if err := s.repo.CreateCustomMerchantSite(site); err != nil {
		switch {
		case errors.Is(err, repository.ErrMerchantSiteQuotaExceeded):
			return nil, ErrCustomDomainQuota
		case errors.Is(err, repository.ErrMerchantSiteDomainTaken):
			return nil, ErrCustomDomainTaken
		default:
			return nil, err
		}
	}
	if err := s.appendMerchantAudit(actor, merchantID, "merchant.site.apply", site.ID, "提交自有域名申请", map[string]any{
		"domain": target, "kind": string(model.MerchantSiteKindCustom),
	}); err != nil {
		return nil, err
	}
	return &CustomDomainSubmitResult{
		Site:        s.toMerchantSiteView(*site, baseDomain),
		CNAMETarget: baseDomain,
		VerifyToken: token,
		CertStatus:  "pending_ops",
	}, nil
}

// MerchantCancelSite 商户撤销自有域名申请。
//
// 只允许撤销 pending（置 disabled，保留可追溯，不物理删除：删掉后同一域名
// 可被他人抢注，且审核轨迹会断）。verified 的解绑必须走管理员（本期明确不做
// 商户自助解绑），这里返回可读错误而不是静默成功。
func (s *Service) MerchantCancelSite(actor *model.User, merchantID string, siteID string) error {
	if _, err := s.RequireMerchantAdmin(actor, merchantID); err != nil {
		return err
	}
	site, err := s.repo.MerchantSiteByID(siteID)
	if err != nil {
		// 不存在与不属于本商户同一出口，不泄露他人站点存在性。
		return ErrCustomSiteNotFound
	}
	if site.MerchantID != merchantID {
		return ErrCustomSiteNotFound
	}
	if site.Status != model.MerchantSitePending {
		return ErrCustomSiteNotCancelable
	}
	if err := s.repo.CancelOwnMerchantSite(merchantID, siteID); err != nil {
		if errors.Is(err, repository.ErrMerchantSiteNotOwned) {
			// 并发下被管理员先一步审核通过，统一成状态不可撤销。
			return ErrCustomSiteNotCancelable
		}
		return err
	}
	return s.appendMerchantAudit(actor, merchantID, "merchant.site.cancel", siteID, "撤销自有域名申请", map[string]any{
		"domain": site.Domain,
	})
}

// AdminMerchantSiteQueue 平台侧跨商户站点审核队列。
func (s *Service) AdminMerchantSiteQueue(actor *model.User, kind string, status string, keyword string, page int, limit int) ([]repository.MerchantSiteQueueRow, int64, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, 0, err
	}
	if kind != "" && !model.MerchantSiteKind(kind).IsValid() {
		return nil, 0, BadAuthRequest("站点类型仅允许 subdomain/custom")
	}
	if status != "" {
		switch model.MerchantSiteStatus(status) {
		case model.MerchantSitePending, model.MerchantSiteVerified, model.MerchantSiteDisabled:
		default:
			return nil, 0, ErrCustomSiteStatusInvalid
		}
	}
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	return s.repo.MerchantSiteQueue(kind, status, strings.TrimSpace(keyword), page, limit)
}

// AdminReviewSite 管理员审核站点（通过/驳回/停用），理由必填。
//
// 与 AdminSetSiteStatus 的分工：本方法处理「带理由的审核」，是商户申请链路的
// 唯一出口；AdminSetSiteStatus 保留给历史调用方，内部转调本方法，确保审核
// 一定有理由、一定留 VerifiedBy。
func (s *Service) AdminReviewSite(actor *model.User, siteID string, status string, note string) (*model.MerchantSite, error) {
	if err := s.RequirePlatformAdminForMerchant(actor); err != nil {
		return nil, err
	}
	var target model.MerchantSiteStatus
	switch status {
	case "pending":
		target = model.MerchantSitePending
	case "verified":
		target = model.MerchantSiteVerified
	case "disabled":
		target = model.MerchantSiteDisabled
	default:
		return nil, ErrCustomSiteStatusInvalid
	}
	trimmed := truncateRunes(strings.TrimSpace(note), 500)
	// 通过与非 pending 的停用都是「审核结论」，必须写理由（会展示给商户）。
	// 把站点从 disabled 改回 pending（重新开启申请）不是结论，可不填。
	if target != model.MerchantSitePending && trimmed == "" {
		return nil, ErrCustomDomainReviewNote
	}
	site, err := s.repo.MerchantSiteByID(siteID)
	if err != nil {
		return nil, err
	}
	// 子域名站点由平台自动下发，没有审核环节；对它做「通过/驳回」会让
	// 审核队列的数据失真，直接拒绝。
	if site.Kind != model.MerchantSiteKindCustom && target != model.MerchantSiteVerified {
		return nil, BadAuthRequest("子域名站点由平台自动生效，无需人工审核")
	}
	if err := s.repo.UpdateMerchantSiteReview(repository.MerchantSiteReview{
		SiteID:     siteID,
		Status:     target,
		ReviewNote: trimmed,
		ReviewerID: actor.ID,
	}); err != nil {
		return nil, err
	}
	if err := s.appendAdminAudit(actor, "merchant.site.status", "merchant_site", siteID, "审核商户站点", map[string]any{
		"status": string(target),
		"note":   trimmed,
		"domain": site.Domain,
		"kind":   string(site.Kind),
	}); err != nil {
		return nil, err
	}
	return s.repo.MerchantSiteByID(siteID)
}

// adminRegisterSiteQuotaCheck 管理员代登记时的配额校验（与商户自助同口径）。
func (s *Service) adminRegisterSiteQuotaCheck(merchantID string) error {
	used, err := s.repo.CountCustomSitesOfMerchant(merchantID)
	if err != nil {
		return err
	}
	if used >= repository.CustomSiteQuota {
		return ErrCustomDomainQuota
	}
	return nil
}

// toMerchantSiteView 站点 → 商户侧视图。cnameTarget 为该请求的基域。
func (s *Service) toMerchantSiteView(site model.MerchantSite, cnameTarget string) MerchantSiteView {
	view := MerchantSiteView{
		ID:            site.ID,
		Kind:          string(site.Kind),
		Domain:        site.Domain,
		Status:        string(site.Status),
		ApplicantNote: site.ApplicantNote,
		ReviewNote:    site.ReviewNote,
		RequestedAt:   site.RequestedAt,
		VerifiedAt:    site.VerifiedAt,
		CreatedAt:     site.CreatedAt,
	}
	if site.Kind == "" {
		// v86 之前的历史行若被漏回填，按子域名展示：它是默认来源，
		// 误判成 custom 会让商户看到「已通过但没审核理由」的矛盾状态。
		view.Kind = string(model.MerchantSiteKindSubdomain)
	}
	if view.Kind == string(model.MerchantSiteKindCustom) {
		view.VerifyToken = site.VerifyToken
		if site.Status != model.MerchantSiteDisabled {
			view.CNAMETarget = cnameTarget
		}
	}
	return view
}

// appendMerchantAudit 商户侧动作的审计（actor 为商户成员或平台管理员）。
//
// 复用平台审计表：商户申请/撤销是会影响放行结果的动作，必须留痕；
// metadata 只放域名与类型，不放令牌（令牌可被用来冒领）。
func (s *Service) appendMerchantAudit(actor *model.User, merchantID string, action string, targetID string, summary string, metadata any) error {
	merged := map[string]any{"merchantId": merchantID}
	if fields, ok := metadata.(map[string]any); ok {
		for key, value := range fields {
			merged[key] = value
		}
	}
	return s.appendAdminAudit(actor, action, "merchant_site", targetID, summary, merged)
}

// normalizeCustomDomain 域名归一：小写、去协议、去路径、去端口、去尾部点。
func (s *Service) normalizeCustomDomain(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.Index(value, "://"); idx >= 0 {
		return ""
	}
	if idx := strings.IndexAny(value, "/?#"); idx >= 0 {
		return ""
	}
	return NormalizeSiteHost(value)
}

// isValidCustomDomain 合法域名：至少一个点、总长 <= 200、每段 1-63 位
// 小写字母数字与连字符、且不以连字符开头结尾、顶级域至少 2 位字母。
//
// 不做完整 IDN/ punycode 支持：商户自行把中文域名转成 xn-- 形式再提交，
// 我们只保证落库形态统一，避免同一域名两种写法各占一条配额。
func isValidCustomDomain(domain string) bool {
	if domain == "" || len(domain) > 200 {
		return false
	}
	if strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	// 顶级域不允许纯数字（IP 形式的输入不该被当成域名）。
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return false
	}
	for _, r := range tld {
		if !(r >= 'a' && r <= 'z') {
			return false
		}
	}
	return true
}

// isPlatformOwnedCustomDomain 平台自有域判断：等于基域或以 .基域 结尾。
//
// 必须带点判断：只写 HasSuffix(domain, base) 会把 fakecreart.vip 误判成
// creart.vip 的子域，直接放行本应拦截的申请。基域为空时不做拦截
// （本地开发环境无基域，此时也没有「平台自有域」概念）。
func isPlatformOwnedCustomDomain(domain string, baseDomain string) bool {
	base := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(baseDomain)), "www.")
	base = strings.Trim(base, ".")
	if base == "" || !strings.Contains(base, ".") {
		return false
	}
	return domain == base || strings.HasSuffix(domain, "."+base)
}

// newVerifyToken 生成 32 位小写 hex 验证令牌（16 字节熵）。
func newVerifyToken() (string, error) {
	buf := make([]byte, verifyTokenBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
