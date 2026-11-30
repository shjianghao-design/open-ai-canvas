package hostupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 回滚顺序必须先是「还原数据库」，再「切回旧镜像」。
//
// schema 单向升级：迁移跑完后旧程序会因为「数据库结构版本高于程序支持版本」
// 拒绝启动。因此配置切换和数据库还原必须同时成立。早先的顺序是先换
// .env/compose、再 restoreDatabase，一旦还原失败就停在「旧镜像 + 新 schema」，
// 站点从「单个容器没起来」直接变成「整体不可用」。
func TestRollbackRestoresDatabaseBeforeSwitchingImages(t *testing.T) {
	m := rollbackManager(t, false)
	m.runRollback("v1.8.7.2-mc-r1", lastBackupOrFail(t, m), true)

	if containsFailure(m, "还原数据库失败") {
		t.Fatalf("数据库还原本应成功：%s", m.state.Operation.RollbackError)
	}
	// 还原成功后应切回旧配置并报告已回退
	if m.state.Operation.Phase != PhaseRolledBack {
		t.Fatalf("phase=%s want rolled_back（rollbackErr=%s）", m.state.Operation.Phase, m.state.Operation.RollbackError)
	}
	env, err := os.ReadFile(m.envPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(env), "1.8.7.2-mc-r1") {
		t.Fatalf(".env 未切回旧版本：\n%s", env)
	}
}

// 数据库还原失败时，绝不能把配置切回旧镜像 —— 那会让旧程序连不上新库，
// 站点彻底起不来。此时应保留新版本镜像继续跑。
func TestRollbackKeepsNewImagesWhenDatabaseRestoreFails(t *testing.T) {
	m := rollbackManager(t, true)
	m.runRollback("v1.8.7.2-mc-r1", lastBackupOrFail(t, m), true)

	env, err := os.ReadFile(m.envPath())
	if err != nil {
		t.Fatal(err)
	}
	// .env 必须仍是新版本（r2），不能被 previous.env 覆盖成 r1
	if !strings.Contains(string(env), "1.8.7.2-mc-r2") {
		t.Fatalf("数据库还原失败却切回了旧镜像，站点将无法启动：\n%s", env)
	}
	if m.state.Operation.Phase != PhaseManualIntervention {
		t.Fatalf("phase=%s want manual_intervention", m.state.Operation.Phase)
	}
	if !strings.Contains(m.state.Operation.RollbackError, "还原数据库失败") {
		t.Fatalf("回滚错误未记录数据库失败原因：%s", m.state.Operation.RollbackError)
	}
}

// LastBackupOrFail 便于测试里安全取备份指针。
func lastBackupOrFail(t *testing.T, m *Manager) Backup {
	t.Helper()
	if m.state.LastBackup == nil {
		t.Fatal("state.LastBackup 为空")
	}
	return *m.state.LastBackup
}

func containsFailure(m *Manager, text string) bool {
	return strings.Contains(m.state.Operation.RollbackError, text)
}

// rollbackManager 准备一个能完整跑完 runRollback 的现场：
// 旧 compose/env 就位、备份可校验、compose 调用全部打桩。
// restoreFails 控制数据库还原是否失败。
func rollbackManager(t *testing.T, restoreFails bool) *Manager {
	t.Helper()
	m := sourceManager(t)
	m.config.StepTimeout = 30
	m.config.StableWindow = 0
	m.config.HealthURL = "http://127.0.0.1:1/api/health/ready"
	m.config.DatabaseService = "container:pg-ext"

	// 当前 .env 是新版本，previous.env 是旧版本
	writeFile(t, m.envPath(), "CANVAS_IMAGE_TAG=1.8.7.2-mc-r2\nCANVAS_BACKEND_IMAGE=ghcr.io/x/backend:1.8.7.2-mc-r2\n")
	writeFile(t, m.previousEnvPath(), "CANVAS_IMAGE_TAG=1.8.7.2-mc-r1\nCANVAS_BACKEND_IMAGE=ghcr.io/x/backend:1.8.7.2-mc-r1\n")
	writeFile(t, m.previousComposePath(), "services: {}\n")

	backup := rollbackTestBackup(t, m, "v1.8.7.2-mc-r1")
	m.state.LastBackup = &backup

	// 健康检查固定通过，让 rollback 能走到成功分支
	m.httpClient.Transport = sourceTransport(func(*http.Request) (*http.Response, error) {
		return sourceResponse(200, healthPayloadFor("v1.8.7.2-mc-r1")), nil
	})

	m.runner = &stdinSourceRunner{onRun: func(_ context.Context, _ string, args, _ []string, _ io.Writer, stderr io.Writer) error {
		joined := strings.Join(args, " ")
		if restoreFails && strings.Contains(joined, "pg_restore") {
			_, _ = io.WriteString(stderr, "pg_restore: error: could not execute query")
			return errors.New("pg_restore failed")
		}
		return nil
	}}
	return m
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func rollbackTestBackup(t *testing.T, m *Manager, version string) Backup {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for name, body := range map[string][]byte{
		"metadata.json":    []byte(`{"format":1}`),
		"database.dump":    []byte("PGDMP-dump"),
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
	dir := m.config.BackupDir
	if dir == "" {
		dir = filepath.Join(m.config.StateDir, "backups")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "backup-rollback-test.zip")
	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(buffer.Bytes())
	sum := "sha256:" + hex.EncodeToString(digest[:])
	return Backup{ID: "backup-rollback-test", Path: path, Checksum: sum, Size: int64(buffer.Len()), Version: version}
}
