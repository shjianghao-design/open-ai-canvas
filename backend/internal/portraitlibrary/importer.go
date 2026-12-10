package portraitlibrary

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/outbound"
)

// ImportRequest 是一次模特包导入。Ages 必须显式列出要导入的年龄段，避免误导入整包。
type ImportRequest struct {
	Data    []byte
	BaseURL string
	Ages    []string
}

type ImportAge struct {
	Name     string `json:"name"`
	Count    int    `json:"count"`
	Imported bool   `json:"imported"`
}

type ImportResult struct {
	Source  model.PortraitLibrarySource `json:"source"`
	Format  string                      `json:"format"`
	Total   int                         `json:"total"`
	Created int                         `json:"created"`
	Updated int                         `json:"updated"`
	Skipped int                         `json:"skipped"`
	Invalid []string                    `json:"invalid,omitempty"`
	Ages    []ImportAge                 `json:"ages"`
}

type importEntry struct {
	key      string
	group    string
	code     string
	age      string
	gender   string
	name     string
	shot     string
	thumb    string
	image    string
	keywords []string
}

type importPack struct {
	format  string
	source  model.PortraitLibrarySource
	entries []importEntry
	invalid []string
}

// genericPack 是影策通用模特包：{"format":"yingce-portrait-library","version":1,"source":{...},"items":[...]}。
type genericPack struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	Source  struct {
		Key         string `json:"key"`
		Name        string `json:"name"`
		Attribution string `json:"attribution"`
		Homepage    string `json:"homepage"`
		BaseURL     string `json:"baseUrl"`
	} `json:"source"`
	Items []struct {
		Key      string   `json:"key"`
		Group    string   `json:"group"`
		Code     string   `json:"code"`
		Age      string   `json:"age"`
		Gender   string   `json:"gender"`
		Name     string   `json:"name"`
		Shot     string   `json:"shot"`
		Thumb    string   `json:"thumb"`
		Image    string   `json:"image"`
		Keywords []string `json:"keywords"`
	} `json:"items"`
}

func parseImportPack(data []byte) (*importPack, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if len(data) == 0 {
		return nil, kernel.BadAuthRequest("导入文件为空")
	}
	if data[0] != '{' {
		return nil, kernel.BadAuthRequest(fmt.Sprintf("模特库只接受影策通用模特包（format=%q 的 JSON 对象）", PackFormat))
	}
	var raw genericPack
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, kernel.BadAuthRequest("无法解析模特包 JSON")
	}
	if raw.Format != PackFormat || raw.Version != 1 {
		return nil, kernel.BadAuthRequest(fmt.Sprintf("模特包须声明 format=%q、version=1", PackFormat))
	}
	key := strings.TrimSpace(raw.Source.Key)
	if !validSourceKey(key) || key == SourceCustom {
		return nil, kernel.BadAuthRequest("模特包 source.key 只能使用 2–64 位小写字母、数字、- 或 _，且不能为 custom")
	}
	name := clip(raw.Source.Name, 120)
	if name == "" {
		name = key
	}
	pack := &importPack{format: PackFormat, source: model.PortraitLibrarySource{
		Key: key, Name: name, Attribution: clip(raw.Source.Attribution, 300), Homepage: clip(raw.Source.Homepage, 500), BaseURL: strings.TrimSpace(raw.Source.BaseURL),
	}}
	for _, item := range raw.Items {
		group := strings.TrimSpace(item.Group)
		if group == "" {
			group = item.Key
		}
		pack.entries = append(pack.entries, importEntry{
			key: item.Key, group: group, code: item.Code, age: item.Age, gender: item.Gender,
			name: item.Name, shot: item.Shot, thumb: item.Thumb, image: item.Image, keywords: item.Keywords,
		})
	}
	return pack, nil
}

func validSourceKey(key string) bool {
	if len(key) < 2 || len(key) > 64 {
		return false
	}
	for _, char := range key {
		if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-' || char == '_') {
			return false
		}
	}
	return true
}

func clip(value string, limit int) string {
	value = strings.TrimSpace(strings.Map(func(char rune) rune {
		if unicode.IsControl(char) {
			return -1
		}
		return char
	}, value))
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	return string([]rune(value)[:limit])
}

func normalizeAge(value string) string {
	value = clip(value, 40)
	if value == "" {
		return defaultAge
	}
	if alias, ok := ageAliases[strings.ToLower(value)]; ok {
		return alias
	}
	return value
}

func normalizeGender(value string) string {
	value = clip(value, 40)
	if value == "" {
		return "女童"
	}
	return value
}

