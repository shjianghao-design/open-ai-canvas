package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"yingce/backend/internal/protocol"
)

// asyncgwTestAdapter 加载自定义 topapis-asyncgw-image 插件（生产 DB plugin_registry 同款）。
func asyncgwTestAdapter(t *testing.T) protocol.Adapter {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "plugin-packages", "topapis-asyncgw-image.yingce-plugin"))
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := protocol.ParsePluginPackage(data)
	if err != nil {
		t.Fatal(err)
	}
	adapters, err := protocol.LoadInstalledProviders(pkg.ManifestRaw, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range adapters {
		if a.Metadata().ID == "topapis-asyncgw-image" {
			return a
		}
	}
	t.Fatal("topapis-asyncgw-image provider missing")
	return nil
}

// gptImage25SunburstCapability 是 CHANNEL_000025/MODEL_001012 的能力配置。
// 2026-12-01 修复：size 增加 defaultTier="1k"（与报价路径隐式选择的档位一致），
// parameter 同步改为 aspect_ratio 以反映真实的混合取值形态。
func gptImage25SunburstCapability(t *testing.T, sizeParameter string, defaultTier string) *ModelCapabilityConfig {
	t.Helper()
	tierClause := ""
	if defaultTier != "" {
		tierClause = `,"defaultTier":"` + defaultTier + `"`
	}
	raw := `{"version":1,"image":{"parameters":null,"references":{"promptMaxChars":32000,"maxImages":16,"maxImageBytes":31457280,"maskSupported":true},"size":{"parameter":"` + sizeParameter + `","values":["auto","1:1","3:2","2:3","4:3","3:4","16:9","21:9","9:16","1024x1024","1360x1024","1024x1360","1536x1024","1024x1536","1024x1280","1280x1024","2048x878","1824x1024","1024x1824","2048x2048","2304x1728","1728x2304","2496x1664","1664x2496","1792x2240","2240x1792","3136x1344","2752x1536","1536x2752","2880x2880","3264x2448","2448x3264","3504x2336","2336x3504","2560x3200","3200x2560","3808x1632","3840x2160","2160x3840"],"default":"1:1","allowCustom":true` + tierClause + `,"presets":[{"tier":"1k","ratio":"1:1","size":"1024x1024","width":1024,"height":1024},{"tier":"1k","ratio":"3:2","size":"1536x1024","width":1536,"height":1024},{"tier":"1k","ratio":"2:3","size":"1024x1536","width":1024,"height":1536},{"tier":"1k","ratio":"4:3","size":"1360x1024","width":1360,"height":1024},{"tier":"1k","ratio":"3:4","size":"1024x1360","width":1024,"height":1360},{"tier":"1k","ratio":"16:9","size":"1824x1024","width":1824,"height":1024},{"tier":"1k","ratio":"21:9","size":"2048x878","width":2048,"height":878},{"tier":"1k","ratio":"9:16","size":"1024x1824","width":1024,"height":1824},{"tier":"2k","ratio":"1:1","size":"2048x2048","width":2048,"height":2048},{"tier":"2k","ratio":"3:2","size":"2496x1664","width":2496,"height":1664},{"tier":"2k","ratio":"2:3","size":"1664x2496","width":1664,"height":2496},{"tier":"2k","ratio":"4:3","size":"2304x1728","width":2304,"height":1728},{"tier":"2k","ratio":"3:4","size":"1728x2304","width":1728,"height":2304},{"tier":"2k","ratio":"16:9","size":"2752x1536","width":2752,"height":1536},{"tier":"2k","ratio":"21:9","size":"3136x1344","width":3136,"height":1344},{"tier":"2k","ratio":"9:16","size":"1536x2752","width":1536,"height":2752},{"tier":"4k","ratio":"1:1","size":"2880x2880","width":2880,"height":2880},{"tier":"4k","ratio":"3:2","size":"3504x2336","width":3504,"height":2336},{"tier":"4k","ratio":"2:3","size":"2336x3504","width":2336,"height":3504},{"tier":"4k","ratio":"4:3","size":"3264x2448","width":3264,"height":2448},{"tier":"4k","ratio":"3:4","size":"2448x3264","width":2448,"height":3264},{"tier":"4k","ratio":"16:9","size":"3840x2160","width":3840,"height":2160},{"tier":"4k","ratio":"21:9","size":"3808x1632","width":3808,"height":1632},{"tier":"4k","ratio":"9:16","size":"2160x3840","width":2160,"height":3840}]},"resolution":{"supported":false,"values":[],"default":"auto"},"quality":{"supported":true,"values":["auto","low","medium","high"],"default":"auto"},"transparentBackground":{"supported":true,"default":false},"responseFormat":{"supported":true},"outputFormat":{"supported":true},"maxOutputs":15}}`
	var config ModelCapabilityConfig
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatal(err)
	}
	return &config
}

