package hostupdate

import "testing"

// 镜像名前缀必须从 repository 的仓库名推导，与 CI 的 image_prefix 同规则。
//
// 这是双栈隔离的关键：主栈与多商户栈共用一个 GitHub owner，如果镜像名只取 owner，
// 两条产品线会推到同一个 GHCR 包互相覆盖。Host Updater 按版本号选镜像，
// 拉到另一条产品线的镜像会因 schema 门禁拒绝启动且无法自愈。
func TestImagePrefixFromRepository(t *testing.T) {
	tests := []struct {
		repository string
		want       string
	}{
		// 主栈：仓库名就是 open-ai-canvas，镜像名保持 open-ai-canvas-backend 不变。
		{"shjianghao-design/open-ai-canvas", "open-ai-canvas"},
		// 多商户栈：仓库名 duozuhu，镜像名 duozuhu-backend，与主栈彻底隔离。
		{"shjianghao-design/duozuhu", "duozuhu"},
		// GitHub 仓库名大小写不敏感，镜像路径必须小写。
		{"Shjianghao-Design/DuoZuHu", "duozuhu"},
		// 配置不完整时退回默认产品名，保持旧行为可用（不 panic）。
		{"shjianghao-design", "open-ai-canvas"},
		{"", "open-ai-canvas"},
	}
	for _, test := range tests {
		if got := imagePrefixFromRepository(test.repository); got != test.want {
			t.Errorf("imagePrefixFromRepository(%q) = %q, want %q", test.repository, got, test.want)
		}
	}
}

// 三条镜像引用必须同时跟随仓库名变化，漏掉任何一条都会让 updater 拉到不存在的包。
func TestImmutableImageRefsFollowsRepository(t *testing.T) {
	tests := []struct {
		repository string
		version    string
		backend    string
		web        string
		agent      string
	}{
		{
			repository: "shjianghao-design/open-ai-canvas",
			version:    "v1.7.2-topapis-r6",
			backend:    "ghcr.io/shjianghao-design/open-ai-canvas-backend:1.7.2-topapis-r6",
			web:        "ghcr.io/shjianghao-design/open-ai-canvas-web:1.7.2-topapis-r6",
			agent:      "ghcr.io/shjianghao-design/open-ai-canvas-yingce-agent:1.7.2-topapis-r6",
		},
		{
			repository: "shjianghao-design/duozuhu",
			version:    "v1.7.2-mc-r1",
			backend:    "ghcr.io/shjianghao-design/duozuhu-backend:1.7.2-mc-r1",
			web:        "ghcr.io/shjianghao-design/duozuhu-web:1.7.2-mc-r1",
			agent:      "ghcr.io/shjianghao-design/duozuhu-yingce-agent:1.7.2-mc-r1",
		},
	}
	for _, test := range tests {
		images := immutableImageRefs(test.repository, test.version)
		if images.backend != test.backend {
			t.Errorf("%s backend = %q, want %q", test.repository, images.backend, test.backend)
		}
		if images.web != test.web {
			t.Errorf("%s web = %q, want %q", test.repository, images.web, test.web)
		}
		if images.agent != test.agent {
			t.Errorf("%s agent = %q, want %q", test.repository, images.agent, test.agent)
		}
	}
}

// 两条产品线的镜像引用不能有任何交集，否则会互相覆盖。
func TestImageRefsDoNotCollideAcrossProducts(t *testing.T) {
	main := immutableImageRefs("shjianghao-design/open-ai-canvas", "v1.7.2")
	multi := immutableImageRefs("shjianghao-design/duozuhu", "v1.7.2")
	for _, pair := range [][2]string{
		{main.backend, multi.backend},
		{main.web, multi.web},
		{main.agent, multi.agent},
	} {
		if pair[0] == pair[1] {
			t.Fatalf("两条产品线镜像引用相同：%q", pair[0])
		}
	}
}
