package app

import (
	"testing"

	"yingce/backend/internal/storage"
)

// 回归背景（2026-11-17 生产事故）：对象存储源站配置为内网 HTTP
// （http://10.10.10.11:9000）时，直传 init 仍会签发预签名 PUT 地址，
// 浏览器在 https 页面里按混合内容策略直接拦截，上传必然失败，
// 并在库里留下 pending 资源堵住同幂等键的后续上传。
// 因此浏览器直传只允许公网 HTTPS 源站，其余情况必须走服务端分片代理。
func TestBrowserDirectUploadUnavailableForPrivateOrInsecureOrigin(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		provider string
	}{
		{name: "内网HTTP源站", endpoint: "http://10.10.10.11:9000", provider: "s3"},
		{name: "公网HTTP源站", endpoint: "http://cdn.topapis.cn", provider: "s3"},
		{name: "回环HTTPS源站", endpoint: "https://127.0.0.1:9000", provider: "s3"},
		{name: "未配置源站", endpoint: "", provider: "s3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setting := storage.Settings{Provider: tc.provider, Endpoint: tc.endpoint, Bucket: "open-ai-canvas"}
			if browserDirectUploadAvailable(setting) {
				t.Fatalf("endpoint=%q 不应允许浏览器直传", tc.endpoint)
			}
		})
	}
}
