package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"yingce/backend/internal/auth"
	"yingce/backend/internal/model"

	"github.com/gin-gonic/gin"
)

// M5 追加项：商户自定义域名申请与管理员人工审核的接口级验收测试。
//
// 覆盖指令文档第五节 11 条门槛中的 1-9、11（第 10 条迁移安全在
// internal/database/migrations_merchant_site_custom_test.go）。
//
// 夹具在 m5Fixture 基础上补挂审核队列路由。

// siteFixture 挂载商户侧 + 平台侧 + 审核队列三组路由。
type siteFixture struct {
	*m5Fixture
}

func newSiteFixture(t *testing.T) *siteFixture {
	t.Helper()
	base := newM5Fixture(t)
	registerMerchantSiteAdminQueueRoutes(base.router.Group("/api"), base.svc)
	return &siteFixture{m5Fixture: base}
}

// del 发送 DELETE 请求。
func (f *siteFixture) del(t *testing.T, path string, host string, cookie string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	req.Host = host
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	var decoded map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return rec, decoded
}

// adminFor 建一个平台管理员并返回其会话 cookie。
func (f *siteFixture) adminFor(t *testing.T) string {
	t.Helper()
	user := &model.User{
		ID: "site-admin", Username: "site-admin",
		Role: model.UserRoleAdmin, Status: model.UserStatusActive,
	}
	if err := f.db.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	return f.sessionFor(t, user)
}

// submitCustom 以商户身份提交自有域名申请。
func (f *siteFixture) submitCustom(t *testing.T, host string, cookie string, domain string, note string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return f.post(t, "/api/merchant/sites/custom", host, cookie, gin.H{"domain": domain, "applicantNote": note})
}

// messageOf 从统一响应体里取错误文案（错误响应用 msg 字段，不是 message）。
func messageOf(body map[string]any) string {
	if value, ok := body["msg"].(string); ok {
		return value
	}
	if value, ok := body["message"].(string); ok {
		return value
	}
	if detail, ok := body["error"].(map[string]any); ok {
		if value, ok := detail["message"].(string); ok {
			return value
		}
	}
	return ""
}

// 门槛 1：配额 1 个 —— 同商户第二次提交被拒，文案含「最多绑定 1 个」；解绑后可再申请。
func TestSiteGate01QuotaOnePerMerchant(t *testing.T) {
	f := newSiteFixture(t)
	cookie := f.sessionFor(t, f.owner)

	rec, body := f.submitCustom(t, "jia.verified.com", cookie, "shop.jia-example.com", "自有品牌站")
	if rec.Code != http.StatusOK {
		t.Fatalf("首次申请应成功：%d %v", rec.Code, body)
	}
	data, _ := body["data"].(map[string]any)
	site, _ := data["site"].(map[string]any)
	if site["status"] != "pending" {
		t.Fatalf("新申请状态应为 pending，实际 %v", site["status"])
	}
	if site["kind"] != "custom" {
		t.Fatalf("新申请 kind 应为 custom，实际 %v", site["kind"])
	}
	firstID, _ := site["id"].(string)
	if firstID == "" {
		t.Fatalf("响应缺少站点 ID：%v", data)
	}

	// 第二次不同域名 → 配额拒绝。
	rec, body = f.submitCustom(t, "jia.verified.com", cookie, "app.jia-example.com", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("超配额应 400，实际 %d %v", rec.Code, body)
	}
	if !strings.Contains(messageOf(body), "最多绑定 1 个") {
		t.Fatalf("配额错误文案不含『最多绑定 1 个』：%q", messageOf(body))
	}

	// 撤销后可再申请。
	rec, body = f.del(t, "/api/merchant/sites/"+firstID, "jia.verified.com", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("撤销应成功：%d %v", rec.Code, body)
	}
	rec, body = f.submitCustom(t, "jia.verified.com", cookie, "app.jia-example.com", "换一个")
	if rec.Code != http.StatusOK {
		t.Fatalf("撤销后应可再申请：%d %v", rec.Code, body)
	}
}

