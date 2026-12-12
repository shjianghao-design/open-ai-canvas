package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestParseSemver(t *testing.T) {
	cases := []struct {
		input   string
		want    []int
		wantOK  bool
		comment string
	}{
		{"1.2.3", []int{1, 2, 3}, true, "标准三段式"},
		{"v1.2.3", []int{1, 2, 3}, true, "带 v 前缀是 Go 侧常见写法"},
		{" 1.2.3 ", []int{1, 2, 3}, true, "首尾空格应容忍"},
		{"1.2", []int{1, 2}, true, "两段式合法"},
		{"1.2.3-beta.1", []int{1, 2, 3}, true, "预发布后缀不参与比较"},
		{"1.2.3+build9", []int{1, 2, 3}, true, "构建元数据同样截断"},
		{"", nil, false, "空值视为无法解析"},
		{"abc", nil, false, "非数字必须拒绝"},
		{"1.x.3", nil, false, "任一段非数字即整体无效"},
		{"-1.2.3", nil, false, "负号不是合法段"},
		{"1.2.3.4.5", nil, false, "超过四段视为异常输入"},
	}
	for _, testCase := range cases {
		got, ok := parseSemver(testCase.input)
		if ok != testCase.wantOK {
			t.Fatalf("parseSemver(%q) ok=%v want=%v（%s）", testCase.input, ok, testCase.wantOK, testCase.comment)
		}
		if !ok {
			continue
		}
		if len(got) != len(testCase.want) {
			t.Fatalf("parseSemver(%q) = %v, want %v", testCase.input, got, testCase.want)
		}
		for index := range got {
			if got[index] != testCase.want[index] {
				t.Fatalf("parseSemver(%q) = %v, want %v", testCase.input, got, testCase.want)
			}
		}
	}
}

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		left, right string
		want        int
		comment     string
	}{
		{"1.2.3", "1.2.3", 0, "相同版本"},
		{"1.2.4", "1.2.3", 1, "补丁位更大"},
		{"1.3.0", "1.2.9", 1, "次版本优先于补丁位"},
		{"2.0.0", "1.99.99", 1, "主版本优先于其余"},
		{"1.2", "1.2.0", 0, "缺段按 0 处理"},
		{"1.2.0", "1.2.1", -1, "低一档补丁"},
	}
	for _, testCase := range cases {
		left, _ := parseSemver(testCase.left)
		right, _ := parseSemver(testCase.right)
		if got := compareSemver(left, right); got != testCase.want {
			t.Fatalf("compareSemver(%s, %s) = %d, want %d（%s）",
				testCase.left, testCase.right, got, testCase.want, testCase.comment)
		}
	}
}

func newGateRouter(minVersion string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	SetDesktopMinimumVersion(minVersion)
	router := gin.New()
	router.Use(DesktopVersionGate())
	router.GET("/api/ping", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	return router
}

func TestDesktopVersionGate(t *testing.T) {
	cases := []struct {
		name       string
		minVersion string
		header     string
		wantStatus int
		comment    string
	}{
		{"未设下限时不拦", "", "0.0.1", 200, "下限为空等于关闭功能"},
		{"未带版本头的请求放行", "1.0.0", "", 200, "网页与开放 API 不应受影响"},
		{"满足下限放行", "1.0.0", "1.0.0", 200, "等于下限是允许的"},
		{"高于下限放行", "1.0.0", "1.2.3", 200, "新客户端正常使用"},
		{"低于下限拦截", "1.2.0", "1.1.9", 426, "必须升到 426 才能触发强制升级"},
		{"无法解析时放行", "1.2.0", "dev-build", 200, "解析失败宁可不拦，避免误伤"},
		{"预发布版按主体比较", "1.2.0", "1.2.0-rc1", 200, "1.2.0-rc1 主体等于 1.2.0，应放行"},
	}
	for _, testCase := range cases {
		router := newGateRouter(testCase.minVersion)
		request := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
		if testCase.header != "" {
			request.Header.Set(DesktopVersionHeader, testCase.header)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != testCase.wantStatus {
			t.Fatalf("%s：status=%d want=%d（%s）", testCase.name, recorder.Code, testCase.wantStatus, testCase.comment)
		}
	}
	SetDesktopMinimumVersion("")
}

func TestDesktopVersionGateReturnsMinimumVersionHeader(t *testing.T) {
	router := newGateRouter("2.0.0")
	request := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	request.Header.Set(DesktopVersionHeader, "1.0.0")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusUpgradeRequired {
		t.Fatalf("status=%d want=426", recorder.Code)
	}
	// 客户端要靠这个头展示「需升级到 x.y.z」，缺了就只能给出无信息的提示。
	if got := recorder.Header().Get(DesktopMinimumVersionHeader); got != "2.0.0" {
		t.Fatalf("min version header=%q want=2.0.0", got)
	}
	SetDesktopMinimumVersion("")
}
