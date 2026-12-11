package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"gorm.io/gorm"
	"yingce/backend/internal/assets"
	"yingce/backend/internal/model"
	"yingce/backend/internal/storage"
)

const (
	resourceThumbnailConcurrency  = 2
	resourceThumbnailQueueSize    = 100
	resourceThumbnailTimeout      = 20 * time.Second
	resourceThumbnailRefreshDelay = 2 * time.Second
	resourceThumbnailSourceBytes  = 32 << 20
	resourceThumbnailSourcePixels = 20 << 20
	resourceThumbnailEdge         = 512
	resourceThumbnailSmallBytes   = 64 << 10
	resourceThumbnailMimeType     = "image/jpeg"
)

type resourceThumbnailWorker struct {
	mu      sync.Mutex
	queue   chan string
	pending map[string]struct{}
}

func resourceThumbnailEligible(resource *model.Resource) bool {
	if resource.Kind != "image" || resource.ObjectKey == "" || resource.Size > resourceThumbnailSourceBytes {
		return false
	}
	switch resource.MimeType {
	case "image/jpeg", "image/png", "image/webp":
		return true
	default:
		return false
	}
}

func (s *Service) startResourceThumbnailWorker() {
	worker := &s.resourceThumbnails
	worker.mu.Lock()
	defer worker.mu.Unlock()
	queue := make(chan string, resourceThumbnailQueueSize)
	pending := make(map[string]struct{})
	worker.queue, worker.pending = queue, pending
	for range resourceThumbnailConcurrency {
		s.runWorkerLoop(func(ctx context.Context) {
			for ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return
				case id := <-queue:
					s.prepareResourceThumbnail(ctx, id)
					worker.mu.Lock()
					delete(pending, id)
					worker.mu.Unlock()
				}
			}
		})
	}
}

func (s *Service) describePendingResourceThumbnail(resource *model.Resource, access *ResourceAccess) {
	if access.RequestedVariant != assets.VariantThumbnail || resource.ThumbnailStatus != "" || !resourceThumbnailEligible(resource) {
		return
	}
	access.FallbackReason = "thumbnail_processing"
	if !s.enqueueResourceThumbnail(resource.ID) {
		access.FallbackReason = "thumbnail_queue_full"
	}
	if refresh := access.IssuedAt.Add(resourceThumbnailRefreshDelay); refresh.Before(access.RefreshAt) {
		access.RefreshAt = refresh
	}
}

// enqueueResourceThumbnail 把资源 ID 投进缩略图 worker 队列。
// 已在队列中的 ID 不会重复投递；队列满返回 false，调用方可据此降级为「稍后重试」。
// 定制线在直传确认后用它主动触发缩略图，避免等到前端第一次请求缩略图才生成。
func (s *Service) enqueueResourceThumbnail(id string) bool {
	if id == "" {
		return false
	}
	worker := &s.resourceThumbnails
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if worker.queue == nil {
		return false
	}
	if _, pending := worker.pending[id]; pending {
		return true
	}
	select {
	case worker.queue <- id:
		worker.pending[id] = struct{}{}
		return true
	default:
		return false
	}
}

type resourceThumbnail struct {
	bytes  []byte
	width  int
	height int
}

func (s *Service) prepareResourceThumbnail(ctx context.Context, id string) {
	s.prepareResourceThumbnailWithForce(ctx, id, false)
}

// prepareResourceThumbnailWithForce 是 prepareResourceThumbnail 的可强制变体。
// force=false 与官方 worker 语义一致：只处理 thumbnail_status 为空的行（一次性状态机）。
// force=true 供存量回填使用：回填需要重跑 status 为 none/failed 的行；另外定制线的
// 缩略图对象键规则从 `.thumb.jpg` 切到官方的 `.thumb-v1.jpg` 后，历史 ready 行指向的
// 对象已不存在，也必须强制重建，否则前端会 404 回落原图。
func (s *Service) prepareResourceThumbnailWithForce(ctx context.Context, id string, force bool) {
	resource, err := s.repo.Resource(id)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			slog.Warn("resource thumbnail lookup failed", "resourceId", id, "error", err)
		}
		return
	}
	if resource.Status != model.ResourceStatusReady || (!force && resource.ThumbnailStatus != "") || !resourceThumbnailEligible(resource) {
		return
	}
	buildCtx, cancel := context.WithTimeout(ctx, resourceThumbnailTimeout)
	defer cancel()
	thumbnail, stage, err := s.buildResourceThumbnail(buildCtx, resource)
	values := map[string]any{"thumbnail_status": model.ThumbnailStatusNone}
	if err != nil {
		if ctx.Err() != nil {
			if stage == "write" {
				s.cleanupUnreferencedResourceThumbnail(resource)
			}
			return
		}
		slog.Warn("resource thumbnail generation failed", "resourceId", id, "stage", stage)
		values["thumbnail_status"] = model.ThumbnailStatusFailed
	} else if len(thumbnail.bytes) > 0 {
		values = map[string]any{
			"thumbnail_status": model.ThumbnailStatusReady, "thumbnail_mime_type": resourceThumbnailMimeType,
			"thumbnail_size": len(thumbnail.bytes), "thumbnail_width": thumbnail.width, "thumbnail_height": thumbnail.height,
		}
	}
	updated, err := s.repo.UpdateResourceThumbnail(resource, values)
	if err != nil {
		slog.Warn("resource thumbnail metadata update failed", "resourceId", id, "error", err)
	}
	if !updated && (len(thumbnail.bytes) > 0 || stage == "write") {
		s.cleanupUnreferencedResourceThumbnail(resource)
	}
}

