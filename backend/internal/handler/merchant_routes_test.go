package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"yingce/backend/internal/auth"
	"yingce/backend/internal/database"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
	"yingce/backend/internal/service"
)

// M2 整改 B2：Host 识别 + 商户权限在真实 HTTP 链路的越权矩阵测试。
// 夹具：平台自营 + 入驻甲/入驻乙，甲 owner（merchant-manager），普通用户，
// 甲站点 verified、pending、disabled 各一；全量 MigrateSchema（含 AuthSession）。

type merchantHTTPFixture struct {
	router   *gin.Engine
	db       *gorm.DB
	svc      *service.Service
	platform *model.Merchant
	jia      *model.Merchant
	yi       *model.Merchant
	owner    *model.User // 甲 owner
	plain    *model.User // 无商户身份普通用户
}

func newMerchantHTTPFixture(t *testing.T) *merchantHTTPFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "m2r.db")+"?_busy_timeout=5000&_journal_mode=WAL"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateSchema(db); err != nil {
		t.Fatal(err)
	}
	// 迁移 v62 已自动创建 platform-self，这里复用；只补两个入驻商户。
	platform := &model.Merchant{}
	if err := db.First(platform, "slug = ?", "platform-self").Error; err != nil {
		t.Fatal(err)
	}
	jia := &model.Merchant{Name: "入驻甲", Slug: "resident-jia", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive}
	yi := &model.Merchant{Name: "入驻乙", Slug: "resident-yi", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive}
	for _, m := range []*model.Merchant{jia, yi} {
		if err := db.Create(m).Error; err != nil {
			t.Fatal(err)
		}
	}
	hash, err := auth.HashPassword("password-1")
	if err != nil {
		t.Fatal(err)
	}
	owner := &model.User{ID: "owner-jia", Username: "owner-jia", Role: model.UserRoleUser, Status: model.UserStatusActive, PasswordHash: hash}
	plain := &model.User{ID: "plain-user", Username: "plain-user", Role: model.UserRoleUser, Status: model.UserStatusActive, PasswordHash: hash}
	if err := db.Create(&[]model.User{*owner, *plain}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantMember{ID: kernel.NewID(), MerchantID: jia.ID, UserID: owner.ID, Role: model.MerchantMemberOwner, Status: model.MerchantMemberActive}).Error; err != nil {
		t.Fatal(err)
	}
	sites := []model.MerchantSite{
		{ID: kernel.NewID(), MerchantID: jia.ID, Domain: "jia.verified.com", Status: model.MerchantSiteVerified},
		{ID: kernel.NewID(), MerchantID: jia.ID, Domain: "jia.pending.com", Status: model.MerchantSitePending},
		{ID: kernel.NewID(), MerchantID: jia.ID, Domain: "jia.disabled.com", Status: model.MerchantSiteDisabled},
	}
	if err := db.Create(&sites).Error; err != nil {
		t.Fatal(err)
	}
	svc := service.New(repository.New(db), dir)
	ConfigureRuntime(svc)
	t.Cleanup(func() { ConfigureRuntime(nil); svc.Close(); sqlDB, _ := db.DB(); _ = sqlDB.Close() })
	router := gin.New()
	RegisterMerchantRoutes(router.Group("/api"), svc)
	return &merchantHTTPFixture{router: router, db: db, svc: svc, platform: platform, jia: jia, yi: yi, owner: owner, plain: plain}
}

