package hostupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 回滚必须能恢复栈外数据库。
//
// 多商户栈的 PostgreSQL 与主栈共用同一实例，compose 里没有 postgres 服务。
// 早先只有 dumpDatabase 认 "container:" 形态，restoreDatabase 仍硬编码
// compose exec postgres，于是每次升级失败后的自动回滚都在恢复数据库时
// 报 service "postgres" is not running，最终落到 manual_intervention，
// 把环境留在「旧镜像 + 新 schema」的不可用组合上。
func TestRestoreDatabaseUsesExternalContainer(t *testing.T) {
	m := sourceManager(t)
	m.config.StepTimeout = 30
	m.config.DatabaseService = "container:open-ai-canvas-postgres-1"

	backup := writeTestBackup(t, m, "v1.0.0")

	var gotArgs []string
	var gotName string
	rec := &stdinSourceRunner{onRun: func(_ context.Context, name string, args, _ []string, _ io.Writer, _ io.Writer) error {
		gotName, gotArgs = name, args
		return nil
	}}
	m.runner = rec
	if err := m.restoreDatabase(backup); err != nil {
		t.Fatalf("restoreDatabase：%v", err)
	}
	if gotName != "docker" {
		t.Fatalf("runner=%q, want docker", gotName)
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.HasPrefix(joined, "exec -i open-ai-canvas-postgres-1 pg_restore ") {
		t.Fatalf("args=%q, want docker exec pg_restore into external container", joined)
	}
	// 栈外容器上不能再出现 compose 子命令与 postgres 服务名
	if strings.Contains(joined, "compose") || strings.Contains(joined, "exec -T postgres") {
		t.Fatalf("args=%q, restore still routes through compose postgres service", joined)
	}
}

// 恢复不能再用 dropdb/createdb：共用实例上 DROP DATABASE 的副作用过大，
// 且会把属主与扩展配置一并丢掉。必须改成库内 --clean --if-exists。
func TestRestoreDatabaseAvoidsDropDatabase(t *testing.T) {
	m := sourceManager(t)
	m.config.StepTimeout = 30
	m.config.DatabaseService = "container:pg-ext"
	backup := writeTestBackup(t, m, "v1.0.0")

	var calls []string
	rec := &stdinSourceRunner{onRun: func(_ context.Context, _ string, args, _ []string, _ io.Writer, _ io.Writer) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}}
	m.runner = rec
	if err := m.restoreDatabase(backup); err != nil {
		t.Fatalf("restoreDatabase：%v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("调用 %d 次，期望 1 次（仅 pg_restore）: %v", len(calls), calls)
	}
	for _, call := range calls {
		if strings.Contains(call, "dropdb") || strings.Contains(call, "createdb") {
			t.Fatalf("restore 仍包含破坏性 dropdb/createdb：%q", call)
		}
	}
	if !strings.Contains(calls[0], "--clean") || !strings.Contains(calls[0], "--if-exists") {
		t.Fatalf("pg_restore 缺少 --clean --if-exists：%q", calls[0])
	}
}

func TestRestoreDatabaseFallsBackToComposeService(t *testing.T) {
	m := sourceManager(t)
	m.config.StepTimeout = 30
	backup := writeTestBackup(t, m, "v1.0.0")

	var gotArgs []string
	rec := &stdinSourceRunner{onRun: func(_ context.Context, _ string, args, _ []string, _ io.Writer, _ io.Writer) error {
		gotArgs = args
		return nil
	}}
	m.runner = rec
	if err := m.restoreDatabase(backup); err != nil {
		t.Fatalf("restoreDatabase：%v", err)
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "exec -T postgres pg_restore") {
		t.Fatalf("args=%q, want compose exec postgres pg_restore", joined)
	}
}

// writeTestBackup 生成一个通过 verifyZipBackup 校验的最小备份包。
func writeTestBackup(t *testing.T, m *Manager, version string) Backup {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for name, body := range map[string][]byte{
		"metadata.json":    []byte(`{"format":1}`),
		"database.dump":    []byte("PGDMP-test-dump"),
		"backend-data.tar": []byte("tar"),
	} {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.config.StateDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "backup-test.zip")
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buffer.Bytes())
	return Backup{
		ID:       "backup-test",
		Path:     path,
		Checksum: "sha256:" + hex.EncodeToString(sum[:]),
		Size:     int64(buffer.Len()),
		Version:  version,
	}
}

// stdinSourceRunner 同时实现 commandRunner 与 stdinRunner，
// 让 pg_restore 的输入路径可以在测试里被完整观测。
type stdinSourceRunner struct {
	onRun      func(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error
	onRunInput func(ctx context.Context, name string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error
	inputBytes []byte
}

func (r *stdinSourceRunner) Run(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error {
	if r.onRun == nil {
		return nil
	}
	return r.onRun(ctx, name, args, env, stdout, stderr)
}

func (r *stdinSourceRunner) RunWithInput(ctx context.Context, name string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if stdin != nil {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		r.inputBytes = data
	}
	if r.onRunInput == nil {
		return r.Run(ctx, name, args, env, stdout, stderr)
	}
	return r.onRunInput(ctx, name, args, env, stdin, stdout, stderr)
}
