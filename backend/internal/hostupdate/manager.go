package hostupdate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxReleaseResponseBytes = 4 << 20

type Config struct {
	Repository   string
	InstallDir   string
	ComposeFile  string
	EnvFile      string
	StateDir     string
	BackupDir    string
	HealthURL    string
	GitHubToken  string
	StableWindow time.Duration
	StepTimeout  time.Duration
	// KeepBackups 是备份保留份数（0 表示使用默认值）。
	// 每次升级都会产出一个完整的数据库 + 数据目录 ZIP，多商户栈单份约 6GB；
	// 没有上限时备份目录会无限增长，最终把磁盘吃满，反而让下次备份直接失败。
	KeepBackups int
	BinaryPath  string
	ServiceName string
	SelfUpdate  bool
	// ComposeServices 限定 updater 管理的 Compose 服务名。
	//
	// 历史背景：pull/stop/start 三处曾硬编码 backend、web、yingce-agent。
	// 多商户栈的 compose 里没有 yingce-agent 服务，docker compose pull 会直接报
	// "no such service: yingce-agent" 让升级在拉镜像阶段中止。留空时回落到
	// 默认三服务，保持主栈行为不变。
	ComposeServices []string
	// DatabaseService 指定备份时执行 pg_dump 的数据库位置。
	//
	// 留空表示 compose 内的 postgres 服务（主栈默认）。以 "container:" 开头
	// 表示复用栈外已运行的容器（多商户栈的 PostgreSQL 与主栈共用一个实例，
	// compose 里没有 postgres 服务，`compose exec postgres` 会报
	// service "postgres" is not running）。
	DatabaseService string
}

type commandRunner interface {
	Run(context.Context, string, []string, []string, io.Writer, io.Writer) error
}

type execRunner struct{ dir string }

func (r execRunner) Run(ctx context.Context, name string, args, environment []string, stdout, stderr io.Writer) error {
	command := exec.CommandContext(ctx, name, args...)
	command.Dir = r.dir
	command.Env = append(os.Environ(), environment...)
	command.Stdout = stdout
	command.Stderr = stderr
	return command.Run()
}

func (r execRunner) RunWithInput(ctx context.Context, name string, args, environment []string, stdin io.Reader, stdout, stderr io.Writer) error {
	command := exec.CommandContext(ctx, name, args...)
	command.Dir = r.dir
	command.Env = append(os.Environ(), environment...)
	command.Stdin = stdin
	command.Stdout = stdout
	command.Stderr = stderr
	return command.Run()
}

// stdinRunner 是 commandRunner 的可选扩展：只有需要喂标准输入的步骤
// （pg_restore）才用到。用可选接口而不是把它并入 commandRunner，
// 是因为绝大多数步骤根本不需要 stdin，强行合并会让所有测试替身
// 都得多实现一个空方法。
type stdinRunner interface {
	RunWithInput(context.Context, string, []string, []string, io.Reader, io.Writer, io.Writer) error
}

type persistedState struct {
	Sources         Sources      `json:"sources"`
	SourceProbe     *SourceProbe `json:"sourceProbe,omitempty"`
	LatestRelease   *Release     `json:"latestRelease,omitempty"`
	LastBackup      *Backup      `json:"lastBackup,omitempty"`
	RollbackVersion string       `json:"rollbackVersion,omitempty"`
	Operation       Operation    `json:"operation"`
}

type Manager struct {
	mu         sync.Mutex
	config     Config
	runner     commandRunner
	httpClient *http.Client
	state      persistedState
}

// defaultComposeServices 是主栈的默认服务清单。
var defaultComposeServices = []string{"backend", "web", "yingce-agent"}

// defaultKeepBackups 是默认保留的备份份数。
//
// 保留 3 份（当前 + 上一次回滚目标 + 一份冗余）足够覆盖「升级失败回滚、
// 回滚也失败再人工取用」的全部场景。多商户栈单份约 6GB，
// 3 份约 18GB，是能在 100GB 级数据盘上长期稳定运行的上限。
const defaultKeepBackups = 3

// normalizeComposeServices 解析服务清单：去空白、去重、稳定排序；留空回落到默认三服务。
func normalizeComposeServices(services []string) []string {
	seen := make(map[string]bool, len(services))
	cleaned := make([]string, 0, len(services))
	for _, service := range services {
		name := strings.TrimSpace(service)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		cleaned = append(cleaned, name)
	}
	if len(cleaned) == 0 {
		return append([]string(nil), defaultComposeServices...)
	}
	return cleaned
}

