package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/portraitlibrary"
)

// L2 能力层：反推 / 衍生 / 出图。
//
// 三个能力刻意做成互相独立的入口、独立的输入输出，因为它们要分别计费：
// 反推和衍生是纯文本调用（管理员自己承担上游成本），出图才建真实任务扣积分。
// 只有拆开，「先审词再出图」才能真的省钱——审核不通过的那批变体一分钱图片费都不花。
//
// 落库一律回到 portraitlibrary 包（见 portraitlibrary/assets.go）：
// 落盘原语和维度规范化都是包内私有，app 层只负责调模型和建任务。

const (
	// portraitDescribeMaxChars 与 model.PortraitLibraryItem.Description 的展示预期一致；
	// 描述会被拼进每条变体提示词，过长会挤占图片模型的有效提示区。
	portraitDescribeMaxChars = 1200
	// portraitVariantsMaxCount 一次衍生的变体上限。多于此数量的人工审核成本高于收益。
	portraitVariantsMaxCount = 12
)

// portraitDescribeSystem 反推的系统提示词。
//
// 这里要求「只描述可见事实」而不是「描述得好看」：描述是后续所有衍生图的身份条款，
// 任何润色都会被图片模型当成新的人。
const portraitDescribeSystem = `你是电商童装模特库的影像档案员。你的任务是给一张模特照片建立可复用的文字身份档案。
只描述照片中真实可见的东西，不推测姓名、国籍、品牌或拍摄意图。
描述必须包含这些维度，用连贯的一段中文陈述，不要分点、不要标题、不要 Markdown：
1. 年龄段与性别（按照片判断，儿童要给具体岁数区间感）
2. 脸型、眉毛、眼睛、鼻子、嘴唇、肤色，以及左右不完全对称的自然特征
3. 发色、长度、发型细节（分缝、碎发、卷度）
4. 穿着：上装、下装或连身衣、鞋袜、配饰
5. 体态与身高感、站姿或坐姿
6. 拍摄机位：全身／半身／坐姿／特写／侧面／背面
输出严格的 JSON 对象，只有一个字段 description，值是上面那段中文陈述。
不要输出任何 JSON 之外的文字。`

// portraitVariantsSystem 衍生的系统提示词。
//
// 关键约束是「身份不变，只改造型与场景」。这是模特库存在的全部意义：
// 同一个孩子在多个 SKU 里出现时，顾客必须能认出是同一个孩子。
const portraitVariantsSystem = `你是电商童装摄影的造型策划。给定一段模特身份描述，你要产出多个拍摄方案变体。
硬性规则：
1. 身份描述里的脸型、五官、肤色、发色、年龄、性别必须原样保留，一个字都不能改，也不能换同义词。
2. 只允许变化四件事：发型造型（hairStyle）、服装（outfit）、场景与光线（scene）、拍摄机位（shot）。
3. shot 只能是这些值之一：全身、半身、坐姿、特写、侧面、背面、爬行、扶站学步、趴卧、亲子抱抱。
4. 每条变体的 prompt 必须是可直接交给图片模型的完整中文提示词，开头先原样复述身份描述，再写这个变体的造型、服装、场景、机位、光线。
5. 变体之间在服装和场景上必须有明显差异，不要只换颜色。
输出严格的 JSON 对象：{"variants":[{"id":"v1","title":"简短标题","hairStyle":"","outfit":"","scene":"","shot":"全身","prompt":"完整提示词"}]}
不要输出任何 JSON 之外的文字。`

// PortraitLibraryDescribeResult 是一次反推的输出。
type PortraitLibraryDescribeResult struct {
	ItemID      string                    `json:"itemId"`
	Description string                    `json:"description"`
	Model       string                    `json:"model"`
	Item        *PortraitLibraryAdminItem `json:"item"`
}

// PortraitLibraryVariantsResult 是一次衍生的输出。
type PortraitLibraryVariantsResult struct {
	ItemID   string                               `json:"itemId"`
	Identity string                               `json:"identity"`
	Model    string                               `json:"model"`
	Variants []model.PortraitLibraryPromptVariant `json:"variants"`
	Item     *PortraitLibraryAdminItem            `json:"item"`
}