// 门槛 2：全局唯一 —— 他商户已占用域名被拒，且报错不含对方商户信息。
func TestSiteGate02GlobalUniqueWithoutLeakingOwner(t *testing.T) {
	f := newSiteFixture(t)
	// 乙先占用一个域名（直接落库，模拟已审核通过的历史记录）。
	if err := f.db.Create(&model.MerchantSite{
		ID: "site-yi-owned", MerchantID: f.yi.ID, Domain: "brand.yi-example.com",
		Kind: model.MerchantSiteKindCustom, Status: model.MerchantSiteVerified,
	}).Error; err != nil {
		t.Fatal(err)
	}
	cookie := f.sessionFor(t, f.owner)
	rec, body := f.submitCustom(t, "jia.verified.com", cookie, "brand.yi-example.com", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("占用域名应 400，实际 %d %v", rec.Code, body)
	}
	msg := messageOf(body)
	if !strings.Contains(msg, "已被占用") {
		t.Fatalf("错误文案应说明被占用：%q", msg)
	}
	// 不得泄露对方商户标识、名称或 ID。
	for _, secret := range []string{f.yi.ID, f.yi.Name, f.yi.Slug} {
		if secret != "" && strings.Contains(msg, secret) {
			t.Fatalf("错误文案泄露了他方商户信息 %q：%q", secret, msg)
		}
	}
	raw := rec.Body.String()
	for _, secret := range []string{f.yi.ID, f.yi.Slug} {
		if secret != "" && strings.Contains(raw, secret) {
			t.Fatalf("响应体泄露了他方商户信息 %q", secret)
		}
	}
}

// 门槛 3：平台域拦截 —— 申请 xxx.creart.vip 或平台基域被拒。
func TestSiteGate03PlatformDomainBlocked(t *testing.T) {
	f := newSiteFixture(t)
	cookie := f.sessionFor(t, f.owner)
	// 请求 Host 即基域：jia.verified.com 去掉 www. → 基域 jia.verified.com。
	// 用 admin.example.com 作请求 Host 更接近真实（商户在平台域名下操作），
	// 但 Host 解析决定了商户身份，因此仍需在 jia 域名下请求。
	cases := []struct {
		name   string
		domain string
	}{
		{"子域名形式", "shop.jia.verified.com"},
		{"等于基域", "jia.verified.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, body := f.submitCustom(t, "jia.verified.com", cookie, tc.domain, "")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("平台域应 400，实际 %d %v", rec.Code, body)
			}
			if !strings.Contains(messageOf(body), "子域名设置") {
				t.Fatalf("平台域拦截文案不符：%q", messageOf(body))
			}
		})
	}

	// 后缀相似但不是域名边界 → 必须放行（不能被 HasSuffix 误伤成平台域）。
	rec, body := f.submitCustom(t, "jia.verified.com", cookie, "fakejia.verified.com", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("fakejia.verified.com 不是平台域，应放行：%d %v", rec.Code, body)
	}
}

// 门槛 4：审核理由必填 —— verified/disabled 时 note 空 → 400；有值 → 落库 ReviewNote。
func TestSiteGate04ReviewNoteRequired(t *testing.T) {
	f := newSiteFixture(t)
	ownerCookie := f.sessionFor(t, f.owner)
	adminCookie := f.adminFor(t)

	rec, body := f.submitCustom(t, "jia.verified.com", ownerCookie, "shop.jia-example.com", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("申请应成功：%d %v", rec.Code, body)
	}
	data, _ := body["data"].(map[string]any)
	site, _ := data["site"].(map[string]any)
	siteID, _ := site["id"].(string)

	for _, status := range []string{"verified", "disabled"} {
		t.Run(status+"-empty-note", func(t *testing.T) {
			rec, body := f.post(t, "/api/admin/merchants/sites/"+siteID+"/status", "jia.verified.com", adminCookie, gin.H{"status": status})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("缺理由应 400，实际 %d %v", rec.Code, body)
			}
			if !strings.Contains(messageOf(body), "审核理由") {
				t.Fatalf("理由缺失文案不符：%q", messageOf(body))
			}
		})
	}

	// 有理由 → 落库。
	rec, body = f.post(t, "/api/admin/merchants/sites/"+siteID+"/status", "jia.verified.com", adminCookie,
		gin.H{"status": "verified", "note": "DNS 已指向平台，用途合规"})
	if rec.Code != http.StatusOK {
		t.Fatalf("带理由审核应成功：%d %v", rec.Code, body)
	}
	var stored model.MerchantSite
	if err := f.db.First(&stored, "id = ?", siteID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != model.MerchantSiteVerified {
		t.Fatalf("状态应为 verified，实际 %q", stored.Status)
	}
	if !strings.Contains(stored.ReviewNote, "DNS 已指向平台") {
		t.Fatalf("ReviewNote 未落库：%q", stored.ReviewNote)
	}
	if stored.VerifiedBy != "site-admin" {
		t.Fatalf("VerifiedBy 应为审核人，实际 %q", stored.VerifiedBy)
	}
	if stored.VerifiedAt == nil {
		t.Fatal("verified 时应写 VerifiedAt")
	}
}

