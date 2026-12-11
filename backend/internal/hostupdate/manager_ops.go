package hostupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type githubRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	Assets      []struct {
		ID                 int64  `json:"id"`
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func (m *Manager) latestRelease(ctx context.Context, sources Sources) (*Release, error) {
	baseURL := "https://api.github.com/repos/" + m.config.Repository + "/releases?per_page=30"
	pageURL := baseURL
	for page := 1; ; page++ {
		releases, hasNext, err := m.githubReleasePage(ctx, pageURL, sources)
		if err != nil {
			return nil, err
		}
		filtered := make([]githubRelease, 0, len(releases))
		for _, release := range releases {
			if !release.Draft && strings.HasPrefix(release.TagName, "v") && IsReleaseVersion(release.TagName) {
				filtered = append(filtered, release)
			}
		}
		if len(filtered) > 0 {
			sort.SliceStable(filtered, func(i, j int) bool { return CompareVersions(filtered[i].TagName, filtered[j].TagName) > 0 })
			latest := filtered[0]
			return &Release{Version: latest.TagName, Name: latest.Name, Body: latest.Body, URL: latest.HTMLURL, PublishedAt: latest.PublishedAt, Prerelease: latest.Prerelease}, nil
		}
		if !hasNext {
			return nil, errors.New("GitHub 尚未发布可用 Release")
		}
		pageURL = fmt.Sprintf("%s&page=%d", baseURL, page+1)
	}
}

func (m *Manager) githubReleasePage(ctx context.Context, pageURL string, sources Sources) ([]githubRelease, bool, error) {
	response, err := m.githubGet(ctx, pageURL, sources, "application/vnd.github+json")
	if err != nil {
		return nil, false, fmt.Errorf("请求 GitHub Release：%w", err)
	}
	defer response.Body.Close()
	var releases []githubRelease
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxReleaseResponseBytes))
	if err := decoder.Decode(&releases); err != nil {
		return nil, false, fmt.Errorf("解析 GitHub Release：%w", err)
	}
	return releases, hasNextGitHubPage(response.Header.Values("Link")), nil
}

func hasNextGitHubPage(linkHeaders []string) bool {
	for _, header := range linkHeaders {
		for _, link := range strings.Split(header, ",") {
			_, parameters, _ := strings.Cut(link, ">")
			for _, parameter := range strings.Split(parameters, ";") {
				if strings.TrimSpace(parameter) == `rel="next"` {
					return true
				}
			}
		}
	}
	return false
}

func (m *Manager) currentVersion() (string, error) {
	values, err := readEnvFile(m.envPath())
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(values["CANVAS_IMAGE_TAG"])
	if version == "" || version == "latest" {
		return "", errors.New("CANVAS_IMAGE_TAG 必须固定为发布版本，不能使用 latest")
	}
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	return version, nil
}

// composeSourceURLs 返回目标 Compose 的候选下载地址，按优先级排列。
//
// 首选 Contents API 而不是 raw.githubusercontent.com：raw 端点不认细粒度
// PAT（github_pat_*），私有仓上无论带不带 token 都返回 404。GitHub 的
// fine-grained token 目前只对 api.github.com 生效，所以只有 Contents API
// 这条路对私有仓可靠。raw 作为回退，兼容公开仓与旧 token。
func (m *Manager) composeSourceURLs(targetVersion string) []string {
	return []string{
		fmt.Sprintf("https://api.github.com/repos/%s/contents/%s?ref=%s",
			m.config.Repository, m.config.ComposeFile, targetVersion),
		fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s",
			m.config.Repository, targetVersion, m.config.ComposeFile),
	}
}

func (m *Manager) prepareTargetCompose(targetVersion string, sources Sources) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var (
		data    []byte
		reasons []string
	)
	for _, url := range m.composeSourceURLs(targetVersion) {
		payload, err := m.fetchCompose(ctx, url, sources)
		if err != nil {
			reasons = append(reasons, err.Error())
			continue
		}
		data = payload
		break
	}
	if data == nil {
		return "", fmt.Errorf("下载目标 Compose：%s", strings.Join(reasons, "；"))
	}
	path := filepath.Join(m.config.StateDir, "compose-"+strings.TrimPrefix(targetVersion, "v")+".next.yml")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("保存目标 Compose：%w", err)
	}
	return path, nil
}

