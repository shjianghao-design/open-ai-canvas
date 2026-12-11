// 资源对应的对象存储配置解析：系统存储、用户自有存储与历史位置。

package app

import (
	"errors"
	"strings"

	"gorm.io/gorm"
	"yingce/backend/internal/model"
)

func (s *Service) activeOSSSetting() (ossSettingValue, error) {
	_, setting, err := s.readOSSSetting()
	if err != nil {
		return ossSettingValue{}, err
	}
	return validateActiveOSSSetting(setting, "管理员尚未启用 OSS", "平台 OSS 配置不完整，请联系管理员")
}

func (s *Service) activeResourceOSSSetting(userID string) (ossSettingValue, string, bool, error) {
	userSetting, value, err := s.readUserOSSSetting(userID)
	if err != nil {
		return ossSettingValue{}, "", false, err
	}
	_, systemValue, err := s.readOSSSetting()
	if err != nil {
		return ossSettingValue{}, "", false, err
	}
	userAllowed := systemValue.AllowUserS3
	if userSetting != nil && value.Enabled && userAllowed {
		value, err = validateActiveOSSSetting(value, "用户 OSS 尚未启用", "你的 OSS 配置不完整")
		if err == nil {
			value, err = s.ensureResourceStorageLocation("user", userID, value)
		}
		return value, value.StorageLocationID, true, err
	}
	if !systemValue.Enabled {
		return ossSettingValue{}, "", false, nil
	}
	systemValue, err = validateActiveOSSSetting(systemValue, "管理员尚未启用 OSS", "平台 OSS 配置不完整，请联系管理员")
	if err == nil {
		systemValue, err = s.ensureResourceStorageLocation("platform", "", systemValue)
	}
	return systemValue, systemValue.StorageLocationID, true, err
}

// 所有云存储上传都登记不可变位置，不能只依赖 S3 连接测试生成的归属记录。
func (s *Service) ensureResourceStorageLocation(scope, ownerID string, value ossSettingValue) (ossSettingValue, error) {
	if value.StorageLocationID != "" {
		location, err := s.repo.StorageLocation(value.StorageLocationID)
		if err == nil && location.Scope == scope && location.OwnerID == ownerID && location.LocationDigest == storageLocationDigest(value) {
			return value, nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return value, err
		}
	}
	location, err := s.upsertStorageLocation(scope, ownerID, value)
	if err != nil {
		return value, err
	}
	value.StorageLocationID = location.ID
	return value, nil
}

func (s *Service) ossSettingForResource(userID string, resource *model.Resource) (ossSettingValue, error) {
	var setting ossSettingValue
	var err error
	if resource.StorageSettingID != "" {
		var location *model.StorageLocation
		location, setting, err = s.storageLocationValue(resource.StorageSettingID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			_, setting, err = s.readUserOSSSettingByID(userID, resource.StorageSettingID)
		}
		if err == nil {
			var current ossSettingValue
			var currentErr error
			if location != nil && location.Scope == "platform" {
				_, current, currentErr = s.readOSSSetting()
			} else {
				_, current, currentErr = s.readUserOSSSetting(userID)
			}
			if currentErr != nil {
				return ossSettingValue{}, currentErr
			}
			// 密钥固定在资源绑定的历史版本；只有存储位置完全一致时，才允许沿用当前 CDN。
			if resourceStorageMatches(current, resource) {
				setting.CDNBaseURL = current.CDNBaseURL
				// CDN 的鉴权方式和回退策略属于分发配置，而不是资源创建时的
				// 凭据。存储位置未变时沿用当前策略，避免历史资源因管理员
				// 刚补齐 CDN 鉴权配置而继续回源。
				setting.Delivery = current.Delivery
			}
		}
	} else {
		// 早期资源没有 StorageSettingID，但资源本身仍记录了 provider/endpoint/bucket。
		// 先从用户 OSS 历史版本中按存储位置反查，不能把当前七牛配置猜给历史阿里云对象。
		setting, err = s.userOSSSettingForResource(userID, resource)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			_, setting, err = s.readOSSSetting()
		}
	}
	if err != nil {
		return ossSettingValue{}, err
	}
	// 存储位置本身可能就把分发域名记成了 endpoint；同样折算回源站，
	// 否则后续所有比较都会拿 CDN 域名去比对真实源站。
	if endpointIsDeliveryHost(setting.Endpoint, setting) {
		setting.Endpoint = ""
		// 位置记录里的 endpoint 已被污染，改用当前生效配置的源站；
		// 两者描述同一个 bucket，源站地址在物理上是唯一的。
		_, currentSource, sourceErr := s.readOSSSetting()
		if sourceErr != nil {
			return ossSettingValue{}, sourceErr
		}
		setting.Endpoint = currentSource.Endpoint
	}
	resourceProvider := strings.ToLower(strings.TrimSpace(resource.Provider))
	resourceMatchesSetting := resourceStorageMatches(setting, resource)
	setting, err = ossSettingForProvider(setting, firstNonEmpty(resource.Provider, setting.Provider))
	if err != nil {
		return ossSettingValue{}, err
	}
	// 历史资源曾把 CDN 域名写进 endpoint 快照，导致 S3 SDK 向分发域名签名请求，
	// 每条读取都走一遍公网 CDN（实测同一对象 4.4s vs 直连 6ms）。
	// 分发域名只用于对外 URL，不能充当源站；命中时回落到存储位置记录的真实源站。
	setting.Endpoint = firstNonEmpty(resourceSourceEndpoint(resource.Endpoint, setting), setting.Endpoint)
	setting.Bucket = firstNonEmpty(resource.Bucket, setting.Bucket)
	if setting.Provider == volcengineTOSProvider {
		// 资源不记录地域；平台换地域后旧资源仍按自身域名里的地域签名。
		if region, ok := tosRegionFromEndpoint(setting.Endpoint); ok {
			setting.Region = region
		}
	}
	// CDN 是具体存储位置的出口，不得在 provider/endpoint/bucket 不匹配时继续沿用，
	// 否则切换到七牛后会把历史阿里云 objectKey 拼成七牛域名。
	if !resourceMatchesSetting || (resourceProvider != "" && resourceProvider != setting.Provider) {
		setting.CDNBaseURL = ""
	}
	if setting.AccessKeyID == "" || setting.AccessKeySecret == "" {
		return ossSettingValue{}, errors.New("对象存储访问密钥不可用")
	}
	return setting, nil
}