// 门槛 5：审核留痕 —— 审计日志含 actor/时间/status/note/domain。
func TestSiteGate05AuditTrail(t *testing.T) {
	f := newSiteFixture(t)
	ownerCookie := f.sessionFor(t, f.owner)
	adminCookie := f.adminFor(t)

	rec, body := f.submitCustom(t, "jia.verified.com", ownerCookie, "shop.jia-example.com", "品牌官网")
	if rec.Code != http.StatusOK {
		t.Fatalf("申请应成功：%d %v", rec.Code, body)
	}
	data, _ := body["data"].(map[string]any)
	site, _ := data["site"].(map[string]any)
	siteID, _ := site["id"].(string)

	if rec, body := f.post(t, "/api/admin/merchants/sites/"+siteID+"/status", "jia.verified.com", adminCookie,
		gin.H{"status": "disabled", "note": "DNS 未指向平台，驳回"}); rec.Code != http.StatusOK {
		t.Fatalf("驳回应成功：%d %v", rec.Code, body)
	}

	var events []model.AdminAuditEvent
	if err := f.db.Where("target_id = ?", siteID).Order("created_at ASC").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if len(events) < 2 {
		t.Fatalf("审计事件至少 2 条（申请 + 审核），实际 %d", len(events))
	}

	var applyEvent, reviewEvent *model.AdminAuditEvent
	for index := range events {
		switch events[index].Action {
		case "merchant.site.apply":
			applyEvent = &events[index]
		case "merchant.site.status":
			reviewEvent = &events[index]
		}
	}
	if applyEvent == nil {
		t.Fatal("缺少申请审计事件 merchant.site.apply")
	}
	if reviewEvent == nil {
		t.Fatal("缺少审核审计事件 merchant.site.status")
	}
	if reviewEvent.ActorUserID != "site-admin" {
		t.Fatalf("审核事件 actor 应为 site-admin，实际 %q", reviewEvent.ActorUserID)
	}
	if reviewEvent.CreatedAt.IsZero() {
		t.Fatal("审核事件缺少时间")
	}
	for _, must := range []string{"shop.jia-example.com", "disabled", "DNS 未指向平台"} {
		if !strings.Contains(reviewEvent.MetadataJSON, must) {
			t.Fatalf("审核审计 metadata 缺少 %q：%s", must, reviewEvent.MetadataJSON)
		}
	}
	if !strings.Contains(applyEvent.MetadataJSON, "shop.jia-example.com") {
		t.Fatalf("申请审计 metadata 缺少域名：%s", applyEvent.MetadataJSON)
	}
}

// 门槛 6：跨商户隔离 —— 甲看不到乙的站点；对乙站点 ID 执行 DELETE 不得成功。
func TestSiteGate06CrossMerchantIsolation(t *testing.T) {
	f := newSiteFixture(t)
	// 乙的自有域名。
	if err := f.db.Create(&model.MerchantSite{
		ID: "site-yi-custom", MerchantID: f.yi.ID, Domain: "brand.yi-example.com",
		Kind: model.MerchantSiteKindCustom, Status: model.MerchantSitePending,
		VerifyToken: "token-of-yi",
	}).Error; err != nil {
		t.Fatal(err)
	}
	// 给乙建一个 verified 站点，让甲能通过乙的域名解析出乙商户再试越权。
	if err := f.db.Create(&model.MerchantSite{
		ID: "site-yi-host", MerchantID: f.yi.ID, Domain: "yi.host.com",
		Kind: model.MerchantSiteKindSubdomain, Status: model.MerchantSiteVerified,
	}).Error; err != nil {
		t.Fatal(err)
	}
	cookie := f.sessionFor(t, f.owner)

	rec, body := f.getPath(t, "/api/merchant/sites", "jia.verified.com", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("甲查自己站点应成功：%d %v", rec.Code, body)
	}
	raw := rec.Body.String()
	if strings.Contains(raw, "brand.yi-example.com") {
		t.Fatal("甲的站点列表泄漏了乙的域名")
	}
	if strings.Contains(raw, "token-of-yi") {
		t.Fatal("甲的站点列表泄漏了乙的验证令牌")
	}

	// 甲尝试删乙的站点。
	rec, body = f.del(t, "/api/merchant/sites/site-yi-custom", "jia.verified.com", cookie)
	if rec.Code == http.StatusOK {
		t.Fatalf("删他人站点不得成功：%d %v", rec.Code, body)
	}
	var still model.MerchantSite
	if err := f.db.First(&still, "id = ?", "site-yi-custom").Error; err != nil {
		t.Fatal(err)
	}
	if still.Status != model.MerchantSitePending {
		t.Fatalf("乙的站点被非法改动：status=%q", still.Status)
	}
}

