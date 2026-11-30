package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// 代理子域名规则。
//
// 校验分三层，缺一不可：
//  1. 字符与长度（本文件纯函数）：小写字母/数字/连字符，5-20 位，首尾不能是连字符，
//     不能含连续连字符（避免 a--b 这类易与 IDN 混淆、也易被浏览器规范化成别的域名）。
//  2. 系统保留词：代码内置兜底列表 + 数据库 merchant_reserved_subdomains。
//     两层都要查——表可被运营清空，代码兜底保证 admin/api/www 这类永远拿不到。
//  3. 全局占用：merchant_sites.domain 全局唯一（v67 起），含已停用记录，
//     避免与历史数据或平台主域撞车。

const (
	// SubdomainMinLen / SubdomainMaxLen 长度约束（用户要求不低于 5 个字符）。
	SubdomainMinLen = 5
	SubdomainMaxLen = 20
)

var (
	ErrSubdomainInvalidFormat = errors.New("子域名只能用小写字母、数字和连字符，5-20 位，且不能以连字符开头或结尾")
	ErrSubdomainReservedWord  = errors.New("该子域名为系统保留词，请换一个")
	ErrSubdomainAlreadyUsed   = errors.New("该子域名已被占用，请换一个")
	ErrSubdomainSameAsBase    = errors.New("子域名不能与主域名相同")
)

// subdomainPattern 小写字母或数字开头结尾，中间允许单连字符。
//
// Go 的 regexp 是 RE2，不支持前瞻断言（(?=...)），因此用
// 「首字符 + 若干 (连字符? 字母数字) + 可选尾字符」的等价写法：
// 每个连字符后面必须紧跟字母数字，天然排除连续连字符与结尾连字符。
var subdomainPattern = regexp.MustCompile(`^[a-z0-9](?:-?[a-z0-9])*$`)

// builtinReservedSubdomains 代码内置保留词兜底。
//
// 与数据库种子（migrations_merchant_agent.go）内容一致；这里保留一份是为了
// 即使表被误清空、或迁移未执行，系统关键前缀依然不可被代理占用。
var builtinReservedSubdomains = map[string]struct{}{}

func init() {
	words := []string{
		"www", "api", "admin", "manage", "console", "dashboard", "app", "m", "mobile",
		"static", "assets", "cdn", "img", "file", "files", "upload", "uploads",
		"download", "media", "video", "mail", "email", "smtp", "imap", "pop",
		"ns", "ns1", "ns2", "dns", "mx", "ftp", "ssh", "git",
		"dev", "test", "staging", "beta", "demo", "sandbox", "pre", "prod",
		"status", "health", "monitor", "metrics", "log", "logs",
		"grafana", "prometheus", "kibana",
		"pay", "payment", "payments", "billing", "invoice",
		"order", "orders", "cart", "checkout", "shop", "store", "mall",
		"help", "support", "service", "kf", "feedback", "about", "contact",
		"blog", "news", "docs", "doc", "wiki", "legal", "terms", "privacy",
		"auth", "login", "logout", "signin", "signup", "register", "oauth", "sso",
		"account", "accounts", "user", "users", "profile", "me", "my",
		"merchant", "merchants", "agent", "agents", "partner", "partners",
		"affiliate", "reseller",
		"root", "sys", "system", "internal", "private", "secure", "security", "sso1",
		"null", "undefined", "localhost", "example", "invalid", "true", "false",
		"new", "old", "default", "public", "common", "shared",
		"temp", "tmp", "cache", "proxy", "gateway",
		"ws", "socket", "ws1", "push", "notify", "notice", "message", "msg", "im", "chat",
		"ai", "bot", "robot",
	}
	for _, w := range words {
		builtinReservedSubdomains[w] = struct{}{}
	}
}

// NormalizeSubdomain 归一用户输入：去空白、转小写。
func NormalizeSubdomain(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// ValidateSubdomainFormat 只做字符与长度校验（纯函数，不查库）。
func ValidateSubdomainFormat(sub string) error {
	if len(sub) < SubdomainMinLen || len(sub) > SubdomainMaxLen {
		return ErrSubdomainInvalidFormat
	}
	if !subdomainPattern.MatchString(sub) {
		return ErrSubdomainInvalidFormat
	}
	// 纯数字拒绝：纯数字子域名易与 IP、版本号混淆，也常被 CDN 误判。
	allDigits := true
	for _, r := range sub {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return ErrSubdomainInvalidFormat
	}
	return nil
}

// IsBuiltinReservedSubdomain 代码内置保留词判断。
func IsBuiltinReservedSubdomain(sub string) bool {
	_, ok := builtinReservedSubdomains[strings.ToLower(strings.TrimSpace(sub))]
	return ok
}

// SubdomainBaseDomain 从平台主域推导子域名基域。
//
// 取 settings 里的站点主域（若无则用传入的 host 去掉 www. 前缀），
// 保证代理子域名拼出来的完整域名与证书/隧道通配符匹配的域一致。
func SubdomainBaseDomain(host string) string {
	normalized := NormalizeSiteHost(host)
	return strings.TrimPrefix(normalized, "www.")
}

// BuildAgentDomain 子域名 + 基域 → 完整域名。
func BuildAgentDomain(sub string, baseDomain string) string {
	sub = NormalizeSubdomain(sub)
	baseDomain = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(baseDomain)), "www.")
	if sub == "" || baseDomain == "" {
		return ""
	}
	return sub + "." + baseDomain
}

