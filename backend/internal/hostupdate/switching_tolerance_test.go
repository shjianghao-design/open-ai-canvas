package hostupdate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// docker compose up --wait 会因为任意一个容器不健康整体失败，
// 但「后端已经跑起来、迁移已成功，只有静态站容器没起来」
// 和「后端完全起不来」是两码事。
//
// 前者若走整库回滚，会把已经升到新 schema 的库配回旧镜像，
// 旧程序拒绝连接新库，可自动恢复的单容器故障立刻变成
// 「站点整体不可用 + manual_intervention」。所以迁移完成后的回滚
// 只应在后端本身不可用时触发。
func TestTolerateSwitchingWaitFailureWhenBackendHealthy(t *testing.T) {
	m := switchingManager(t)
	waitErr := errors.New("container mc-web is unhealthy")

	if !m.tolerateSwitchingWaitFailure(waitErr, nil) {
		t.Fatal("后端健康时必须放行 --wait 失败，否则会触发整库回滚")
	}
	if strings.TrimSpace(m.state.Operation.Warning) == "" {
		t.Fatal("放行必须留下告警，不能静默吞掉")
	}
	if m.state.Operation.Error != "" {
		t.Fatalf("不该把 --wait 失败记成致命错误：%s", m.state.Operation.Error)
	}
}

// 后端不可用时必须照旧回滚，这是保命路径，不能被上面的放行逻辑放松。
func TestRejectSwitchingWaitFailureWhenBackendUnhealthy(t *testing.T) {
	m := switchingManager(t)
	waitErr := errors.New("container mc-web is unhealthy")
	healthErr := errors.New("健康接口返回 HTTP 502")

	if m.tolerateSwitchingWaitFailure(waitErr, healthErr) {
		t.Fatal("后端不健康时必须回滚，不能放行")
	}
}

// 正常情况下不应产生告警。
func TestTolerateSwitchingWaitFailureNoopOnSuccess(t *testing.T) {
	m := switchingManager(t)
	if !m.tolerateSwitchingWaitFailure(nil, nil) {
		t.Fatal("--wait 成功时应直接放行")
	}
	if m.state.Operation.Warning != "" {
		t.Fatalf("成功路径不该写告警：%s", m.state.Operation.Warning)
	}
}

func switchingManager(t *testing.T) *Manager {
	t.Helper()
	return sourceManager(t)
}

func stubHealthPayload(m *Manager, body string) {
	m.httpClient.Transport = sourceTransport(func(*http.Request) (*http.Response, error) {
		return sourceResponse(http.StatusOK, body), nil
	})
}

func healthPayloadFor(version string) string {
	return `{"code":0,"data":{"status":"ok","ready":true,"build":{"version":"` + version + `"},` +
		`"schema":{"current":122,"expected":122,"ready":true},` +
		`"checks":{"database":true,"runtime":true,"schema":true}}}`
}

// 迁移前失败只能重启旧容器，不能动数据库。
func TestFailBeforeMigrationDoesNotRestoreDatabase(t *testing.T) {
	m := switchingManager(t)
	m.config.StableWindow = 0
	m.config.HealthURL = "http://127.0.0.1:1/api/health/ready"
	stubHealthPayload(m, healthPayloadFor("v1.8.7.2-mc-r1"))
	restored := false
	m.runner = sourceRunner(func(_ context.Context, _ string, args, _ []string, _ io.Writer, _ io.Writer) error {
		if strings.Contains(strings.Join(args, " "), "pg_restore") {
			restored = true
		}
		return nil
	})
	m.failBeforeMigration(errors.New("停止容器失败"), "v1.8.7.2-mc-r1")
	if restored {
		t.Fatal("迁移前的失败不应恢复数据库备份")
	}
}
