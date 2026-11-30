package database

import (
	"fmt"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// migrateMerchantSiteDomainGlobal v67：商户站点域名收敛为全局唯一。
//
// 背景：v62 建表时 merchant_sites 的唯一索引是 (merchant_id, domain) 复合唯一，
// 允许多个商户登记同一域名。而 repository.MerchantSiteByDomain 用 First 取第一条，
// 命中哪条取决于物理顺序 —— 子域名体系下一个域名可能同时是代理 A 的申请结果和
// 代理 B 的历史遗留，归属会随机。本迁移把唯一性提到全局。
//
// 处理顺序（必须先收敛重复再建索引，否则建索引直接失败）：
//  1. 查重复域名，按 created_at 最早（同时刻按 id 最小）保留一条；
//  2. 其余改名为 <domain>.dup-<id前8位> 并置 disabled，保留可追溯，不物理删除；
//  3. 删旧复合唯一索引；
//  4. AutoMigrate 建新全局唯一索引。
func migrateMerchantSiteDomainGlobal(db *gorm.DB) error {
	if err := dedupeMerchantSiteDomains(db); err != nil {
		return err
	}

	// 旧索引名由 GORM 按 (merchant_id, domain) 复合唯一生成；SQLite 与 PG 同名。
	//
	// 不能用 db.Migrator().DropIndex：GORM 在 PostgreSQL 上会生成
	//   DROP INDEX CURRENT_SCHEMA()."idx_merchant_site_domain"
	// 这条语句 PG 直接报 42601 语法错误（CURRENT_SCHEMA 是函数，不能当标识符用）。
	// 改为原生 SQL，IF EXISTS 保证重复执行安全。
	if db.Migrator().HasIndex(&model.MerchantSite{}, "idx_merchant_site_domain") {
		if err := db.Exec(`DROP INDEX IF EXISTS "idx_merchant_site_domain"`).Error; err != nil {
			return fmt.Errorf("删除旧复合唯一索引：%w", err)
		}
	}

	if err := db.AutoMigrate(&model.MerchantSite{}); err != nil {
		return fmt.Errorf("建立域名全局唯一索引：%w", err)
	}
	return nil
}

// dedupeMerchantSiteDomains 收敛重复域名：每个域名只留一条可用记录。
func dedupeMerchantSiteDomains(db *gorm.DB) error {
	type dupRow struct {
		Domain string
		Total  int64
	}
	var dups []dupRow
	if err := db.Model(&model.MerchantSite{}).
		Select("domain, COUNT(*) AS total").
		Group("domain").
		Having("COUNT(*) > 1").
		Scan(&dups).Error; err != nil {
		return fmt.Errorf("查询重复域名：%w", err)
	}

	for _, dup := range dups {
		var sites []model.MerchantSite
		if err := db.Where("domain = ?", dup.Domain).
			Order("created_at ASC, id ASC").
			Find(&sites).Error; err != nil {
			return fmt.Errorf("查询域名 %s 的站点：%w", dup.Domain, err)
		}
		if len(sites) <= 1 {
			continue
		}
		// sites[0] 保留；其余改名 + 停用。
		for _, site := range sites[1:] {
			suffix := site.ID
			if len(suffix) > 8 {
				suffix = suffix[:8]
			}
			newDomain := fmt.Sprintf("%s.dup-%s", dup.Domain, suffix)
			if err := db.Model(&model.MerchantSite{}).
				Where("id = ?", site.ID).
				Updates(map[string]any{
					"domain": newDomain,
					"status": string(model.MerchantSiteDisabled),
				}).Error; err != nil {
				return fmt.Errorf("收敛重复域名 %s（站点 %s）：%w", dup.Domain, site.ID, err)
			}
		}
	}
	return nil
}