// composeServices 返回 updater 管理的服务名清单。
func (m *Manager) composeServices() []string {
	return normalizeComposeServices(m.config.ComposeServices)
}

// composeServiceArgs 把服务清单展开为 docker compose 的位置参数。
func (m *Manager) composeServiceArgs(order ...string) []string {
	services := m.composeServices()
	if len(order) == 0 {
		return services
	}
	preferred := make([]string, 0, len(order))
	for _, name := range order {
		for _, service := range services {
			if service == name {
				preferred = append(preferred, service)
				break
			}
		}
	}
	for _, service := range services {
		found := false
		for _, existing := range preferred {
			if existing == service {
				found = true
				break
			}
		}
		if !found {
			preferred = append(preferred, service)
		}
	}
	return preferred
}

func NewManager(config Config) (*Manager, error) {
	config.Repository = strings.TrimSpace(config.Repository)
	if config.Repository == "" {
		config.Repository = "ddcat-ai/open-ai-canvas"
	}
	if config.InstallDir == "" {
		config.InstallDir = "/opt/open-ai-canvas"
	}
	if config.ComposeFile == "" {
		config.ComposeFile = "docker-compose.deploy.yml"
	}
	if config.EnvFile == "" {
		config.EnvFile = ".env"
	}
	if config.StateDir == "" {
		config.StateDir = "/var/lib/open-ai-canvas-updater"
	}
	if config.BackupDir == "" {
		config.BackupDir = filepath.Join(config.InstallDir, "backups")
	}
	if config.StableWindow <= 0 {
		config.StableWindow = 30 * time.Second
	}
	if config.StepTimeout <= 0 {
		config.StepTimeout = 20 * time.Minute
	}
	config.ComposeServices = normalizeComposeServices(config.ComposeServices)
	if err := os.MkdirAll(config.StateDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建更新器状态目录：%w", err)
	}
	if err := os.MkdirAll(config.BackupDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建备份目录：%w", err)
	}
	// 不设置 http.Client.Timeout：它覆盖「建连 + 读完整个 body」的总时长，
	// 拉取数十 MB 的 Host Updater 二进制时会在慢链路上必然失败。
	// 单次请求的时限统一由各调用点的 context deadline 控制，
	// ResponseHeaderTimeout 只约束等到响应头的时间，body 传输不限速。
	manager := &Manager{
		config: config,
		runner: execRunner{dir: config.InstallDir},
		httpClient: &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				ResponseHeaderTimeout: 45 * time.Second,
				TLSHandshakeTimeout:   20 * time.Second,
				IdleConnTimeout:       90 * time.Second,
				ForceAttemptHTTP2:     true,
			},
		},
		state: persistedState{Operation: Operation{Phase: PhaseIdle, Logs: []LogEntry{}}},
	}
	if err := manager.loadState(); err != nil {
		return nil, err
	}
	if manager.state.Sources == (Sources{}) {
		manager.state.Sources = Sources{GitHubSource: "direct", ImageSource: "ghcr"}
	}
	if err := manager.state.Sources.Validate(); err != nil {
		return nil, fmt.Errorf("读取更新来源配置：%w", err)
	}
	if probe := manager.state.SourceProbe; probe != nil && probe.Status == "running" {
		now := time.Now().UTC()
		probe.Status, probe.FinishedAt = "failed", &now
		for i := range probe.Checks {
			if probe.Checks[i].Status == "pending" {
				probe.Checks[i].Status, probe.Checks[i].Detail = "failed", "更新器已重启，请重新检测"
			}
		}
		if err := manager.saveStateLocked(); err != nil {
			return nil, err
		}
	}
	if manager.state.Operation.Phase == PhaseChecking {
		manager.state.Operation.Phase = PhaseIdle
		manager.state.LatestRelease = nil
		manager.appendLogLocked(PhaseIdle, "更新器已重启，请重新检查版本")
		_ = manager.saveStateLocked()
	} else if manager.state.Operation.Phase.Active() {
		manager.state.Operation.Phase = PhaseManualIntervention
		manager.state.Operation.Error = "更新器进程在操作期间退出，请检查容器与数据库状态后手动处理"
		manager.appendLogLocked(PhaseManualIntervention, manager.state.Operation.Error)
		_ = manager.saveStateLocked()
	}
	return manager, nil
}

