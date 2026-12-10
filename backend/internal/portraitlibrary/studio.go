package portraitlibrary

// 模特衍生工作区（studio）。
//
// 对应参考产品的独立加工页：上传/选择原图 → 反推 → 相似提示词 → 出图 → 人工确认。
// 中间产物一律是「临时资产」，确认后转正为「模特资产」。两级都复用
// portrait_library_items 表，零迁移：
//   - 临时资产 = source_key=studio 且 enabled=false。用户目录按 visible 过滤天然看不到；
//     后台模特库列表用 ExcludeSourceKey 过滤，两张列表互不混杂。
//   - 模特资产 = 转正（source_key 改回 custom、enabled=true）或直接以 custom 落库。
//
// 加工管线（反推/衍生/出图）不在这个文件里——那些能力本来就按条目 ID 工作，
// 对 studio 条目直接复用 portraitlibrary/assets.go 与 app 层管线即可。

import (
	"errors"
	"strings"
	"time"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// StudioPage 是工作区临时资产的分页结果。
type StudioPage struct {
	Items    []AdminItem `json:"items"`
	Total    int64       `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"pageSize"`
}

// studioItem 读取一条工作区条目，来源必须是 studio。
// 转正、删除这类只应在工作区内发生的操作走它，防止拿着模特库条目 ID 误改库内资产。
func (s *Service) studioItem(id string) (*model.PortraitLibraryItem, error) {
	item, err := s.adminItem(id)
	if err != nil {
		return nil, err
	}
	if item.SourceKey != SourceStudio {
		return nil, kernel.NotFound("临时资产不存在")
	}
	return item, nil
}

// StudioList 分页列出工作区临时资产，最新加工的在前（sort_order 建条目时递增）。
func (s *Service) StudioList(actor *model.User, page, pageSize int) (*StudioPage, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	page, pageSize = normalizePage(page, pageSize)
	items, total, err := s.repo.AdminPortraitLibraryItems(repository.PortraitLibraryFilter{SourceKey: SourceStudio}, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	views := make([]AdminItem, 0, len(items))
	for _, item := range items {
		views = append(views, AdminItem{PortraitLibraryItem: item, Version: itemVersion(item)})
	}
	return &StudioPage{Items: views, Total: total, Page: page, PageSize: pageSize}, nil
}

// StudioCreateRequest 描述一张要放进工作区的图（原图或中间产物）。
type StudioCreateRequest struct {
	Name         string
	Age          string
	Gender       string
	Shot         string
	Description  string
	ParentID     string
	VariantID    string
	RenderTaskID string
	Data         []byte
}

// CreateStudioItem 保存一张工作区图片为临时资产，直接以 ready 落库：
// studio 条目没有 remote_image，若按 pending 落库会被同步 worker 永远跳过。
// 身份描述随产物携带（继承母版），转正后库里立刻是一条有身份条款的模特。
func (s *Service) CreateStudioItem(actor *model.User, req StudioCreateRequest) (*AdminItem, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	name := clip(req.Name, 160)
	if name == "" {
		name = "工作区资产"
	}
	if int64(len(req.Data)) > MaxImageBytes {
		return nil, kernel.BadAuthRequest("图片不能超过 20 MB")
	}
	original, err := inspectImage(req.Data)
	if err != nil {
		return nil, err
	}
	thumb, err := makeThumbnail(original)
	if err != nil {
		return nil, err
	}
	if err := s.ensureStudioSource(actor); err != nil {
		return nil, err
	}
	maxOrder, err := s.repo.MaxPortraitLibrarySortOrder()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	id := kernel.NewID()
	age := normalizeAge(req.Age)
	gender := normalizeGender(req.Gender)
	shot := normalizeShot(req.Shot)
	description := clip(req.Description, 4000)
	item := &model.PortraitLibraryItem{
		ID: id, SourceKey: SourceStudio, ExternalKey: id, GroupKey: SourceStudio + ":" + id,
		Age: age, Gender: gender, Shot: shot, Name: name,
		SearchText: searchText(name, age, gender, shot, "", id, description),
		SortOrder:  maxOrder + 1, Enabled: false, Status: model.PortraitLibraryStatusPending,
		Description: description,
		Origin:      model.PortraitLibraryOriginStudio,
		ParentID:    clip(strings.TrimSpace(req.ParentID), 36),
		VariantID:   clip(req.VariantID, 64), RenderTaskID: clip(req.RenderTaskID, 36),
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
	saved, err := s.studioItem(id)
	if err != nil {
		return nil, err
	}
	if err := s.admin.AppendAudit(actor, "portrait_studio.create", "portrait_library_item", id, "工作区新增临时资产 "+name, map[string]any{"parentId": item.ParentID, "renderTaskId": item.RenderTaskID}); err != nil {
		return nil, err
	}
	return &AdminItem{PortraitLibraryItem: *saved, Version: itemVersion(*saved)}, nil
}

// StudioPromoteRequest 是「存为模特资产」的入参：维度可在转正瞬间修正。
type StudioPromoteRequest struct {
	Name   string `json:"name"`
	Age    string `json:"age"`
	Gender string `json:"gender"`
	Shot   string `json:"shot"`
}

// PromoteStudioItem 把一张临时资产转正为模特资产：
// source_key 改回 custom、enabled=true，谱系字段（origin/parent_id 等）保留不动。
// external_key 换成条目自身 ID——custom 组里可能有其他条目占着同名 external_key，
// 而 ID 全局唯一，转正永远不会撞 (source_key, external_key) 唯一索引。
func (s *Service) PromoteStudioItem(actor *model.User, id string, req StudioPromoteRequest) (*AdminItem, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	item, err := s.studioItem(id)
	if err != nil {
		return nil, err
	}
	name := item.Name
	if strings.TrimSpace(req.Name) != "" {
		name = clip(req.Name, 160)
	}
	age := item.Age
	if strings.TrimSpace(req.Age) != "" {
		age = normalizeAge(req.Age)
	}
	gender := item.Gender
	if strings.TrimSpace(req.Gender) != "" {
		gender = normalizeGender(req.Gender)
	}
	shot := item.Shot
	if strings.TrimSpace(req.Shot) != "" {
		shot = normalizeShot(req.Shot)
	}
	now := time.Now()
	fields := map[string]any{
		"source_key":   SourceCustom,
		"external_key": item.ID,
		"group_key":    SourceCustom + ":" + item.ID,
		"enabled":      true,
		"name":         name,
		"age":          age,
		"gender":       gender,
		"shot":         shot,
		"updated_at":   now,
	}
	item.SearchText = searchText(name, age, gender, shot, item.Code, item.ExternalKey, item.Description)
	fields["search_text"] = item.SearchText
	affected, err := s.repo.UpdatePortraitLibraryItem(item.ID, fields)
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, kernel.NotFound("临时资产不存在")
	}
	if err := s.admin.AppendAudit(actor, "portrait_studio.promote", "portrait_library_item", item.ID, "临时资产转正为模特 "+name, map[string]any{"parentId": item.ParentID}); err != nil {
		return nil, err
	}
	saved, err := s.adminItem(item.ID)
	if err != nil {
		return nil, err
	}
	return &AdminItem{PortraitLibraryItem: *saved, Version: itemVersion(*saved)}, nil
}

// DeleteStudioItem 删除一张临时资产（记录 + 图片文件）。只允许删 studio 来源。
func (s *Service) DeleteStudioItem(actor *model.User, id string) error {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return err
	}
	item, err := s.studioItem(id)
	if err != nil {
		return err
	}
	if err := s.deleteItems([]string{item.ID}); err != nil {
		return err
	}
	return s.admin.AppendAudit(actor, "portrait_studio.delete", "portrait_library_item", item.ID, "删除临时资产 "+item.Name, nil)
}

// ensureStudioSource 保证 studio 来源署名存在（上传原图、存临时产物共用）。
func (s *Service) ensureStudioSource(actor *model.User) error {
	now := time.Now()
	source := &model.PortraitLibrarySource{Key: SourceStudio, Name: "模特衍生工作区", Attribution: "加工中的临时资产，转正后进入模特库", CreatedBy: actor.ID, CreatedAt: now, UpdatedAt: now}
	return s.repo.UpsertPortraitLibrarySource(source)
}