// PortraitLibraryVariantsRequest 是衍生入参。
type PortraitLibraryVariantsRequest struct {
	Count int    `json:"count"`
	Hint  string `json:"hint"`
}

// PortraitLibraryRenderRequest 是出图入参。
//
// VariantID 与 Prompt 二选一：走 VariantID 时提示词从已存变体里取，
// 这样「审核通过的是哪条词」和「实际发出去的是哪条词」必然是同一份数据。
type PortraitLibraryRenderRequest struct {
	VariantID string `json:"variantId"`
	Prompt    string `json:"prompt"`
}

// PortraitLibraryRenderResult 是一次出图提交的输出。
// 出图是异步任务，这里只返回任务号与本次实际使用的提示词，产物由 commit 收进模特库。
type PortraitLibraryRenderResult struct {
	ItemID     string `json:"itemId"`
	TaskID     string `json:"taskId"`
	VariantID  string `json:"variantId"`
	Prompt     string `json:"prompt"`
	ChannelID  string `json:"channelId"`
	Model      string `json:"model"`
	ResourceID string `json:"resourceId"`
}

// PortraitLibraryRenderCommitRequest 把已完成任务的产物登记为新模特条目。
type PortraitLibraryRenderCommitRequest struct {
	TaskID    string `json:"taskId"`
	VariantID string `json:"variantId"`
	Name      string `json:"name"`
	Shot      string `json:"shot"`
}

// PortraitLibraryDescribe 能力①：图 → 文本。
//
// 反推走识图模型：它必须能读图，因此用 ecommerceVisionText 而不是 planning 模型。
// 写回时若描述发生变化，既有变体一律作废（见 portraitlibrary.SaveDescription），
// 因为旧变体的身份条款已经和新描述对不上，留着只会生成身份漂移的图。
func (s *Service) PortraitLibraryDescribe(ctx context.Context, actor *model.User, itemID string) (*PortraitLibraryDescribeResult, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	item, data, err := s.portraitLibraryDomain().AdminItemImage(actor, itemID)
	if err != nil {
		return nil, err
	}
	cfg, err := s.portraitTextConfig(actor.ID, true)
	if err != nil {
		return nil, err
	}
	dataURL := "data:" + portraitImageMime(item) + ";base64," + base64.StdEncoding.EncodeToString(data)
	traceID := newID()
	var payload struct {
		Description string `json:"description"`
	}
	if err := s.ecommerceChatJSON(ctx, cfg, traceID, portraitDescribeSystem,
		"为这张模特照片建立身份档案："+portraitDescribeHint(item), []string{dataURL}, &payload); err != nil {
		return nil, err
	}
	description := strings.TrimSpace(payload.Description)
	if description == "" {
		return nil, ecommerceErr("UPSTREAM_ERROR", "识图模型没有返回可用的身份描述，请重试")
	}
	if runes := []rune(description); len(runes) > portraitDescribeMaxChars {
		description = string(runes[:portraitDescribeMaxChars])
	}
	saved, err := s.portraitLibraryDomain().SaveDescription(actor, itemID, PortraitLibraryDescription{
		Description: description, Model: cfg.TextModel, TaskID: traceID,
	})
	if err != nil {
		return nil, err
	}
	return &PortraitLibraryDescribeResult{ItemID: itemID, Description: description, Model: cfg.TextModel, Item: saved}, nil
}

// PortraitLibraryVariantList 是条目变体清单的读取结果。
//
// 条目详情的 prompt_variants_json 是 json:"-"，不会随列表返回，
// 出图选变体时必须单独取一次。
type PortraitLibraryVariantList struct {
	Item     *PortraitLibraryAdminItem            `json:"item"`
	Variants []model.PortraitLibraryPromptVariant `json:"variants"`
}

// PortraitLibraryListVariants 读取一条模特已生成的变体清单，供出图时挑选。
func (s *Service) PortraitLibraryListVariants(actor *model.User, itemID string) (*PortraitLibraryVariantList, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	item, variants, err := s.portraitLibraryDomain().AdminItemVariants(actor, itemID)
	if err != nil {
		return nil, err
	}
	if variants == nil {
		variants = []model.PortraitLibraryPromptVariant{}
	}
	return &PortraitLibraryVariantList{Item: item, Variants: variants}, nil
}

