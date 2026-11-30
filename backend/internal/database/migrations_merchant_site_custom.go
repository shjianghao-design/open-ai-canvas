package database

import (
	"fmt"
	"os"
	"strings"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// migrateMerchantSiteCustomDomain v86：站点区分平台子域名与商户自有域名。
//
// 背景：v80 建 MerchantSite 时只有 Domain/Status 两个业务字段，站点只有一种来源
// ——平台自己下发的子域名（EnsureAgentSite 创建即 verified）。M5 追加「商户自助
// 申请自有域名 + 管理员人工审核」后，两类站点的生命周期完全不同：
//
//   - subdomain：平台通配符证书与隧道承载，创建即 verified，不占商户配额；
//   - custom：第三方 DNS，必须管理员线下核验后放行，每商户最多 1 个未停用记录。
//
// 不加区分就无法做配额（会把子域名算进 1 个自有域名的额度）与审核（会让
// 子域名进待审队列）。本迁移只加列与回填，不建新表、不动 Domain 全局唯一索引。
//
// 回填规则：
//  1. 基域候选 = CANVAS_AGENT_BASE_DOMAIN（逗号分隔可多个）
//     + CANVAS_PUBLIC_BASE_URL 的 host；
//  2. 域名等于基域或以 .基域 结尾 → subdomain，否则 → custom；
//  3. 两个变量都为空时统一回填 subdomain。
//     理由：多商户栈上线至今商户侧从未有过自助申请入口，库里的站点全部是
//     EnsureAgentSite 下发的子域名或管理员代登记的平台域；把「无法判定」按
//     subdomain 处理不会误占配额（误判成 custom 反而会让商户永远申请不了）。
//     需要精确归类时配好 CANVAS_AGENT_BASE_DOMAIN 后按 domain 手工 UPDATE 即可。
//  4. 回填只针对「没有任何申请元数据」的历史行（verify_token / requested_at /
//     applicant_note / review_note / verified_by 全空）。自有域名申请一定带
//     令牌与提交时间，子域名下发也会显式写 Kind，因此不会被回填逻辑改写。
//     用这个判据而不是「kind 为空」：AutoMigrate 加 NOT NULL DEFAULT 列时
//     老行已被填成默认值 subdomain，不存在「空值」可查。
func migrateMerchantSiteCustomDomain(db *gorm.DB) error {
	// 加列：Kind 带默认值 subdomain 且非空，老行由 DB 默认值补齐后由下面的
	// 回填按域名改写；其余 5 列全部可空，老数据不受影响。
	if err := db.AutoMigrate(&model.MerchantSite{}); err != nil {
		return fmt.Errorf("商户站点新增自定义域名字段：%w", err)
	}
	// 顺序敏感：必须「先回填、再去重、最后建索引」。
	// 先建索引会让回填阶段把多条同商户记录改成 custom 时直接撞 (merchant_id)
	// 唯一约束，迁移中断在中间状态。
	if err := backfillMerchantSiteKind(db, platformBaseDomainCandidates()); err != nil {
		return err
	}
	if err := dedupeCustomSiteQuota(db); err != nil {
		return err
	}
	return ensureCustomSiteQuotaIndex(db)
}

// dedupeCustomSiteQuota 收敛「同一商户超过 1 条未停用自有域名」的历史数据。
//
// 建唯一索引前必须先收敛，否则索引创建直接失败、迁移中断。规则与 v85 的域名
// 去重一致：按 created_at 最早（同时刻按 id 最小）保留一条，其余置 disabled
// 保留可追溯，不物理删除。
//
// 正常情况下不会命中：M5 之前商户侧没有申请入口，自定义域名只可能来自管理员
// 代登记，数量极少。这里是防御性收敛，避免迁移在存量库上炸掉。
func dedupeCustomSiteQuota(db *gorm.DB) error {
	type dupRow struct {
		MerchantID string
		Total      int64
	}
	var dups []dupRow
	if err := db.Model(&model.MerchantSite{}).
		Select("merchant_id, COUNT(*) AS total").
		Where("kind = ? AND status <> ?", string(model.MerchantSiteKindCustom), string(model.MerchantSiteDisabled)).
		Group("merchant_id").
		Having("COUNT(*) > ?", 1).
		Scan(&dups).Error; err != nil {
		return fmt.Errorf("查询超出配额的自有域名：%w", err)
	}
	for _, dup := range dups {
		var sites []model.MerchantSite
		if err := db.Where("merchant_id = ? AND kind = ? AND status <> ?",
			dup.MerchantID, string(model.MerchantSiteKindCustom), string(model.MerchantSiteDisabled)).
			Order("created_at ASC, id ASC").
			Find(&sites).Error; err != nil {
			return fmt.Errorf("查询商户 %s 的自有域名：%w", dup.MerchantID, err)
		}
		for _, site := range sites[1:] {
			if err := db.Model(&model.MerchantSite{}).
				Where("id = ?", site.ID).
				Update("status", string(model.MerchantSiteDisabled)).Error; err != nil {
				return fmt.Errorf("收敛超额自有域名 %s：%w", site.Domain, err)
			}
		}
	}
	return nil
}

// customSiteQuotaIndexName 每商户 1 个自有域名的部分唯一索引。
const customSiteQuotaIndexName = "idx_merchant_site_custom_quota"

// ensureCustomSiteQuotaIndex 建部分唯一索引：(merchant_id) UNIQUE，
// 仅覆盖 kind='custom' 且 status<>'disabled' 的行。
//
// 为什么 DB 层也要兜一层：应用层在事务内 COUNT 再 INSERT 已能让 PostgreSQL
// 上的并发串行化（商户行加锁），但 SQLite 测试路径没有行级锁，两个并发事务
// 可能都读到 0 条后先后写入。部分唯一索引让第二个写入必然失败，是配额的
// 最终保证；服务层把它翻译成同一句「最多绑定 1 个」提示。
//
// 兼容性：PostgreSQL 与 SQLite 3.8+ 都支持带 WHERE 的部分索引。IF NOT EXISTS
// 保证迁移可重入。不依赖 GORM 索引标签——GORM 无法表达 WHERE 条件。
func ensureCustomSiteQuotaIndex(db *gorm.DB) error {
	if db.Migrator().HasIndex(&model.MerchantSite{}, customSiteQuotaIndexName) {
		return nil
	}
	stmt := fmt.Sprintf(
		`CREATE UNIQUE INDEX IF NOT EXISTS "%s" ON merchant_sites (merchant_id) WHERE kind = 'custom' AND status <> 'disabled'`,
		customSiteQuotaIndexName,
	)
	if err := db.Exec(stmt).Error; err != nil {
		return fmt.Errorf("建立自有域名配额唯一索引：%w", err)
	}
	return nil
}

// platformBaseDomainCandidates 返回可用于判定「平台自有域」的基域列表（小写、去 www.）。
func platformBaseDomainCandidates() []string {
	var out []string
	appendCandidate := func(raw string) {
		raw = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "www.")
		raw = strings.Trim(raw, ".")
		if raw == "" || !strings.Contains(raw, ".") {
			return
		}
		for _, existing := range out {
			if existing == raw {
				return
			}
		}
		out = append(out, raw)
	}

	for _, item := range strings.Split(os.Getenv("CANVAS_AGENT_BASE_DOMAIN"), ",") {
		appendCandidate(item)
	}
	if base := strings.TrimSpace(os.Getenv("CANVAS_PUBLIC_BASE_URL")); base != "" {
		// 只取 host：CANVAS_PUBLIC_BASE_URL 可能是 https://creart.vip/ 形式。
		if idx := strings.Index(base, "://"); idx >= 0 {
			base = base[idx+3:]
		}
		if idx := strings.Index(base, "/"); idx >= 0 {
			base = base[:idx]
		}
		if idx := strings.Index(base, ":"); idx >= 0 {
			base = base[:idx]
		}
		appendCandidate(base)
	}
	return out
}