// 门槛 7：商户不能自审 —— 商户身份调审核接口 403。
func TestSiteGate07MerchantCannotSelfReview(t *testing.T) {
	f := newSiteFixture(t)
	ownerCookie := f.sessionFor(t, f.owner)

	rec, body := f.submitCustom(t, "jia.verified.com", ownerCookie, "shop.jia-example.com", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("申请应成功：%d %v", rec.Code, body)
	}
	data, _ := body["data"].(map[string]any)
	site, _ := data["site"].(map[string]any)
	siteID, _ := site["id"].(string)

	rec, body = f.post(t, "/api/admin/merchants/sites/"+siteID+"/status", "jia.verified.com", ownerCookie,
		gin.H{"status": "verified", "note": "自己批自己"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("商户自审应 403，实际 %d %v", rec.Code, body)
	}
	// 审核队列同样不可读。
	rec, body = f.getPath(t, "/api/admin/merchant-sites?status=pending", "jia.verified.com", ownerCookie)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("商户读审核队列应 403，实际 %d %v", rec.Code, body)
	}
	var stored model.MerchantSite
	if err := f.db.First(&stored, "id = ?", siteID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != model.MerchantSitePending {
		t.Fatalf("自审后状态被改成 %q", stored.Status)
	}
}

// 门槛 8 + 9：pending 不影响访问（回退平台自营 + 原因 pending）；verified 后生效。
func TestSiteGate08And09PendingInactiveVerifiedActive(t *testing.T) {
	f := newSiteFixture(t)
	ownerCookie := f.sessionFor(t, f.owner)
	adminCookie := f.adminFor(t)

	rec, body := f.submitCustom(t, "jia.verified.com", ownerCookie, "shop.jia-example.com", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("申请应成功：%d %v", rec.Code, body)
	}
	data, _ := body["data"].(map[string]any)
	site, _ := data["site"].(map[string]any)
	siteID, _ := site["id"].(string)

	// 用带中间件上下文的路由探针观察 pending 域名的解析结果。
	probe := gin.New()
	probe.Use(func(c *gin.Context) {
		MerchantSiteMiddleware(f.svc)(c)
		c.Next()
	})
	probe.GET("/probe", func(c *gin.Context) {
		ok(c, gin.H{"reason": MerchantFallbackReasonFromContext(c), "merchant": MerchantFromContext(c).Slug})
	})
	probeHost := func(host string) map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/probe", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		probe.ServeHTTP(rec, req)
		var decoded map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
		payload, _ := decoded["data"].(map[string]any)
		return payload
	}

	// 门槛 8：pending → 回退平台自营，原因 pending。
	pending := probeHost("shop.jia-example.com")
	if pending["reason"] != "pending" {
		t.Fatalf("pending 域名回退原因应为 pending，实际 %v", pending["reason"])
	}
	if pending["merchant"] != "platform-self" {
		t.Fatalf("pending 域名应回退平台自营，实际 %v", pending["merchant"])
	}

	// 门槛 9：置 verified 后同域名定位到甲。
	if rec, body := f.post(t, "/api/admin/merchants/sites/"+siteID+"/status", "jia.verified.com", adminCookie,
		gin.H{"status": "verified", "note": "核验通过"}); rec.Code != http.StatusOK {
		t.Fatalf("审核通过应成功：%d %v", rec.Code, body)
	}
	verified := probeHost("shop.jia-example.com")
	if verified["merchant"] != f.jia.Slug {
		t.Fatalf("verified 域名应定位到甲（%s），实际 %v", f.jia.Slug, verified["merchant"])
	}
	if verified["reason"] != "" {
		t.Fatalf("verified 域名不应有回退原因，实际 %v", verified["reason"])
	}
}

