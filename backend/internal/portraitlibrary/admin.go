package portraitlibrary

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"gorm.io/gorm"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

type Stats struct {
	Total    int64 `json:"total"`
	Ready    int64 `json:"ready"`
	Pending  int64 `json:"pending"`
	Failed   int64 `json:"failed"`
	Disabled int64 `json:"disabled"`
}

type AdminQuery struct {
	Keyword   string
	SourceKey string
	Age       string
	Status    string
	Page      int
	PageSize  int
}

type AdminItem struct {
	model.PortraitLibraryItem
	Version int64 `json:"version"`
}

type AdminPage struct {
	Items    []AdminItem                            `json:"items"`
	Total    int64                                  `json:"total"`
	Page     int                                    `json:"page"`
	PageSize int                                    `json:"pageSize"`
	Stats    Stats                                  `json:"stats"`
	Sources  []model.PortraitLibrarySource          `json:"sources"`
	Ages     []repository.PortraitLibraryAgeSummary `json:"ages"`
}

func (s *Service) stats() (Stats, error) {
	// 工作区临时资产有独立页面管理，不计入模特库的总数与同步状态。
	rows, err := s.repo.PortraitLibraryStatusCounts(SourceStudio)
	if err != nil {
		return Stats{}, err
	}
	var stats Stats
	for _, row := range rows {
		stats.Total += row.Count
		switch row.Status {
		case model.PortraitLibraryStatusReady:
			stats.Ready += row.Count
		case model.PortraitLibraryStatusPending:
			stats.Pending += row.Count
		case model.PortraitLibraryStatusFailed:
			stats.Failed += row.Count
		}
		if !row.Enabled {
			stats.Disabled += row.Count
		}
	}
	return stats, nil
}

func (s *Service) AdminList(actor *model.User, query AdminQuery) (*AdminPage, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	switch query.Status {
	case "", model.PortraitLibraryStatusPending, model.PortraitLibraryStatusReady, model.PortraitLibraryStatusFailed:
	default:
		return nil, kernel.BadAuthRequest("同步状态无效")
	}
	page, pageSize := normalizePage(query.Page, query.PageSize)
	pageSize = min(max(pageSize, 1), 100)
	items, total, err := s.repo.AdminPortraitLibraryItems(repository.PortraitLibraryFilter{Keyword: clip(query.Keyword, 80), SourceKey: clip(query.SourceKey, 64), ExcludeSourceKey: SourceStudio, Age: clip(query.Age, 40), Status: query.Status}, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	views := make([]AdminItem, 0, len(items))
	for _, item := range items {
		views = append(views, AdminItem{PortraitLibraryItem: item, Version: itemVersion(item)})
	}
	stats, err := s.stats()
	if err != nil {
		return nil, err
	}
	sources, err := s.repo.PortraitLibrarySources()
	if err != nil {
		return nil, err
	}
	visibleSources := make([]model.PortraitLibrarySource, 0, len(sources))
	for _, source := range sources {
		if source.Key != SourceStudio {
			visibleSources = append(visibleSources, source)
		}
	}
	ages, err := s.repo.PortraitLibraryAgeSummaries(SourceStudio)
	if err != nil {
		return nil, err
	}
	return &AdminPage{Items: views, Total: total, Page: page, PageSize: pageSize, Stats: stats, Sources: visibleSources, Ages: ages}, nil
}

type UpdateItemRequest struct {
	Name    *string `json:"name"`
	Age     *string `json:"age"`
	Gender  *string `json:"gender"`
	Shot    *string `json:"shot"`
	Code    *string `json:"code"`
	Enabled *bool   `json:"enabled"`
}

func (s *Service) adminItem(id string) (*model.PortraitLibraryItem, error) {
	id = strings.TrimSpace(id)
	if !validItemID(id) {
		return nil, kernel.NotFound("模特不存在")
	}
	item, err := s.repo.PortraitLibraryItem(id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, kernel.NotFound("模特不存在")
	}
	return item, err
}

func (s *Service) UpdateItem(actor *model.User, id string, req UpdateItemRequest) (*AdminItem, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	item, err := s.adminItem(id)
	if err != nil {
		return nil, err
	}
	fields := map[string]any{}
	text := func(value *string, limit int, column string, target *string, required bool) error {
		if value == nil {
			return nil
		}
		next := clip(*value, limit)
		if required && next == "" {
			return kernel.BadAuthRequest("名称、年龄段和性别不能为空")
		}
		*target = next
		fields[column] = next
		return nil
	}
	if err := text(req.Name, 160, "name", &item.Name, true); err != nil {
		return nil, err
	}
	if err := text(req.Age, 40, "age", &item.Age, true); err != nil {
		return nil, err
	}
	if err := text(req.Gender, 40, "gender", &item.Gender, true); err != nil {
		return nil, err
	}
	if err := text(req.Code, 40, "code", &item.Code, false); err != nil {
		return nil, err
	}
	if req.Shot != nil {
		item.Shot = normalizeShot(*req.Shot)
		fields["shot"] = item.Shot
	}
	if req.Enabled != nil {
		item.Enabled = *req.Enabled
		fields["enabled"] = item.Enabled
	}
	if len(fields) == 0 {
		return &AdminItem{PortraitLibraryItem: *item, Version: itemVersion(*item)}, nil
	}
	item.SearchText = searchText(item.Name, item.Age, item.Gender, item.Shot, item.Code, item.ExternalKey)
	item.UpdatedAt = time.Now()
	fields["search_text"] = item.SearchText
	fields["updated_at"] = item.UpdatedAt
	affected, err := s.repo.UpdatePortraitLibraryItem(item.ID, fields)
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, kernel.NotFound("模特不存在")
	}
	if err := s.admin.AppendAudit(actor, "portrait_library.update", "portrait_library_item", item.ID, "修改模特 "+item.Name, fields); err != nil {
		return nil, err
	}
	return &AdminItem{PortraitLibraryItem: *item, Version: itemVersion(*item)}, nil
}

