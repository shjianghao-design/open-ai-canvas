package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"yingce/backend/internal/auth"
	"yingce/backend/internal/model"

	"github.com/gin-gonic/gin"
)

// M5-⑤：权限边界与导出隔离矩阵。
//
// 验收门槛原文：「商户不能修改供货价、VIP 档位或佣金（接口级测试：商户调用管理端接口 403）」
// 「导出隔离（商户导出含他人数据 = 失败）」。
//
// 夹具复用 merchant_routes_test.go 的 newMerchantHTTPFixture，但这里需要同时挂
// 平台侧与管理侧路由，因此单独构造 router。

// m5Fixture 同时挂 /api/admin/merchants 与 /api/merchant 两组路由。
type m5Fixture struct {
	*merchantHTTPFixture
}

func newM5Fixture(t *testing.T) *m5Fixture {
	t.Helper()
	base := newMerchantHTTPFixture(t)
	// 补挂平台侧路由（原夹具只挂了商户侧）。
	RegisterMerchantAdminRoutes(base.router.Group("/api"), base.svc)
	return &m5Fixture{merchantHTTPFixture: base}
}

// post 发送带 JSON body 的请求（原夹具只有 get，M5 需要 POST 覆盖写接口）。
func (f *m5Fixture) post(t *testing.T, path string, host string, cookie string, payload any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set("Content-Type", "application/json")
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

// getPath 发送指定路径的 GET 请求。
func (f *m5Fixture) getPath(t *testing.T, path string, host string, cookie string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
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

// TestM5MerchantCannotCallAdminWriteEndpoints 商户 owner 调用管理端写接口必须 403。
// 这是验收门槛「商户不能修改供货价、VIP 档位或佣金」的接口级证据。
func TestM5MerchantCannotCallAdminWriteEndpoints(t *testing.T) {
	f := newM5Fixture(t)
	cookie := f.sessionFor(t, f.owner)

	cases := []struct {
		name    string
		path    string
		payload any
	}{
		{"修改佣金费率", "/api/admin/merchants/" + f.jia.ID + "/commission-rate", gin.H{"commissionBps": 9000}},
		{"修改供货价", "/api/admin/merchants/products/supply-price", gin.H{"productId": "p-1", "merchantId": f.jia.ID, "supplyPriceMicrocredits": 1}},
		{"设置VIP档位", "/api/admin/merchants/users/some-user/vip-level", gin.H{"level": 3}},
		{"新建商户", "/api/admin/merchants", gin.H{"name": "偷建", "slug": "stolen"}},
		{"变更商户状态", "/api/admin/merchants/" + f.jia.ID + "/status", gin.H{"status": "disabled"}},
		{"登记站点", "/api/admin/merchants/sites", gin.H{"merchantId": f.jia.ID, "domain": "evil.com"}},
		{"转属客户", "/api/admin/merchants/reassign", gin.H{"userId": "plain-user", "toMerchantId": f.yi.ID, "reason": "越权"}},
		{"授权商品", "/api/admin/merchants/products/grants", gin.H{"merchantId": f.jia.ID, "productId": "p-1"}},
		{"手动触发对账", "/api/admin/merchants/reconciliation-runs", gin.H{"merchantId": f.jia.ID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, body := f.post(t, tc.path, "jia.verified.com:443", cookie, tc.payload)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s：期望 403，实际 %d body=%v", tc.name, rec.Code, body)
			}
		})
	}
}

// TestM5MerchantCannotReadAdminEndpoints 商户 owner 调用管理端读接口同样 403。
func TestM5MerchantCannotReadAdminEndpoints(t *testing.T) {
	f := newM5Fixture(t)
	cookie := f.sessionFor(t, f.owner)

	paths := []string{
		"/api/admin/merchants",
		"/api/admin/merchants/" + f.jia.ID,
		"/api/admin/merchants/" + f.jia.ID + "/customers",
		"/api/admin/merchants/" + f.jia.ID + "/members",
		"/api/admin/merchants/" + f.jia.ID + "/sites",
		"/api/admin/merchants/commissions",
		"/api/admin/merchants/commissions/export.csv",
		"/api/admin/merchants/reconciliation-runs",
		"/api/admin/merchants/" + f.jia.ID + "/revenue-summary",
		"/api/admin/merchants/" + f.jia.ID + "/audit-events",
		"/api/admin/merchants/reassign-history/plain-user",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			rec, body := f.getPath(t, path, "jia.verified.com:443", cookie)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s：期望 403，实际 %d body=%v", path, rec.Code, body)
			}
		})
	}
}