func (m *Manager) Snapshot() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *Manager) Check(ctx context.Context) (Status, error) {
	m.mu.Lock()
	if m.busyLocked() {
		status := m.snapshotLocked()
		m.mu.Unlock()
		return status, ErrBusy
	}
	sources := m.state.Sources
	previous := m.state
	m.state.Operation.Phase = PhaseChecking
	m.state.Operation.Error = ""
	m.state.LatestRelease = nil
	m.appendLogLocked(PhaseChecking, "正在读取 GitHub Release："+sources.description())
	if err := m.saveStateLocked(); err != nil {
		m.state = previous
		status := m.snapshotLocked()
		m.mu.Unlock()
		return status, fmt.Errorf("保存版本检查任务：%w", err)
	}
	m.mu.Unlock()

	release, err := m.latestRelease(ctx, sources)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.state.Operation.Phase = PhaseFailed
		m.state.Operation.Error = err.Error()
		m.appendLogLocked(PhaseFailed, "检查更新失败")
		_ = m.saveStateLocked()
		return m.snapshotLocked(), err
	}
	m.state.LatestRelease = release
	current, currentErr := m.currentVersion()
	if currentErr != nil {
		m.state.Operation.Phase = PhaseFailed
		m.state.Operation.Error = currentErr.Error()
		_ = m.saveStateLocked()
		return m.snapshotLocked(), currentErr
	}
	if CompareVersions(current, release.Version) < 0 {
		m.state.Operation.Phase = PhaseReady
		if IsReleaseVersion(current) {
			m.appendLogLocked(PhaseReady, fmt.Sprintf("发现新版本 %s", release.Version))
		} else {
			m.appendLogLocked(PhaseReady, fmt.Sprintf("当前部署为 %s，可更新到正式版 %s", current, release.Version))
		}
	} else {
		m.state.Operation.Phase = PhaseNoUpdate
		m.appendLogLocked(PhaseNoUpdate, "当前已是最新版本")
	}
	_ = m.saveStateLocked()
	return m.snapshotLocked(), nil
}

func (m *Manager) StartUpdate(targetVersion string) (Status, error) {
	targetVersion = strings.TrimSpace(targetVersion)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busyLocked() {
		return m.snapshotLocked(), ErrBusy
	}
	if m.state.LatestRelease == nil || m.state.LatestRelease.Version != targetVersion {
		return m.snapshotLocked(), errors.New("目标版本与最近一次检查结果不一致，请重新检查更新")
	}
	current, err := m.currentVersion()
	if err != nil {
		return m.snapshotLocked(), err
	}
	if CompareVersions(current, targetVersion) >= 0 {
		return m.snapshotLocked(), errors.New("目标版本必须高于当前版本")
	}
	now := time.Now().UTC()
	sources := m.state.Sources
	previous := m.state.Operation
	m.state.Operation = Operation{
		Sources:       &sources,
		ID:            randomID(),
		Phase:         PhasePreflight,
		FromVersion:   current,
		TargetVersion: targetVersion,
		StartedAt:     &now,
		Logs:          []LogEntry{{At: now, Phase: PhasePreflight, Message: "开始更新前检查，来源：" + sources.description()}},
	}
	if err := m.saveStateLocked(); err != nil {
		m.state.Operation = previous
		return m.snapshotLocked(), fmt.Errorf("保存更新任务：%w", err)
	}
	go m.runUpdate(current, targetVersion, sources)
	return m.snapshotLocked(), nil
}

func (m *Manager) StartRollback(reason string) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busyLocked() {
		return m.snapshotLocked(), ErrBusy
	}
	if m.state.RollbackVersion == "" || m.state.LastBackup == nil {
		return m.snapshotLocked(), errors.New("没有可用的回退版本或已校验备份")
	}
	current, err := m.currentVersion()
	if err != nil {
		return m.snapshotLocked(), err
	}
	now := time.Now().UTC()
	target := m.state.RollbackVersion
	m.state.Operation = Operation{
		ID:            randomID(),
		Phase:         PhaseRollingBack,
		FromVersion:   current,
		TargetVersion: target,
		StartedAt:     &now,
		Logs:          []LogEntry{{At: now, Phase: PhaseRollingBack, Message: "管理员发起人工回退：" + strings.TrimSpace(reason)}},
	}
	_ = m.saveStateLocked()
	backup := *m.state.LastBackup
	go m.runRollback(target, backup, false)
	return m.snapshotLocked(), nil
}

