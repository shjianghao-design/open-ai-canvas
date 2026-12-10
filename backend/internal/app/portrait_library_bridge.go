package app

import (
	"context"

	"yingce/backend/internal/model"
	"yingce/backend/internal/portraitlibrary"
)

const (
	PortraitLibraryMaxImportBytes = portraitlibrary.MaxImportBytes
	PortraitLibraryMaxImageBytes  = portraitlibrary.MaxImageBytes
	PortraitLibraryFileThumb      = portraitlibrary.FileThumb
	PortraitLibraryFileImage      = portraitlibrary.FileImage
)

type (
	PortraitLibraryCatalogQuery         = portraitlibrary.CatalogQuery
	PortraitLibraryCatalogPage          = portraitlibrary.CatalogPage
	PortraitLibraryFileVariant          = portraitlibrary.FileVariant
	PortraitLibraryOpenedFile           = portraitlibrary.OpenedFile
	PortraitLibraryAdminQuery           = portraitlibrary.AdminQuery
	PortraitLibraryAdminPage            = portraitlibrary.AdminPage
	PortraitLibraryAdminItem            = portraitlibrary.AdminItem
	PortraitLibraryImportRequest        = portraitlibrary.ImportRequest
	PortraitLibraryImportResult         = portraitlibrary.ImportResult
	PortraitLibrarySyncRequest          = portraitlibrary.SyncRequest
	PortraitLibrarySyncResult           = portraitlibrary.SyncResult
	PortraitLibraryUpdateItemRequest    = portraitlibrary.UpdateItemRequest
	PortraitLibraryBulkRequest          = portraitlibrary.BulkRequest
	PortraitLibraryBulkResult           = portraitlibrary.BulkResult
	PortraitLibraryCreateItemRequest    = portraitlibrary.CreateItemRequest
	PortraitLibraryDerivedItemRequest   = portraitlibrary.DerivedItemRequest
	PortraitLibraryStudioPage           = portraitlibrary.StudioPage
	PortraitLibraryStudioCreateRequest  = portraitlibrary.StudioCreateRequest
	PortraitLibraryStudioPromoteRequest = portraitlibrary.StudioPromoteRequest
	PortraitLibraryDescription          = portraitlibrary.AssetDescription
	PortraitLibraryAssetVariants        = portraitlibrary.AssetVariants
	PortraitLibraryPromptVariant        = model.PortraitLibraryPromptVariant
)

// PortraitLibraryUseResult 是一张选用后复制到当前用户名下的模特图。
type PortraitLibraryUseResult struct {
	ItemID   string          `json:"itemId"`
	Name     string          `json:"name"`
	Age      string          `json:"age"`
	Gender   string          `json:"gender"`
	Shot     string          `json:"shot"`
	Resource *model.Resource `json:"resource"`
}

type portraitLibraryAdminGate struct{ svc *Service }

func (g portraitLibraryAdminGate) RequireAdmin(user *model.User) error {
	if g.svc == nil {
		return Unauthorized("请先登录")
	}
	return g.svc.RequireAdmin(user)
}

func (g portraitLibraryAdminGate) AppendAudit(actor *model.User, action, targetType, targetID, summary string, metadata any) error {
	if g.svc == nil {
		return Unauthorized("请先登录")
	}
	return g.svc.appendAdminAudit(actor, action, targetType, targetID, summary, metadata)
}

func (s *Service) portraitLibraryDomain() *portraitlibrary.Service {
	if s.portraitLibrary != nil {
		return s.portraitLibrary
	}
	return portraitlibrary.New(s.repo, s.dataDir, portraitLibraryAdminGate{svc: s})
}

func (s *Service) PortraitLibraryCatalog(actor *model.User, query PortraitLibraryCatalogQuery) (*PortraitLibraryCatalogPage, error) {
	return s.portraitLibraryDomain().Catalog(actor, query)
}

func (s *Service) OpenPortraitLibraryFile(actor *model.User, id string, variant PortraitLibraryFileVariant) (*PortraitLibraryOpenedFile, error) {
	return s.portraitLibraryDomain().OpenFile(actor, id, variant)
}

// UsePortraitLibraryItems 把选中的模特原图复制成当前用户的资源，画布节点和生成任务只引用用户自己的资源。
// 上传幂等键绑定条目与原图摘要：同一用户重复插入同一张图复用已有资源，不重复占用额度。
func (s *Service) UsePortraitLibraryItems(actor *model.User, ids []string) ([]PortraitLibraryUseResult, error) {
	sources, err := s.portraitLibraryDomain().ImagesForUse(actor, ids)
	if err != nil {
		return nil, err
	}
	results := make([]PortraitLibraryUseResult, 0, len(sources))
	for _, source := range sources {
		uploadKey := normalizedResourceUploadKey([]string{"portrait-library:" + source.Item.ID + ":" + source.Item.ImageSHA256})
		existing, err := s.resourceForUploadKey(actor.ID, uploadKey)
		if err != nil {
			return nil, err
		}
		if existing != nil && existing.Status == model.ResourceStatusPending {
			return nil, resourceUploadInProgress()
		}
		resource, err := s.storeFetchedResource(actor.ID, existing, uploadKey, source.FileName, source.Data, source.Item.Width, source.Item.Height, 0)
		if err != nil {
			return nil, err
		}
		results = append(results, PortraitLibraryUseResult{ItemID: source.Item.ID, Name: source.Item.Name, Age: source.Item.Age, Gender: source.Item.Gender, Shot: source.Item.Shot, Resource: resource})
	}
	return results, nil
}

func (s *Service) AdminPortraitLibraryItems(actor *model.User, query PortraitLibraryAdminQuery) (*PortraitLibraryAdminPage, error) {
	return s.portraitLibraryDomain().AdminList(actor, query)
}

func (s *Service) ImportPortraitLibrary(actor *model.User, req PortraitLibraryImportRequest) (*PortraitLibraryImportResult, error) {
	return s.portraitLibraryDomain().Import(actor, req)
}

func (s *Service) SyncPortraitLibraryImages(ctx context.Context, actor *model.User, req PortraitLibrarySyncRequest) (*PortraitLibrarySyncResult, error) {
	return s.portraitLibraryDomain().SyncImages(ctx, actor, req)
}

func (s *Service) UpdatePortraitLibraryItem(actor *model.User, id string, req PortraitLibraryUpdateItemRequest) (*PortraitLibraryAdminItem, error) {
	return s.portraitLibraryDomain().UpdateItem(actor, id, req)
}

func (s *Service) DeletePortraitLibraryItem(actor *model.User, id string) error {
	return s.portraitLibraryDomain().DeleteItem(actor, id)
}

func (s *Service) BulkPortraitLibraryItems(actor *model.User, req PortraitLibraryBulkRequest) (*PortraitLibraryBulkResult, error) {
	return s.portraitLibraryDomain().Bulk(actor, req)
}

func (s *Service) CreatePortraitLibraryItem(actor *model.User, req PortraitLibraryCreateItemRequest) (*PortraitLibraryAdminItem, error) {
	return s.portraitLibraryDomain().CreateCustomItem(actor, req)
}
