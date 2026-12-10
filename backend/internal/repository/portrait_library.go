package repository

import (
	"strings"
	"time"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PortraitLibraryFilter 是模特库列表的筛选条件。VisibleOnly 只返回已启用且图片已同步的条目。
// ExcludeSourceKey 把一个来源整体排除出后台列表——工作室（studio）的临时资产有独立页面管理，
// 混进模特库列表只会让运营分不清哪些已经定稿。
type PortraitLibraryFilter struct {
	Keyword          string
	SourceKey        string
	ExcludeSourceKey string
	Age              string
	Gender           string
	Shot             string
	Status           string
	VisibleOnly      bool
}

type PortraitLibraryFacet struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

type PortraitLibraryStatusCount struct {
	Status  string
	Enabled bool
	Count   int64
}

type PortraitLibraryAgeSummary struct {
	SourceKey string `json:"sourceKey"`
	Age       string `json:"age"`
	Total     int64  `json:"total"`
	Ready     int64  `json:"ready"`
	Enabled   int64  `json:"enabled"`
}

const portraitLibraryBatchSize = 400

func (r *Repository) portraitLibraryQuery(filter PortraitLibraryFilter) *gorm.DB {
	query := r.db.Model(&model.PortraitLibraryItem{})
	if filter.VisibleOnly {
		query = query.Where("enabled = ? AND status = ?", true, model.PortraitLibraryStatusReady)
	}
	if filter.SourceKey != "" {
		query = query.Where("source_key = ?", filter.SourceKey)
	}
	if filter.ExcludeSourceKey != "" {
		query = query.Where("source_key <> ?", filter.ExcludeSourceKey)
	}
	if filter.Age != "" {
		query = query.Where("age = ?", filter.Age)
	}
	if filter.Gender != "" {
		query = query.Where("gender = ?", filter.Gender)
	}
	if filter.Shot != "" {
		query = query.Where("shot = ?", filter.Shot)
	}
	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}
	if keyword := strings.TrimSpace(filter.Keyword); keyword != "" {
		query = query.Where("search_text LIKE ? ESCAPE '\\'", "%"+strings.ToLower(escapeLike(keyword))+"%")
	}
	return query
}

func (r *Repository) UpsertPortraitLibrarySource(source *model.PortraitLibrarySource) error {
	return r.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "attribution", "homepage", "base_url", "updated_at"}),
	}).Create(source).Error
}

func (r *Repository) PortraitLibrarySources() ([]model.PortraitLibrarySource, error) {
	sources := []model.PortraitLibrarySource{}
	err := r.db.Order("created_at asc, key asc").Find(&sources).Error
	return sources, err
}

// PortraitLibraryItemsByExternalKeys 按来源内的外部 ID 读取已有条目，用于导入时判断新增还是更新。
func (r *Repository) PortraitLibraryItemsByExternalKeys(sourceKey string, keys []string) (map[string]model.PortraitLibraryItem, error) {
	existing := make(map[string]model.PortraitLibraryItem, len(keys))
	for start := 0; start < len(keys); start += portraitLibraryBatchSize {
		end := min(start+portraitLibraryBatchSize, len(keys))
		var items []model.PortraitLibraryItem
		if err := r.db.Where("source_key = ? AND external_key IN ?", sourceKey, keys[start:end]).Find(&items).Error; err != nil {
			return nil, err
		}
		for _, item := range items {
			existing[item.ExternalKey] = item
		}
	}
	return existing, nil
}