// 门槛 11：并发安全 —— 同商户并发两次提交，最终只成功 1 条。
func TestSiteGate11ConcurrentSubmitOnlyOneWins(t *testing.T) {
	f := newSiteFixture(t)
	cookie := f.sessionFor(t, f.owner)

	const workers = 4
	var wg sync.WaitGroup
	codes := make([]int, workers)
	start := make(chan struct{})
	for index := 0; index < workers; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			<-start
			domain := "concurrent-" + string(rune('a'+slot)) + ".jia-example.com"
			req, err := newJSONRequest(http.MethodPost, "/api/merchant/sites/custom", gin.H{
				"domain": domain, "applicantNote": "并发提交",
			}, "jia.verified.com", cookie)
			if err != nil {
				codes[slot] = -1
				return
			}
			rec := httptest.NewRecorder()
			f.router.ServeHTTP(rec, req)
			codes[slot] = rec.Code
		}(index)
	}
	close(start)
	wg.Wait()

	success := 0
	for _, code := range codes {
		switch code {
		case http.StatusOK:
			success++
		case http.StatusBadRequest, http.StatusConflict, http.StatusInternalServerError:
			// 配额拒绝 / 数据库忙 / 唯一冲突都是可接受失败；不能是「静默成功」。
		default:
			t.Fatalf("并发提交出现意外状态码 %d（全部：%v）", code, codes)
		}
	}
	if success != 1 {
		t.Fatalf("并发提交应只成功 1 条，实际成功 %d 条（状态码 %v）", success, codes)
	}
	var count int64
	if err := f.db.Model(&model.MerchantSite{}).
		Where("merchant_id = ? AND kind = ?", f.jia.ID, string(model.MerchantSiteKindCustom)).
		Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("库中应有 1 条自有域名，实际 %d 条", count)
	}
}

// newJSONRequest 构造带 JSON body 与 Cookie 的请求（并发测试里不能用 t.Helper 的封装）。
func newJSONRequest(method string, path string, payload any, host string, cookie string) (*http.Request, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Host = host
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
	}
	return req, nil
}

// TestSiteListReturnsCNAMEGuidance 列表接口给未通过的自有域名返回 CNAME 指向与令牌。
func TestSiteListReturnsCNAMEGuidance(t *testing.T) {
	f := newSiteFixture(t)
	cookie := f.sessionFor(t, f.owner)
	if rec, body := f.submitCustom(t, "jia.verified.com", cookie, "shop.jia-example.com", "用途说明"); rec.Code != http.StatusOK {
		t.Fatalf("申请应成功：%d %v", rec.Code, body)
	}

	rec, body := f.getPath(t, "/api/merchant/sites", "jia.verified.com", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("列表应成功：%d %v", rec.Code, body)
	}
	// 接口返回本商户全部站点（子域名 + 自有域名），这里只看自有域名那条。
	custom := customSitesOf(t, body)
	if len(custom) != 1 {
		t.Fatalf("自有域名应 1 条，实际 %d", len(custom))
	}
	first := custom[0]
	if first["cnameTarget"] != "jia.verified.com" {
		t.Fatalf("CNAME 目标应为请求基域，实际 %v", first["cnameTarget"])
	}
	token, _ := first["verifyToken"].(string)
	if len(token) != 32 {
		t.Fatalf("验证令牌应为 32 位 hex，实际 %q（长度 %d）", token, len(token))
	}
	if first["applicantNote"] != "用途说明" {
		t.Fatalf("申请说明未回显：%v", first["applicantNote"])
	}
}

// customSitesOf 从列表响应里挑出 kind=custom 的项。
func customSitesOf(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	items, _ := body["data"].([]any)
	out := make([]map[string]any, 0, len(items))
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if item["kind"] == "custom" {
			out = append(out, item)
		}
	}
	return out
}