// fetchCompose 下载并校验目标 Compose 内容。
//
// Contents API 返回 JSON（content 为 base64），raw 端点直接返回文件正文，
// 两种形态都要能解析，所以先按 JSON 试，失败再当纯文本。
func (m *Manager) fetchCompose(ctx context.Context, url string, sources Sources) ([]byte, error) {
	accept := ""
	if strings.HasPrefix(url, "https://api.github.com/") {
		accept = "application/vnd.github+json"
	}
	response, err := m.githubGet(ctx, url, sources, accept)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("来源返回 HTTP %d：目标版本或资源不存在", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, (2<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 2<<20 {
		return nil, errors.New("目标 Compose 文件超过允许大小")
	}
	data := raw
	if json.Valid(raw) {
		var payload struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
		}
		if err := json.Unmarshal(raw, &payload); err == nil && payload.Content != "" {
			if payload.Encoding != "" && payload.Encoding != "base64" {
				return nil, fmt.Errorf("目标 Compose 使用了不支持的编码：%s", payload.Encoding)
			}
			decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(payload.Content, "\n", ""))
			if err != nil {
				return nil, fmt.Errorf("解码目标 Compose：%w", err)
			}
			data = decoded
		}
	}
	if len(data) == 0 {
		return nil, errors.New("目标 Compose 文件为空")
	}
	return data, nil
}

func (m *Manager) preflight(composePath, targetVersion string, sources Sources) error {
	if _, err := os.Stat(m.composePath()); err != nil {
		return fmt.Errorf("读取当前 Compose：%w", err)
	}
	if _, err := os.Stat(m.envPath()); err != nil {
		return fmt.Errorf("读取部署环境：%w", err)
	}
	if m.config.SelfUpdate {
		if strings.TrimSpace(m.config.BinaryPath) == "" {
			return errors.New("检查 Host Updater 安装目录：二进制路径为空")
		}
		if err := checkWritableDirectory(filepath.Dir(m.config.BinaryPath)); err != nil {
			return fmt.Errorf("检查 Host Updater 安装目录：%w", err)
		}
	}
	if err := checkBackupDiskSpace(m.config.BackupDir); err != nil {
		return err
	}
	if err := m.composeWithImages(composePath, targetVersion, sources.images(m.config.Repository, targetVersion), 2*time.Minute, nil, "config", "--quiet"); err != nil {
		return fmt.Errorf("目标 Compose 校验失败：%w", err)
	}
	current, err := m.currentVersion()
	if err != nil {
		return err
	}
	if err := m.checkHealthOnce(m.healthURL(), current); err != nil {
		return fmt.Errorf("当前运行版本与部署配置不一致或服务未就绪：%w", err)
	}
	return nil
}

func checkWritableDirectory(directory string) error {
	directory = strings.TrimSpace(directory)
	if directory == "" {
		return errors.New("Host Updater 二进制路径为空")
	}
	temporary, err := os.CreateTemp(directory, ".updater-write-test-*")
	if err != nil {
		return err
	}
	name := temporary.Name()
	if closeErr := temporary.Close(); closeErr != nil {
		_ = os.Remove(name)
		return closeErr
	}
	if removeErr := os.Remove(name); removeErr != nil {
		return removeErr
	}
	return nil
}

func (m *Manager) prepareUpdaterBinary(targetVersion string, sources Sources) (string, error) {
	if !m.config.SelfUpdate {
		return "", nil
	}
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return "", fmt.Errorf("Host Updater 自更新不支持 %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if strings.TrimSpace(m.config.BinaryPath) == "" {
		return "", errors.New("未配置 Host Updater 二进制路径")
	}
	asset := "open-ai-canvas-host-updater-linux-" + runtime.GOARCH
	checksums, err := m.downloadReleaseAssetAny(targetVersion, "SHA256SUMS", 1<<20, sources)
	if err != nil {
		return "", fmt.Errorf("下载 Host Updater 校验清单：%w", err)
	}
	expected, err := releaseChecksum(checksums, asset)
	if err != nil {
		return "", err
	}
	binary, err := m.downloadReleaseAssetAny(targetVersion, asset, 128<<20, sources)
	if err != nil {
		return "", fmt.Errorf("下载目标 Host Updater：%w", err)
	}
	hash := sha256.Sum256(binary)
	actual := hex.EncodeToString(hash[:])
	if actual != expected {
		return "", fmt.Errorf("Host Updater 校验失败：期望 %s，实际 %s", expected, actual)
	}
	path := filepath.Join(m.config.StateDir, asset+"-"+strings.TrimPrefix(targetVersion, "v")+".next")
	if err := os.WriteFile(path, binary, 0o700); err != nil {
		return "", err
	}
	return path, nil
}