func (f *merchantHTTPFixture) sessionFor(t *testing.T, user *model.User) string {
	t.Helper()
	sessionID := "sess-" + user.ID
	token := "token-" + user.ID
	if err := f.db.Create(&model.AuthSession{ID: sessionID, UserID: user.ID, TokenHash: auth.HashToken(token), ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	return sessionID + "." + token
}

func (f *merchantHTTPFixture) get(t *testing.T, host string, cookie string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/merchant/self", nil)
	req.Host = host
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec, body
}

// 甲 owner 在 verified 站点域名下访问 → 命中甲商户，返回甲信息。
func TestMerchantSelfOwnerOnVerifiedHostGetsOwnMerchant(t *testing.T) {
	f := newMerchantHTTPFixture(t)
	cookie := f.sessionFor(t, f.owner)
	rec, body := f.get(t, "jia.verified.com:443", cookie)
	if rec.Code != 200 {
		t.Fatalf("owner on verified host: %d %s", rec.Code, rec.Body.String())
	}
	data, _ := body["data"].(map[string]any)
	if data["id"] != f.jia.ID {
		t.Fatalf("expected merchant jia, got %v", data["id"])
	}
}

// 未知域名 → 回退平台自营；owner 非平台商户成员 → 403。
func TestMerchantSelfUnknownHostFallsBackToPlatformAndOwnerDenied(t *testing.T) {
	f := newMerchantHTTPFixture(t)
	cookie := f.sessionFor(t, f.owner)
	rec, body := f.get(t, "unknown.example.com", cookie)
	if rec.Code != 403 {
		t.Fatalf("owner on unknown host should be denied by platform merchant, got %d %v", rec.Code, body)
	}
}

// pending/disabled 站点域名 → 回退平台自营，回退原因被记录（B1 审计）。
func TestMerchantSelfPendingAndDisabledHostsFallbackReasonRecorded(t *testing.T) {
	f := newMerchantHTTPFixture(t)
	// 用中间件上下文直查：构造带中间件的路由把原因透出。
	router := gin.New()
	router.Use(func(c *gin.Context) {
		MerchantSiteMiddleware(f.svc)(c)
		c.Next()
	})
	router.GET("/probe", func(c *gin.Context) {
		ok(c, gin.H{"reason": MerchantFallbackReasonFromContext(c), "merchant": MerchantFromContext(c).Slug})
	})
	for _, tc := range []struct{ host, wantReason string }{
		{"jia.pending.com", "pending"},
		{"jia.disabled.com", "disabled"},
		{"never-registered.com", "unknown"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/probe", nil)
		req.Host = tc.host
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		data, _ := body["data"].(map[string]any)
		if data["reason"] != tc.wantReason {
			t.Fatalf("host %q fallback reason = %v, want %q", tc.host, data["reason"], tc.wantReason)
		}
		if data["merchant"] != "platform-self" {
			t.Fatalf("host %q should fall back to platform-self, got %v", tc.host, data["merchant"])
		}
	}
}

// 伪造 Host（未登记域名）→ 回退平台自营，不能命中任何入驻商户。
func TestMerchantSelfForgedHostCannotHitResidentMerchant(t *testing.T) {
	f := newMerchantHTTPFixture(t)
	cookie := f.sessionFor(t, f.owner)
	for _, host := range []string{"jia.verified.com.evil.com", "fake-jia.verified.com", "yi.verified.com"} {
		rec, _ := f.get(t, host, cookie)
		if rec.Code == 200 {
			t.Fatalf("forged host %q must not resolve to a resident merchant", host)
		}
	}
}

// 普通用户（非任何商户成员）在 verified 站点下 → 403。
func TestMerchantSelfPlainUserForbidden(t *testing.T) {
	f := newMerchantHTTPFixture(t)
	cookie := f.sessionFor(t, f.plain)
	rec, _ := f.get(t, "jia.verified.com", cookie)
	if rec.Code != 403 {
		t.Fatalf("plain user should be 403, got %d %s", rec.Code, rec.Body.String())
	}
}

// owner 访问另一商户（乙的域名若存在则走乙；这里用"甲 owner + 未知域名回退平台自营"验证跨商户语义：
// owner 只属甲，对平台自营无成员身份 → 403，证明跨商户不扩权）。
// 更直接的跨商户场景：乙 owner 访问甲站点域名。补一个乙 owner。
func TestMerchantSelfCrossMerchantOwnerForbidden(t *testing.T) {
	f := newMerchantHTTPFixture(t)
	yiOwner := &model.User{ID: "owner-yi", Username: "owner-yi", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := f.db.Create(yiOwner).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&model.MerchantMember{ID: kernel.NewID(), MerchantID: f.yi.ID, UserID: yiOwner.ID, Role: model.MerchantMemberOwner, Status: model.MerchantMemberActive}).Error; err != nil {
		t.Fatal(err)
	}
	cookie := f.sessionFor(t, yiOwner)
	// 乙 owner 在甲的 verified 站点域名下请求 → Host 解析为甲，乙 owner 对甲无权限 → 403。
	rec, _ := f.get(t, "jia.verified.com", cookie)
	if rec.Code != 403 {
		t.Fatalf("cross-merchant owner should be 403, got %d %s", rec.Code, rec.Body.String())
	}
}

// 平台管理员在任何域名下都可读（RequireMerchantAdmin 平台管理员直通）。
func TestMerchantSelfPlatformAdminPassesAnywhere(t *testing.T) {
	f := newMerchantHTTPFixture(t)
	admin := &model.User{ID: "admin-root", Username: "admin-root", Role: model.UserRoleAdmin, Status: model.UserStatusActive}
	if err := f.db.Create(admin).Error; err != nil {
		t.Fatal(err)
	}
	cookie := f.sessionFor(t, admin)
	rec, body := f.get(t, "jia.verified.com", cookie)
	if rec.Code != 200 {
		t.Fatalf("platform admin should pass, got %d %s", rec.Code, rec.Body.String())
	}
	data, _ := body["data"].(map[string]any)
	if data["id"] != f.jia.ID {
		t.Fatalf("admin on jia host should see jia, got %v", data["id"])
	}
	// 未知域名 → 平台自营。
	rec, body = f.get(t, "anything.example.com", cookie)
	if rec.Code != 200 {
		t.Fatalf("platform admin on unknown host should pass, got %d", rec.Code)
	}
	data, _ = body["data"].(map[string]any)
	if data["id"] != f.platform.ID {
		t.Fatalf("admin on unknown host should see platform, got %v", data["id"])
	}
}

// 匿名请求 → 401（先于权限判定）。
func TestMerchantSelfAnonymousUnauthorized(t *testing.T) {
	f := newMerchantHTTPFixture(t)
	rec, _ := f.get(t, "jia.verified.com", "")
	if rec.Code != 401 {
		t.Fatalf("anonymous should be 401, got %d", rec.Code)
	}
}

// 伪造会话 token → 401。
func TestMerchantSelfForgedSessionUnauthorized(t *testing.T) {
	f := newMerchantHTTPFixture(t)
	rec, _ := f.get(t, "jia.verified.com", "sess-owner-jia.forged-token")
	if rec.Code != 401 {
		t.Fatalf("forged session should be 401, got %d", rec.Code)
	}
}
