package hostupdate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

// 多商户栈的 PostgreSQL 与主栈共用一个实例，compose 里没有 postgres 服务。
// 留空走 compose exec 会报 service "postgres" is not running，
// 因此必须支持 container:<name> 直接 docker exec。
func TestDumpDatabaseUsesExternalContainer(t *testing.T) {
	m := &Manager{config: Config{
		DatabaseService: "container:open-ai-canvas-postgres-1",
		StepTimeout:     30,
	}}
	var gotName string
	var gotArgs []string
	m.runner = sourceRunner(func(_ context.Context, name string, args, _ []string, _ io.Writer, _ io.Writer) error {
		gotName, gotArgs = name, args
		return nil
	})
	var out bytes.Buffer
	if err := m.dumpDatabase("v2.0.0", &out, "open_ai_canvas", "open_ai_canvas_mc"); err != nil {
		t.Fatal(err)
	}
	if gotName != "docker" {
		t.Fatalf("runner=%q, want docker", gotName)
	}
	joined := strings.Join(gotArgs, " ")
	want := "exec -i open-ai-canvas-postgres-1 pg_dump -U open_ai_canvas -d open_ai_canvas_mc -Fc"
	if joined != want {
		t.Fatalf("args=%q, want %q", joined, want)
	}
}

func TestDumpDatabaseFallsBackToComposeService(t *testing.T) {
	m := sourceManager(t)
	m.config.StepTimeout = 30
	var gotArgs []string
	m.runner = sourceRunner(func(_ context.Context, name string, args, _ []string, _ io.Writer, _ io.Writer) error {
		if name != "docker" {
			t.Fatalf("runner=%q, want docker", name)
		}
		gotArgs = args
		return nil
	})
	var out bytes.Buffer
	if err := m.dumpDatabase("v2.0.0", &out, "open_ai_canvas", "open_ai_canvas"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "exec -T postgres pg_dump") {
		t.Fatalf("args=%q, want compose exec postgres", joined)
	}
}

func TestDumpDatabaseHonoursCustomComposeService(t *testing.T) {
	m := sourceManager(t)
	m.config.StepTimeout = 30
	m.config.DatabaseService = "db"
	var gotArgs []string
	m.runner = sourceRunner(func(_ context.Context, _ string, args, _ []string, _ io.Writer, _ io.Writer) error {
		gotArgs = args
		return nil
	})
	var out bytes.Buffer
	if err := m.dumpDatabase("v2.0.0", &out, "u", "d"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(gotArgs, " "), "exec -T db pg_dump") {
		t.Fatalf("args=%v, want custom service db", gotArgs)
	}
}

func TestDumpDatabaseRejectsEmptyContainer(t *testing.T) {
	m := &Manager{config: Config{DatabaseService: "container:", StepTimeout: 30}}
	m.runner = sourceRunner(func(context.Context, string, []string, []string, io.Writer, io.Writer) error {
		t.Fatal("runner must not be called")
		return nil
	})
	var out bytes.Buffer
	if err := m.dumpDatabase("v2.0.0", &out, "u", "d"); err == nil {
		t.Fatal("empty container name accepted")
	}
}

func TestDumpDatabaseSurfacesExecError(t *testing.T) {
	m := &Manager{config: Config{DatabaseService: "container:pg", StepTimeout: 30}}
	m.runner = sourceRunner(func(_ context.Context, _ string, _ []string, _ []string, _ io.Writer, stderr io.Writer) error {
		_, _ = io.WriteString(stderr, "container not found")
		return errors.New("exit 1")
	})
	var out bytes.Buffer
	err := m.dumpDatabase("v2.0.0", &out, "u", "d")
	if err == nil || !strings.Contains(err.Error(), "container not found") {
		t.Fatalf("err=%v, want stderr detail", err)
	}
}