// backfillMerchantSiteKind 给「历史遗留站点」补 Kind。
//
// 判据是「没有任何申请元数据」而不是「Kind 为空」：AutoMigrate 加 NOT NULL
// DEFAULT 列时老行已被填成 subdomain，查不到空值。反过来，本迁移之后新建的
// 站点——不论是商户申请（带 verify_token/requested_at）还是子域名下发
// （Kind 显式写入）——都不会被这条 UPDATE 命中，已审核通过的记录不会被改写。
func backfillMerchantSiteKind(db *gorm.DB, baseDomains []string) error {
	legacy := func() *gorm.DB {
		return db.Model(&model.MerchantSite{}).
			Where("COALESCE(verify_token, '') = ''").
			Where("COALESCE(applicant_note, '') = ''").
			Where("COALESCE(review_note, '') = ''").
			Where("COALESCE(verified_by, '') = ''").
			Where("requested_at IS NULL")
	}
	var sites []model.MerchantSite
	if err := legacy().Select("id", "domain").Find(&sites).Error; err != nil {
		return fmt.Errorf("查询待回填的商户站点：%w", err)
	}
	if len(sites) == 0 {
		return nil
	}
	// 基域不可得时全部留在默认值 subdomain：没有任何域名能被证明是第三方域，
	// 硬按「不是基域后缀」判 custom 会把平台子域名算进自有域名配额，商户从此
	// 申请不了自有域名。配好基域后可据此判据手工精确归类。
	if len(baseDomains) == 0 {
		if err := legacy().Update("kind", string(model.MerchantSiteKindSubdomain)).Error; err != nil {
			return fmt.Errorf("回填站点 Kind：%w", err)
		}
		return nil
	}
	for _, site := range sites {
		kind := model.MerchantSiteKindCustom
		if isPlatformOwnedDomain(site.Domain, baseDomains) {
			kind = model.MerchantSiteKindSubdomain
		}
		if err := db.Model(&model.MerchantSite{}).
			Where("id = ?", site.ID).
			Update("kind", string(kind)).Error; err != nil {
			return fmt.Errorf("回填站点 %s 的 Kind：%w", site.Domain, err)
		}
	}
	return nil
}

// isPlatformOwnedDomain 域名是否属于平台自有域（等于基域或以 .基域 结尾）。
func isPlatformOwnedDomain(domain string, baseDomains []string) bool {
	domain = strings.ToLower(strings.Trim(strings.TrimSpace(domain), "."))
	if domain == "" {
		return true // 空域名无从判定，按平台自有域处理，避免误占自定义域名配额
	}
	for _, base := range baseDomains {
		if domain == base || strings.HasSuffix(domain, "."+base) {
			return true
		}
	}
	return false
}