// PortraitLibraryVariants 能力②：文本 → N 条变体。
//
// 依赖已存在的描述：没有描述就没有身份条款，衍生出来的 N 条词彼此之间是 N 个不同的人，
// 对模特库毫无价值。所以这里明确要求先反推。
func (s *Service) PortraitLibraryVariants(ctx context.Context, actor *model.User, itemID string, req PortraitLibraryVariantsRequest) (*PortraitLibraryVariantsResult, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	detail, err := s.portraitLibraryDomain().AdminItemDetail(actor, itemID)
	if err != nil {
		return nil, err
	}
	item := detail.PortraitLibraryItem
	identity := strings.TrimSpace(item.Description)
	if identity == "" {
		return nil, ecommerceErr("UNAVAILABLE", "请先反推该模特的描述，再衍生变体")
	}
	count := req.Count
	if count <= 0 {
		count = 4
	}
	if count > portraitVariantsMaxCount {
		count = portraitVariantsMaxCount
	}
	cfg, err := s.portraitTextConfig(actor.ID, false)
	if err != nil {
		return nil, err
	}
	prompt := fmt.Sprintf("身份描述：%s\n\n请产出 %d 条变体。", identity, count)
	if hint := strings.TrimSpace(req.Hint); hint != "" {
		prompt += "\n额外要求：" + portraitClipText(hint, 300)
	}
	traceID := newID()
	var payload struct {
		Variants []struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			HairStyle string `json:"hairStyle"`
			Outfit    string `json:"outfit"`
			Scene     string `json:"scene"`
			Shot      string `json:"shot"`
			Prompt    string `json:"prompt"`
		} `json:"variants"`
	}
	if err := s.ecommerceChatJSON(ctx, cfg, traceID, portraitVariantsSystem, prompt, nil, &payload); err != nil {
		return nil, err
	}
	variants := make([]model.PortraitLibraryPromptVariant, 0, len(payload.Variants))
	for _, variant := range payload.Variants {
		variants = append(variants, model.PortraitLibraryPromptVariant{
			ID: variant.ID, Title: variant.Title,
			HairStyle: variant.HairStyle, Outfit: variant.Outfit, Scene: variant.Scene,
			Shot: variant.Shot, Prompt: variant.Prompt,
		})
	}
	if len(variants) == 0 {
		return nil, ecommerceErr("UPSTREAM_ERROR", "策划模型没有返回可用变体，请重试")
	}
	saved, err := s.portraitLibraryDomain().SaveVariants(actor, itemID, PortraitLibraryAssetVariants{
		Variants: variants, Model: cfg.TextModel, TaskID: traceID,
	})
	if err != nil {
		return nil, err
	}
	return &PortraitLibraryVariantsResult{
		ItemID: itemID, Identity: identity, Model: cfg.TextModel,
		Variants: portraitVariantsOf(saved), Item: saved,
	}, nil
}