// 复现线上 400「当前比例与分辨率缺少明确的像素尺寸映射」：size.parameter=size 时，
// 通用参数导入给 size 字段 encoding=pixels，而 projectImageParameters 因 values
// 混入比例把 Size.Parameter 降级为 aspect_ratio，多档位 preset 又没有档位选择器，
// activeImageSizePresets 返回 nil，比例 1:1 无法换算成像素，准入直接报错。
func TestAsyncgwImageRatioSubmissionMatchesProductionIncident(t *testing.T) {
	a := asyncgwTestAdapter(t)
	registry, err := protocol.NewRegistry(a)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := NormalizeModelCapabilityConfigForModel("image", "topapis-asyncgw-image", "gpt-image-2.5-sunburst", gptImage25SunburstCapability(t, "size", ""), registry)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Image.Parameters == nil {
		t.Fatal("expected imported image parameters")
	}
	config := providerConfig{Size: "1:1", Quality: "auto", ImageResolution: "auto"}
	err = applyImageParameterValues(&config, legacy.Image)
	if err == nil || err.Error() != "当前比例与分辨率缺少明确的像素尺寸映射" {
		t.Fatalf("legacy config did not reproduce the production error, got: %v", err)
	}
}

// 修复后的配置（size.defaultTier="1k"）必须放行比例提交：默认档位补齐换算表，
// 比例按 1k 档换算成像素（与报价 6.4 积分、价格档 {"size":"1024x1024"} 一致）。
func TestAsyncgwImageRatioSubmissionAfterParameterFix(t *testing.T) {
	a := asyncgwTestAdapter(t)
	registry, err := protocol.NewRegistry(a)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := NormalizeModelCapabilityConfigForModel("image", "topapis-asyncgw-image", "gpt-image-2.5-sunburst", gptImage25SunburstCapability(t, "aspect_ratio", "1k"), registry)
	if err != nil {
		t.Fatal(err)
	}
	if fixed.Image.Parameters == nil {
		t.Fatal("expected imported image parameters")
	}

	ratioConfig := providerConfig{Size: "1:1", Quality: "auto", ImageResolution: "auto"}
	if err := applyImageParameterValues(&ratioConfig, fixed.Image); err != nil {
		t.Fatalf("ratio submission must pass after the fix: %v", err)
	}
	if ratioConfig.Size != "1024x1024" {
		t.Fatalf("ratio submission should resolve to the default-tier pixels, got %q", ratioConfig.Size)
	}
	if ratioConfig.ImageParameters["size"] != "1024x1024" {
		t.Fatalf("outbound size parameter = %#v, want the default-tier pixels", ratioConfig.ImageParameters["size"])
	}

	pixelConfig := providerConfig{Size: "1024x1024", Quality: "auto"}
	if err := applyImageParameterValues(&pixelConfig, fixed.Image); err != nil {
		t.Fatalf("pixel submission must still pass: %v", err)
	}
	if pixelConfig.Size != "1024x1024" {
		t.Fatalf("pixel submission should be preserved, got %q", pixelConfig.Size)
	}

	if _, err := resolveImageParameterValues(fixed.Image.Parameters, map[string]any{"size": "1024x1024", "quality": "auto"}); err != nil {
		t.Fatalf("parameter resolution rejected the pixel preset: %v", err)
	}
}