func normalizeShot(value string) string {
	value = clip(value, 20)
	if value == "" {
		return shotOrder[0]
	}
	if alias, ok := shotAliases[strings.ToLower(value)]; ok {
		return alias
	}
	return value
}

func searchText(parts ...string) string {
	joined := strings.ToLower(strings.Join(parts, " "))
	for len(joined) > 1000 {
		_, size := utf8.DecodeLastRuneInString(joined)
		joined = joined[:len(joined)-size]
	}
	return joined
}

// parseBaseURL 校验图片来源根地址；导入时解析一次 DNS，实际下载时出站客户端仍按 SSRF 策略逐次拦截。
func parseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if len(raw) > 500 {
		return nil, kernel.BadAuthRequest("图片来源地址过长")
	}
	parsed, err := validateOutboundURL(raw)
	if err != nil {
		return nil, err
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, kernel.BadAuthRequest("图片来源地址不能包含查询参数")
	}
	if !strings.HasSuffix(parsed.Path, "/") {
		parsed.Path += "/"
	}
	return parsed, nil
}

// validateOutboundURL 把出站校验的参数错误转成 400，其余错误（如 DNS 失败）保持原样。
func validateOutboundURL(raw string) (*url.URL, error) {
	parsed, err := outbound.ValidateOutboundURL(raw)
	var invalid *outbound.BadRequestError
	if errors.As(err, &invalid) {
		return nil, kernel.BadAuthRequest(invalid.Message)
	}
	return parsed, err
}

// resolveRemote 把条目里的相对路径拼到来源根地址；绝对地址只允许 http/https。
func resolveRemote(base *url.URL, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if len(ref) > 600 || strings.ContainsAny(ref, "\\\x00") {
		return "", fmt.Errorf("图片路径无效")
	}
	parsed, err := url.Parse(ref)
	if err != nil {
		return "", fmt.Errorf("图片路径无效")
	}
	if parsed.Scheme != "" || parsed.Host != "" {
		if parsed.Scheme != "https" && parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil {
			return "", fmt.Errorf("图片地址只支持 http/https")
		}
		return parsed.String(), nil
	}
	if base == nil {
		return "", fmt.Errorf("缺少图片来源地址")
	}
	if strings.HasPrefix(ref, "/") || strings.Contains(ref, "..") {
		return "", fmt.Errorf("图片路径不能以 / 开头或包含 ..")
	}
	return base.ResolveReference(parsed).String(), nil
}