func (m *Manager) downloadReleaseAsset(url string, limit int64, sources Sources) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	response, err := m.githubGet(ctx, url, sources, "")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	reader := io.LimitReader(response.Body, limit+1)
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("Release 资产超过允许大小")
	}
	return data, nil
}

// downloadReleaseAssetByAPI 通过 api.github.com 下载指定 Release 的资产。
//
// 私有仓的 github.com/{repo}/releases/download/{tag}/{asset} 端点即便带上
// Bearer 令牌也会返回 404（细粒度 PAT 只对 api.github.com 生效），而
// api.github.com/repos/{repo}/releases/assets/{id} 配合
// Accept: application/octet-stream 可以稳定取到二进制内容。
func (m *Manager) downloadReleaseAssetByAPI(targetVersion, assetName string, limit int64, sources Sources) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	tagURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", m.config.Repository, targetVersion)
	response, err := m.githubGet(ctx, tagURL, sources, "application/vnd.github+json")
	if err != nil {
		return nil, fmt.Errorf("查询 Release 资产列表：%w", err)
	}
	var release githubRelease
	decodeErr := json.NewDecoder(io.LimitReader(response.Body, maxReleaseResponseBytes)).Decode(&release)
	response.Body.Close()
	if decodeErr != nil {
		return nil, fmt.Errorf("解析 Release 资产列表：%w", decodeErr)
	}
	var assetID int64
	for _, asset := range release.Assets {
		if asset.Name == assetName {
			assetID = asset.ID
			break
		}
	}
	if assetID == 0 {
		return nil, fmt.Errorf("目标 Release 未包含资产 %s", assetName)
	}
	assetURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/assets/%d", m.config.Repository, assetID)
	assetResponse, err := m.githubGet(ctx, assetURL, sources, "application/octet-stream")
	if err != nil {
		return nil, fmt.Errorf("下载 Release 资产 %s：%w", assetName, err)
	}
	defer assetResponse.Body.Close()
	data, err := io.ReadAll(io.LimitReader(assetResponse.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("Release 资产超过允许大小")
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("Release 资产 %s 内容为空", assetName)
	}
	return data, nil
}

// downloadReleaseAssetAny 先走 API 资产端点，失败再回退到公开下载地址。
// 公开仓两条路都可用；私有仓只有 API 端点能穿透。
func (m *Manager) downloadReleaseAssetAny(targetVersion, assetName string, limit int64, sources Sources) ([]byte, error) {
	data, apiErr := m.downloadReleaseAssetByAPI(targetVersion, assetName, limit, sources)
	if apiErr == nil {
		return data, nil
	}
	publicURL := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", m.config.Repository, targetVersion, assetName)
	data, fallbackErr := m.downloadReleaseAsset(publicURL, limit, sources)
	if fallbackErr == nil {
		return data, nil
	}
	return nil, fmt.Errorf("%w；公开下载地址同样失败：%v", apiErr, fallbackErr)
}

func releaseChecksum(data []byte, asset string) (string, error) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != asset {
			continue
		}
		digest, err := hex.DecodeString(fields[0])
		if err == nil && len(digest) == sha256.Size {
			return strings.ToLower(fields[0]), nil
		}
		break
	}
	return "", fmt.Errorf("目标 Release 的 SHA256SUMS 缺少有效的 %s 校验值", asset)
}

