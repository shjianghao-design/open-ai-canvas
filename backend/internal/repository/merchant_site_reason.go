package repository

import (
	"errors"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// MerchantSiteAnyStatus 按域名查站点（不限状态）。
// 与 MerchantSiteByDomain 的差异：verified 之外的状态（pending/disabled）也返回，
// 供回退原因判定使用；域名不存在返回 ErrMerchantSiteNotFound。
func (r *Repository) MerchantSiteAnyStatus(domain string) (*model.MerchantSite, error) {
	var site model.MerchantSite
	if err := r.db.First(&site, "domain = ?", domain).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMerchantSiteNotFound
		}
		return nil, err
	}
	return &site, nil
}