// Import 解析并写入模特包：新条目进入待同步，已有条目只更新元数据，已同步的图片保持不动。
func (s *Service) Import(actor *model.User, req ImportRequest) (*ImportResult, error) {
	if err := s.admin.RequireAdmin(actor); err != nil {
		return nil, err
	}
	if int64(len(req.Data)) > MaxImportBytes {
		return nil, kernel.BadAuthRequest("导入文件不能超过 16 MB")
	}
	pack, err := parseImportPack(req.Data)
	if err != nil {
		return nil, err
	}
	if len(pack.entries) > maxImportItems {
		return nil, kernel.BadAuthRequest(fmt.Sprintf("单次最多导入 %d 条模特", maxImportItems))
	}
	baseRaw := strings.TrimSpace(req.BaseURL)
	if baseRaw == "" {
		baseRaw = pack.source.BaseURL
	}
	base, err := parseBaseURL(baseRaw)
	if err != nil {
		return nil, err
	}
	if base != nil {
		pack.source.BaseURL = base.String()
	} else {
		pack.source.BaseURL = ""
	}
	selected := map[string]bool{}
	for _, age := range req.Ages {
		if age = normalizeAge(age); age != "" {
			selected[age] = true
		}
	}
	if len(selected) == 0 {
		return nil, kernel.BadAuthRequest("请至少选择一个要导入的年龄段")
	}

	result := &ImportResult{Format: pack.format, Total: len(pack.entries)}
	ageIndex := map[string]int{}
	type candidate struct {
		entry       importEntry
		order       int
		remoteThumb string
		remoteImage string
	}
	candidates := make([]candidate, 0, len(pack.entries))
	seen := map[string]bool{}
	invalid := func(index int, reason string) {
		result.Skipped++
		if len(result.Invalid) < 8 {
			result.Invalid = append(result.Invalid, fmt.Sprintf("第 %d 条：%s", index+1, reason))
		}
	}
	for index, entry := range pack.entries {
		entry.key = clip(entry.key, 160)
		entry.name = clip(entry.name, 160)
		entry.age = normalizeAge(entry.age)
		entry.gender = normalizeGender(entry.gender)
		entry.code = clip(entry.code, 40)
		entry.shot = normalizeShot(entry.shot)
		entry.group = clip(entry.group, 160)
		if entry.group == "" {
			entry.group = entry.key
		}
		position, known := ageIndex[entry.age]
		if !known {
			position = len(result.Ages)
			ageIndex[entry.age] = position
			result.Ages = append(result.Ages, ImportAge{Name: entry.age, Imported: selected[entry.age]})
		}
		result.Ages[position].Count++
		if !selected[entry.age] {
			continue
		}
		if entry.key == "" || entry.name == "" {
			invalid(index, "缺少 ID 或名称")
			continue
		}
		if seen[entry.key] {
			invalid(index, "ID 重复："+entry.key)
			continue
		}
		remoteImage, err := resolveRemote(base, entry.image)
		if err != nil || remoteImage == "" {
			reason := "缺少原图路径"
			if err != nil {
				reason = err.Error()
			}
			invalid(index, reason)
			continue
		}
		remoteThumb, err := resolveRemote(base, entry.thumb)
		if err != nil {
			invalid(index, err.Error())
			continue
		}
		seen[entry.key] = true
		candidates = append(candidates, candidate{entry: entry, order: index, remoteThumb: remoteThumb, remoteImage: remoteImage})
	}
	if len(candidates) == 0 {
		return nil, kernel.BadAuthRequest("所选年龄段里没有可导入的模特")
	}

	keys := make([]string, 0, len(candidates))
	for _, item := range candidates {
		keys = append(keys, item.entry.key)
	}
	existing, err := s.repo.PortraitLibraryItemsByExternalKeys(pack.source.Key, keys)
	if err != nil {
		return nil, err
	}
	orders := make(map[string]int, len(candidates))
	for _, item := range candidates {
		orders[item.entry.key] = item.order
	}
	sortBase, err := s.sourceSortBase(existing, orders)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	created := make([]model.PortraitLibraryItem, 0, len(candidates))
	updated := make([]model.PortraitLibraryItem, 0)
	for _, item := range candidates {
		entry := item.entry
		record, found := existing[entry.key]
		if !found {
			record = model.PortraitLibraryItem{ID: kernel.NewID(), SourceKey: pack.source.Key, ExternalKey: entry.key, Enabled: true, Status: model.PortraitLibraryStatusPending, CreatedBy: actor.ID, CreatedAt: now}
		}
		record.GroupKey = pack.source.Key + ":" + entry.group
		record.Code = entry.code
		record.Age = entry.age
		record.Gender = entry.gender
		record.Shot = entry.shot
		record.Name = entry.name
		record.SearchText = searchText(append([]string{entry.name, entry.age, entry.gender, entry.shot, entry.code, entry.key}, entry.keywords...)...)
		record.SortOrder = sortBase + item.order
		record.RemoteThumb = item.remoteThumb
		record.RemoteImage = item.remoteImage
		record.UpdatedAt = now
		if record.Status == model.PortraitLibraryStatusFailed {
			// 换了来源地址或重新导入后让失败条目重新排队。
			record.Status = model.PortraitLibraryStatusPending
			record.Error = ""
		}
		if found {
			updated = append(updated, record)
		} else {
			created = append(created, record)
		}
	}
	source := pack.source
	source.CreatedBy = actor.ID
	source.CreatedAt = now
	source.UpdatedAt = now
	if err := s.repo.SavePortraitLibraryImport(&source, created, updated); err != nil {
		return nil, err
	}
	result.Source = source
	result.Created = len(created)
	result.Updated = len(updated)
	if err := s.admin.AppendAudit(actor, "portrait_library.import", "portrait_library_source", source.Key, fmt.Sprintf("导入模特库 %s：新增 %d，更新 %d", source.Name, result.Created, result.Updated), map[string]any{"created": result.Created, "updated": result.Updated, "skipped": result.Skipped, "ages": req.Ages}); err != nil {
		return nil, err
	}
	return result, nil
}

// sortSourceStride 给每个导入来源预留一段排序号，同一来源追加年龄段时不会插进其他来源中间。
const sortSourceStride = 100000

// sourceSortBase 让同一来源重新导入时沿用原来的排序起点，新来源从下一段排序号开始。
func (s *Service) sourceSortBase(existing map[string]model.PortraitLibraryItem, orders map[string]int) (int, error) {
	found := false
	base := 0
	for key, item := range existing {
		candidate := item.SortOrder - orders[key]
		if !found || candidate < base {
			base, found = candidate, true
		}
	}
	if found {
		return base, nil
	}
	maxOrder, err := s.repo.MaxPortraitLibrarySortOrder()
	if err != nil {
		return 0, err
	}
	return (maxOrder/sortSourceStride + 1) * sortSourceStride, nil
}