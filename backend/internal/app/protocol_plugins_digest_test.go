package app

import (
	"encoding/json"
	"testing"
	"time"

	"yingce/backend/internal/protocol"
)

// 升级到新镜像后，官方内置包的摘要会变。数据卷里的旧记录若与新包同版本
// 但摘要不同，retainRequestPackage 会报错。此前该错误直接上抛，导致
// bootstrapBuiltInPlugins 失败、后端启动即退出、站点不可用。
// 启动路径必须把它降级为告警并重建历史。
func TestRetainRequestPackageRejectsSameVersionDifferentDigest(t *testing.T) {
	previous := protocol.Manifest{}
	previous.Metadata.ID = "novita-video"
	previous.Metadata.Version = "2.0.0"
	previous.Contributes.Providers = []protocol.ManifestProvider{{ID: "novita"}}
	raw, err := json.Marshal(previous)
	if err != nil {
		t.Fatal(err)
	}
	record := pluginRegistryRecord{
		ID:            "novita-video",
		Raw:           raw,
		PackagePath:   "old.yingce-plugin",
		PackageSHA256: "19f476f6",
		InstalledAt:   time.Now().UTC(),
	}
	next := previous
	if _, err := retainRequestPackage(record, next, "6209885f"); err == nil {
		t.Fatal("same version with different digest must be reported")
	}
}

// 版本号变化时应当把旧版本压进历史，而不是报错。
func TestRetainRequestPackageArchivesBumpedVersion(t *testing.T) {
	previous := protocol.Manifest{}
	previous.Metadata.ID = "novita-video"
	previous.Metadata.Version = "1.9.0"
	previous.Contributes.Providers = []protocol.ManifestProvider{{ID: "novita"}}
	raw, err := json.Marshal(previous)
	if err != nil {
		t.Fatal(err)
	}
	record := pluginRegistryRecord{
		ID:            "novita-video",
		Raw:           raw,
		PackagePath:   "old.yingce-plugin",
		PackageSHA256: "aaa",
	}
	next := previous
	next.Metadata.Version = "2.0.0"
	history, err := retainRequestPackage(record, next, "bbb")
	if err != nil {
		t.Fatalf("bumped version must not fail: %v", err)
	}
	if len(history) != 1 || history[0].Version != "1.9.0" || history[0].SHA256 != "aaa" {
		t.Fatalf("history=%+v, want previous 1.9.0 archived", history)
	}
}

// 没有包路径的新记录（首次登记）必须直接放行，不能因为空字段报错。
func TestRetainRequestPackageAllowsFirstRegistration(t *testing.T) {
	manifest := protocol.Manifest{}
	manifest.Metadata.ID = "novita-video"
	manifest.Metadata.Version = "2.0.0"
	history, err := retainRequestPackage(pluginRegistryRecord{ID: "novita-video"}, manifest, "abc")
	if err != nil {
		t.Fatalf("first registration must not fail: %v", err)
	}
	if len(history) != 0 {
		t.Fatalf("history=%+v, want empty", history)
	}
}
