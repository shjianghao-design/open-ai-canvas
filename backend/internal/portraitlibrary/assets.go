package portraitlibrary

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
)

// 资产层（L2）落在这个包里，而不是 app 包，原因有两条：
//
//  1. 落盘原语（inspectImage / makeThumbnail / storeItemImages / writeItemFile）都是包内私有的，
//     app 包拿不到；出图产物要写回 portrait-library/<ID>/ 就必须在这里做。
//  2. 维度规范化（normalizeShot / normalizeGender / searchText）同样私有，
//     衍生条目的机位必须和导入条目用同一套映射，否则库里会出现「全身」与「full」两种值。
//
// 调模型、计费、建任务仍然只属于 app 包；这里只负责「已经拿到结果之后怎么落库」。

// AssetDescription 是一次反推的结果，由 app 包调模型后回传。
type AssetDescription struct {
	Description string
	Model       string
	TaskID      string
}

// AssetVariants 是一次衍生的结果，由 app 包调模型后回传。
type AssetVariants struct {
	Variants []model.PortraitLibraryPromptVariant
	Model    string
	TaskID   string
}

// DerivedItemRequest 描述一张由出图任务产出的新模特图。
//
// 衍生条目的身份条款直接继承母版（Description），而不是重新反推：
// 一旦重新读图，脸部就会被重新描述成另一个人，「同一身份」的承诺随之失效。
type DerivedItemRequest struct {
	ParentID     string
	Name         string
	Age          string
	Gender       string
	Shot         string
	Code         string
	VariantID    string
	RenderTaskID string
	Description  string
	Data         []byte
}

// AdminItemDetail 读取一条模特条目，不读原图字节。
//
// 反推之外的环节（衍生、出图、采用产物）只需要元数据，读整张原图纯属浪费；
// 同时这条路径不做 visibleItem 的启用校验，理由同 AdminItemImage。
func (s *Service) AdminItemDetail(actor *model.User, id string) (*AdminItem, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	item, err := s.adminItem(id)
	if err != nil {
		return nil, err
	}
	return &AdminItem{PortraitLibraryItem: *item, Version: itemVersion(*item)}, nil
}

// AdminItemImage 读取一条模特条目及其原图字节，供反推使用。
//
// 不用 ImagesForUse：那个走 visibleItem，会拒绝停用或未同步的条目；
// 后台维护时恰恰需要处理这类条目（例如先反推描述、再修正维度后启用）。
func (s *Service) AdminItemImage(actor *model.User, id string) (*model.PortraitLibraryItem, []byte, error) {
	detail, err := s.AdminItemDetail(actor, id)
	if err != nil {
		return nil, nil, err
	}
	item := detail.PortraitLibraryItem
	if item.Status != model.PortraitLibraryStatusReady || item.ImageFile == "" {
		return nil, nil, kernel.NotFound("模特图片尚未同步，请先同步图片")
	}
	file, _, err := s.openItemFile(item.ImageFile)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	data, err := readLimited(file, MaxImageBytes)
	if err != nil {
		return nil, nil, err
	}
	return &item, data, nil
}

// SaveDescription 写回反推结果。描述是身份条款，一旦变更，既有变体就与描述不再一致，
// 因此这里连同变体一起清空，逼使衍生重做——保留旧变体等于留下了一批身份对不上的提示词。
func (s *Service) SaveDescription(actor *model.User, id string, result AssetDescription) (*AdminItem, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	item, err := s.adminItem(id)
	if err != nil {
		return nil, err
	}
	description := clip(result.Description, 4000)
	if description == "" {
		return nil, kernel.BadAuthRequest("描述不能为空")
	}
	now := time.Now()
	fields := map[string]any{
		"description":         description,
		"description_model":   clip(result.Model, 120),
		"description_task_id": clip(result.TaskID, 36),
		"described_at":        now,
	}
	if item.Description != description {
		fields["prompt_variants_json"] = ""
		fields["variants_model"] = ""
		fields["variants_task_id"] = ""
		fields["variants_generated_at"] = nil
	}
	item.Description = description
	item.SearchText = searchText(item.Name, item.Age, item.Gender, item.Shot, item.Code, item.ExternalKey, description)
	item.UpdatedAt = now
	fields["search_text"] = item.SearchText
	fields["updated_at"] = now
	affected, err := s.repo.UpdatePortraitLibraryItem(item.ID, fields)
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, kernel.NotFound("模特不存在")
	}
	if err := s.admin.AppendAudit(actor, "portrait_library.describe", "portrait_library_item", item.ID, "反推模特描述 "+item.Name, map[string]any{"model": fields["description_model"], "taskId": fields["description_task_id"]}); err != nil {
		return nil, err
	}
	saved, err := s.adminItem(item.ID)
	if err != nil {
		return nil, err
	}
	return &AdminItem{PortraitLibraryItem: *saved, Version: itemVersion(*saved)}, nil
}