// TestM5PlainUserCannotAccessMerchantEndpoints 无商户身份用户访问商户侧接口 403。
func TestM5PlainUserCannotAccessMerchantEndpoints(t *testing.T) {
	f := newM5Fixture(t)
	cookie := f.sessionFor(t, f.plain)

	paths := []string{
		"/api/merchant/customers",
		"/api/merchant/revenue-summary",
		"/api/merchant/commissions",
		"/api/merchant/commissions/export.csv",
		"/api/merchant/offers",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			rec, body := f.getPath(t, path, "jia.verified.com:443", cookie)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s：期望 403，实际 %d body=%v", path, rec.Code, body)
			}
		})
	}
}

// TestM5MerchantCannotSeeOtherMerchantData 甲 owner 在乙域名下不能读到乙的数据。
// 乙没有 owner 记录，甲在乙域名下 RequireMerchantAdmin 应失败。
func TestM5MerchantCannotSeeOtherMerchantData(t *testing.T) {
	f := newM5Fixture(t)
	cookie := f.sessionFor(t, f.owner)

	// 给乙建一个站点，甲 owner 访问乙域名。
	if err := f.db.Create(&model.MerchantSite{
		ID: "site-yi", MerchantID: f.yi.ID, Domain: "yi.verified.com", Status: model.MerchantSiteVerified,
	}).Error; err != nil {
		t.Fatal(err)
	}

	paths := []string{
		"/api/merchant/customers",
		"/api/merchant/revenue-summary",
		"/api/merchant/commissions",
		"/api/merchant/commissions/export.csv",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			rec, body := f.getPath(t, path, "yi.verified.com:443", cookie)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s：甲在乙域名下期望 403，实际 %d body=%v", path, rec.Code, body)
			}
		})
	}
}

