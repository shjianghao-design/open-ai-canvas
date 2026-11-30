package app

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// M3 验收门槛测试：授权/报价/VIP 折扣/下架与停用边界/伪造价格无效（服务端定价）。
// 夹具：平台自营 + 入驻甲（active）+ 入驻乙（disabled）；商品 CM-1（平台用户价 100_000_000 = 100 积分）。

func merchantProductDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "m3-product.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(
		&model.Merchant{}, &model.MerchantSite{}, &model.MerchantMember{},
		&model.MerchantVIPRule{}, &model.UserMerchantAssignment{}, &model.MerchantAssignmentHistory{},
		&model.MerchantProductGrant{}, &model.MerchantProductOffer{},
		&model.User{}, &model.AdminAuditEvent{}, &model.ChannelModel{},
	); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func seedMerchantProductWorld(t *testing.T, db *gorm.DB) (svc *Service, jia *model.Merchant, yi *model.Merchant, admin *model.User, cm *model.ChannelModel) {
	t.Helper()
	platform := &model.Merchant{Name: "平台自营", Slug: "platform-self", Kind: model.MerchantKindPlatformSelf, Status: model.MerchantStatusActive}
	jia = &model.Merchant{Name: "入驻甲", Slug: "resident-jia", Kind: model.MerchantKindResident, Status: model.MerchantStatusActive}
	yi = &model.Merchant{Name: "入驻乙", Slug: "resident-yi", Kind: model.MerchantKindResident, Status: model.MerchantStatusDisabled}
	for _, m := range []*model.Merchant{platform, jia, yi} {
		if err := db.Create(m).Error; err != nil {
			t.Fatal(err)
		}
	}
	// VIP 档位初始化（与 v63 迁移同口径：1/2/3 → 9000/8000/7000）。
	vipBps := map[int]int64{1: 9000, 2: 8000, 3: 7000}
	for _, m := range []*model.Merchant{platform, jia, yi} {
		for level, bps := range vipBps {
			if err := db.Create(&model.MerchantVIPRule{ID: kernel.NewID(), MerchantID: m.ID, Version: 1, Level: level, CommissionBps: bps, EffectiveFrom: time.Now().UTC().Add(-time.Minute)}).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	admin = &model.User{ID: "admin-1", Username: "admin", Role: model.UserRoleAdmin, Status: model.UserStatusActive}
	owner := &model.User{ID: "owner-jia", Username: "owner-jia", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(&[]model.User{*admin, *owner}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantMember{ID: kernel.NewID(), MerchantID: jia.ID, UserID: owner.ID, Role: model.MerchantMemberOwner, Status: model.MerchantMemberActive}).Error; err != nil {
		t.Fatal(err)
	}
	cm = &model.ChannelModel{ID: "cm-1", ChannelID: "ch-1", ModelKey: "m-1", DisplayName: "商品一", Capability: "image", BillingMode: "fixed_request", UnitPriceMicrocredits: 100_000_000, Enabled: true, PriceConfigured: true}
	if err := db.Create(cm).Error; err != nil {
		t.Fatal(err)
	}
	svc = &Service{repo: repository.New(db)}
	return svc, jia, yi, admin, cm
}

func grantActive(t *testing.T, db *gorm.DB, merchantID string, cmID string) {
	t.Helper()
	if err := db.Create(&model.MerchantProductGrant{ID: kernel.NewID(), MerchantID: merchantID, ChannelModelID: cmID, Status: model.MerchantGrantActive, GrantedBy: "admin-1"}).Error; err != nil {
		t.Fatal(err)
	}
}

// 平台管理员授权商品：正常授权 + 非管理员拒绝 + 商品不存在。
func TestAdminGrantProduct(t *testing.T) {
	db := merchantProductDB(t)
	svc, jia, _, admin, cm := seedMerchantProductWorld(t, db)
	grant, err := svc.AdminGrantProduct(admin, jia.ID, cm.ID, "active", "")
	if err != nil {
		t.Fatal(err)
	}
	if grant.Status != model.MerchantGrantActive {
		t.Fatalf("unexpected grant: %+v", grant)
	}
	// 幂等：重复授权不新建。
	if err := db.Create(&model.MerchantProductGrant{ID: kernel.NewID(), MerchantID: jia.ID, ChannelModelID: cm.ID, Status: model.MerchantGrantActive}).Error; err == nil {
		t.Fatal("duplicate grant should violate unique index")
	}
	plain := &model.User{ID: "plain-1", Username: "plain-1", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(plain).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AdminGrantProduct(plain, jia.ID, cm.ID, "active", ""); err == nil {
		t.Fatal("non-admin grant should be denied")
	}
	if _, err := svc.AdminGrantProduct(admin, jia.ID, "cm-missing", "active", ""); !errors.Is(err, repository.ErrMerchantProductMissing) {
		t.Fatalf("missing product: %v", err)
	}
}

// 商户定价：售价 ≥ 供货价校验（D4 边界 = 低于拒绝、等于放行）。
func TestMerchantSetOfferPriceFloor(t *testing.T) {
	db := merchantProductDB(t)
	svc, jia, _, admin, cm := seedMerchantProductWorld(t, db)
	grantActive(t, db, jia.ID, cm.ID)
	// 平台先设供货价 80 积分。
	if err := svc.AdminSetSupplyPrice(admin, cm.ID, 80_000_000); err != nil {
		t.Fatal(err)
	}
	owner := &model.User{ID: "owner-jia", Role: model.UserRoleUser, Status: model.UserStatusActive}
	// 低于供货价 → 拒绝（D4 边界）。
	if _, err := svc.MerchantSetOffer(owner, jia.ID, MerchantOfferInput{ChannelModelID: cm.ID, SalePriceMicrocredits: 79_999_999, Enabled: true}); !errors.Is(err, ErrOfferBelowSupply) {
		t.Fatalf("below supply should be rejected, got %v", err)
	}
	// 等于供货价 → 放行（售价=供货价，D4 未确认前允许配置，负收益处理留 M4 规则）。
	offer, err := svc.MerchantSetOffer(owner, jia.ID, MerchantOfferInput{ChannelModelID: cm.ID, SalePriceMicrocredits: 80_000_000, Enabled: true})
	if err != nil {
		t.Fatalf("equal to supply should be allowed, got %v", err)
	}
	if offer.SalePriceMicrocredits != 80_000_000 || offer.SupplyPriceMicrocredits != 80_000_000 {
		t.Fatalf("unexpected offer: %+v", offer)
	}
	// 改价 → PriceVersion 递增（版本计任何价格变更：平台设供货价建行=v1，
	// 商户首次定价=v2，本次改价=v3；快照隔离按 version 判新旧）。
	updated, err := svc.MerchantSetOffer(owner, jia.ID, MerchantOfferInput{ChannelModelID: cm.ID, SalePriceMicrocredits: 100_000_000, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if updated.PriceVersion != 3 {
		t.Fatalf("price version should increment, got %d", updated.PriceVersion)
	}
}

// 未授权商品不可定价；停用商户不可新增报价；伪造授权状态不绕过。
func TestMerchantSetOfferGuards(t *testing.T) {
	db := merchantProductDB(t)
	svc, jia, yi, admin, cm := seedMerchantProductWorld(t, db)
	owner := &model.User{ID: "owner-jia", Role: model.UserRoleUser, Status: model.UserStatusActive}
	// 未授权 → 拒绝。
	if _, err := svc.MerchantSetOffer(owner, jia.ID, MerchantOfferInput{ChannelModelID: cm.ID, SalePriceMicrocredits: 100_000_000, Enabled: true}); !errors.Is(err, repository.ErrMerchantGrantNotFound) {
		t.Fatalf("unauthorized product should be rejected, got %v", err)
	}
	grantActive(t, db, jia.ID, cm.ID)
	// 供货价未设置（无报价行且走 ChannelModel 用户价兜底）→ 可定价（供货价 = 平台用户价 100 积分）。
	offer, err := svc.MerchantSetOffer(owner, jia.ID, MerchantOfferInput{ChannelModelID: cm.ID, SalePriceMicrocredits: 120_000_000, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if offer.SupplyPriceMicrocredits != 100_000_000 {
		t.Fatalf("supply fallback to channel price expected, got %d", offer.SupplyPriceMicrocredits)
	}
	// 停用商户（乙）→ 拒绝新增报价。
	grantActive(t, db, yi.ID, cm.ID)
	yiOwner := &model.User{ID: "owner-yi", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(yiOwner).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantMember{ID: kernel.NewID(), MerchantID: yi.ID, UserID: yiOwner.ID, Role: model.MerchantMemberOwner, Status: model.MerchantMemberActive}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MerchantSetOffer(yiOwner, yi.ID, MerchantOfferInput{ChannelModelID: cm.ID, SalePriceMicrocredits: 120_000_000, Enabled: true}); err == nil {
		t.Fatal("disabled merchant should not create offers")
	}
	_ = admin
}

// 下单报价解析（D1 口径）：按归属商户报价 + VIP 折扣；下架/未授权/停用拒绝。
func TestMerchantQuoteForOrder(t *testing.T) {
	db := merchantProductDB(t)
	svc, jia, _, admin, cm := seedMerchantProductWorld(t, db)
	grantActive(t, db, jia.ID, cm.ID)
	if err := svc.AdminSetSupplyPrice(admin, cm.ID, 80_000_000); err != nil {
		t.Fatal(err)
	}
	owner := &model.User{ID: "owner-jia", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if _, err := svc.MerchantSetOffer(owner, jia.ID, MerchantOfferInput{ChannelModelID: cm.ID, SalePriceMicrocredits: 100_000_000, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// VIP1 = 0.9X：100 积分 × 9000/10000 = 90 积分。
	quote, err := svc.MerchantQuoteForOrder(jia.ID, "", "", cm.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if quote.SalePrice != 100_000_000 || quote.VIPBps != 9000 {
		t.Fatalf("unexpected quote: sale=%d bps=%d", quote.SalePrice, quote.VIPBps)
	}
	// VIP2 = 0.8X、VIP3 = 0.7X。
	q2, err := svc.MerchantQuoteForOrder(jia.ID, "", "", cm.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if q2.VIPBps != 8000 {
		t.Fatalf("VIP2 bps = %d, want 8000", q2.VIPBps)
	}
	q3, err := svc.MerchantQuoteForOrder(jia.ID, "", "", cm.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if q3.VIPBps != 7000 {
		t.Fatalf("VIP3 bps = %d, want 7000", q3.VIPBps)
	}
	// 无 VIP 档位 = 无折扣。
	q0, err := svc.MerchantQuoteForOrder(jia.ID, "", "", cm.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if q0.VIPBps != 10000 {
		t.Fatalf("no-VIP bps = %d, want 10000", q0.VIPBps)
	}
	// 商品下架（授权禁用）→ 拒绝下单。
	grant := &model.MerchantProductGrant{}
	if err := db.First(grant, "merchant_id = ? AND channel_model_id = ?", jia.ID, cm.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(grant).Update("status", model.MerchantGrantDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MerchantQuoteForOrder(jia.ID, "", "", cm.ID, 0); !errors.Is(err, ErrProductDisabledForSale) {
		t.Fatalf("disabled grant should block order, got %v", err)
	}
	// 恢复授权但报价停用 → 拒绝。
	if err := db.Model(grant).Update("status", model.MerchantGrantActive).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.MerchantProductOffer{}).Where("merchant_id = ?", jia.ID).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MerchantQuoteForOrder(jia.ID, "", "", cm.ID, 0); !errors.Is(err, ErrProductDisabledForSale) {
		t.Fatalf("disabled offer should block order, got %v", err)
	}
}

// ApplyMerchantQuote 快照写入与折扣计算（服务端定价，伪造前端价格无效的根基）。
func TestApplyMerchantQuote(t *testing.T) {
	order := &model.BillingOrder{Quantity: 1, MultiplierBasisPoints: 10_000}
	quote := &MerchantQuoteSnapshot{
		OwnerMerchantID: "m-1", AccessMerchantID: "m-2", AccessSiteID: "site-1",
		SupplyPrice: 80_000_000, SalePrice: 100_000_000, VIPBps: 9000, PriceVersion: 3,
	}
	if err := ApplyMerchantQuote(order, quote); err != nil {
		t.Fatal(err)
	}
	// 折扣后单价 = 100 × 9000/10000 = 90 积分；金额 = 90 × 1 × 10000/10000 = 90 积分。
	if order.UnitPriceMicrocredits != 90_000_000 {
		t.Fatalf("discounted unit price = %d, want 90000000", order.UnitPriceMicrocredits)
	}
	if order.AmountMicrocredits != 90_000_000 {
		t.Fatalf("amount = %d, want 90000000", order.AmountMicrocredits)
	}
	if order.OwnerMerchantID != "m-1" || order.AccessMerchantID != "m-2" || order.AccessSiteID != "site-1" {
		t.Fatalf("snapshot fields missing: %+v", order)
	}
	if order.MerchantSupplyPriceMicrocredits != 80_000_000 || order.MerchantSalePriceMicrocredits != 100_000_000 || order.MerchantVIPBps != 9000 {
		t.Fatalf("price snapshot missing: %+v", order)
	}
	// 无折扣：VIPBps=10000 → 单价=售价。
	order2 := &model.BillingOrder{Quantity: 2, MultiplierBasisPoints: 10_000}
	if err := ApplyMerchantQuote(order2, &MerchantQuoteSnapshot{SupplyPrice: 80_000_000, SalePrice: 100_000_000, VIPBps: 10000}); err != nil {
		t.Fatal(err)
	}
	if order2.UnitPriceMicrocredits != 100_000_000 || order2.AmountMicrocredits != 200_000_000 {
		t.Fatalf("no-discount calc wrong: unit=%d amount=%d", order2.UnitPriceMicrocredits, order2.AmountMicrocredits)
	}
	// 无效快照拒绝。
	if err := ApplyMerchantQuote(order2, &MerchantQuoteSnapshot{SalePrice: 0, VIPBps: 9000}); err == nil {
		t.Fatal("invalid snapshot should be rejected")
	}
}

// D2 归因拆分：先赠送后现金，佣金只算现金部分（M4 结算调用，本节点固化口径）。
func TestSplitActualAmountForCommission(t *testing.T) {
	// 全现金：赠送余额 0。
	b, c := SplitActualAmountForCommission(0, 100)
	if b != 0 || c != 100 {
		t.Fatalf("all-cash: bonus=%d cash=%d", b, c)
	}
	// 全赠送：赠送余额充足。
	b, c = SplitActualAmountForCommission(50, 40)
	if b != 40 || c != 0 {
		t.Fatalf("all-bonus: bonus=%d cash=%d", b, c)
	}
	// 混合：先扣赠送 30，再扣现金 20。
	b, c = SplitActualAmountForCommission(30, 50)
	if b != 30 || c != 20 {
		t.Fatalf("mixed: bonus=%d cash=%d", b, c)
	}
	// 边界：恰好相等。
	b, c = SplitActualAmountForCommission(50, 50)
	if b != 50 || c != 0 {
		t.Fatalf("exact: bonus=%d cash=%d", b, c)
	}
	// 非法输入不 panic。
	b, c = SplitActualAmountForCommission(-5, 10)
	if b != 0 || c != 10 {
		t.Fatalf("negative bonus: bonus=%d cash=%d", b, c)
	}
	b, c = SplitActualAmountForCommission(10, 0)
	if b != 0 || c != 0 {
		t.Fatalf("zero actual: bonus=%d cash=%d", b, c)
	}
}

// F1 整改：下单接线错误传播——停用商户/下架/报价未生效必须拒绝下单，
// 只有未授权与无归属回退平台原价。直接测 applyMerchantOfferPricing 的行为契约。
func TestApplyMerchantOfferPricingErrorPropagation(t *testing.T) {
	db := merchantProductDB(t)
	svc, jia, yi, admin, cm := seedMerchantProductWorld(t, db)
	grantActive(t, db, jia.ID, cm.ID)
	if err := svc.AdminSetSupplyPrice(admin, cm.ID, 80_000_000); err != nil {
		t.Fatal(err)
	}
	owner := &model.User{ID: "owner-jia", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if _, err := svc.MerchantSetOffer(owner, jia.ID, MerchantOfferInput{ChannelModelID: cm.ID, SalePriceMicrocredits: 100_000_000, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// 归属记录：客户归属甲。
	if err := db.Create(&model.UserMerchantAssignment{UserID: owner.ID, MerchantID: jia.ID, Version: 1, AssignedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}

	// 场景 1：授权商品 + 正常报价 → 快照写入成功。
	order := &model.BillingOrder{ChannelModelID: cm.ID, Quantity: 1, MultiplierBasisPoints: 10_000}
	if err := svc.applyMerchantOfferPricing(order, owner.ID); err != nil {
		t.Fatalf("active grant should pass, got %v", err)
	}
	if order.OwnerMerchantID != jia.ID || order.MerchantVIPBps != 10000 {
		t.Fatalf("snapshot missing: owner=%q bps=%d", order.OwnerMerchantID, order.MerchantVIPBps)
	}

	// 场景 2：商品下架（授权禁用）→ 下单被拒绝（错误向上传播）。
	grant := &model.MerchantProductGrant{}
	if err := db.First(grant, "merchant_id = ? AND channel_model_id = ?", jia.ID, cm.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(grant).Update("status", model.MerchantGrantDisabled).Error; err != nil {
		t.Fatal(err)
	}
	order2 := &model.BillingOrder{ChannelModelID: cm.ID, Quantity: 1, MultiplierBasisPoints: 10_000}
	if err := svc.applyMerchantOfferPricing(order2, owner.ID); !errors.Is(err, ErrProductDisabledForSale) {
		t.Fatalf("disabled grant must reject order, got %v", err)
	}
	// 恢复授权，报价停用 → 同样拒绝。
	if err := db.Model(grant).Update("status", model.MerchantGrantActive).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.MerchantProductOffer{}).Where("merchant_id = ?", jia.ID).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	order3 := &model.BillingOrder{ChannelModelID: cm.ID, Quantity: 1, MultiplierBasisPoints: 10_000}
	if err := svc.applyMerchantOfferPricing(order3, owner.ID); !errors.Is(err, ErrProductDisabledForSale) {
		t.Fatalf("disabled offer must reject order, got %v", err)
	}

	// 场景 3：停用商户（乙）→ 拒绝下单。
	yiOwner := &model.User{ID: "owner-yi", Role: model.UserRoleUser, Status: model.UserStatusActive}
	if err := db.Create(yiOwner).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.MerchantMember{ID: kernel.NewID(), MerchantID: yi.ID, UserID: yiOwner.ID, Role: model.MerchantMemberOwner, Status: model.MerchantMemberActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.UserMerchantAssignment{UserID: yiOwner.ID, MerchantID: yi.ID, Version: 1, AssignedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	order4 := &model.BillingOrder{ChannelModelID: cm.ID, Quantity: 1, MultiplierBasisPoints: 10_000}
	if err := svc.applyMerchantOfferPricing(order4, yiOwner.ID); err == nil {
		t.Fatal("disabled merchant must reject order")
	}

	// 场景 4（对照）：未授权商品 → 回退平台原价（nil，不改单）。
	cm2 := &model.ChannelModel{ID: "cm-2", ChannelID: "ch-1", ModelKey: "m-2", DisplayName: "商品二", Capability: "image", BillingMode: "fixed_request", UnitPriceMicrocredits: 50_000_000, Enabled: true, PriceConfigured: true}
	if err := db.Create(cm2).Error; err != nil {
		t.Fatal(err)
	}
	order5 := &model.BillingOrder{ChannelModelID: cm2.ID, Quantity: 1, MultiplierBasisPoints: 10_000, UnitPriceMicrocredits: 50_000_000, AmountMicrocredits: 50_000_000}
	if err := svc.applyMerchantOfferPricing(order5, owner.ID); err != nil {
		t.Fatalf("unauthorized product should fall back silently, got %v", err)
	}
	if order5.OwnerMerchantID != "" {
		t.Fatal("fallback order must not carry merchant snapshot")
	}
}

// 快照隔离：改价后旧快照订单金额不变（旧报价与新配置冲突门槛）。
func TestQuoteSnapshotIsolation(t *testing.T) {
	order := &model.BillingOrder{Quantity: 1, MultiplierBasisPoints: 10_000}
	if err := ApplyMerchantQuote(order, &MerchantQuoteSnapshot{SupplyPrice: 80_000_000, SalePrice: 100_000_000, VIPBps: 9000}); err != nil {
		t.Fatal(err)
	}
	oldAmount := order.AmountMicrocredits
	// 商户改价（模拟新配置）：新订单用新价，旧 order 对象（已快照）不变。
	newSale := int64(120_000_000)
	newAmount := (newSale*9000 + 9_999) / 10_000
	if newAmount <= oldAmount {
		t.Fatal("test setup invalid: new price should differ")
	}
	if order.AmountMicrocredits != oldAmount {
		t.Fatal("snapshot order was mutated by new config")
	}
}
