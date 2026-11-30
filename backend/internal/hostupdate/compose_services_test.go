package hostupdate

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestNormalizeComposeServicesDefaultsWhenEmpty(t *testing.T) {
	got := normalizeComposeServices(nil)
	if len(got) != 3 || got[0] != "backend" || got[1] != "web" || got[2] != "yingce-agent" {
		t.Fatalf("unexpected default services: %v", got)
	}
	empty := normalizeComposeServices([]string{"", "   "})
	if len(empty) != 3 {
		t.Fatalf("blank entries must fall back to defaults: %v", empty)
	}
}

func TestNormalizeComposeServicesDeduplicatesAndTrims(t *testing.T) {
	got := normalizeComposeServices([]string{" backend ", "web", "backend", "", "web"})
	if len(got) != 2 || got[0] != "backend" || got[1] != "web" {
		t.Fatalf("unexpected normalized services: %v", got)
	}
}

func TestComposeServiceArgsHonorsConfiguredSubset(t *testing.T) {
	m := &Manager{config: Config{ComposeServices: []string{"backend", "web"}}}
	args := m.composeServiceArgs()
	if strings.Join(args, " ") != "backend web" {
		t.Fatalf("unexpected pull args: %v", args)
	}
}

func TestComposeServiceArgsKeepsPreferredOrder(t *testing.T) {
	m := &Manager{config: Config{ComposeServices: []string{"backend", "web", "yingce-agent"}}}
	stop := m.composeServiceArgs("web", "backend", "yingce-agent")
	if strings.Join(stop, " ") != "web backend yingce-agent" {
		t.Fatalf("unexpected stop order: %v", stop)
	}
	start := m.composeServiceArgs("backend", "yingce-agent", "web")
	if strings.Join(start, " ") != "backend yingce-agent web" {
		t.Fatalf("unexpected start order: %v", start)
	}
}

func TestComposeServiceArgsSkipsUnmanagedServices(t *testing.T) {
	// 多商户栈没有 yingce-agent 服务，请求里带上它会让 docker compose 直接报错。
	m := &Manager{config: Config{ComposeServices: []string{"backend", "web"}}}
	args := m.composeServiceArgs("web", "backend", "yingce-agent")
	if strings.Join(args, " ") != "web backend" {
		t.Fatalf("unmanaged service leaked into args: %v", args)
	}
}

func TestVerifyImagesSkipsUnmanagedAgent(t *testing.T) {
	m := &Manager{config: Config{ComposeServices: []string{"backend", "web"}}}
	m.runner = sourceRunner(func(_ context.Context, _ string, args, _ []string, stdout, _ io.Writer) error {
		if len(args) > 1 && args[1] == "inspect" {
			image := args[2]
			repository := strings.Split(image, ":")[0]
			_, _ = stdout.Write([]byte(`["` + repository + `@sha256:` + strings.Repeat("a", 64) + `"]`))
		}
		return nil
	})
	verified, err := m.verifyImages(deploymentImages{
		backend: "ghcr.io/owner/prefix-backend:1.0.0",
		web:     "ghcr.io/owner/prefix-web:1.0.0",
		agent:   "ghcr.io/owner/prefix-yingce-agent:1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if verified.backend == "" || verified.web == "" {
		t.Fatalf("backend/web digests missing: %+v", verified)
	}
	if verified.agent != "" {
		t.Fatalf("unmanaged agent digest must stay empty: %+v", verified)
	}
}
