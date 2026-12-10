package model

import "time"

const (
	PortraitLibraryStatusPending = "pending"
	PortraitLibraryStatusReady   = "ready"
	PortraitLibraryStatusFailed  = "failed"
)

// PortraitLibraryItemOrigin 标记一张模特图的来历：手工上传、导入包、或由衍生出图产生。
// 谱系（ParentID）只在衍生与衍生出的后代之间建立，导入包内部的多取景仍靠 GroupKey 聚合。
const (
	PortraitLibraryOriginManual  = "manual"
	PortraitLibraryOriginImport  = "import"
	PortraitLibraryOriginDerived = "derived"
	// PortraitLibraryOriginStudio 标记工作区加工产生的条目。
	// 临时资产和由它转正的模特资产都保留这个来历，供谱系回溯。
	PortraitLibraryOriginStudio = "studio"
)

// PortraitLibraryPromptVariant 是一条衍生提示词。
//
// 身份条款（Identity）在所有变体里保持字面一致，这是「同一张脸、不同造型」得以成立的前提；
// 变量只允许出现在造型、服装、场景、机位这四项上。HairStyle 与 Scene 单独存字段，
// 是为了让后台能按发型/场景做二次筛选，而不是把整段文本再解析一遍。
type PortraitLibraryPromptVariant struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	HairStyle string `json:"hairStyle,omitempty"`
	Outfit    string `json:"outfit,omitempty"`
	Scene     string `json:"scene,omitempty"`
	Shot      string `json:"shot,omitempty"`
	// Prompt 是可直接送去出图的完整提示词：身份条款 + 本条变量 + 通用摄影约束。
	Prompt string `json:"prompt"`
}

// PortraitLibrarySource 是一个模特数据来源（一次导入包）及其署名。
// BaseURL 只在把图片同步到本站时使用，用户浏览和选用都不再访问来源站点。
type PortraitLibrarySource struct {
	Key         string    `json:"key" gorm:"primaryKey;size:64"`
	Name        string    `json:"name" gorm:"size:120;not null"`
	Attribution string    `json:"attribution" gorm:"size:300"`
	Homepage    string    `json:"homepage" gorm:"size:500"`
	BaseURL     string    `json:"baseUrl" gorm:"size:500"`
	CreatedBy   string    `json:"createdBy" gorm:"size:36"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// PortraitLibraryItem 是模特库里的一张模特参考图。
//
// 与姿势库的差异：姿势库按「姿势 + 视角」组织，模特库按「年龄段 + 性别 + 取景」组织，
// 因此维度字段是 Age（0-3岁 / 3-10岁 …）、Gender（女童 / 男童 …）、Shot（全身 / 半身 / 特写 / 坐姿）。
// 同一 GroupKey 的多张图是同一模特的不同取景；图片文件保存在数据目录 portrait-library/<ID>/ 下。
type PortraitLibraryItem struct {
	ID          string `json:"id" gorm:"primaryKey;size:36"`
	SourceKey   string `json:"sourceKey" gorm:"size:64;not null;uniqueIndex:idx_portrait_library_items_source_external,priority:1"`
	ExternalKey string `json:"externalKey" gorm:"size:160;not null;uniqueIndex:idx_portrait_library_items_source_external,priority:2"`
	GroupKey    string `json:"groupKey" gorm:"size:240;not null;index"`
	Code        string `json:"code" gorm:"size:40"`
	Age         string `json:"age" gorm:"size:40;not null;index:idx_portrait_library_items_visible,priority:3"`
	Gender      string `json:"gender" gorm:"size:40;not null"`
	Shot        string `json:"shot" gorm:"size:20;not null"`
	Name        string `json:"name" gorm:"size:160;not null"`
	SearchText  string `json:"-" gorm:"size:1000"`
	SortOrder   int    `json:"sortOrder" gorm:"not null;default:0;index"`
	Enabled     bool   `json:"enabled" gorm:"not null;index:idx_portrait_library_items_visible,priority:1"`
	Status      string `json:"status" gorm:"size:16;not null;index:idx_portrait_library_items_visible,priority:2"`
	Error       string `json:"error,omitempty" gorm:"size:500"`
	RemoteThumb string `json:"remoteThumb,omitempty" gorm:"size:800"`
	RemoteImage string `json:"remoteImage,omitempty" gorm:"size:800"`
	ThumbFile   string `json:"-" gorm:"size:200"`
	ThumbMime   string `json:"-" gorm:"size:40"`
	ImageFile   string `json:"-" gorm:"size:200"`
	ImageMime   string `json:"imageMime,omitempty" gorm:"size:40"`
	ImageSHA256 string `json:"-" gorm:"size:64"`
	ImageBytes  int64  `json:"imageBytes"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`

	// —— L2 资产层：描述、变体与谱系 ——
	//
	// 真正的可复用资产是描述文本，不是图片：图片是描述的渲染结果。
	// Description 由视觉模型读图反推得到，一旦确定就成为该模特的「身份条款」，
	// 后续所有衍生提示词都以它为恒定前缀，因此描述变更会使已有变体失效。
	Description       string     `json:"description,omitempty" gorm:"type:text"`
	DescriptionModel  string     `json:"descriptionModel,omitempty" gorm:"size:120"`
	DescriptionTaskID string     `json:"descriptionTaskId,omitempty" gorm:"size:36;index"`
	DescribedAt       *time.Time `json:"describedAt,omitempty"`

	// PromptVariantsJSON 是 []PortraitLibraryPromptVariant 的 JSON 文本。
	// 存 JSON 而非独立表：变体只服务于它所属的这一条模特，没有跨条目查询需求，
	// 独立表会引入一份不必要的关联维护。
	PromptVariantsJSON  string     `json:"-" gorm:"type:text"`
	VariantsModel       string     `json:"variantsModel,omitempty" gorm:"size:120"`
	VariantsTaskID      string     `json:"variantsTaskId,omitempty" gorm:"size:36;index"`
	VariantsGeneratedAt *time.Time `json:"variantsGeneratedAt,omitempty"`

	// Origin 记录来历；ParentID 指向母版条目，仅有衍生图才有值。
	// ParentID 是判断「哪张是母版、哪张是后代」的唯一依据——没有它，资产库会退化成素材文件夹。
	Origin   string `json:"origin,omitempty" gorm:"size:16;index"`
	ParentID string `json:"parentId,omitempty" gorm:"size:36;index"`
	// RenderTaskID 是产生这张衍生图的任务 ID，用于回溯某张图由哪条变体、哪次调用生成。
	RenderTaskID string `json:"renderTaskId,omitempty" gorm:"size:36"`
	VariantID    string `json:"variantId,omitempty" gorm:"size:64"`

	CreatedBy string     `json:"createdBy" gorm:"size:36"`
	SyncedAt  *time.Time `json:"syncedAt,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}
