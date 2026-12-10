package portraitlibrary

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 这些用例覆盖 L2 三条不能靠「代码看起来对」保证的规则：
//
//  1. 描述变更必须作废旧变体；描述不变则保留。
//  2. 变体提示词必须包含身份条款，模型漏抄要补。
//  3. 衍生条目继承母版身份描述，且以 ready 直接落库（否则永远留在 pending）。

type assetFixture struct {
	service *Service
	repo    *repository.Repository
	admin   *model.User
	itemID  string
}

func newAssetFixture(t *testing.T) *assetFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&model.PortraitLibrarySource{}, &model.PortraitLibraryItem{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	admin := &model.User{ID: "admin", Username: "admin", Role: model.UserRoleAdmin, Status: model.UserStatusActive}
	repo := repository.New(db)
	service := New(repo, t.TempDir(), adminGateStub{actor: admin})
	// 唯一索引要求 (source_key, external_key)，测试里固定用一个外部键。
	item := &model.PortraitLibraryItem{
		ID: "item-1", SourceKey: SourceCustom, ExternalKey: "ext-1", GroupKey: SourceCustom + ":M001",
		Code: "M001", Age: "3-10岁", Gender: "女童", Shot: "全身", Name: "小雨",
		Status: model.PortraitLibraryStatusPending, Enabled: true,
		CreatedBy: admin.ID, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := repo.CreatePortraitLibraryItem(item); err != nil {
		t.Fatal(err)
	}
	return &assetFixture{service: service, repo: repo, admin: admin, itemID: item.ID}
}

// adminGateStub 只做「放行 + 记账」，把审核关注点留给真实实现。
type adminGateStub struct{ actor *model.User }

func (g adminGateStub) RequireAdmin(actor *model.User) error {
	if actor == nil || actor.Role != model.UserRoleAdmin {
		return errNotAdmin
	}
	return nil
}

func (g adminGateStub) AppendAudit(*model.User, string, string, string, string, any) error { return nil }

type stubError string

func (e stubError) Error() string { return string(e) }

const errNotAdmin = stubError("需要管理员权限")

// TestSaveDescriptionInvalidatesVariantsWhenIdentityChanges 守住「描述变了变体必须作废」。
// 反例的危害是静默的：旧变体仍能出图，但脸已经不是描述里那个人。
func TestSaveDescriptionInvalidatesVariantsWhenIdentityChanges(t *testing.T) {
	fx := newAssetFixture(t)

	first, err := fx.service.SaveDescription(fx.admin, fx.itemID, AssetDescription{Description: "3-10岁女童，圆脸，单眼皮", Model: "vision-a", TaskID: "task-1"})
	if err != nil {
		t.Fatalf("首次反推失败: %v", err)
	}
	if first.Description != "3-10岁女童，圆脸，单眼皮" {
		t.Fatalf("描述未写回: %q", first.Description)
	}

	if _, err := fx.service.SaveVariants(fx.admin, fx.itemID, AssetVariants{
		Variants: []model.PortraitLibraryPromptVariant{{ID: "v1", Prompt: "3-10岁女童，圆脸，单眼皮，白色连衣裙，户外草地"}},
		Model:    "plan-b",
		TaskID:   "task-2",
	}); err != nil {
		t.Fatalf("衍生失败: %v", err)
	}
	saved, variants, err := fx.service.AdminItemVariants(fx.admin, fx.itemID)
	if err != nil {
		t.Fatal(err)
	}
	if saved == nil {
		t.Fatal("条目详情不应为空")
	}
	if len(variants) != 1 {
		t.Fatalf("变体应有 1 条，实际 %d", len(variants))
	}

	// 描述不变：变体必须留住，否则每次重复反推都要重花钱衍生。
	if _, err := fx.service.SaveDescription(fx.admin, fx.itemID, AssetDescription{Description: "3-10岁女童，圆脸，单眼皮", Model: "vision-a", TaskID: "task-3"}); err != nil {
		t.Fatal(err)
	}
	if _, variants, err = fx.service.AdminItemVariants(fx.admin, fx.itemID); err != nil {
		t.Fatal(err)
	}
	if len(variants) != 1 {
		t.Fatalf("描述未变时变体应保留，实际 %d 条", len(variants))
	}

	// 描述变了：变体必须清空。
	if _, err := fx.service.SaveDescription(fx.admin, fx.itemID, AssetDescription{Description: "3-10岁女童，鹅蛋脸，双眼皮", Model: "vision-a", TaskID: "task-4"}); err != nil {
		t.Fatal(err)
	}
	item, variants, err := fx.service.AdminItemVariants(fx.admin, fx.itemID)
	if err != nil {
		t.Fatal(err)
	}
	if len(variants) != 0 {
		t.Fatalf("描述变更后变体应清空，实际 %d 条", len(variants))
	}
	if item.PromptVariantsJSON != "" {
		t.Fatalf("描述变更后 prompt_variants_json 应为空，实际 %q", item.PromptVariantsJSON)
	}
	if item.VariantsModel != "" || item.VariantsTaskID != "" || item.VariantsGeneratedAt != nil {
		t.Fatalf("描述变更后变体元数据应清空: model=%q task=%q at=%v", item.VariantsModel, item.VariantsTaskID, item.VariantsGeneratedAt)
	}
}

// TestSaveVariantsForcesIdentityPrefix 守住「身份条款不可缺」。
// 模型经常把身份描述润色成自己的话；润色过的脸就是另一张脸。
func TestSaveVariantsForcesIdentityPrefix(t *testing.T) {
	fx := newAssetFixture(t)
	identity := "5岁女童，圆脸，单眼皮，黑短发，肤色偏白"
	if _, err := fx.service.SaveDescription(fx.admin, fx.itemID, AssetDescription{Description: identity}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.service.SaveVariants(fx.admin, fx.itemID, AssetVariants{
		Variants: []model.PortraitLibraryPromptVariant{
			{ID: "v1", Prompt: "穿黄色卫衣，室内白墙，半身"},
			{ID: "v2", Title: "海边", Prompt: identity + "，白色吊带裙，海边沙滩，全身"},
			{ID: "v3", Prompt: "   "},
		},
	}); err != nil {
		t.Fatal(err)
	}
	_, variants, err := fx.service.AdminItemVariants(fx.admin, fx.itemID)
	if err != nil {
		t.Fatal(err)
	}
	if len(variants) != 2 {
		t.Fatalf("空提示词应被跳过，期望 2 条，实际 %d", len(variants))
	}
	if !strings.HasPrefix(variants[0].Prompt, identity) {
		t.Fatalf("缺失身份条款的提示词应补前缀，实际 %q", variants[0].Prompt)
	}
	if variants[0].Title != "变体 1" {
		t.Fatalf("空标题应自动编号，实际 %q", variants[0].Title)
	}
	if strings.Count(variants[1].Prompt, identity) != 1 {
		t.Fatalf("已含身份条款的提示词不应重复补齐，实际 %q", variants[1].Prompt)
	}
}

// TestSaveVariantsRequiresDescription 守住能力顺序：没有身份条款就不允许衍生。
func TestSaveVariantsRequiresDescription(t *testing.T) {
	fx := newAssetFixture(t)
	_, err := fx.service.SaveVariants(fx.admin, fx.itemID, AssetVariants{
		Variants: []model.PortraitLibraryPromptVariant{{ID: "v1", Prompt: "任意"}},
	})
	if err == nil {
		t.Fatal("缺少描述时应拒绝衍生")
	}
	if !strings.Contains(err.Error(), "先反推") {
		t.Fatalf("错误信息应指向反推，实际 %v", err)
	}
}

// TestCreateDerivedItemInheritsIdentityAndLandsReady 守住衍生条目的两条不变量：
// 身份描述继承母版（不重新反推），并且直接 ready（否则同步 worker 永远领不到）。
func TestCreateDerivedItemInheritsIdentityAndLandsReady(t *testing.T) {
	fx := newAssetFixture(t)
	identity := "5岁女童，圆脸，单眼皮"
	if _, err := fx.service.SaveDescription(fx.admin, fx.itemID, AssetDescription{Description: identity, Model: "vision-a"}); err != nil {
		t.Fatal(err)
	}

	derived, err := fx.service.CreateDerivedItem(fx.admin, DerivedItemRequest{
		ParentID:     fx.itemID,
		Shot:         "halfbody",
		VariantID:    "v1",
		RenderTaskID: "task-render-1",
		Data:         samplePNG(t),
	})
	if err != nil {
		t.Fatalf("创建衍生条目失败: %v", err)
	}
	if derived.Description != identity {
		t.Fatalf("衍生条目应继承母版描述，实际 %q", derived.Description)
	}
	if derived.DescriptionModel != "vision-a" {
		t.Fatalf("衍生条目应继承描述模型，实际 %q", derived.DescriptionModel)
	}
	if derived.Origin != model.PortraitLibraryOriginDerived {
		t.Fatalf("origin 应为 derived，实际 %q", derived.Origin)
	}
	if derived.ParentID != fx.itemID {
		t.Fatalf("parent_id 未记录，实际 %q", derived.ParentID)
	}
	if derived.RenderTaskID != "task-render-1" || derived.VariantID != "v1" {
		t.Fatalf("谱系字段缺失: task=%q variant=%q", derived.RenderTaskID, derived.VariantID)
	}
	if derived.Status != model.PortraitLibraryStatusReady {
		t.Fatalf("衍生条目应直接 ready，实际 %q", derived.Status)
	}
	if derived.Shot != "半身" {
		t.Fatalf("取景应规范化，期望 半身，实际 %q", derived.Shot)
	}
	if derived.Age != "3-10岁" || derived.Gender != "女童" {
		t.Fatalf("维度应继承母版: age=%q gender=%q", derived.Age, derived.Gender)
	}
	if derived.Code != "M001" {
		t.Fatalf("编号应继承母版，实际 %q", derived.Code)
	}
	if !strings.Contains(derived.SearchText, identity) {
		t.Fatalf("搜索文本应含身份描述，实际 %q", derived.SearchText)
	}
	if derived.ImageFile == "" || derived.ThumbFile == "" {
		t.Fatalf("图片文件未落盘: image=%q thumb=%q", derived.ImageFile, derived.ThumbFile)
	}

	// 同步 worker 只领 pending 且有 remote_image 的条目，衍生条目不能被它重复处理。
	pending, err := fx.repo.PortraitLibraryItemsForSync(50)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range pending {
		if entry.ID == derived.ID {
			t.Fatal("衍生条目不应出现在待同步队列")
		}
	}
}

// TestCreateDerivedItemRejectsOversizeImage 守住大小上限，避免把超大产物写进数据目录。
func TestCreateDerivedItemRejectsOversizeImage(t *testing.T) {
	fx := newAssetFixture(t)
	if _, err := fx.service.SaveDescription(fx.admin, fx.itemID, AssetDescription{Description: "身份"}); err != nil {
		t.Fatal(err)
	}
	_, err := fx.service.CreateDerivedItem(fx.admin, DerivedItemRequest{
		ParentID: fx.itemID,
		Data:     make([]byte, MaxImageBytes+1),
	})
	if err == nil {
		t.Fatal("超过大小上限应被拒绝")
	}
	if !strings.Contains(err.Error(), "20 MB") {
		t.Fatalf("错误信息应说明上限，实际 %v", err)
	}
}

// TestDecodeVariantsToleratesEmptyAndBroken 守住读取路径不因脏数据报错：
// 变体 JSON 是附加信息，读不出来最多是「没有变体」，不该让整个条目打不开。
func TestDecodeVariantsToleratesEmptyAndBroken(t *testing.T) {
	if got := DecodeVariants(""); len(got) != 0 {
		t.Fatalf("空值应返回空切片，实际 %d 条", len(got))
	}
	if got := DecodeVariants("not json"); len(got) != 0 {
		t.Fatalf("坏值应返回空切片，实际 %d 条", len(got))
	}
	if got := DecodeVariants(`[{"id":"v1","prompt":"x"}]`); len(got) != 1 || got[0].ID != "v1" {
		t.Fatalf("正常值解析失败: %+v", got)
	}
}

// samplePNG 生成一张 8×8 的合法 PNG，用于走通 inspectImage/makeThumbnail。
func samplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		for y := 0; y < 8; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 30), B: 200, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}