func (m *Manager) restartSelf() {
	time.Sleep(time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = m.runner.Run(ctx, "systemctl", []string{"restart", m.config.ServiceName}, nil, io.Discard, io.Discard)
}

type deploymentImages struct {
	backend string
	web     string
	agent   string
}

// imagePrefixFromRepository 从 repository 推导镜像名前缀，与 CI 的 image_prefix 规则保持一致。
//
// CI 侧（publish-images.yml）用 github.event.repository.name 做前缀，这里取 "owner/repo"
// 的 repo 部分并转小写，两边必须同规则，否则 updater 会去拉一个不存在的镜像包。
//
// 历史背景：镜像名原来硬编码为 open-ai-canvas-{web,backend,yingce-agent} 且只取 owner，
// 同一 owner 下的多条产品线（主栈 open-ai-canvas、多商户栈 duozuhu）会推到完全相同的
// GHCR 包互相覆盖。Host Updater 按版本号选镜像，一旦拉到另一条产品线的镜像，
// schema 门禁会拒绝启动且无法自愈——这是必须隔离的原因。
func imagePrefixFromRepository(repository string) string {
	parts := strings.SplitN(repository, "/", 2)
	if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
		return strings.ToLower(strings.TrimSpace(parts[1]))
	}
	// repository 只给了 owner（配置不完整）时退回默认产品名，保持旧行为可用。
	return "open-ai-canvas"
}

func immutableImageRefs(repository, version string) deploymentImages {
	owner := strings.SplitN(repository, "/", 2)[0]
	prefix := imagePrefixFromRepository(repository)
	tag := strings.TrimPrefix(version, "v")
	return deploymentImages{
		backend: "ghcr.io/" + owner + "/" + prefix + "-backend:" + tag,
		web:     "ghcr.io/" + owner + "/" + prefix + "-web:" + tag,
		agent:   "ghcr.io/" + owner + "/" + prefix + "-yingce-agent:" + tag,
	}
}

func (m *Manager) compose(composePath, imageTag string, timeout time.Duration, stdout io.Writer, arguments ...string) error {
	return m.composeWithImages(composePath, imageTag, deploymentImages{}, timeout, stdout, arguments...)
}

func (m *Manager) composeWithImages(composePath, imageTag string, images deploymentImages, timeout time.Duration, stdout io.Writer, arguments ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	envFile := m.envPath()
	if images.backend != "" {
		var err error
		envFile, err = m.writeComposeEnvOverride(images)
		if err != nil {
			return fmt.Errorf("准备目标 Compose 环境：%w", err)
		}
		defer os.Remove(envFile)
	}
	args := []string{"compose", "--project-name", composeProjectName(m.config.InstallDir), "--env-file", envFile, "-f", composePath}
	args = append(args, arguments...)
	var stderr bytes.Buffer
	if stdout == nil {
		stdout = io.Discard
	}
	environment := []string{"CANVAS_IMAGE_TAG=" + strings.TrimPrefix(imageTag, "v")}
	// Shell 环境优先于 --env-file，必须显式覆盖，防止已导出的旧镜像绕过所选来源。
	values, err := readEnvFile(envFile)
	if err != nil {
		return err
	}
	for _, key := range []string{"CANVAS_BACKEND_IMAGE", "CANVAS_WEB_IMAGE", "CANVAS_YINGCE_AGENT_IMAGE"} {
		if value := values[key]; value != "" {
			environment = append(environment, key+"="+value)
		}
	}
	err = m.runner.Run(ctx, "docker", args, environment, stdout, &stderr)
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if len(message) > 1000 {
			message = message[len(message)-1000:]
		}
		if message != "" {
			return fmt.Errorf("docker compose %s：%s", strings.Join(arguments, " "), message)
		}
		return fmt.Errorf("docker compose %s：%w", strings.Join(arguments, " "), err)
	}
	return nil
}

func composeProjectName(installDir string) string {
	name := filepath.Base(filepath.Clean(installDir))
	if name == "." || name == string(filepath.Separator) || name == "" {
		return "open-ai-canvas"
	}
	var builder strings.Builder
	for _, char := range strings.ToLower(name) {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' || char == '_' {
			builder.WriteRune(char)
		}
	}
	if result := strings.Trim(builder.String(), "-_ "); result != "" {
		return result
	}
	return "open-ai-canvas"
}