func (m *Manager) runUpdate(fromVersion, targetVersion string, sources Sources) {
	nextCompose, err := m.prepareTargetCompose(targetVersion, sources)
	if err != nil {
		m.failWithoutRollback(PhaseFailed, err)
		return
	}
	defer os.Remove(nextCompose)
	if err := m.preflight(nextCompose, targetVersion, sources); err != nil {
		m.failWithoutRollback(PhaseFailed, err)
		return
	}
	updaterBinary, err := m.prepareUpdaterBinary(targetVersion, sources)
	if err != nil {
		m.failWithoutRollback(PhaseFailed, err)
		return
	}
	if updaterBinary != "" {
		defer os.Remove(updaterBinary)
	}

	m.setPhase(PhasePulling, "拉取目标版本镜像："+sources.description())
	targetImages := sources.images(m.config.Repository, targetVersion)
	pullArgs := append([]string{"pull"}, m.composeServiceArgs()...)
	if err := m.composeWithImages(nextCompose, targetVersion, targetImages, m.config.StepTimeout, nil, pullArgs...); err != nil {
		m.failWithoutRollback(PhaseFailed, err)
		return
	}
	targetImages, err = m.verifyImages(targetImages)
	if err != nil {
		m.failWithoutRollback(PhaseFailed, err)
		return
	}

	m.setPhase(PhaseDraining, "停止 Web、Backend 与 Agent，等待后台任务优雅退出")
	stopArgs := append([]string{"stop"}, m.composeServiceArgs("web", "backend", "yingce-agent")...)
	if err := m.compose(m.composePath(), fromVersion, m.config.StepTimeout, nil, stopArgs...); err != nil {
		m.failBeforeMigration(err, fromVersion)
		return
	}

	// 最终备份必须包含旧服务退出前的全部写入；镜像下载不占用停服窗口。
	m.setPhase(PhaseBackingUp, "创建停服后的 PostgreSQL 与数据目录 ZIP 备份")
	backup, err := m.createBackup(fromVersion)
	if err != nil {
		m.failBeforeMigration(err, fromVersion)
		return
	}
	if err := replaceFile(m.composePath(), m.previousComposePath(), 0o600); err != nil {
		m.failBeforeMigration(fmt.Errorf("保存旧 Compose 配置：%w", err), fromVersion)
		return
	}
	if err := replaceFile(m.envPath(), m.previousEnvPath(), 0o600); err != nil {
		m.failBeforeMigration(fmt.Errorf("保存旧部署环境：%w", err), fromVersion)
		return
	}
	m.mu.Lock()
	m.state.LastBackup = &backup
	m.state.RollbackVersion = fromVersion
	_ = m.saveStateLocked()
	m.mu.Unlock()

	m.setPhase(PhaseMigrating, "执行目标版本数据库迁移")
	if err := m.composeWithImages(nextCompose, targetVersion, targetImages, m.config.StepTimeout, nil, "run", "--rm", "migrate"); err != nil {
		m.failWithRollback(err, fromVersion, backup)
		return
	}

	m.setPhase(PhaseSwitching, "切换 Compose 配置与镜像版本")
	if err := setDeploymentImages(m.envPath(), targetVersion, targetImages); err != nil {
		m.failWithRollback(err, fromVersion, backup)
		return
	}
	if err := replaceFile(nextCompose, m.composePath(), 0o600); err != nil {
		_ = setEnvValue(m.envPath(), "CANVAS_IMAGE_TAG", strings.TrimPrefix(fromVersion, "v"))
		m.failWithRollback(err, fromVersion, backup)
		return
	}
	if err := m.composeWithImages(m.composePath(), targetVersion, targetImages, m.config.StepTimeout, nil, "up", "-d", "--remove-orphans", "--wait", "--wait-timeout", "600"); err != nil {
		// --wait 会因为任意一个容器不健康而整体失败，但失败后各容器的实际状态
		// 差别巨大：后端已经跑起来、迁移已成功，只有静态站容器没起来，
		// 与后端完全起不来是两回事。前者绝不能整库回滚 —— schema 已经升到新版，
		// 回滚旧镜像后旧程序会拒绝连接新库，把「可自动恢复的单容器故障」
		// 升级成「站点整体不可用 + 人工介入」。迁移完成后的回滚只在
		// 后端本身不可用时才有意义。
		apiErr := m.verifyHealthy(targetVersion)
		if !m.tolerateSwitchingWaitFailure(err, apiErr) {
			m.failWithRollback(errors.Join(err, fmt.Errorf("后端健康检查失败：%w", apiErr)), fromVersion, backup)
			return
		}
	}

	m.setPhase(PhaseVerifying, "验证健康状态、运行版本和稳定窗口")
	if err := m.verifyHealthy(targetVersion); err != nil {
		m.failWithRollback(err, fromVersion, backup)
		return
	}
	if updaterBinary != "" {
		if err := replaceFile(updaterBinary, m.config.BinaryPath, 0o755); err != nil {
			m.mu.Lock()
			now := time.Now().UTC()
			m.state.Operation.Phase = PhaseManualIntervention
			m.state.Operation.FinishedAt = &now
			m.state.Operation.Error = "应用已更新，但 Host Updater 自更新失败：" + safeOperationError(err)
			m.appendLogLocked(PhaseManualIntervention, "应用版本已切换，更新器二进制需要人工更新")
			_ = m.saveStateLocked()
			m.mu.Unlock()
			return
		}
	}
	m.mu.Lock()
	now := time.Now().UTC()
	m.state.Operation.Phase = PhaseSucceeded
	m.state.Operation.FinishedAt = &now
	m.state.Operation.Error = ""
	m.appendLogLocked(PhaseSucceeded, fmt.Sprintf("已成功更新到 %s", targetVersion))
	if updaterBinary != "" {
		m.appendLogLocked(PhaseSucceeded, "Host Updater 二进制已同步到目标 Release")
	}
	_ = m.saveStateLocked()
	m.mu.Unlock()
	if updaterBinary != "" && m.config.ServiceName != "" {
		go m.restartSelf()
	}
}

