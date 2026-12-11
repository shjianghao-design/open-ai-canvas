package app

import (
	"testing"

	"yingce/backend/internal/model"
)

// 历史写入路径曾把 CDN 域名当源站存进资源快照与存储位置记录，导致每次读取
// 都向分发域名签名请求（实测同一对象 4.4s vs MinIO 直连 6ms）。这组用例锁定
// 「分发域名绝不作为源站」这一不变量。
func TestEndpointIsDeliveryHostDetectsSnapshotPollution(t *testing.T) {
	setting := ossSettingValue{CDNBaseURL: "https://cdn.topapis.cn"}
	for _, test := range []struct {
		name     string
		endpoint string
		setting  ossSettingValue
		want     bool
	}{
		{name: "cdn as endpoint", endpoint: "https://cdn.topapis.cn", setting: setting, want: true},
		{name: "cdn with trailing slash", endpoint: "https://cdn.topapis.cn/", setting: setting, want: true},
		{name: "case insensitive", endpoint: "https://CDN.topapis.cn", setting: setting, want: true},
		{name: "real origin", endpoint: "http://10.10.10.11:9000", setting: setting, want: false},
		{name: "other delivery host", endpoint: "https://img.creart.topapis.cn", setting: setting, want: false},
		{name: "empty endpoint", endpoint: "", setting: setting, want: false},
		{name: "no cdn configured", endpoint: "https://cdn.topapis.cn", setting: ossSettingValue{}, want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := endpointIsDeliveryHost(test.endpoint, test.setting); got != test.want {
				t.Fatalf("endpointIsDeliveryHost(%q) = %v, want %v", test.endpoint, got, test.want)
			}
		})
	}
}

// 快照被污染时仍必须认出「同一个存储位置」，否则会丢失该位置的 CDN 分发配置，
// 让历史资源全部退回源站代理。
func TestResourceStorageMatchesIgnoresPollutedEndpoint(t *testing.T) {
	setting := ossSettingValue{
		Provider: "s3", Endpoint: "http://10.10.10.11:9000", Bucket: "open-ai-canvas",
		CDNBaseURL: "https://cdn.topapis.cn",
	}
	polluted := &model.Resource{
		Provider: "s3", Endpoint: "https://cdn.topapis.cn", Bucket: "open-ai-canvas",
	}
	if !resourceStorageMatches(setting, polluted) {
		t.Fatal("polluted endpoint snapshot must still match its own storage location")
	}
	other := &model.Resource{Provider: "s3", Endpoint: "http://10.10.10.11:9000", Bucket: "other-bucket"}
	if resourceStorageMatches(setting, other) {
		t.Fatal("different bucket must not match")
	}
}

func TestResourceSourceEndpointFallsBackForDeliveryHost(t *testing.T) {
	setting := ossSettingValue{CDNBaseURL: "https://cdn.topapis.cn"}
	if got := resourceSourceEndpoint("https://cdn.topapis.cn", setting); got != "" {
		t.Fatalf("delivery host must collapse to empty origin, got %q", got)
	}
	if got := resourceSourceEndpoint("https://old-origin.example.com", setting); got != "https://old-origin.example.com" {
		t.Fatalf("genuine origin must be preserved, got %q", got)
	}
}