// TestM5MerchantExportExcludesOtherMerchantRows 导出隔离：甲导出的 CSV 不含乙的数据。
func TestM5MerchantExportExcludesOtherMerchantRows(t *testing.T) {
	f := newM5Fixture(t)
	cookie := f.sessionFor(t, f.owner)

	// 甲、乙各一条佣金记录。
	for _, item := range []struct {
		id         string
		merchantID string
		orderID    string
	}{
		{"ledger-jia", f.jia.ID, "order-jia"},
		{"ledger-yi", f.yi.ID, "order-yi"},
	} {
		if err := f.db.Create(&model.MerchantCommissionLedger{
			ID: item.id, BillingOrderID: item.orderID, SettlementRound: 1,
			MerchantID: item.merchantID, UserID: "u-1",
			ActualAmountMicrocredits: 5_000_000, CashCreditsUsedMicrocredits: 5_000_000,
			SupplyPriceMicrocredits: 80_000_000, SalePriceMicrocredits: 100_000_000,
			VIPBps: 10000, CommissionBps: 500, CommissionMicrocredits: 250_000,
			PlatformNetMicrocredits: 19_750_000, Status: model.CommissionStatusActive,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}

	rec, _ := f.getPath(t, "/api/merchant/commissions/export.csv", "jia.verified.com:443", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("导出失败：%d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !bytes.Contains([]byte(body), []byte("order-jia")) {
		t.Fatalf("导出内容缺少自己商户的订单 order-jia")
	}
	if bytes.Contains([]byte(body), []byte("order-yi")) {
		t.Fatalf("导出内容泄漏了乙商户的订单 order-yi")
	}
	// 凭据不得出现在导出中。
	for _, secret := range []string{"password_hash", "PasswordHash", "token", "Token"} {
		if bytes.Contains([]byte(body), []byte(secret)) {
			t.Fatalf("导出内容包含敏感字段关键字 %q", secret)
		}
	}
}

// TestM5MerchantExportIgnoresMerchantIDQuery 商户导出时传 merchantId 参数不能越权。
func TestM5MerchantExportIgnoresMerchantIDQuery(t *testing.T) {
	f := newM5Fixture(t)
	cookie := f.sessionFor(t, f.owner)

	if err := f.db.Create(&model.MerchantCommissionLedger{
		ID: "ledger-yi-only", BillingOrderID: "order-yi-only", SettlementRound: 1,
		MerchantID: f.yi.ID, UserID: "u-1",
		ActualAmountMicrocredits: 5_000_000, CashCreditsUsedMicrocredits: 5_000_000,
		SupplyPriceMicrocredits: 80_000_000, SalePriceMicrocredits: 100_000_000,
		VIPBps: 10000, CommissionBps: 500, CommissionMicrocredits: 250_000,
		PlatformNetMicrocredits: 19_750_000, Status: model.CommissionStatusActive,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// 甲尝试用 merchantId 参数指定乙。
	rec, _ := f.getPath(t, "/api/merchant/commissions/export.csv?merchantId="+f.yi.ID, "jia.verified.com:443", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("导出失败：%d %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("order-yi-only")) {
		t.Fatalf("merchantId 参数覆盖生效，导出泄漏乙商户数据")
	}
}

// TestM5MerchantOrderTraceCrossTenantForbidden 商户查他人订单链路 403。
func TestM5MerchantOrderTraceCrossTenantForbidden(t *testing.T) {
	f := newM5Fixture(t)
	cookie := f.sessionFor(t, f.owner)

	// 乙的订单。
	if err := f.db.Create(&model.BillingOrder{
		ID: "order-yi-trace", UserID: "u-1", IdempotencyKey: "idem-yi-trace",
		OwnerMerchantID: f.yi.ID, Status: model.BillingStatusSettled,
		ActualAmountMicrocredits:        5_000_000,
		MerchantSupplyPriceMicrocredits: 80_000_000, MerchantSalePriceMicrocredits: 100_000_000,
		MerchantVIPBps: 10000,
	}).Error; err != nil {
		t.Fatal(err)
	}

	rec, body := f.getPath(t, "/api/merchant/orders/order-yi-trace/trace", "jia.verified.com:443", cookie)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("跨商户查订单链路：期望 403，实际 %d body=%v", rec.Code, body)
	}
}

// TestM5MerchantOrderTraceOwnOrderOK 商户查自己订单链路可读且链条完整。
func TestM5MerchantOrderTraceOwnOrderOK(t *testing.T) {
	f := newM5Fixture(t)
	cookie := f.sessionFor(t, f.owner)

	order := &model.BillingOrder{
		ID: "order-jia-trace", UserID: "u-1", IdempotencyKey: "idem-jia-trace",
		OwnerMerchantID: f.jia.ID, Status: model.BillingStatusSettled,
		ActualAmountMicrocredits:        5_000_000,
		MerchantSupplyPriceMicrocredits: 80_000_000, MerchantSalePriceMicrocredits: 100_000_000,
		MerchantVIPBps: 10000,
	}
	if err := f.db.Create(order).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&model.CreditLedgerEntry{
		ID: "entry-jia-trace", UserID: "u-1", Type: model.CreditLedgerConsume,
		AmountMicrocredits: -5_000_000, BillingOrderID: order.ID,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&model.MerchantCommissionLedger{
		ID: "ledger-jia-trace", BillingOrderID: order.ID, SettlementRound: 1,
		MerchantID: f.jia.ID, UserID: "u-1",
		ActualAmountMicrocredits: 5_000_000, CashCreditsUsedMicrocredits: 5_000_000,
		SupplyPriceMicrocredits: 80_000_000, SalePriceMicrocredits: 100_000_000,
		VIPBps: 10000, CommissionBps: 500, CommissionMicrocredits: 250_000,
		PlatformNetMicrocredits: 19_750_000, Status: model.CommissionStatusActive,
	}).Error; err != nil {
		t.Fatal(err)
	}

	rec, body := f.getPath(t, "/api/merchant/orders/order-jia-trace/trace", "jia.verified.com:443", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("查自己订单链路失败：%d %v", rec.Code, body)
	}
	data, _ := body["data"].(map[string]any)
	if data == nil {
		t.Fatalf("响应缺少 data：%v", body)
	}
	if complete, _ := data["chainComplete"].(bool); !complete {
		t.Fatalf("链条应完整，实际 chainComplete=false notes=%v", data["chainNotes"])
	}
	credits, _ := data["creditEntries"].([]any)
	if len(credits) != 1 {
		t.Fatalf("扣款流水应为 1 条，实际 %d", len(credits))
	}
	commissions, _ := data["commissions"].([]any)
	if len(commissions) != 1 {
		t.Fatalf("佣金记录应为 1 条，实际 %d", len(commissions))
	}
}