func (m *Manager) writeComposeEnvOverride(images deploymentImages) (string, error) {
	data, err := os.ReadFile(m.envPath())
	if err != nil {
		return "", err
	}
	path := filepath.Join(m.config.StateDir, ".compose-env-override-"+randomID())
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	cleanup := func() { _ = os.Remove(path) }
	if err := setEnvValue(path, "CANVAS_BACKEND_IMAGE", images.backend); err != nil {
		cleanup()
		return "", err
	}
	if err := setEnvValue(path, "CANVAS_WEB_IMAGE", images.web); err != nil {
		cleanup()
		return "", err
	}
	if strings.TrimSpace(images.agent) != "" {
		if err := setEnvValue(path, "CANVAS_YINGCE_AGENT_IMAGE", images.agent); err != nil {
			cleanup()
			return "", err
		}
	}
	return path, nil
}

func (m *Manager) verifyImages(images deploymentImages) (deploymentImages, error) {
	verified := deploymentImages{}
	for _, service := range m.composeServices() {
		var image string
		switch service {
		case "backend":
			image = images.backend
		case "web":
			image = images.web
		case "yingce-agent":
			image = images.agent
		default:
			continue
		}
		if strings.TrimSpace(image) == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		var output bytes.Buffer
		var stderr bytes.Buffer
		err := m.runner.Run(ctx, "docker", []string{"image", "inspect", image, "--format", "{{json .RepoDigests}}"}, nil, &output, &stderr)
		cancel()
		if err != nil {
			return deploymentImages{}, fmt.Errorf("校验目标镜像摘要失败：%s", strings.TrimSpace(stderr.String()))
		}
		var repositoryDigests []string
		if err := json.Unmarshal(output.Bytes(), &repositoryDigests); err != nil {
			return deploymentImages{}, fmt.Errorf("解析目标镜像摘要失败：%w", err)
		}
		repository := strings.Split(image, ":")[0]
		var digest string
		for _, candidate := range repositoryDigests {
			if strings.HasPrefix(candidate, repository+"@sha256:") {
				decoded, err := hex.DecodeString(strings.TrimPrefix(candidate, repository+"@sha256:"))
				if err != nil || len(decoded) != sha256.Size {
					continue
				}
				digest = candidate
				break
			}
		}
		if digest == "" {
			return deploymentImages{}, fmt.Errorf("目标镜像 %s 未包含仓库摘要", image)
		}
		switch service {
		case "backend":
			verified.backend = digest
		case "web":
			verified.web = digest
		case "yingce-agent":
			verified.agent = digest
		}
	}
	return verified, nil
}

func setDeploymentImages(path, version string, images deploymentImages) error {
	if err := setEnvValue(path, "CANVAS_IMAGE_TAG", strings.TrimPrefix(version, "v")); err != nil {
		return err
	}
	if err := setEnvValue(path, "CANVAS_BACKEND_IMAGE", images.backend); err != nil {
		return err
	}
	if err := setEnvValue(path, "CANVAS_WEB_IMAGE", images.web); err != nil {
		return err
	}
	if strings.TrimSpace(images.agent) != "" {
		if err := setEnvValue(path, "CANVAS_YINGCE_AGENT_IMAGE", images.agent); err != nil {
			return err
		}
	}
	return ensureAgentToken(path)
}

func ensureAgentToken(path string) error {
	values, err := readEnvFile(path)
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(values["YINGCE_AGENT_TOKEN"])) >= 32 {
		return nil
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return fmt.Errorf("生成 Agent 服务凭证：%w", err)
	}
	return setEnvValue(path, "YINGCE_AGENT_TOKEN", hex.EncodeToString(token))
}