// TestSiteRejectNoteVisibleToMerchant 驳回理由必须对商户可见（前端「驳回理由原文」的数据来源）。
func TestSiteRejectNoteVisibleToMerchant(t *testing.T) {
	f := newSiteFixture(t)
	ownerCookie := f.sessionFor(t, f.owner)
	adminCookie := f.adminFor(t)

	rec, body := f.submitCustom(t, "jia.verified.com", ownerCookie, "shop.jia-example.com", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("申请应成功：%d %v", rec.Code, body)
	}
	data, _ := body["data"].(map[string]any)
	site, _ := data["site"].(map[string]any)
	siteID, _ := site["id"].(string)

	rejectNote := "该域名 DNS 未指向平台，请配置 CNAME 后重新申请"
	if rec, body := f.post(t, "/api/admin/merchants/sites/"+siteID+"/status", "jia.verified.com", adminCookie,
		gin.H{"status": "disabled", "note": rejectNote}); rec.Code != http.StatusOK {
		t.Fatalf("驳回应成功：%d %v", rec.Code, body)
	}

	rec, body = f.getPath(t, "/api/merchant/sites", "jia.verified.com", ownerCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("商户查列表应成功：%d %v", rec.Code, body)
	}
	custom := customSitesOf(t, body)
	if len(custom) != 1 {
		t.Fatalf("自有域名应 1 条，实际 %d", len(custom))
	}
	first := custom[0]
	if first["reviewNote"] != rejectNote {
		t.Fatalf("驳回理由未透出给商户：%v", first["reviewNote"])
	}
	if first["status"] != "disabled" {
		t.Fatalf("状态应为 disabled，实际 %v", first["status"])
	}
}

// TestAdminQueueListsPendingAcrossMerchants 审核队列跨商户返回 pending，且带商户名与令牌。
func TestAdminQueueListsPendingAcrossMerchants(t *testing.T) {
	f := newSiteFixture(t)
	ownerCookie := f.sessionFor(t, f.owner)
	adminCookie := f.adminFor(t)

	if rec, body := f.submitCustom(t, "jia.verified.com", ownerCookie, "shop.jia-example.com", "甲的站"); rec.Code != http.StatusOK {
		t.Fatalf("申请应成功：%d %v", rec.Code, body)
	}
	// 乙的 pending 记录（直接落库）。
	if err := f.db.Create(&model.MerchantSite{
		ID: "site-yi-queue", MerchantID: f.yi.ID, Domain: "brand.yi-example.com",
		Kind: model.MerchantSiteKindCustom, Status: model.MerchantSitePending,
		VerifyToken: "token-yi-queue", ApplicantNote: "乙的站",
	}).Error; err != nil {
		t.Fatal(err)
	}

	rec, body := f.getPath(t, "/api/admin/merchant-sites?status=pending&kind=custom", "jia.verified.com", adminCookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("审核队列应成功：%d %v", rec.Code, body)
	}
	data, _ := body["data"].(map[string]any)
	items, _ := data["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("队列应含 2 条跨商户 pending，实际 %d：%v", len(items), data)
	}
	seen := map[string]bool{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		slug, _ := item["merchantSlug"].(string)
		seen[slug] = true
		if item["verifyToken"] == "" || item["verifyToken"] == nil {
			t.Fatalf("队列项缺少验证令牌（人工核验需要）：%v", item)
		}
	}
	if !seen[f.jia.Slug] || !seen[f.yi.Slug] {
		t.Fatalf("队列应同时包含甲与乙，实际 %v", seen)
	}
}

// TestAdminRegisterSiteRespectsQuota 管理员代登记同样受 1 个配额限制。
func TestAdminRegisterSiteRespectsQuota(t *testing.T) {
	f := newSiteFixture(t)
	adminCookie := f.adminFor(t)

	rec, body := f.post(t, "/api/admin/merchants/sites", "jia.verified.com", adminCookie,
		gin.H{"merchantId": f.jia.ID, "domain": "manual.jia-example.com", "kind": "custom"})
	if rec.Code != http.StatusOK {
		t.Fatalf("首条代登记应成功：%d %v", rec.Code, body)
	}
	rec, body = f.post(t, "/api/admin/merchants/sites", "jia.verified.com", adminCookie,
		gin.H{"merchantId": f.jia.ID, "domain": "manual2.jia-example.com", "kind": "custom"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("超配额应 400，实际 %d %v", rec.Code, body)
	}
	if !strings.Contains(messageOf(body), "最多绑定 1 个") {
		t.Fatalf("配额文案不符：%q", messageOf(body))
	}
	// 子域名类型不受配额限制。
	rec, body = f.post(t, "/api/admin/merchants/sites", "jia.verified.com", adminCookie,
		gin.H{"merchantId": f.jia.ID, "domain": "sub.jia.verified.com", "kind": "subdomain"})
	if rec.Code != http.StatusOK {
		t.Fatalf("子域名代登记不受配额限制：%d %v", rec.Code, body)
	}
}