// CheckSubdomain 完整校验（格式 + 内置保留词 + 数据库保留词 + 全局占用）。
// baseDomain 用于拒绝「子域名恰好等于基域第一段」这种自我冲突的情况。
func (s *Service) CheckSubdomain(sub string, baseDomain string) error {
	sub = NormalizeSubdomain(sub)
	if err := ValidateSubdomainFormat(sub); err != nil {
		return err
	}
	if IsBuiltinReservedSubdomain(sub) {
		return ErrSubdomainReservedWord
	}
	reserved, err := s.repo.ReservedSubdomainExists(sub)
	if err != nil {
		return fmt.Errorf("查询保留词失败：%w", err)
	}
	if reserved {
		return ErrSubdomainReservedWord
	}
	domain := BuildAgentDomain(sub, baseDomain)
	if domain == "" {
		return ErrSubdomainInvalidFormat
	}
	if domain == strings.TrimPrefix(strings.ToLower(strings.TrimSpace(baseDomain)), "www.") {
		return ErrSubdomainSameAsBase
	}
	taken, err := s.repo.MerchantSiteDomainExists(domain)
	if err != nil {
		return fmt.Errorf("查询域名占用失败：%w", err)
	}
	if taken {
		return ErrSubdomainAlreadyUsed
	}
	return nil
}

// SuggestSubdomain 从用户名/邮箱前缀派生一个可用子域名建议（前端占位提示用）。
// 只做形态收敛，不保证可用；调用方仍需走 CheckSubdomain。
func SuggestSubdomain(seed string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(seed) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.' || r == ' ':
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	// 压缩连续连字符
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	if len(out) > SubdomainMaxLen {
		out = strings.Trim(out[:SubdomainMaxLen], "-")
	}
	if len(out) < SubdomainMinLen {
		out = out + "-agent"
	}
	if err := ValidateSubdomainFormat(out); err != nil {
		return ""
	}
	return out
}

// AgentSubdomainView 代理当前子域名信息（前端展示用）。
type AgentSubdomainView struct {
	Subdomain  string `json:"subdomain"`
	Domain     string `json:"domain"`
	SiteID     string `json:"siteId,omitempty"`
	SiteStatus string `json:"siteStatus,omitempty"`
}

// AgentSubdomainOf 查询代理商户已下发的子域名（取该商户第一条站点记录）。
func (s *Service) AgentSubdomainOf(merchantID string, baseDomain string) (*AgentSubdomainView, error) {
	sites, err := s.repo.MerchantSites(merchantID)
	if err != nil {
		return nil, err
	}
	base := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(baseDomain)), "www.")
	for _, site := range sites {
		sub := strings.TrimSuffix(site.Domain, "."+base)
		if sub == site.Domain {
			continue // 不是本基域下的子域名（自定义域名），跳过
		}
		return &AgentSubdomainView{
			Subdomain:  sub,
			Domain:     site.Domain,
			SiteID:     site.ID,
			SiteStatus: string(site.Status),
		}, nil
	}
	return nil, nil
}

// EnsureAgentSite 为代理商户登记子域名站点（幂等：已存在同域名直接返回）。
// 站点状态直接置 verified —— 子域名由平台自己的通配符证书与隧道承载，
// 不存在第三方 DNS 验证环节，pending 没有实际意义。
func (s *Service) EnsureAgentSite(merchantID string, sub string, baseDomain string) (*model.MerchantSite, error) {
	domain := BuildAgentDomain(sub, baseDomain)
	if domain == "" {
		return nil, ErrSubdomainInvalidFormat
	}
	existing, err := s.repo.MerchantSiteByDomain(domain)
	if err == nil {
		if existing.MerchantID != merchantID {
			return nil, ErrSubdomainAlreadyUsed
		}
		return existing, nil
	}
	site := &model.MerchantSite{
		MerchantID: merchantID,
		Domain:     domain,
		// 显式写 Kind：不依赖 DB 默认值，避免 v86 回填判据（无申请元数据）
		// 把新下发的子域名当成历史遗留行再算一遍。
		Kind:   model.MerchantSiteKindSubdomain,
		Status: model.MerchantSiteVerified,
	}
	if err := s.repo.CreateAgentMerchantSite(site); err != nil {
		if errors.Is(err, repository.ErrMerchantSiteDomainTaken) {
			return nil, ErrSubdomainAlreadyUsed
		}
		return nil, err
	}
	if site.CreatedAt.IsZero() {
		// verified_at 与创建同刻，避免前端显示「已验证但无时间」。
		if err := s.repo.UpdateMerchantSiteStatus(site.ID, model.MerchantSiteVerified); err != nil {
			return nil, err
		}
	}
	return site, nil
}