// dumpDatabase 把 PostgreSQL 备份写入 out。
//
// 两种定位方式：
//   - 留空：走 compose 内的 postgres 服务（主栈形态）
//   - "container:<name>"：直接 docker exec 到栈外已运行的容器
//
// 多商户栈的 PostgreSQL 与主栈共用同一个实例，compose 里没有 postgres
// 服务，用 compose exec 会报 service "postgres" is not running。
func (m *Manager) dumpDatabase(version string, out io.Writer, user, database string) error {
	args, external, err := m.databaseExecArgs("pg_dump", "-U", user, "-d", database, "-Fc")
	if err != nil {
		return err
	}
	if !external {
		return m.compose(m.composePath(), version, m.config.StepTimeout, out, args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.config.StepTimeout)
	defer cancel()
	var stderr bytes.Buffer
	if err := m.runner.Run(ctx, "docker", args, nil, out, &stderr); err != nil {
		return fmt.Errorf("docker exec %s pg_dump：%s", m.databaseContainer(), strings.TrimSpace(stderr.String()))
	}
	return nil
}

// databaseContainer 返回 "container:<name>" 形态里配置的容器名，非该形态返回空串。
func (m *Manager) databaseContainer() string {
	service := strings.TrimSpace(m.config.DatabaseService)
	if !strings.HasPrefix(service, "container:") {
		return ""
	}
	return strings.TrimPrefix(service, "container:")
}

// databaseExecArgs 统一构造数据库侧命令参数，保证备份与回滚走同一条路径。
//
// 之前只有 dumpDatabase 认 "container:" 形态，restoreDatabase 仍硬编码
// compose exec postgres；多商户栈的 PostgreSQL 在栈外容器里，回滚时
// "service postgres is not running" 必然失败，于是每次都落到
// manual_intervention —— 环境被留在旧镜像 + 新 schema 的不可用组合上。
// 备份与恢复必须共用同一套定位逻辑，不能各写一份。
func (m *Manager) databaseExecArgs(command string, extra ...string) ([]string, bool, error) {
	service := strings.TrimSpace(m.config.DatabaseService)
	if strings.HasPrefix(service, "container:") {
		container := strings.TrimPrefix(service, "container:")
		if container == "" {
			return nil, true, errors.New("数据库容器名称为空")
		}
		return append([]string{"exec", "-i", container, command}, extra...), true, nil
	}
	service = firstNonEmpty(service, "postgres")
	args := []string{"compose", "--env-file", m.envPath(), "-f", m.composePath(), "exec", "-T", service, command}
	return append(args, extra...), false, nil
}

func (m *Manager) createBackup(version string) (Backup, error) {
	now := time.Now().UTC()
	id := "backup-" + now.Format("20060102-150405")
	path := filepath.Join(m.config.BackupDir, id+".zip")
	temporary := path + ".partial"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Backup{}, fmt.Errorf("创建备份文件：%w", err)
	}
	removeTemporary := true
	defer func() {
		_ = file.Close()
		if removeTemporary {
			_ = os.Remove(temporary)
		}
	}()
	hasher := sha256.New()
	archive := zip.NewWriter(io.MultiWriter(file, hasher))
	metadata, _ := json.MarshalIndent(map[string]any{"id": id, "version": version, "createdAt": now, "format": 1}, "", "  ")
	if err := writeZipBytes(archive, "metadata.json", metadata); err != nil {
		return Backup{}, err
	}
	databaseEntry, err := archive.CreateHeader(&zip.FileHeader{Name: "database.dump", Method: zip.Store})
	if err != nil {
		return Backup{}, err
	}
	values, err := readEnvFile(m.envPath())
	if err != nil {
		return Backup{}, err
	}
	postgresUser := firstNonEmpty(values["POSTGRES_USER"], "open_ai_canvas")
	postgresDB := firstNonEmpty(values["POSTGRES_DB"], "open_ai_canvas")
	if err := m.dumpDatabase(version, databaseEntry, postgresUser, postgresDB); err != nil {
		return Backup{}, fmt.Errorf("备份 PostgreSQL：%w", err)
	}
	dataEntry, err := archive.CreateHeader(&zip.FileHeader{Name: "backend-data.tar", Method: zip.Store})
	if err != nil {
		return Backup{}, err
	}
	// Backend 已停止；复用旧镜像与原数据卷，只执行 tar，不启动业务或依赖服务。
	if err := m.compose(m.composePath(), version, m.config.StepTimeout, dataEntry, "run", "--rm", "--no-deps", "--pull", "never", "-T", "--user", "root", "--entrypoint", "tar", "backend", "-C", "/data", "--exclude=./database-backups", "-cf", "-", "."); err != nil {
		return Backup{}, fmt.Errorf("备份数据目录：%w", err)
	}
	if err := archive.Close(); err != nil {
		return Backup{}, fmt.Errorf("完成 ZIP 备份：%w", err)
	}
	if err := file.Sync(); err != nil {
		return Backup{}, fmt.Errorf("同步 ZIP 备份：%w", err)
	}
	if err := file.Close(); err != nil {
		return Backup{}, err
	}
	if err := os.Rename(temporary, path); err != nil {
		return Backup{}, fmt.Errorf("提交 ZIP 备份：%w", err)
	}
	removeTemporary = false
	stat, err := os.Stat(path)
	if err != nil {
		return Backup{}, err
	}
	checksum := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if err := verifyZipBackup(path, checksum); err != nil {
		return Backup{}, err
	}
	// 备份已经落盘并校验通过，再清理超出保留份数的旧备份。
	// 多商户栈单份 ZIP 约 6GB，没有上限时备份目录会无限增长直到把磁盘吃满，
	// 届时下一次升级会在检查磁盘空间时直接失败。
	m.pruneBackups(path)
	return Backup{ID: id, Path: path, Checksum: checksum, Size: stat.Size(), CreatedAt: now, Version: version}, nil
}

