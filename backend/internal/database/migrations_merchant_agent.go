package database

import (
	"fmt"
	"strings"
	"time"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

// migrateMerchantAgent v66：代理商体系。
//
//  1. 建三张表：merchant_applications（申请单）、merchant_reserved_subdomains（子域名保留词）、
//     user_notifications（用户级站内信）；
//  2. merchants 补 is_agent 列（AutoMigrate 只加列，既有商户默认 false）；
//  3. oauth_states 补 source_site_id 列，OAuth 回调建号时用于归属到来源站点所属商户；
//  4. 为所有商户补 VIP level 4 = 8500（八五折）规则。
//
// 第 4 点是必做：v63 的 vipBps map 只有 {1:9000, 2:8000, 3:7000}，且 v63 已应用、
// checksum 已固化，不能回改。代理商八五折档必须由本迁移补。补法与 v63 一致：
// 按 merchant+level 幂等，只补缺失，不覆盖平台手工配置。
func migrateMerchantAgent(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&model.MerchantApplication{},
		&model.MerchantReservedSubdomain{},
		&model.UserNotification{},
		&model.Merchant{},
		&model.OAuthState{},
	); err != nil {
		return fmt.Errorf("创建代理商体系表：%w", err)
	}

	if err := seedAgentVIPRule(db); err != nil {
		return err
	}
	return seedReservedSubdomains(db)
}

// seedAgentVIPRule 为每个商户补 VIP4 = 8500（八五折）规则。
func seedAgentVIPRule(db *gorm.DB) error {
	const agentVIPLevel = 4
	const agentVIPBps int64 = 8500

	now := time.Now().UTC()
	var merchants []model.Merchant
	if err := db.Find(&merchants).Error; err != nil {
		return fmt.Errorf("查询商户：%w", err)
	}
	for _, merchant := range merchants {
		var count int64
		if err := db.Model(&model.MerchantVIPRule{}).
			Where("merchant_id = ? AND level = ?", merchant.ID, agentVIPLevel).
			Count(&count).Error; err != nil {
			return fmt.Errorf("查询 VIP%d 规则：%w", agentVIPLevel, err)
		}
		if count > 0 {
			continue
		}
		rule := model.MerchantVIPRule{
			MerchantID:    merchant.ID,
			Version:       1,
			Level:         agentVIPLevel,
			CommissionBps: agentVIPBps,
			EffectiveFrom: now,
		}
		if err := db.Create(&rule).Error; err != nil {
			return fmt.Errorf("初始化 VIP%d 规则：%w", agentVIPLevel, err)
		}
	}
	return nil
}