// SaveVariants 写回衍生变体。
//
// 身份条款由这里强制前置，而不是指望模型照抄：模型经常「顺手润色」身份描述，
// 润色过的脸就是另一张脸。只要变体提示词里整段缺失 identity，就补齐前缀。
func (s *Service) SaveVariants(actor *model.User, id string, result AssetVariants) (*AdminItem, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	item, err := s.adminItem(id)
	if err != nil {
		return nil, err
	}
	identity := strings.TrimSpace(item.Description)
	if identity == "" {
		return nil, kernel.BadAuthRequest("请先反推该模特的描述，再衍生变体")
	}
	variants := make([]model.PortraitLibraryPromptVariant, 0, len(result.Variants))
	for index, variant := range result.Variants {
		prompt := strings.TrimSpace(variant.Prompt)
		if prompt == "" {
			continue
		}
		if !strings.Contains(prompt, identity) {
			prompt = identity + "，" + prompt
		}
		title := clip(variant.Title, 80)
		if title == "" {
			title = "变体 " + strconv.Itoa(index+1)
		}
		variantID := strings.TrimSpace(variant.ID)
		if variantID == "" || len(variantID) > 64 {
			variantID = "v" + strconv.Itoa(index+1)
		}
		variants = append(variants, model.PortraitLibraryPromptVariant{
			ID:        clip(variantID, 64),
			Title:     title,
			HairStyle: clip(variant.HairStyle, 120),
			Outfit:    clip(variant.Outfit, 200),
			Scene:     clip(variant.Scene, 200),
			Shot:      normalizeShot(variant.Shot),
			Prompt:    clip(prompt, 4000),
		})
	}
	if len(variants) == 0 {
		return nil, kernel.BadAuthRequest("衍生结果为空，请重试")
	}
	encoded, err := json.Marshal(variants)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	fields := map[string]any{
		"prompt_variants_json":  string(encoded),
		"variants_model":        clip(result.Model, 120),
		"variants_task_id":      clip(result.TaskID, 36),
		"variants_generated_at": now,
		"updated_at":            now,
	}
	item.SearchText = searchText(item.Name, item.Age, item.Gender, item.Shot, item.Code, item.ExternalKey, item.Description)
	item.UpdatedAt = now
	fields["search_text"] = item.SearchText
	affected, err := s.repo.UpdatePortraitLibraryItem(item.ID, fields)
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, kernel.NotFound("模特不存在")
	}
	if err := s.admin.AppendAudit(actor, "portrait_library.variants", "portrait_library_item", item.ID, "衍生模特变体 "+item.Name, map[string]any{"count": len(variants), "model": fields["variants_model"], "taskId": fields["variants_task_id"]}); err != nil {
		return nil, err
	}
	saved, err := s.adminItem(item.ID)
	if err != nil {
		return nil, err
	}
	return &AdminItem{PortraitLibraryItem: *saved, Version: itemVersion(*saved)}, nil
}

// AdminItemVariants 读取一条模特的变体清单，供出图时挑具体变体。
func (s *Service) AdminItemVariants(actor *model.User, id string) (*AdminItem, []model.PortraitLibraryPromptVariant, error) {
	item, err := s.AdminItemDetail(actor, id)
	if err != nil {
		return nil, nil, err
	}
	return item, DecodeVariants(item.PromptVariantsJSON), nil
}

