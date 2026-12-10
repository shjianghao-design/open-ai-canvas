package app

import "testing"

// TestPortraitReferenceCapacity 锁住目录投影的解码口径。
//
// 目录下发的 capabilityConfig 经过 json.Marshal/map[string]any，
// 数字一律变成 float64；缺失键为 nil，类型不符为别的类型。三种都必须判成 0，
// 否则 portraitRenderModel 会把不支持参考图的模型当成可用，
// 最终在 CreateTask 里退化成 model_capability_not_supported。
func TestPortraitReferenceCapacity(t *testing.T) {
	cases := []struct {
		name   string
		config map[string]any
		want   int
	}{
		{"nil config", nil, 0},
		{"no image block", map[string]any{"video": map[string]any{}}, 0},
		{"no references block", map[string]any{"image": map[string]any{}}, 0},
		{"references without maxImages", map[string]any{"image": map[string]any{"references": map[string]any{}}}, 0},
		{"maxImages zero", map[string]any{"image": map[string]any{"references": map[string]any{"maxImages": float64(0)}}}, 0},
		{"maxImages float64", map[string]any{"image": map[string]any{"references": map[string]any{"maxImages": float64(10)}}}, 10},
		{"maxImages int", map[string]any{"image": map[string]any{"references": map[string]any{"maxImages": 3}}}, 3},
		{"maxImages wrong type", map[string]any{"image": map[string]any{"references": map[string]any{"maxImages": "10"}}}, 0},
	}
	for _, tc := range cases {
		if got := portraitReferenceCapacity(tc.config); got != tc.want {
			t.Errorf("%s: portraitReferenceCapacity() = %d, want %d", tc.name, got, tc.want)
		}
	}
}
