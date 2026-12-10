// Package portraitlibrary 维护站点级模特（人像）参考图库。
//
// 数据边界与姿势库一致：
//   - 模特元数据由管理员导入（影策通用模特包格式，或上游模特 JSON），
//     代码仓库和发布镜像不携带任何模特图片。
//   - 图片由管理员触发同步，从导入时填写的来源地址下载到数据目录 portrait-library/<条目ID>/，
//     之后浏览、预览和选用只读本站文件，不再访问来源站点。
//   - 用户选用时由 app 层把原图复制成该用户自己的资源，生成任务继续按资源归属校验。
//
// 与姿势库的差异只在维度：姿势按「体系 / 分类 / 视角」，模特按「年龄段 / 性别 / 取景」。
package portraitlibrary

import (
	"net/http"
	"time"

	"yingce/backend/internal/model"
	"yingce/backend/internal/outbound"
	"yingce/backend/internal/repository"
)

const (
	// SourceCustom 是管理员在后台逐张上传的自建模特。
	SourceCustom = "custom"
	// SourceStudio 标记模特衍生工作区的临时资产：未定稿的加工产物。
	// 这类条目 enabled=false，不进用户目录、不出现在模特库列表，
	// 只有在工作区里点「存为模特资产」转正（改回 custom + enabled）后才对外可见。
	SourceStudio = "studio"
	// PackFormat 是影策通用模特包格式标识，供以后接入其他模特来源。
	PackFormat = "yingce-portrait-library"

	// MaxImportBytes 是导入 JSON 的大小上限。
	MaxImportBytes int64 = 16 << 20
	// MaxImageBytes 是单张原图上限（同步下载与后台上传共用）。
	MaxImageBytes int64 = 20 << 20
	// MaxUseItems 是一次插入画布的模特图数量上限。
	MaxUseItems = 16

	maxThumbBytes   int64 = 4 << 20
	maxImportItems        = 20000
	maxImageEdge          = 8192
	maxImagePixels        = 40 << 20
	thumbEdge             = 480
	defaultSyncSize       = 12
	maxSyncSize           = 40
	syncWorkers           = 4
	// 单次同步请求的时间预算：超过后不再领取新条目，管理页继续发起下一批。
	syncBudget          = 40 * time.Second
	syncDownloadTimeout = 30 * time.Second
	defaultPageSize     = 24
	maxPageSize         = 60
)

// AdminGate 由 app 注入：管理员校验与审计写入。
type AdminGate interface {
	RequireAdmin(*model.User) error
	AppendAudit(actor *model.User, action, targetType, targetID, summary string, metadata any) error
}

type Service struct {
	repo    *repository.Repository
	dataDir string
	admin   AdminGate
	client  *http.Client
}

func New(repo *repository.Repository, dataDir string, admin AdminGate) *Service {
	return &Service{repo: repo, dataDir: dataDir, admin: admin, client: outbound.OutboundHTTPClient(syncDownloadTimeout)}
}

// ageOrder 是年龄段筛选的固定顺序（由小到大）；不在列表里的自定义年龄段排在后面。
var ageOrder = []string{"0-1岁", "0-3岁", "3-10岁", "10-16岁", "成人"}

// defaultAge 是导入时未填写年龄段的兜底值。独立于 ageOrder，
// 避免将来在 ageOrder 前面插入更细分的档位时把空值误分类到最小档。
var defaultAge = "0-3岁"

var ageAliases = map[string]string{
	"0-1": "0-1岁", "0-1岁": "0-1岁", "0~1": "0-1岁", "0~1岁": "0-1岁", "0-12月": "0-1岁", "0-12月龄": "0-1岁",
	"婴儿": "0-1岁", "婴幼儿": "0-1岁", "新生儿": "0-1岁", "宝宝": "0-1岁", "baby": "0-1岁", "infant": "0-1岁", "newborn": "0-1岁",
	"0-3": "0-3岁", "0-3岁": "0-3岁", "0~3": "0-3岁", "0~3岁": "0-3岁", "幼儿": "0-3岁", "toddler": "0-3岁",
	"3-10": "3-10岁", "3-10岁": "3-10岁", "3~10": "3-10岁", "3~10岁": "3-10岁", "儿童": "3-10岁", "kid": "3-10岁", "child": "3-10岁",
	"10-16": "10-16岁", "10-16岁": "10-16岁", "10~16": "10-16岁", "少年": "10-16岁", "teen": "10-16岁",
	"成人": "成人", "adult": "成人", "成年": "成人",
}

func ageRank(age string) int {
	for index, value := range ageOrder {
		if value == age {
			return index
		}
	}
	return len(ageOrder)
}

// shotOrder 是卡片内取景切换的固定顺序；不在列表里的自定义取景排在后面。
// 前六项是站姿/常规取景，后四项是婴幼儿与亲子场景专用姿势。
var shotOrder = []string{"全身", "半身", "坐姿", "特写", "侧面", "背面", "爬行", "扶站学步", "趴卧", "亲子抱抱"}

var shotAliases = map[string]string{
	"full": "全身", "fullbody": "全身", "全身": "全身", "全身照": "全身", "站姿": "全身",
	"half": "半身", "halfbody": "半身", "半身": "半身", "半身照": "半身", "upper": "半身",
	"sit": "坐姿", "sitting": "坐姿", "坐姿": "坐姿", "坐着": "坐姿", "坐立": "坐姿",
	"close": "特写", "closeup": "特写", "portrait": "特写", "特写": "特写", "头像": "特写",
	"side": "侧面", "profile": "侧面", "侧面": "侧面",
	"back": "背面", "rear": "背面", "背面": "背面",
	"crawl": "爬行", "crawling": "爬行", "爬行": "爬行", "爬": "爬行", "学爬": "爬行",
	"stand": "扶站学步", "standing": "扶站学步", "扶站": "扶站学步", "学步": "扶站学步",
	"扶站学步": "扶站学步", "学走路": "扶站学步", "走路": "扶站学步", "walk": "扶站学步",
	"tummytime": "趴卧", "趴卧": "趴卧", "趴着": "趴卧", "俯卧": "趴卧", "抬头": "趴卧",
	"hold": "亲子抱抱", "holding": "亲子抱抱", "抱": "亲子抱抱", "抱抱": "亲子抱抱",
	"亲子": "亲子抱抱", "亲子抱抱": "亲子抱抱", "妈妈抱": "亲子抱抱", "怀抱": "亲子抱抱",
}

func shotRank(shot string) int {
	for index, value := range shotOrder {
		if value == shot {
			return index
		}
	}
	return len(shotOrder)
}

// genderOrder 是性别筛选项顺序。
var genderOrder = []string{"女童", "男童", "女", "男"}

func genderRank(gender string) int {
	for index, value := range genderOrder {
		if value == gender {
			return index
		}
	}
	return len(genderOrder)
}
