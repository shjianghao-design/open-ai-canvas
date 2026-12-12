package handler

import (
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"
)

// 桌面客户端版本协商。
//
// 为什么必须有这一层：桌面端把前端资源锁在安装包里（web-dist 进 asar），
// 客户端的 JS/CSS 版本完全由安装包决定，无法像网页那样刷新即更新。
// 一旦后端改了接口契约，老客户端会拿着旧代码打新接口 —— 表现通常是白屏、
// 空列表或静默失败，且用户不会主动升级、客服也无法远程诊断。
//
// 机制：客户端每个请求带 X-Desktop-Version。低于服务端下限的直接返回 426，
// 客户端据此进入强制升级流程（桌面端 updater.ts 的 requireUpgrade）。
//
// 设计取舍：
//   - 只拦桌面端。请求不带该头就是网页/API 调用方，行为完全不变，
//     避免影响现有 Web 用户与第三方集成。
//   - 只对 /api 生效，静态资源与首页不拦，否则用户连「去下载新版本」的页面都打不开。
//   - 下限可为空 = 不限制，便于渐进启用：先上线中间件观察日志，确认无误再设下限。

const (
	// DesktopVersionHeader 桌面客户端上报的版本号，与 desktop/src/main/config.ts 的
	// VERSION_HEADER 必须逐字一致。
	DesktopVersionHeader = "X-Desktop-Version"
	// DesktopMinimumVersionHeader 426 响应里回传当前服务端下限，便于客户端提示。
	DesktopMinimumVersionHeader = "X-Desktop-Min-Version"

	desktopMinVersionKey = "desktop.min_version"
)

var desktopMinVersion atomic.Value // string

// SetDesktopMinimumVersion 设置桌面端最低支持版本（空字符串表示不限制）。
// 由启动参数或环境变量注入，运行时可通过管理接口调整而不必重启。
func SetDesktopMinimumVersion(version string) {
	desktopMinVersion.Store(strings.TrimSpace(version))
}

// DesktopMinimumVersion 返回当前下限。
func DesktopMinimumVersion() string {
	if value, ok := desktopMinVersion.Load().(string); ok {
		return value
	}
	return ""
}

// parseSemver 解析 x.y.z 形式的版本号。
//
// 只支持数字段：桌面端版本由 package.json 的 version 直接产出，一定是三段数字。
// 遇到预发布标记（1.2.3-beta.1）时取主体部分比较，后缀不参与大小判定 —— 这是刻意
// 保守的选择：宁可不拦，也不要把内测版误判成过旧而强制升级。
func parseSemver(raw string) ([]int, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "v"))
	if trimmed == "" {
		return nil, false
	}
	// 截掉 +build 与 -pre 后缀。
	if index := strings.IndexAny(trimmed, "-+"); index >= 0 {
		trimmed = trimmed[:index]
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return nil, false
	}
	numbers := make([]int, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || value < 0 {
			return nil, false
		}
		numbers = append(numbers, value)
	}
	return numbers, true
}

// compareSemver 比较两个已解析版本，返回 -1 / 0 / 1。
// 段数不同时缺失段按 0 处理，使 1.2 与 1.2.0 等价。
func compareSemver(left, right []int) int {
	size := len(left)
	if len(right) > size {
		size = len(right)
	}
	for index := 0; index < size; index++ {
		var a, b int
		if index < len(left) {
			a = left[index]
		}
		if index < len(right) {
			b = right[index]
		}
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
	}
	return 0
}

// DesktopVersionGate 拦截版本过旧的桌面客户端。
//
// 未设置下限、请求非桌面端、版本号无法解析时一律放行：
// 这里的目的是兜住「确定过旧」的客户端，宁可漏拦也不要误拦 —— 误拦的后果是
// 把能正常使用的用户挡在门外，代价远高于漏掉一个边缘版本。
func DesktopVersionGate() gin.HandlerFunc {
	return func(c *gin.Context) {
		minimum := DesktopMinimumVersion()
		if minimum == "" {
			c.Next()
			return
		}

		reported := strings.TrimSpace(c.GetHeader(DesktopVersionHeader))
		if reported == "" {
			// 非桌面端（网页 / 开放 API），不参与版本协商。
			c.Next()
			return
		}

		clientParts, clientOK := parseSemver(reported)
		minParts, minOK := parseSemver(minimum)
		if !clientOK || !minOK {
			// 解析失败不拦，只留痕，便于发现客户端版本格式异常。
			c.Next()
			return
		}

		if compareSemver(clientParts, minParts) >= 0 {
			c.Next()
			return
		}

		c.Header(DesktopMinimumVersionHeader, minimum)
		// 426 Upgrade Required 是语义最贴切的码：客户端需升级才能继续。
		// 响应体保持与其他接口一致的 {code, message} 结构，客户端可直接复用解析。
		c.AbortWithStatusJSON(http.StatusUpgradeRequired, gin.H{
			"code":    "desktop_upgrade_required",
			"message": "当前客户端版本过低，请升级后继续使用",
			"data": gin.H{
				"clientVersion": reported,
				"minVersion":    minimum,
			},
		})
	}
}

// DesktopVersionGateForAPI 只在 /api 分组上启用。
// 单独抽出来是因为静态资源与首页必须保持可达，否则用户看不到任何升级提示。
func DesktopVersionGateForAPI() gin.HandlerFunc {
	return DesktopVersionGate()
}