type BulkRequest struct {
	Action    string   `json:"action"`
	IDs       []string `json:"ids"`
	SourceKey string   `json:"sourceKey"`
	Age       string   `json:"age"`
}

type BulkResult struct {
	Affected int64 `json:"affected"`
}

// Bulk 按条目 ID 或按"来源 + 年龄段"批量启用、停用或删除。删除先移除记录，再清理图片目录。
func (s *Service) Bulk(actor *model.User, req BulkRequest) (*BulkResult, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	switch req.Action {
	case "enable", "disable", "delete", "resync":
	default:
		return nil, kernel.BadAuthRequest("批量操作无效")
	}
	var ids []string
	if len(req.IDs) > 0 {
		if len(req.IDs) > 1000 {
			return nil, kernel.BadAuthRequest("一次最多处理 1000 条")
		}
		for _, id := range req.IDs {
			if id = strings.TrimSpace(id); validItemID(id) {
				ids = append(ids, id)
			}
		}
	} else {
		age := clip(req.Age, 40)
		if age == "" {
			return nil, kernel.BadAuthRequest("请指定条目或年龄段")
		}
		var err error
		ids, err = s.repo.PortraitLibraryItemIDs(repository.PortraitLibraryFilter{SourceKey: clip(req.SourceKey, 64), Age: age})
		if err != nil {
			return nil, err
		}
	}
	if len(ids) == 0 {
		return &BulkResult{}, nil
	}
	var affected int64
	var err error
	switch req.Action {
	case "delete":
		err = s.deleteItems(ids)
		affected = int64(len(ids))
	case "resync":
		// 数据目录丢失或来源图片更新后重新下载；自建条目没有来源地址，不受影响。
		affected, err = s.repo.RequeuePortraitLibraryItems(ids)
	default:
		affected, err = s.repo.SetPortraitLibraryItemsEnabled(ids, req.Action == "enable")
	}
	if err != nil {
		return nil, err
	}
	summary := fmt.Sprintf("模特库批量%s %d 条", map[string]string{"enable": "启用", "disable": "停用", "delete": "删除", "resync": "重新同步"}[req.Action], affected)
	if err := s.admin.AppendAudit(actor, "portrait_library.bulk_"+req.Action, "portrait_library", req.Age, summary, map[string]any{"count": affected, "sourceKey": req.SourceKey, "age": req.Age}); err != nil {
		return nil, err
	}
	return &BulkResult{Affected: affected}, nil
}

func (s *Service) DeleteItem(actor *model.User, id string) error {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return err
	}
	item, err := s.adminItem(id)
	if err != nil {
		return err
	}
	if err := s.deleteItems([]string{item.ID}); err != nil {
		return err
	}
	return s.admin.AppendAudit(actor, "portrait_library.delete", "portrait_library_item", item.ID, "删除模特 "+item.Name, nil)
}

// deleteItems 删除后用户已插入画布的模特不受影响：画布节点引用的是选用时复制出的用户资源。
func (s *Service) deleteItems(ids []string) error {
	if err := s.repo.DeletePortraitLibraryItems(ids); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.removeItemFiles(id); err != nil {
			log.Printf("portrait library: remove files of %s failed: %v", id, err)
		}
	}
	return nil
}

type CreateItemRequest struct {
	Name   string
	Age    string
	Gender string
	Shot   string
	Code   string
	Data   []byte
	// 工作区「存为模特资产」带过来的加工上下文：身份条款直接继承，不重新反推。
	Description  string
	ParentID     string
	VariantID    string
	RenderTaskID string
}

// CreateCustomItem 保存管理员上传的一张自建模特图。填写相同编号的多张图会合并为同一模特的不同取景。
func (s *Service) CreateCustomItem(actor *model.User, req CreateItemRequest) (*AdminItem, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	name := clip(req.Name, 160)
	if name == "" {
		return nil, kernel.BadAuthRequest("请填写模特名称")
	}
	age := normalizeAge(req.Age)
	gender := normalizeGender(req.Gender)
	if int64(len(req.Data)) > MaxImageBytes {
		return nil, kernel.BadAuthRequest("模特图不能超过 20 MB")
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
	code := clip(req.Code, 40)
	group := id
	if code != "" {
		group = code
	}
	shot := normalizeShot(req.Shot)
	description := clip(req.Description, 4000)
	origin := model.PortraitLibraryOriginManual
	if strings.TrimSpace(req.ParentID) != "" || strings.TrimSpace(req.RenderTaskID) != "" {
		origin = model.PortraitLibraryOriginStudio
	}
	item := &model.PortraitLibraryItem{
		ID: id, SourceKey: SourceCustom, ExternalKey: id, GroupKey: SourceCustom + ":" + group, Code: code,
		Age: age, Gender: gender, Shot: shot, Name: name, SearchText: searchText(name, age, gender, shot, code, "", description),
		SortOrder: maxOrder + 1, Enabled: true, Status: model.PortraitLibraryStatusPending,
		Description: description, Origin: origin,
		ParentID: clip(strings.TrimSpace(req.ParentID), 36), VariantID: clip(req.VariantID, 64), RenderTaskID: clip(req.RenderTaskID, 36),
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
	if err := s.admin.AppendAudit(actor, "portrait_library.create", "portrait_library_item", id, "新增模特 "+name, nil); err != nil {
		return nil, err
	}
	return &AdminItem{PortraitLibraryItem: *saved, Version: itemVersion(*saved)}, nil
}