// pruneBackups 只保留最近的 KeepBackups 份备份，keep 指定的文件永不删除。
//
// 删除失败不视为致命错误：磁盘清理失败的后果只是多占空间，
// 而因此让整次升级中止的代价要大得多，因此只忽略错误。
func (m *Manager) pruneBackups(keep string) {
	keepCount := m.config.KeepBackups
	if keepCount <= 0 {
		keepCount = defaultKeepBackups
	}
	entries, err := os.ReadDir(m.config.BackupDir)
	if err != nil {
		return
	}
	type backupFile struct {
		path    string
		modTime time.Time
	}
	files := make([]backupFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".zip") || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, backupFile{path: filepath.Join(m.config.BackupDir, entry.Name()), modTime: info.ModTime()})
	}
	if len(files) <= keepCount {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.After(files[j].modTime) })
	for _, file := range files[keepCount:] {
		if file.path == keep {
			continue
		}
		_ = os.Remove(file.path)
	}
}

func writeZipBytes(writer *zip.Writer, name string, data []byte) error {
	entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
	if err != nil {
		return err
	}
	_, err = entry.Write(data)
	return err
}

func verifyZipBackup(path, expected string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	actual := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	if actual != expected {
		return fmt.Errorf("ZIP 备份校验失败：期望 %s，实际 %s", expected, actual)
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("ZIP 备份无法打开：%w", err)
	}
	defer archive.Close()
	required := map[string]bool{"metadata.json": false, "database.dump": false, "backend-data.tar": false}
	for _, entry := range archive.File {
		if _, ok := required[entry.Name]; ok && entry.UncompressedSize64 > 0 {
			required[entry.Name] = true
		}
	}
	for name, present := range required {
		if !present {
			return fmt.Errorf("ZIP 备份缺少有效文件 %s", name)
		}
	}
	return nil
}

func (m *Manager) restoreDatabase(backup Backup) error {
	if err := verifyZipBackup(backup.Path, backup.Checksum); err != nil {
		return fmt.Errorf("拒绝恢复未通过校验的备份：%w", err)
	}
	archive, err := zip.OpenReader(backup.Path)
	if err != nil {
		return err
	}
	defer archive.Close()
	var dump *zip.File
	for _, entry := range archive.File {
		if entry.Name == "database.dump" {
			dump = entry
			break
		}
	}
	if dump == nil {
		return errors.New("备份中不存在 database.dump")
	}
	reader, err := dump.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	values, err := readEnvFile(m.envPath())
	if err != nil {
		return err
	}
	postgresUser := firstNonEmpty(values["POSTGRES_USER"], "open_ai_canvas")
	postgresDB := firstNonEmpty(values["POSTGRES_DB"], "open_ai_canvas")
	if postgresDB == "postgres" || strings.HasPrefix(postgresDB, "template") {
		return fmt.Errorf("拒绝覆盖 PostgreSQL 系统数据库 %q", postgresDB)
	}
	// 不用 dropdb/createdb：DROP DATABASE 会连带删掉数据库对象上的权限、
	// 属主与扩展配置，且在共用实例（多商户栈与主栈同 PG）上风险过高。
	// pg_restore --clean --if-exists 在同一个库内先删后建，等价且可控。
	args, external, err := m.databaseExecArgs("pg_restore", "-U", postgresUser, "-d", postgresDB, "--no-owner", "--no-privileges", "--clean", "--if-exists", "--single-transaction")
	if err != nil {
		return err
	}
	if external {
		ctx, cancel := context.WithTimeout(context.Background(), m.config.StepTimeout)
		defer cancel()
		var stderr bytes.Buffer
		command := execCommandWithInput{runner: m.runner, input: reader}
		if err := command.Run(ctx, "docker", args, nil, io.Discard, &stderr); err != nil {
			return fmt.Errorf("恢复 PostgreSQL：%s", strings.TrimSpace(stderr.String()))
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.config.StepTimeout)
	defer cancel()
	// args 已在上方由 databaseExecArgs 生成（兼容 container: 前缀的外置数据库容器），
	// 官方侧在这里重新声明 args 会与上限作用域重名，故不采纳。
	var stderr bytes.Buffer
	command := execCommandWithInput{runner: m.runner, input: reader}
	if err := command.Run(ctx, "docker", args, []string{"CANVAS_IMAGE_TAG=" + strings.TrimPrefix(backup.Version, "v")}, io.Discard, &stderr); err != nil {
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return fmt.Errorf("恢复 PostgreSQL：%s：%w", detail, err)
		}
		return fmt.Errorf("恢复 PostgreSQL：%w", err)
	}
	return nil
}

