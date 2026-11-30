package app

import (
	"fmt"
	"strings"

	"yingce/backend/internal/model"
)

// 代理商体系对 handler 层的公开入口。
// handler 只依赖 service 包，不能直接调 app 的内部方法，这里做薄转发。

// CheckSubdomainPublic 子域名可用性预检（格式 + 保留词 + 占用）。
func (s *Service) CheckSubdomainPublic(sub string, baseDomain string) error {
	return s.CheckSubdomain(sub, baseDomain)
}

// BuildAgentDomainPublic 子域名 + 基域 → 完整域名。
func (s *Service) BuildAgentDomainPublic(sub string, baseDomain string) string {
	return BuildAgentDomain(sub, baseDomain)
}

// ReservedSubdomains 保留词列表（仅平台管理员）。
func (s *Service) ReservedSubdomains(actor *model.User) ([]model.MerchantReservedSubdomain, error) {
	if err := s.RequireAdmin(actor); err != nil {
		return nil, err
	}
	return s.repo.ReservedSubdomains()
}

// AddReservedSubdomain 新增保留词（仅平台管理员）。
func (s *Service) AddReservedSubdomain(actor *model.User, word string, note string) error {
	if err := s.RequireAdmin(actor); err != nil {
		return err
	}
	word = NormalizeSubdomain(word)
	if err := ValidateSubdomainFormat(word); err != nil {
		return NewAppError(400, "保留词必须是合法的子域名形态（小写字母数字连字符，5-20 位）")
	}
	if err := s.repo.AddReservedSubdomain(word, strings.TrimSpace(note)); err != nil {
		return fmt.Errorf("新增保留词失败：%w", err)
	}
	return nil
}

// RemoveReservedSubdomain 删除保留词（仅平台管理员）。
// 内置兜底列表不受影响：删掉 www 的库记录，www 依然不可被申请。
func (s *Service) RemoveReservedSubdomain(actor *model.User, word string) error {
	if err := s.RequireAdmin(actor); err != nil {
		return err
	}
	return s.repo.RemoveReservedSubdomain(word)
}