// tolerateSwitchingWaitFailure 判断 compose up --wait 的失败是否可以放行。
//
// 放行条件：后端健康检查通过。此时新版本后端已经接管流量、数据库已在新
// schema 上运行，唯一没就绪的是静态站容器（例如发布锁/静态资源异常）。
// 这种单容器故障可以靠重启 web 修掉，而整库回滚会因为旧镜像
// 无法连接新 schema 直接把站点打进 manual_intervention。
// 放行时必须留下告警，让后台页面能看到「有容器没起来」。
func (m *Manager) tolerateSwitchingWaitFailure(waitErr, healthErr error) bool {
	if waitErr == nil {
		return true
	}
	if healthErr != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state.Operation.Warning = safeOperationError(waitErr)
	m.appendLogLocked(PhaseSwitching,
		"静态站容器未在等待窗口内就绪，但后端与数据库已就绪；保留新版本并继续，站点内容由发布流程补齐")
	_ = m.saveStateLocked()
	return true
}

func (m *Manager) failWithoutRollback(phase Phase, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	m.state.Operation.Phase = phase
	m.state.Operation.Error = safeOperationError(err)
	m.state.Operation.FinishedAt = &now
	m.appendLogLocked(phase, "更新已中止，尚未修改运行版本")
	_ = m.saveStateLocked()
}

// 迁移前只有容器被停止，恢复旧容器即可，不能恢复更早的数据库快照。
func (m *Manager) failBeforeMigration(cause error, version string) {
	startArgs := append([]string{"start"}, m.composeServiceArgs("backend", "yingce-agent", "web")...)
	err := m.compose(m.composePath(), version, m.config.StepTimeout, nil, startArgs...)
	if err == nil {
		err = m.verifyHealthy(version)
	}
	if err != nil {
		m.failWithoutRollback(PhaseManualIntervention, errors.Join(cause, fmt.Errorf("恢复旧服务：%w", err)))
		return
	}
	m.failWithoutRollback(PhaseFailed, cause)
}

func (m *Manager) failWithRollback(cause error, targetVersion string, backup Backup) {
	m.mu.Lock()
	m.state.Operation.Error = safeOperationError(cause)
	m.state.Operation.AutomaticRollback = true
	m.state.Operation.Phase = PhaseRollingBack
	m.appendLogLocked(PhaseRollingBack, "更新失败，正在自动恢复旧版本和数据库备份")
	_ = m.saveStateLocked()
	m.mu.Unlock()
	m.runRollback(targetVersion, backup, true)
}