func (s *Service) userOSSSettingForResource(userID string, resource *model.Resource) (ossSettingValue, error) {
	settings, err := s.repo.UserOSSSettingsForUser(userID)
	if err != nil {
		return ossSettingValue{}, err
	}
	for index := range settings {
		value, valueErr := s.userOSSSettingValue(&settings[index])
		if valueErr != nil {
			return ossSettingValue{}, valueErr
		}
		if resourceStorageMatches(value, resource) {
			return value, nil
		}
	}
	return ossSettingValue{}, gorm.ErrRecordNotFound
}

// endpointIsDeliveryHost 判断快照里的 endpoint 是否其实是分发域名而非源站。
//
// 历史写入路径曾把 CDN 域名存进 resources.endpoint / resource_objects.endpoint，
// 于是 S3 客户端把对象请求签名打到 CDN 上：功能上仍能取到字节，但每次读取都要
// 经过公网 CDN（实测 2~4MB 原图 3.4~5.5s，同对象 MinIO 直连 6ms），缩略图回填
// 的 20s 单条超时会成批失败。CDN 只负责对外交付，绝不能作为源站。
//
// 判定依据是「快照 endpoint 与配置的 CDNBaseURL 同源」：只要是把 CDN 地址当源站
// 存下来的历史行都会命中，与具体域名无关。
func endpointIsDeliveryHost(endpoint string, setting ossSettingValue) bool {
	endpoint = strings.TrimSpace(endpoint)
	delivery := strings.TrimSpace(setting.CDNBaseURL)
	if endpoint == "" || delivery == "" {
		return false
	}
	return strings.EqualFold(strings.TrimRight(endpoint, "/"), strings.TrimRight(delivery, "/"))
}

func resourceStorageMatches(setting ossSettingValue, resource *model.Resource) bool {
	if resource == nil {
		return false
	}
	setting = normalizeOSSSetting(setting)
	// 资源快照可能把分发域名当成了 endpoint；比较存储身份前必须折算回源站，
	// 否则同一位置会被判成「不同存储」，进而错误地丢失该位置的 CDN 分发配置。
	// 折算为空表示「快照没记录源站」，此时以配置里的源站为准——两者描述同一个 bucket。
	endpoint := resourceSourceEndpoint(resource.Endpoint, setting)
	if endpoint == "" {
		endpoint = setting.Endpoint
	}
	return setting.Provider == strings.ToLower(strings.TrimSpace(resource.Provider)) &&
		setting.Endpoint == strings.TrimRight(strings.TrimSpace(endpoint), "/") &&
		setting.Bucket == strings.TrimSpace(resource.Bucket)
}

// resourceSourceEndpoint 把资源快照里的 endpoint 折算成真实源站地址。
// 快照等于配置的 CDNBaseURL 时，它记录的是分发出口而不是源站，返回空串让调用方
// 回落到配置里的源站；其余情况原样返回（历史资源可能指向已下线的旧源站）。
func resourceSourceEndpoint(endpoint string, setting ossSettingValue) string {
	if endpointIsDeliveryHost(endpoint, setting) {
		return ""
	}
	return endpoint
}

func ossSettingForProvider(setting ossSettingValue, provider string) (ossSettingValue, error) {
	setting = normalizeOSSSetting(setting)
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" || provider == setting.Provider {
		return setting, nil
	}
	credentials, ok := setting.ArchivedCredentials[provider]
	if !ok || credentials.AccessKeyID == "" || credentials.AccessKeySecret == "" {
		return ossSettingValue{}, errors.New("历史对象存储访问密钥不可用")
	}
	setting.Provider = provider
	setting.AccessKeyID = credentials.AccessKeyID
	setting.AccessKeySecret = credentials.AccessKeySecret
	return setting, nil
}

func validateActiveOSSSetting(setting ossSettingValue, disabledMessage string, incompleteMessage string) (ossSettingValue, error) {
	setting = normalizeOSSSetting(setting)
	if !setting.Enabled {
		return ossSettingValue{}, BadAuthRequest(disabledMessage)
	}
	if !supportedOSSProvider(setting.Provider) {
		return ossSettingValue{}, BadAuthRequest(unsupportedOSSProviderMessage)
	}
	if setting.Bucket == "" || setting.Endpoint == "" || setting.AccessKeyID == "" || setting.AccessKeySecret == "" {
		return ossSettingValue{}, BadAuthRequest(incompleteMessage)
	}
	return setting, nil
}