// SavePortraitLibraryImport 在一个事务里写入来源、新增条目和元数据更新，导入要么整体生效要么不生效。
func (r *Repository) SavePortraitLibraryImport(source *model.PortraitLibrarySource, created []model.PortraitLibraryItem, updated []model.PortraitLibraryItem) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"name", "attribution", "homepage", "base_url", "updated_at"}),
		}).Create(source).Error; err != nil {
			return err
		}
		if len(created) > 0 {
			if err := tx.CreateInBatches(created, 200).Error; err != nil {
				return err
			}
		}
		// 只改元数据列：Save 会把并发删除的条目重新插回，也会覆盖同步刚写入的图片字段。
		for index := range updated {
			item := &updated[index]
			if err := tx.Model(&model.PortraitLibraryItem{ID: item.ID}).
				Select("group_key", "code", "age", "gender", "shot", "name", "search_text", "sort_order", "status", "error", "remote_thumb", "remote_image", "updated_at").
				Updates(item).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Repository) PortraitLibraryItem(id string) (*model.PortraitLibraryItem, error) {
	var item model.PortraitLibraryItem
	if err := r.db.First(&item, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

func (r *Repository) PortraitLibraryItemsByIDs(ids []string) ([]model.PortraitLibraryItem, error) {
	var items []model.PortraitLibraryItem
	if len(ids) == 0 {
		return items, nil
	}
	err := r.db.Where("id IN ?", ids).Find(&items).Error
	return items, err
}

func (r *Repository) CreatePortraitLibraryItem(item *model.PortraitLibraryItem) error {
	return r.db.Create(item).Error
}

// UpdatePortraitLibraryItem 只更新给定列；返回受影响行数，0 表示条目已被删除。
func (r *Repository) UpdatePortraitLibraryItem(id string, fields map[string]any) (int64, error) {
	result := r.db.Model(&model.PortraitLibraryItem{}).Where("id = ?", id).Updates(fields)
	return result.RowsAffected, result.Error
}

// PortraitLibraryItemsForSync 返回等待下载图片的条目；只有带远程地址的条目才需要同步。
func (r *Repository) PortraitLibraryItemsForSync(limit int) ([]model.PortraitLibraryItem, error) {
	var items []model.PortraitLibraryItem
	err := r.db.Where("status = ? AND remote_image <> ''", model.PortraitLibraryStatusPending).Order("sort_order asc, id asc").Limit(limit).Find(&items).Error
	return items, err
}

// RequeuePortraitLibraryItems 把带来源地址的条目放回待同步，已有文件在重新下载成功前继续可用路径不变。
func (r *Repository) RequeuePortraitLibraryItems(ids []string) (int64, error) {
	var affected int64
	err := r.db.Transaction(func(tx *gorm.DB) error {
		for start := 0; start < len(ids); start += portraitLibraryBatchSize {
			end := min(start+portraitLibraryBatchSize, len(ids))
			result := tx.Model(&model.PortraitLibraryItem{}).Where("id IN ? AND remote_image <> ''", ids[start:end]).
				Updates(map[string]any{"status": model.PortraitLibraryStatusPending, "error": "", "updated_at": time.Now()})
			if result.Error != nil {
				return result.Error
			}
			affected += result.RowsAffected
		}
		return nil
	})
	return affected, err
}

func (r *Repository) RequeueFailedPortraitLibraryItems() (int64, error) {
	result := r.db.Model(&model.PortraitLibraryItem{}).Where("status = ? AND remote_image <> ''", model.PortraitLibraryStatusFailed).
		Updates(map[string]any{"status": model.PortraitLibraryStatusPending, "error": "", "updated_at": time.Now()})
	return result.RowsAffected, result.Error
}

func (r *Repository) PortraitLibraryItemIDs(filter PortraitLibraryFilter) ([]string, error) {
	var ids []string
	err := r.portraitLibraryQuery(filter).Order("sort_order asc, id asc").Pluck("id", &ids).Error
	return ids, err
}

func (r *Repository) DeletePortraitLibraryItems(ids []string) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		for start := 0; start < len(ids); start += portraitLibraryBatchSize {
			end := min(start+portraitLibraryBatchSize, len(ids))
			if err := tx.Where("id IN ?", ids[start:end]).Delete(&model.PortraitLibraryItem{}).Error; err != nil {
				return err
			}
		}
		// 来源下已没有条目时一并移除来源署名，避免模态框继续展示空来源。
		return tx.Where("key NOT IN (?)", tx.Model(&model.PortraitLibraryItem{}).Distinct("source_key")).Delete(&model.PortraitLibrarySource{}).Error
	})
}

func (r *Repository) SetPortraitLibraryItemsEnabled(ids []string, enabled bool) (int64, error) {
	var affected int64
	err := r.db.Transaction(func(tx *gorm.DB) error {
		for start := 0; start < len(ids); start += portraitLibraryBatchSize {
			end := min(start+portraitLibraryBatchSize, len(ids))
			result := tx.Model(&model.PortraitLibraryItem{}).Where("id IN ?", ids[start:end]).Updates(map[string]any{"enabled": enabled, "updated_at": time.Now()})
			if result.Error != nil {
				return result.Error
			}
			affected += result.RowsAffected
		}
		return nil
	})
	return affected, err
}

