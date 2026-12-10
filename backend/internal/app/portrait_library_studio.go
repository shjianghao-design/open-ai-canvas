package app

import (
	"context"
	"io"
	"strings"

	"yingce/backend/internal/model"
)

// 模特衍生工作区（studio）的 app 层。
//
// 页面流程按参考产品独立加工页实现：
//   上传原图/选库内模特 → ① 反推描述 → ② 相似提示词 N 方案 → ③ 出图 →
//   产物「下载 / 存为临时资产 / 存为模特资产」。
//
// ①②③ 直接复用 L2 能力层（portrait_library_assets.go）——它们按条目 ID 工作，
// 对 studio 条目（enabled=false）同样成立：反推走 AdminItemImage，出图走
// UsePortraitLibraryItems→visibleItem（管理员可见停用条目）。这里只补工作区
// 特有的四件事：建条目、列表、收编产物、转正/删除。

// PortraitStudioUploadRequest 是「上传原图进工作区」的入参。
type PortraitStudioUploadRequest = portraitStudioUploadRequest

type portraitStudioUploadRequest struct {
	Name   string
	Age    string
	Gender string
	Shot   string
	Data   []byte
}

// PortraitStudioUpload 把管理员上传的一张原图放进工作区做加工起点。
func (s *Service) PortraitStudioUpload(actor *model.User, req PortraitStudioUploadRequest) (*PortraitLibraryAdminItem, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	return s.portraitLibraryDomain().CreateStudioItem(actor, PortraitLibraryStudioCreateRequest{
		Name: req.Name, Age: req.Age, Gender: req.Gender, Shot: req.Shot, Data: req.Data,
	})
}

// PortraitStudioList 分页列出工作区临时资产。
func (s *Service) PortraitStudioList(actor *model.User, page, pageSize int) (*PortraitLibraryStudioPage, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	return s.portraitLibraryDomain().StudioList(actor, page, pageSize)
}

// PortraitStudioDelete 删除一张临时资产。
func (s *Service) PortraitStudioDelete(actor *model.User, id string) error {
	if actor == nil {
		return Unauthorized("请先登录")
	}
	return s.portraitLibraryDomain().DeleteStudioItem(actor, id)
}

// PortraitStudioPromote 把一张已看过、确认满意的临时资产转正为模特资产。
func (s *Service) PortraitStudioPromote(actor *model.User, id string, req PortraitLibraryStudioPromoteRequest) (*PortraitLibraryAdminItem, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	return s.portraitLibraryDomain().PromoteStudioItem(actor, id, req)
}

// PortraitStudioSaveTaskAssetRequest 把一次出图任务的产物收进工作区或模特库。
//
// 与 L2 的 render/commit 的差别只在去向：commit 直接进库，这里可以只存为临时资产，
// 让「生成图示 → 不满意再生成 → 满意才入库」的循环不产生库内垃圾。
type PortraitStudioSaveTaskAssetRequest struct {
	OriginID  string `json:"originId"` // 加工起点的条目（原图/母版），可为空
	TaskID    string `json:"taskId"`
	VariantID string `json:"variantId"`
	Name      string `json:"name"`
	Shot      string `json:"shot"`
	Model     bool   `json:"model"` // true=存为模特资产，false=存为临时资产
}

// PortraitStudioSaveTaskAsset 收编一次已完成出图任务的图片产物。
func (s *Service) PortraitStudioSaveTaskAsset(ctx context.Context, actor *model.User, req PortraitStudioSaveTaskAssetRequest) (*PortraitLibraryAdminItem, error) {
	if actor == nil {
		return nil, Unauthorized("请先登录")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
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
	// 母版上下文：名称、维度、身份条款尽量从起点条目继承。
	var (
		origin      *model.PortraitLibraryItem
		description string
		age, gender string
	)
	originID := strings.TrimSpace(req.OriginID)
	if originID != "" {
		if detail, detailErr := s.portraitLibraryDomain().AdminItemDetail(actor, originID); detailErr == nil {
			item := detail.PortraitLibraryItem
			origin = &item
			description = item.Description
			age, gender = item.Age, item.Gender
		}
	}
	shot := strings.TrimSpace(req.Shot)
	if shot == "" && origin != nil {
		shot = origin.Shot
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		if origin != nil {
			name = origin.Name
		}
		if strings.TrimSpace(req.VariantID) != "" {
			name = name + " · " + req.VariantID
		}
	}
	if req.Model {
		return s.portraitLibraryDomain().CreateCustomItem(actor, PortraitLibraryCreateItemRequest{
			Name: name, Age: age, Gender: gender, Shot: shot, Data: data,
			Description: description, ParentID: originID,
			VariantID: strings.TrimSpace(req.VariantID), RenderTaskID: taskID,
		})
	}
	return s.portraitLibraryDomain().CreateStudioItem(actor, PortraitLibraryStudioCreateRequest{
		Name: name, Age: age, Gender: gender, Shot: shot, Data: data,
		Description: description, ParentID: originID,
		VariantID: strings.TrimSpace(req.VariantID), RenderTaskID: taskID,
	})
}