// DecodeVariants 解析条目里的变体 JSON。空值返回空切片而不是错误：
// 没衍生过的条目是常态，不是异常。
func DecodeVariants(raw string) []model.PortraitLibraryPromptVariant {
	if strings.TrimSpace(raw) == "" {
		return []model.PortraitLibraryPromptVariant{}
	}
	var variants []model.PortraitLibraryPromptVariant
	if err := json.Unmarshal([]byte(raw), &variants); err != nil {
		return []model.PortraitLibraryPromptVariant{}
	}
	return variants
}

// CreateDerivedItem 保存一张出图产物为新的模特条目。
//
// 与 CreateCustomItem 的差别：
//   - 直接以 ready 落库。衍生条目没有 remote_image，交给同步 worker 只会永远留在 pending；
//   - 写入 origin/parent_id/render_task_id/variant_id，让「哪张是母版、哪张由哪条变体第几次生成」可回溯；
//   - 身份条款从母版继承，不重新反推。
//
// 落盘失败时删除刚建立的条目，不留半张图。
func (s *Service) CreateDerivedItem(actor *model.User, req DerivedItemRequest) (*AdminItem, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	parent, err := s.adminItem(req.ParentID)
	if err != nil {
		return nil, err
	}
	name := clip(req.Name, 160)
	if name == "" {
		name = clip(parent.Name+" · "+normalizeShot(req.Shot), 160)
	}
	age := normalizeAge(firstNonEmpty(req.Age, parent.Age))
	gender := normalizeGender(firstNonEmpty(req.Gender, parent.Gender))
	shot := normalizeShot(req.Shot)
	if int64(len(req.Data)) > MaxImageBytes {
		return nil, kernel.BadAuthRequest("衍生图不能超过 20 MB")
	}
	original, err := inspectImage(req.Data)
	if err != nil {
		return nil, err
	}
	thumb, err := makeThumbnail(original)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	source := &model.PortraitLibrarySource{Key: SourceCustom, Name: "站点自建", Attribution: "本站管理员上传", CreatedBy: actor.ID, CreatedAt: now, UpdatedAt: now}
	if err := s.repo.UpsertPortraitLibrarySource(source); err != nil {
		return nil, err
	}
	maxOrder, err := s.repo.MaxPortraitLibrarySortOrder()
	if err != nil {
		return nil, err
	}
	id := kernel.NewID()
	code := clip(firstNonEmpty(req.Code, parent.Code), 40)
	group := id
	if code != "" {
		group = code
	}
	description := clip(firstNonEmpty(req.Description, parent.Description), 4000)
	item := &model.PortraitLibraryItem{
		ID: id, SourceKey: SourceCustom, ExternalKey: id, GroupKey: SourceCustom + ":" + group, Code: code,
		Age: age, Gender: gender, Shot: shot, Name: name,
		SearchText: searchText(name, age, gender, shot, code, description),
		SortOrder:  maxOrder + 1, Enabled: true, Status: model.PortraitLibraryStatusPending,
		Description: description, DescriptionModel: parent.DescriptionModel, DescribedAt: parent.DescribedAt,
		Origin: model.PortraitLibraryOriginDerived, ParentID: parent.ID,
		RenderTaskID: clip(req.RenderTaskID, 36), VariantID: clip(req.VariantID, 64),
		CreatedBy: actor.ID, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.repo.CreatePortraitLibraryItem(item); err != nil {
		return nil, err
	}
	if err := s.storeItemImages(id, original, thumb); err != nil {
		if deleteErr := s.deleteItems([]string{id}); deleteErr != nil {
			return nil, errors.Join(err, deleteErr)
		}
		return nil, err
	}
	saved, err := s.adminItem(id)
	if err != nil {
		return nil, err
	}
	if err := s.admin.AppendAudit(actor, "portrait_library.render", "portrait_library_item", id, "出图新增衍生模特 "+name, map[string]any{"parentId": parent.ID, "variantId": item.VariantID, "renderTaskId": item.RenderTaskID}); err != nil {
		return nil, err
	}
	return &AdminItem{PortraitLibraryItem: *saved, Version: itemVersion(*saved)}, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