func (r *Repository) AdminPortraitLibraryItems(filter PortraitLibraryFilter, limit int, offset int) ([]model.PortraitLibraryItem, int64, error) {
	var total int64
	if err := r.portraitLibraryQuery(filter).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []model.PortraitLibraryItem
	err := r.portraitLibraryQuery(filter).Order("sort_order asc, id asc").Limit(limit).Offset(offset).Find(&items).Error
	return items, total, err
}

// PortraitLibraryStatusCounts 按状态与启用位分组计数；excludeSourceKey 非空时排除该来源
// （工作区临时资产不算进模特库的统计口径）。
func (r *Repository) PortraitLibraryStatusCounts(excludeSourceKey string) ([]PortraitLibraryStatusCount, error) {
	var rows []PortraitLibraryStatusCount
	query := r.db.Model(&model.PortraitLibraryItem{})
	if excludeSourceKey != "" {
		query = query.Where("source_key <> ?", excludeSourceKey)
	}
	err := query.Select("status, enabled, COUNT(*) AS count").Group("status, enabled").Scan(&rows).Error
	return rows, err
}

func (r *Repository) PortraitLibraryAgeSummaries(excludeSourceKey string) ([]PortraitLibraryAgeSummary, error) {
	rows := []PortraitLibraryAgeSummary{}
	query := r.db.Model(&model.PortraitLibraryItem{})
	if excludeSourceKey != "" {
		query = query.Where("source_key <> ?", excludeSourceKey)
	}
	err := query.
		Select("source_key, age, COUNT(*) AS total, SUM(CASE WHEN status = ? THEN 1 ELSE 0 END) AS ready, SUM(CASE WHEN enabled THEN 1 ELSE 0 END) AS enabled", model.PortraitLibraryStatusReady).
		Group("source_key, age").Order("MIN(sort_order) asc").Scan(&rows).Error
	return rows, err
}

func (r *Repository) MaxPortraitLibrarySortOrder() (int, error) {
	var value int
	err := r.db.Model(&model.PortraitLibraryItem{}).Select("COALESCE(MAX(sort_order), 0)").Scan(&value).Error
	return value, err
}

// PortraitLibraryGroupPage 按模特分组分页：一个模特的多个取景算一项，顺序沿用导入顺序。
func (r *Repository) PortraitLibraryGroupPage(filter PortraitLibraryFilter, limit int, offset int) ([]string, int64, error) {
	var total int64
	if err := r.portraitLibraryQuery(filter).Distinct("group_key").Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []struct {
		GroupKey string
		SortKey  int
	}
	err := r.portraitLibraryQuery(filter).Select("group_key, MIN(sort_order) AS sort_key").Group("group_key").Order("sort_key asc, group_key asc").Limit(limit).Offset(offset).Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, row.GroupKey)
	}
	return keys, total, nil
}

func (r *Repository) PortraitLibraryVisibleItemsByGroups(groupKeys []string) ([]model.PortraitLibraryItem, error) {
	var items []model.PortraitLibraryItem
	if len(groupKeys) == 0 {
		return items, nil
	}
	err := r.portraitLibraryQuery(PortraitLibraryFilter{VisibleOnly: true}).Where("group_key IN ?", groupKeys).Order("sort_order asc, id asc").Find(&items).Error
	return items, err
}

// PortraitLibraryGroupFacets 统计每个取值下的模特数（按分组去重），用于筛选项计数。
func (r *Repository) PortraitLibraryGroupFacets(column string, filter PortraitLibraryFilter) ([]PortraitLibraryFacet, error) {
	switch column {
	case "age", "gender", "shot":
	default:
		return nil, gorm.ErrInvalidField
	}
	rows := []PortraitLibraryFacet{}
	err := r.portraitLibraryQuery(filter).Select(column + " AS name, COUNT(DISTINCT group_key) AS count").Group(column).Order("MIN(sort_order) asc").Scan(&rows).Error
	return rows, err
}