// runRollback 是两段式的，不能一口气把配置和数据库都推回旧状态。
//
// schema 是单向升级的：迁移一旦跑完，旧程序会因为「数据库结构版本高于
// 程序支持版本」直接拒绝启动。因此「把 .env 换回旧镜像」和「把数据
// 还原到旧 schema」必须同时成立才有意义。早先的顺序是先换 .env/compose
// 再 restoreDatabase，一旦还原失败就留在「旧镜像 + 新 schema」，
// 站点从「单个容器没起来」变成「整体不可用 + 人工介入」。
//
// 现在的顺序：
//  1. 停机
//  2. 先在停机状态下还原数据库（此时配置还没动，失败也无副作用）
//  3. 还原成功 → 才切回旧 compose/env → 用旧镜像启动
//  4. 还原失败 → 保持新 compose/env 不动 → 继续用新镜像启动
//     这样至少站点还是可用的，只是没能退回旧版本，明确标记人工介入。
func (m *Manager) runRollback(targetVersion string, backup Backup, automatic bool) {
	var failures []error
	stopArgs := append([]string{"stop"}, m.composeServiceArgs("web", "backend", "yingce-agent")...)
	if err := m.compose(m.composePath(), targetVersion, 5*time.Minute, nil, stopArgs...); err != nil {
		failures = append(failures, err)
	}

	// 先还原数据库。失败时保留新版本，绝不把配置切回旧镜像。
	keptNewVersion := false
	if err := m.restoreDatabase(backup); err != nil {
		keptNewVersion = true
		failures = append(failures, fmt.Errorf("还原数据库失败，已保留新版本程序：%w", err))
	}

	if !keptNewVersion {
		if _, err := os.Stat(m.previousComposePath()); err == nil {
			if err := replaceFile(m.previousComposePath(), m.composePath(), 0o600); err != nil {
				failures = append(failures, fmt.Errorf("恢复旧 Compose 配置：%w", err))
			}
		}
		if _, err := os.Stat(m.previousEnvPath()); err == nil {
			if err := replaceFile(m.previousEnvPath(), m.envPath(), 0o600); err != nil {
				failures = append(failures, fmt.Errorf("恢复旧部署环境：%w", err))
			}
		}
	}

	started := true
	if err := m.compose(m.composePath(), targetVersion, m.config.StepTimeout, nil, "up", "-d", "--pull", "never", "--remove-orphans", "--wait", "--wait-timeout", "600"); err != nil {
		started = false
		failures = append(failures, err)
	}
	if started {
		if err := m.verifyHealthy(targetVersion); err != nil {
			failures = append(failures, err)
		}
	}
	rollbackErr := errors.Join(failures...)
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	m.state.Operation.FinishedAt = &now
	m.state.Operation.AutomaticRollback = automatic
	if rollbackErr != nil {
		m.state.Operation.Phase = PhaseManualIntervention
		m.state.Operation.RollbackError = safeOperationError(rollbackErr)
		if keptNewVersion {
			m.appendLogLocked(PhaseManualIntervention,
				"数据库未能还原到旧版本，配置保持在新版本；站点应以新版本继续运行，请人工确认后再处理")
		} else {
			m.appendLogLocked(PhaseManualIntervention, "自动回退未能完成，需要人工介入")
		}
	} else {
		m.state.Operation.Phase = PhaseRolledBack
		m.state.Operation.RollbackError = ""
		m.appendLogLocked(PhaseRolledBack, fmt.Sprintf("已恢复到 %s", targetVersion))
	}
	_ = m.saveStateLocked()
}

// 注意：官方 v1.9.x 把回退抽成 restorePreviousVersion，其顺序是「先换 compose/env
// 再还原数据库」。定制线保留 runRollback 内联的「先还原数据库、成功后才换配置」，
// 因为 schema 单向升级：先换配置会让站点停在「旧镜像 + 新 schema」直接起不来。
// 因此这里不再保留官方的 restorePreviousVersion（未被任何代码引用）。