func (s *Service) buildResourceThumbnail(ctx context.Context, resource *model.Resource) (resourceThumbnail, string, error) {
	var source io.ReadCloser
	var setting ossSettingValue
	if resource.Provider == "local" {
		file, err := os.Open(s.resourceObjectPath(resource.ObjectKey))
		if err != nil {
			return resourceThumbnail{}, "open", err
		}
		source = file
	} else {
		var err error
		setting, err = s.ossSettingForResource(resource.UserID, resource)
		if err != nil {
			return resourceThumbnail{}, "storage_settings", err
		}
		setting = s.storageSettingWithRuntimePolicy(setting)
		stream, err := storage.GetOriginObjectRangeContext(ctx, setting, resource.ObjectKey, "")
		if err != nil {
			return resourceThumbnail{}, "read_origin", err
		}
		source = stream.Body
	}
	data, err := io.ReadAll(io.LimitReader(source, resourceThumbnailSourceBytes+1))
	_ = source.Close()
	if err != nil {
		return resourceThumbnail{}, "read", err
	}
	thumbnail, err := resizeResourceThumbnail(data)
	if err != nil || len(thumbnail.bytes) == 0 {
		return thumbnail, "resize", err
	}
	if err := ctx.Err(); err != nil {
		return resourceThumbnail{}, "resize", err
	}
	key := assets.ThumbnailObjectKey(resource.ObjectKey)
	if resource.Provider == "local" {
		err = writeLocalResourceThumbnail(s.resourceObjectPath(key), thumbnail.bytes)
	} else {
		_, err = putOSSObjectContext(ctx, setting, key, resourceThumbnailMimeType, int64(len(thumbnail.bytes)), bytes.NewReader(thumbnail.bytes))
	}
	if err != nil {
		return resourceThumbnail{}, "write", err
	}
	return thumbnail, "", nil
}

func resizeResourceThumbnail(data []byte) (resourceThumbnail, error) {
	if len(data) > resourceThumbnailSourceBytes {
		return resourceThumbnail{}, nil
	}
	metadata, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return resourceThumbnail{}, err
	}
	longest := max(metadata.Width, metadata.Height)
	if metadata.Width <= 0 || metadata.Height <= 0 || metadata.Width > resourceThumbnailSourcePixels/metadata.Height || (longest <= resourceThumbnailEdge && len(data) <= resourceThumbnailSmallBytes) {
		return resourceThumbnail{}, nil
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return resourceThumbnail{}, err
	}
	width := max(1, metadata.Width*min(longest, resourceThumbnailEdge)/longest)
	height := max(1, metadata.Height*min(longest, resourceThumbnailEdge)/longest)
	target := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(target, target.Bounds(), image.White, image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(target, target.Bounds(), source, source.Bounds(), draw.Over, nil)
	var output bytes.Buffer
	if err := jpeg.Encode(&output, target, &jpeg.Options{Quality: 80}); err != nil {
		return resourceThumbnail{}, err
	}
	return resourceThumbnail{bytes: output.Bytes(), width: width, height: height}, nil
}

func (s *Service) resourceObjectPath(key string) string {
	return filepath.Join(s.dataDir, "resources", filepath.FromSlash(key))
}

func writeLocalResourceThumbnail(destination string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(destination), ".thumb-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), destination)
}

func (s *Service) cleanupUnreferencedResourceThumbnail(resource *model.Resource) {
	references, err := s.repo.ResourceStorageReferenceCount(resource, nil)
	if err != nil {
		slog.Warn("resource thumbnail cleanup reference check failed", "resourceId", resource.ID, "error", err)
		return
	}
	if references == 0 {
		job := resourceObjectDeletionJob(resource.UserID, resource, assets.ThumbnailObjectKey(resource.ObjectKey), time.Now())
		if err := s.repo.EnqueueResourceDeletionJob(&job); err != nil {
			slog.Warn("resource thumbnail cleanup enqueue failed", "resourceId", resource.ID, "error", err)
		}
	}
}