type execCommandWithInput struct {
	runner commandRunner
	input  io.Reader
}

func (c execCommandWithInput) Run(ctx context.Context, name string, args, environment []string, stdout, stderr io.Writer) error {
	runner, ok := c.runner.(stdinRunner)
	if !ok {
		return errors.New("当前命令执行器不支持标准输入")
	}
	return runner.RunWithInput(ctx, name, args, environment, c.input, stdout, stderr)
}

func (m *Manager) verifyHealthy(targetVersion string) error {
	healthURL := m.healthURL()
	deadline := time.Now().Add(10 * time.Minute)
	stableSince := time.Time{}
	for time.Now().Before(deadline) {
		if err := m.checkHealthOnce(healthURL, targetVersion); err != nil {
			stableSince = time.Time{}
		} else if stableSince.IsZero() {
			stableSince = time.Now()
		} else if time.Since(stableSince) >= m.config.StableWindow {
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("目标版本 %s 未在健康检查窗口内稳定就绪", targetVersion)
}

func (m *Manager) healthURL() string {
	if configured := strings.TrimSpace(m.config.HealthURL); configured != "" {
		return configured
	}
	values, err := readEnvFile(m.envPath())
	if err != nil {
		return "http://127.0.0.1:3000/api/health/ready"
	}
	return "http://127.0.0.1:" + firstNonEmpty(values["CANVAS_HTTP_PORT"], "3000") + "/api/health/ready"
}

func (m *Manager) checkHealthOnce(healthURL, targetVersion string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
	response, err := m.httpClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("健康接口返回 HTTP %d", response.StatusCode)
	}
	var payload struct {
		Code int `json:"code"`
		Data struct {
			Build struct {
				Version string `json:"version"`
			} `json:"build"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 256<<10)).Decode(&payload); err != nil {
		return err
	}
	if payload.Code != 0 {
		return errors.New("健康接口业务状态异常")
	}
	if IsReleaseVersion(targetVersion) && payload.Data.Build.Version != "" && CompareVersions(payload.Data.Build.Version, targetVersion) != 0 {
		return fmt.Errorf("运行版本仍为 %s，期望 %s", payload.Data.Build.Version, targetVersion)
	}
	return nil
}

func readEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 %s：%w", path, err)
	}
	values := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok {
			values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), "\"")
		}
	}
	return values, nil
}

func setEnvValue(path, key, value string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	found := false
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, key+"=") {
			lines[index] = key + "=" + value
			found = true
		}
	}
	if !found {
		lines = append(lines, key+"="+value)
	}
	stat, err := os.Stat(path)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".env-*.tmp")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if err := temporary.Chmod(stat.Mode().Perm()); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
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
	return os.Rename(temporaryName, path)
}

func replaceFile(source, target string, mode os.FileMode) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if mode == 0 {
		if stat, statErr := os.Stat(target); statErr == nil {
			mode = stat.Mode().Perm()
		} else {
			mode = 0o600
		}
	}
	temporary, err := os.CreateTemp(filepath.Dir(target), ".compose-*.tmp")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if err := temporary.Chmod(mode); err != nil {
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
	return os.Rename(temporaryName, target)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