func (m *Manager) snapshotLocked() Status {
	current, err := m.currentVersion()
	checks := m.checks(current, err)
	status := Status{
		Sources:         cloneSources(&m.state.Sources),
		SourceProbe:     cloneSourceProbe(m.state.SourceProbe),
		Supported:       true,
		Connected:       true,
		Repository:      m.config.Repository,
		Deployment:      "docker-compose-host-updater",
		CurrentVersion:  current,
		LatestRelease:   cloneRelease(m.state.LatestRelease),
		Checks:          checks,
		LastBackup:      cloneBackup(m.state.LastBackup),
		RollbackVersion: m.state.RollbackVersion,
		Operation:       cloneOperation(m.state.Operation),
	}
	if status.LatestRelease != nil && err == nil {
		status.UpdateAvailable = CompareVersions(current, status.LatestRelease.Version) < 0
	}
	return status
}

func (m *Manager) checks(current string, currentErr error) []Check {
	items := []Check{
		{Key: "updater", Label: "Host Updater", Status: "passed", Detail: runtime.GOOS + "/" + runtime.GOARCH, Blocking: true},
		{Key: "version", Label: "当前版本", Status: "passed", Detail: current, Blocking: true},
		{Key: "backup", Label: "数据库备份 ZIP", Status: "pending", Detail: "开始更新后自动创建并校验", Blocking: true},
		{Key: "images", Label: "目标镜像", Status: "pending", Detail: "拉取后校验仓库摘要", Blocking: true},
		{Key: "migration", Label: "数据库迁移", Status: "pending", Detail: "在旧服务完全停止后执行", Blocking: true},
	}
	if currentErr != nil {
		items[1].Status = "failed"
		items[1].Detail = currentErr.Error()
	} else if current != "" && !IsReleaseVersion(current) {
		items[1].Detail = current + " · 非正式镜像标签，可切换到正式 Release"
	}
	if m.state.LastBackup != nil {
		items[2].Status = "passed"
		items[2].Detail = m.state.LastBackup.ID + " · " + m.state.LastBackup.Checksum
	}
	return items
}

func (m *Manager) setPhase(phase Phase, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state.Operation.Phase = phase
	m.appendLogLocked(phase, message)
	_ = m.saveStateLocked()
}

func (m *Manager) appendLogLocked(phase Phase, message string) {
	m.state.Operation.Logs = append(m.state.Operation.Logs, LogEntry{At: time.Now().UTC(), Phase: phase, Message: message})
	if len(m.state.Operation.Logs) > 200 {
		m.state.Operation.Logs = append([]LogEntry(nil), m.state.Operation.Logs[len(m.state.Operation.Logs)-200:]...)
	}
}

func (m *Manager) loadState() error {
	data, err := os.ReadFile(m.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取更新器状态：%w", err)
	}
	if err := json.Unmarshal(data, &m.state); err != nil {
		return fmt.Errorf("解析更新器状态：%w", err)
	}
	if m.state.Operation.Phase == "" {
		m.state.Operation.Phase = PhaseIdle
	}
	return nil
}

func (m *Manager) saveStateLocked() error {
	data, err := json.MarshalIndent(m.state, "", "  ")
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(m.config.StateDir, ".state-*.json")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, m.statePath())
}

func (m *Manager) statePath() string { return filepath.Join(m.config.StateDir, "state.json") }
func (m *Manager) composePath() string {
	return filepath.Join(m.config.InstallDir, m.config.ComposeFile)
}
func (m *Manager) envPath() string { return filepath.Join(m.config.InstallDir, m.config.EnvFile) }
func (m *Manager) previousComposePath() string {
	return filepath.Join(m.config.StateDir, "previous-compose.yml")
}
func (m *Manager) previousEnvPath() string {
	return filepath.Join(m.config.StateDir, "previous.env")
}

func randomID() string {
	buffer := make([]byte, 12)
	if _, err := rand.Read(buffer); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(buffer)
}

func safeOperationError(err error) string {
	if err == nil {
		return ""
	}
	message := strings.TrimSpace(err.Error())
	if len(message) > 1200 {
		message = message[:1200]
	}
	return message
}

func cloneRelease(value *Release) *Release {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func cloneBackup(value *Backup) *Backup {
	if value == nil {
		return nil
	}
	cloned := *value
	cloned.Path = ""
	return &cloned
}

func cloneOperation(value Operation) Operation {
	value.Sources = cloneSources(value.Sources)
	value.Logs = append([]LogEntry(nil), value.Logs...)
	return value
}

func cloneSources(value *Sources) *Sources {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

func cloneSourceProbe(value *SourceProbe) *SourceProbe {
	if value == nil {
		return nil
	}
	cloned := *value
	cloned.Checks = append([]Check(nil), value.Checks...)
	return &cloned
}
