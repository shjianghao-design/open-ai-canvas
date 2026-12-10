package service

import "yingce/backend/internal/app"

const (
	PortraitLibraryMaxImportBytes = app.PortraitLibraryMaxImportBytes
	PortraitLibraryMaxImageBytes  = app.PortraitLibraryMaxImageBytes
	PortraitLibraryFileThumb      = app.PortraitLibraryFileThumb
	PortraitLibraryFileImage      = app.PortraitLibraryFileImage
)

type PortraitLibraryFileVariant = app.PortraitLibraryFileVariant
type PortraitLibraryCatalogQuery = app.PortraitLibraryCatalogQuery
type PortraitLibraryAdminQuery = app.PortraitLibraryAdminQuery
type PortraitLibraryImportRequest = app.PortraitLibraryImportRequest
type PortraitLibrarySyncRequest = app.PortraitLibrarySyncRequest
type PortraitLibraryUpdateItemRequest = app.PortraitLibraryUpdateItemRequest
type PortraitLibraryBulkRequest = app.PortraitLibraryBulkRequest
type PortraitLibraryCreateItemRequest = app.PortraitLibraryCreateItemRequest

// L2 能力层：反推 / 衍生 / 出图。
type PortraitLibraryDescribeResult = app.PortraitLibraryDescribeResult
type PortraitLibraryVariantList = app.PortraitLibraryVariantList
type PortraitLibraryVariantsRequest = app.PortraitLibraryVariantsRequest
type PortraitLibraryVariantsResult = app.PortraitLibraryVariantsResult
type PortraitLibraryRenderRequest = app.PortraitLibraryRenderRequest
type PortraitLibraryRenderResult = app.PortraitLibraryRenderResult
type PortraitLibraryRenderCommitRequest = app.PortraitLibraryRenderCommitRequest

// 模特衍生工作区。
type PortraitStudioUploadRequest = app.PortraitStudioUploadRequest
type PortraitStudioSaveTaskAssetRequest = app.PortraitStudioSaveTaskAssetRequest
type PortraitStudioPromoteRequest = app.PortraitLibraryStudioPromoteRequest
type PortraitStudioPage = app.PortraitLibraryStudioPage
type PortraitStudioItem = app.PortraitLibraryAdminItem