// builtinReservedSubdomains 内置保留词种子。
//
// 与 app/merchant_agent_subdomain.go 的代码内置兜底列表职责不同：这里落库是为了让
// 运营在后台看得见、能增删；代码兜底保证即使表被清空，系统保留词依然生效。
func builtinReservedSubdomains() []model.MerchantReservedSubdomain {
	words := []struct{ word, note string }{
		{"www", "主站"},
		{"api", "接口"},
		{"admin", "管理后台"},
		{"manage", "管理后台"},
		{"console", "控制台"},
		{"dashboard", "控制台"},
		{"app", "应用"},
		{"m", "移动端"},
		{"mobile", "移动端"},
		{"static", "静态资源"},
		{"assets", "静态资源"},
		{"cdn", "静态资源"},
		{"img", "静态资源"},
		{"file", "静态资源"},
		{"files", "静态资源"},
		{"upload", "上传"},
		{"uploads", "上传"},
		{"download", "下载"},
		{"media", "媒体"},
		{"video", "媒体"},
		{"mail", "邮件"},
		{"email", "邮件"},
		{"smtp", "邮件"},
		{"imap", "邮件"},
		{"pop", "邮件"},
		{"ns", "DNS"},
		{"ns1", "DNS"},
		{"ns2", "DNS"},
		{"dns", "DNS"},
		{"mx", "DNS"},
		{"ftp", "文件传输"},
		{"ssh", "运维"},
		{"git", "代码托管"},
		{"dev", "开发环境"},
		{"test", "测试环境"},
		{"staging", "测试环境"},
		{"beta", "测试环境"},
		{"demo", "演示"},
		{"sandbox", "测试环境"},
		{"pre", "预发"},
		{"prod", "生产"},
		{"status", "状态页"},
		{"health", "健康检查"},
		{"monitor", "监控"},
		{"metrics", "监控"},
		{"log", "日志"},
		{"logs", "日志"},
		{"grafana", "监控"},
		{"prometheus", "监控"},
		{"kibana", "监控"},
		{"pay", "支付"},
		{"payment", "支付"},
		{"payments", "支付"},
		{"billing", "计费"},
		{"invoice", "计费"},
		{"order", "订单"},
		{"orders", "订单"},
		{"cart", "购物车"},
		{"checkout", "结算"},
		{"shop", "商城"},
		{"store", "商城"},
		{"mall", "商城"},
		{"help", "帮助"},
		{"support", "客服"},
		{"service", "客服"},
		{"kf", "客服"},
		{"feedback", "反馈"},
		{"about", "关于"},
		{"contact", "联系"},
		{"blog", "博客"},
		{"news", "公告"},
		{"docs", "文档"},
		{"doc", "文档"},
		{"wiki", "文档"},
		{"legal", "法务"},
		{"terms", "协议"},
		{"privacy", "隐私"},
		{"auth", "认证"},
		{"login", "登录"},
		{"logout", "登录"},
		{"signin", "登录"},
		{"signup", "注册"},
		{"register", "注册"},
		{"oauth", "认证"},
		{"sso", "认证"},
		{"account", "账户"},
		{"accounts", "账户"},
		{"user", "用户"},
		{"users", "用户"},
		{"profile", "用户"},
		{"me", "用户"},
		{"my", "用户"},
		{"merchant", "商户"},
		{"merchants", "商户"},
		{"agent", "代理"},
		{"agents", "代理"},
		{"partner", "合作"},
		{"partners", "合作"},
		{"affiliate", "推广"},
		{"reseller", "分销"},
		{"root", "系统"},
		{"sys", "系统"},
		{"system", "系统"},
		{"internal", "系统"},
		{"private", "系统"},
		{"secure", "系统"},
		{"security", "系统"},
		{"sso1", "系统"},
		{"null", "非法"},
		{"undefined", "非法"},
		{"localhost", "非法"},
		{"example", "非法"},
		{"invalid", "非法"},
		{"true", "非法"},
		{"false", "非法"},
		{"new", "非法"},
		{"old", "非法"},
		{"default", "非法"},
		{"public", "非法"},
		{"common", "非法"},
		{"shared", "非法"},
		{"temp", "非法"},
		{"tmp", "非法"},
		{"cache", "非法"},
		{"proxy", "非法"},
		{"gateway", "非法"},
		{"ws", "非法"},
		{"socket", "非法"},
		{"ws1", "非法"},
		{"push", "非法"},
		{"notify", "非法"},
		{"notice", "非法"},
		{"message", "非法"},
		{"msg", "非法"},
		{"im", "非法"},
		{"chat", "非法"},
		{"ai", "非法"},
		{"bot", "非法"},
		{"robot", "非法"},
	}
	out := make([]model.MerchantReservedSubdomain, 0, len(words))
	for _, w := range words {
		out = append(out, model.MerchantReservedSubdomain{
			Word: strings.ToLower(w.word),
			Note: w.note,
		})
	}
	return out
}

// seedReservedSubdomains 写入内置保留词，已存在的不覆盖（运营改过的 Note 保留）。
func seedReservedSubdomains(db *gorm.DB) error {
	for _, item := range builtinReservedSubdomains() {
		var count int64
		if err := db.Model(&model.MerchantReservedSubdomain{}).
			Where("word = ?", item.Word).
			Count(&count).Error; err != nil {
			return fmt.Errorf("查询保留词 %s：%w", item.Word, err)
		}
		if count > 0 {
			continue
		}
		if err := db.Create(&item).Error; err != nil {
			return fmt.Errorf("写入保留词 %s：%w", item.Word, err)
		}
	}
	return nil
}
