package portraitlibrary

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"gorm.io/gorm"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

type CatalogQuery struct {
	Keyword  string
	Age      string
	Gender   string
	Shot     string
	Page     int
	PageSize int
}

type CatalogItem struct {
	ID      string `json:"id"`
	Shot    string `json:"shot"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Version int64  `json:"version"`
}

// CatalogPortrait 是一个模特（同组多取景）。
type CatalogPortrait struct {
	Key       string        `json:"key"`
	Code      string        `json:"code"`
	Name      string        `json:"name"`
	Age       string        `json:"age"`
	Gender    string        `json:"gender"`
	SourceKey string        `json:"sourceKey"`
	Items     []CatalogItem `json:"items"`
}

type CatalogFacets struct {
	Ages     []repository.PortraitLibraryFacet `json:"ages"`
	Genders  []repository.PortraitLibraryFacet `json:"genders"`
	Shots    []repository.PortraitLibraryFacet `json:"shots"`
}

// CatalogPage 不带来源署名：模特库可以只装站点自己的素材，来源信息只在后台展示。
type CatalogPage struct {
	Portraits []CatalogPortrait `json:"portraits"`
	Total     int64             `json:"total"`
	Page      int               `json:"page"`
	PageSize  int               `json:"pageSize"`
	Facets    CatalogFacets     `json:"facets"`
}

func normalizePage(page int, pageSize int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	return page, min(pageSize, maxPageSize)
}

func itemVersion(item model.PortraitLibraryItem) int64 {
	if item.SyncedAt != nil {
		return item.SyncedAt.Unix()
	}
	return item.UpdatedAt.Unix()
}

// Catalog 返回登录用户可见的模特分页（只含已启用且图片已同步的条目）和筛选计数。
func (s *Service) Catalog(actor *model.User, query CatalogQuery) (*CatalogPage, error) {
	if actor == nil {
		return nil, kernel.Unauthorized("请先登录")
	}
	page, pageSize := normalizePage(query.Page, query.PageSize)
	filter := repository.PortraitLibraryFilter{
		VisibleOnly: true,
		Keyword:     clip(query.Keyword, 80),
		Age:         clip(query.Age, 40),
		Gender:      clip(query.Gender, 40),
		Shot:        clip(query.Shot, 20),
	}
	groupKeys, total, err := s.repo.PortraitLibraryGroupPage(filter, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, err
	}
	items, err := s.repo.PortraitLibraryVisibleItemsByGroups(groupKeys)
	if err != nil {
		return nil, err
	}
	byGroup := make(map[string][]model.PortraitLibraryItem, len(groupKeys))
	for _, item := range items {
		byGroup[item.GroupKey] = append(byGroup[item.GroupKey], item)
	}
	portraits := make([]CatalogPortrait, 0, len(groupKeys))
	for _, key := range groupKeys {
		group := byGroup[key]
		if len(group) == 0 {
			continue
		}
		sort.SliceStable(group, func(left, right int) bool {
			if rankLeft, rankRight := shotRank(group[left].Shot), shotRank(group[right].Shot); rankLeft != rankRight {
				return rankLeft < rankRight
			}
			return group[left].SortOrder < group[right].SortOrder
		})
		head := group[0]
		portrait := CatalogPortrait{Key: key, Code: head.Code, Name: head.Name, Age: head.Age, Gender: head.Gender, SourceKey: head.SourceKey, Items: make([]CatalogItem, 0, len(group))}
		for _, item := range group {
			portrait.Items = append(portrait.Items, CatalogItem{ID: item.ID, Shot: item.Shot, Width: item.Width, Height: item.Height, Version: itemVersion(item)})
		}
		portraits = append(portraits, portrait)
	}
	facets, err := s.catalogFacets(filter)
	if err != nil {
		return nil, err
	}
	return &CatalogPage{Portraits: portraits, Total: total, Page: page, PageSize: pageSize, Facets: facets}, nil
}

// catalogFacets 逐级收窄：年龄段计数看全部，性别计数看所选年龄段，取景计数看所选年龄段和性别。
func (s *Service) catalogFacets(filter repository.PortraitLibraryFilter) (CatalogFacets, error) {
	ages, err := s.repo.PortraitLibraryGroupFacets("age", repository.PortraitLibraryFilter{VisibleOnly: true})
	if err != nil {
		return CatalogFacets{}, err
	}
	sort.SliceStable(ages, func(left, right int) bool { return ageRank(ages[left].Name) < ageRank(ages[right].Name) })
	genders, err := s.repo.PortraitLibraryGroupFacets("gender", repository.PortraitLibraryFilter{VisibleOnly: true, Age: filter.Age})
	if err != nil {
		return CatalogFacets{}, err
	}
	sort.SliceStable(genders, func(left, right int) bool { return genderRank(genders[left].Name) < genderRank(genders[right].Name) })
	shots, err := s.repo.PortraitLibraryGroupFacets("shot", repository.PortraitLibraryFilter{VisibleOnly: true, Age: filter.Age, Gender: filter.Gender})
	if err != nil {
		return CatalogFacets{}, err
	}
	sort.SliceStable(shots, func(left, right int) bool { return shotRank(shots[left].Name) < shotRank(shots[right].Name) })
	return CatalogFacets{Ages: ages, Genders: genders, Shots: shots}, nil
}

// visibleItem 读取用户可用的条目：普通用户只能看已启用且已同步的图，管理员还能预览停用条目。
func (s *Service) visibleItem(actor *model.User, id string) (*model.PortraitLibraryItem, error) {
	if actor == nil {
		return nil, kernel.Unauthorized("请先登录")
	}
	id = strings.TrimSpace(id)
	if !validItemID(id) {
		return nil, kernel.NotFound("模特不存在")
	}
	item, err := s.repo.PortraitLibraryItem(id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, kernel.NotFound("模特不存在")
		}
		return nil, err
	}
	if item.Status != model.PortraitLibraryStatusReady {
		return nil, kernel.NotFound("模特图片尚未同步")
	}
	if !item.Enabled && s.admin.RequireAdmin(actor) != nil {
		return nil, kernel.NotFound("模特不存在")
	}
	return item, nil
}

type FileVariant string

const (
	FileThumb FileVariant = "thumb"
	FileImage FileVariant = "image"
)

type OpenedFile struct {
	File     *os.File
	Info     os.FileInfo
	MimeType string
}

func (s *Service) OpenFile(actor *model.User, id string, variant FileVariant) (*OpenedFile, error) {
	item, err := s.visibleItem(actor, id)
	if err != nil {
		return nil, err
	}
	relative, mimeType := item.ThumbFile, item.ThumbMime
	if variant == FileImage {
		relative, mimeType = item.ImageFile, item.ImageMime
	}
	file, info, err := s.openItemFile(relative)
	if err != nil {
		return nil, err
	}
	return &OpenedFile{File: file, Info: info, MimeType: mimeType}, nil
}

// UseSource 是一张准备复制到用户资源的原图。
type UseSource struct {
	Item     model.PortraitLibraryItem
	Data     []byte
	FileName string
}

// ImagesForUse 校验选中的条目并读取原图字节，按请求顺序返回。
func (s *Service) ImagesForUse(actor *model.User, ids []string) ([]UseSource, error) {
	if actor == nil {
		return nil, kernel.Unauthorized("请先登录")
	}
	if len(ids) == 0 {
		return nil, kernel.BadAuthRequest("请选择要插入的模特")
	}
	if len(ids) > MaxUseItems {
		return nil, kernel.BadAuthRequest(fmt.Sprintf("一次最多插入 %d 张模特图", MaxUseItems))
	}
	seen := map[string]bool{}
	sources := make([]UseSource, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		item, err := s.visibleItem(actor, id)
		if err != nil {
			return nil, err
		}
		file, _, err := s.openItemFile(item.ImageFile)
		if err != nil {
			return nil, err
		}
		data, readErr := readLimited(file, MaxImageBytes)
		file.Close()
		if readErr != nil {
			return nil, readErr
		}
		sources = append(sources, UseSource{Item: *item, Data: data, FileName: useFileName(*item)})
	}
	return sources, nil
}

func useFileName(item model.PortraitLibraryItem) string {
	name := strings.Map(func(char rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, char) {
			return '-'
		}
		return char
	}, clip(item.Name+"-"+item.Shot, 60))
	return "模特-" + name + imageExtension(item.ImageMime)
}

func readLimited(reader io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, kernel.BadAuthRequest("模特原图超过大小上限")
	}
	return data, nil
}