// PortraitLibraryRender 能力③：图 + 文本 → 图。
//
// 出图走真实任务队列，因此这里只做三件事：把模特原图转成本人资源、挑一个可用的图片模型、
// 建任务。计费、重试、产物落对象存储全部交给既有任务链路，
// 这样模特库出图和画布出图不会有两套互相不一致的计费与失败处理。
func (s *Service) PortraitLibraryRender(ctx context.Context, actor *model.User, itemID string, req PortraitLibraryRenderRequest) (*PortraitLibraryRenderResult, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	detail, err := s.portraitLibraryDomain().AdminItemDetail(actor, itemID)
	if err != nil {
		return nil, err
	}
	prompt := strings.TrimSpace(req.Prompt)
	variantID := strings.TrimSpace(req.VariantID)
	if variantID != "" {
		variants := portraitVariantsOf(detail)
		matched := false
		for _, variant := range variants {
			if variant.ID == variantID {
				prompt, matched = variant.Prompt, true
				break
			}
		}
		if !matched {
			return nil, BadAuthRequest("该变体已不存在，请重新衍生")
		}
	}
	if prompt == "" {
		return nil, BadAuthRequest("请先选择一条变体或填写提示词")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	channelID, modelKey, err := s.portraitRenderModel(actor)
	if err != nil {
		return nil, err
	}
	used, err := s.UsePortraitLibraryItems(actor, []string{itemID})
	if err != nil {
		return nil, err
	}
	if len(used) == 0 || used[0].Resource == nil {
		return nil, ecommerceErr("UNAVAILABLE", "模特原图不可用，请重新同步后重试")
	}
	resource := used[0].Resource
	input := map[string]any{
		"mode":   "image",
		"prompt": prompt,
		"referenceImages": []any{
			map[string]any{"storageKey": "resource:" + resource.ID},
		},
		"config": map[string]any{"channelId": channelID, "model": modelKey},
	}
	task, err := s.CreateTask(actor.ID, CreateTaskRequest{
		Type:    "canvas_image",
		Prompt:  prompt,
		Input:   input,
		TraceID: newID(),
	})
	if err != nil {
		return nil, err
	}
	return &PortraitLibraryRenderResult{
		ItemID: itemID, TaskID: task.ID, VariantID: variantID, Prompt: prompt,
		ChannelID: channelID, Model: modelKey, ResourceID: resource.ID,
	}, nil
}

// PortraitLibraryCommitRender 把一次已成功的出图任务收进模特库。
//
// 不在这里自动触发：任务成功到人工确认之间必须留一个「看一眼」的环节。
// 画坏的图直接进库，后续按维度检索时会污染整批投放素材。
func (s *Service) PortraitLibraryCommitRender(actor *model.User, itemID string, req PortraitLibraryRenderCommitRequest) (*PortraitLibraryAdminItem, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	taskID := strings.TrimSpace(req.TaskID)
	if taskID == "" {
		return nil, BadAuthRequest("缺少任务号")
	}
	task, err := s.repo.Task(taskID)
	if err != nil {
		return nil, err
	}
	if task.UserID != actor.ID {
		return nil, Forbidden("只能收编自己创建的任务产物")
	}
	if task.Status != model.TaskStatusSucceeded {
		return nil, BadAuthRequest("任务尚未成功，不能收编产物")
	}
	resourceID, _ := taskOutputResource(task.ResultJSON, task.Type)
	if resourceID == "" {
		return nil, BadAuthRequest("该任务没有可收编的图片产物")
	}
	_, body, err := s.OpenResource(actor.ID, resourceID)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, PortraitLibraryMaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > PortraitLibraryMaxImageBytes {
		return nil, BadAuthRequest("出图产物超过模特库的大小上限")
	}
	parent, err := s.portraitLibraryDomain().AdminItemDetail(actor, itemID)
	if err != nil {
		return nil, err
	}
	shot := strings.TrimSpace(req.Shot)
	if shot == "" {
		shot = parent.PortraitLibraryItem.Shot
	}
	return s.portraitLibraryDomain().CreateDerivedItem(actor, PortraitLibraryDerivedItemRequest{
		ParentID:     itemID,
		Name:         strings.TrimSpace(req.Name),
		Age:          parent.PortraitLibraryItem.Age,
		Gender:       parent.PortraitLibraryItem.Gender,
		Shot:         shot,
		VariantID:    strings.TrimSpace(req.VariantID),
		RenderTaskID: taskID,
		Data:         data,
	})
}

// portraitTextConfig 解析反推／衍生使用的文本模型。
//
// AI_MODE 必须为 live：disabled 会在配置解析阶段直接失败，mock 没有真实密钥，
// 两种情况都在这里给出可读的原因，而不是把「上游 401」抛给管理员。
func (s *Service) portraitTextConfig(userID string, vision bool) (ecommerceProviderConfig, error) {
	cfg := ecommerceConfig()
	if cfg.Mode != "live" {
		if cfg.Mode == "disabled" {
			return cfg, ecommerceErr("UNAVAILABLE", "模特库反推与衍生尚未配置：请设置 AI_MODE=live 并配置文本模型")
		}
		return cfg, ecommerceErr("UNAVAILABLE", "模特库反推与衍生需要 AI_MODE=live（mock 模式没有真实模型）")
	}
	var err error
	if vision {
		cfg, err = s.ecommerceVisionText(userID, cfg)
	} else {
		cfg, err = s.ecommerceConfiguredText(userID, cfg)
	}
	if err != nil {
		return cfg, err
	}
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	if cfg.TextProvider == nil && strings.TrimSpace(cfg.TextKey) == "" {
		return cfg, ecommerceErr("UNAVAILABLE", "没有可用的文本模型：请在后台选择识图模型，或配置 TEXT_API_KEY")
	}
	return cfg, nil
}

// portraitRenderModel 挑一个当前账号可用、且能吃下参考图的图片渠道模型。
//
// 用本人分组视角查目录而不是读 ECOMMERCE_<CHANNEL>_CHANNEL_ID：
// 前者自动遵守分组可见性，也不要求在部署时写死一个渠道名。
//
// 目录的 intent 只负责筛出「图片模型」，不保证它支持参考图，
// 因此这里必须再读一次 capabilityConfig.image.references.maxImages。
// 少了这道校验，模特出图会在 CreateTask 里退化成 model_capability_not_supported，
// 管理员看到的是一个跟真实原因无关的报错。
func (s *Service) portraitRenderModel(actor *model.User) (string, string, error) {
	catalog, err := s.ModelCatalogForUser(actor, &ModelRequestIntent{Capability: "image", Inputs: map[string]int{"image": 1}})
	if err != nil {
		return "", "", err
	}
	skipped := 0
	for _, channel := range catalog.Channels {
		for _, candidate := range channel.Models {
			if candidate.Capability != "image" || !candidate.Available {
				continue
			}
			if portraitReferenceCapacity(candidate.CapabilityConfig) < 1 {
				skipped++
				continue
			}
			return channel.ID, candidate.ModelKey, nil
		}
	}
	if skipped > 0 {
		return "", "", ecommerceErr("UNAVAILABLE", "没有支持参考图的图片模型：请为图片渠道开启参考图能力（最大参考图数至少 1）")
	}
	return "", "", ecommerceErr("UNAVAILABLE", "没有可用的图片模型：请先在后台启用一个支持参考图的图片渠道")
}

// portraitReferenceCapacity 从目录投影里读图片模型的最大参考图数。
//
// 目录下发的 capabilityConfig 是 json.Marshal(ModelCapabilityConfig) 的产物，
// 数字经过 map[string]any 后变成 float64，缺失时是 nil，两种都要按 0 处理。
func portraitReferenceCapacity(config map[string]any) int {
	image, ok := config["image"].(map[string]any)
	if !ok {
		return 0
	}
	references, ok := image["references"].(map[string]any)
	if !ok {
		return 0
	}
	switch value := references["maxImages"].(type) {
	case float64:
		return int(value)
	case int:
		return value
	case json.Number:
		parsed, err := value.Int64()
		if err != nil {
			return 0
		}
		return int(parsed)
	}
	return 0
}

// portraitDescribeHint 给识图模型补充已知维度，避免它把「女童」写成「成年女性」。
func portraitDescribeHint(item *model.PortraitLibraryItem) string {
	parts := make([]string, 0, 3)
	if item.Age != "" {
		parts = append(parts, "库内登记年龄段："+item.Age)
	}
	if item.Gender != "" {
		parts = append(parts, "库内登记性别："+item.Gender)
	}
	if item.Shot != "" {
		parts = append(parts, "库内登记机位："+item.Shot)
	}
	if len(parts) == 0 {
		return "按照片内容判断。"
	}
	return strings.Join(parts, "；") + "。以照片实际内容为准，登记有误时按照片描述。"
}

func portraitImageMime(item *model.PortraitLibraryItem) string {
	if mime := strings.TrimSpace(item.ImageMime); mime != "" {
		return mime
	}
	return "image/jpeg"
}

// portraitVariantsOf 读出条目上已存盘的变体。
// VariantsJSON 在 model 层是 json:"-"，不会出现在后台列表里，
// 因此后台要展示变体必须显式解析后随响应返回。
func portraitVariantsOf(item *PortraitLibraryAdminItem) []model.PortraitLibraryPromptVariant {
	if item == nil {
		return []model.PortraitLibraryPromptVariant{}
	}
	return portraitlibrary.DecodeVariants(item.PromptVariantsJSON)
}

// portraitClipText 按 rune 截断，避免把多字节字符切坏。
func portraitClipText(value string, limit int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit])
}
