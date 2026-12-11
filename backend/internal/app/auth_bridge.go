package app

import (
	"context"
	"os"
	"strings"
	"time"

	"yingce/backend/internal/auth"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
)

const SessionCookieName = auth.SessionCookieName

type (
	EmailCodeCooldownError      = auth.EmailCodeCooldownError
	RegisterRequest             = auth.RegisterRequest
	LoginRequest                = auth.LoginRequest
	LoginContext                = auth.LoginContext
	PublicAuthSettings          = auth.PublicAuthSettings
	AuthSessionResult           = auth.AuthSessionResult
	AuthUser                    = auth.AuthUser
	RegistrationSettingRequest  = auth.RegistrationSettingRequest
	PublicRegistrationSetting   = auth.PublicRegistrationSetting
	CaptchaSettingRequest       = auth.CaptchaSettingRequest
	PublicCaptchaSetting        = auth.PublicCaptchaSetting
	EmailCodeRequest            = auth.EmailCodeRequest
	PasswordResetRequest        = auth.PasswordResetRequest
	EmailSettingRequest         = auth.EmailSettingRequest
	PublicEmailSetting          = auth.PublicEmailSetting
	EmailLogQuery               = auth.EmailLogQuery
	EmailLogPage                = auth.EmailLogPage
	LinuxDOSettingRequest       = auth.LinuxDOSettingRequest
	PublicLinuxDOSetting        = auth.PublicLinuxDOSetting
	LinuxDOCallbackResult       = auth.OAuthCallbackResult
	WeChatSettingRequest        = auth.WeChatSettingRequest
	PublicWeChatSetting         = auth.PublicWeChatSetting
	WeChatQRCode                = auth.WeChatQRCode
	WeChatLoginStatus           = auth.WeChatLoginStatus
	GoogleSettingRequest        = auth.GoogleSettingRequest
	PublicGoogleSetting         = auth.PublicGoogleSetting
	GoogleCallbackResult        = auth.GoogleCallbackResult
	LibTVSettingRequest         = auth.LibTVSettingRequest
	PublicLibTVSetting          = auth.PublicLibTVSetting
	LibTVConnectStartRequest    = auth.LibTVConnectStartRequest
	LibTVConnectStartResult     = auth.LibTVConnectStartResult
	LibTVConnectCompleteRequest = auth.LibTVConnectCompleteRequest
	LibTVImportRequest          = auth.LibTVImportRequest
	LibTVImportResult           = auth.LibTVImportResult
	LibTVCanvasConnection       = auth.LibTVCanvasConnection
	LibTVCanvasNode             = auth.LibTVCanvasNode
	LibTVImportIssue            = auth.LibTVImportIssue
	LibTVImportMetadata         = auth.LibTVImportMetadata
	LibTVImportWarning          = auth.LibTVImportWarning
	TapNowImportRequest         = auth.TapNowImportRequest
	TapNowImportResult          = auth.TapNowImportResult
	TapNowCanvasConnection      = auth.TapNowCanvasConnection
	TapNowCanvasNode            = auth.TapNowCanvasNode
	TapNowImportIssue           = auth.TapNowImportIssue
	TapNowImportMetadata        = auth.TapNowImportMetadata
	TapNowImportWarning         = auth.TapNowImportWarning
	JimengImportRequest         = auth.JimengImportRequest
	JimengImportResult          = auth.JimengImportResult
	JimengCanvasConnection      = auth.JimengCanvasConnection
	JimengCanvasNode            = auth.JimengCanvasNode
	JimengImportIssue           = auth.JimengImportIssue
	JimengImportMetadata        = auth.JimengImportMetadata
	JimengImportWarning         = auth.JimengImportWarning
	JimengMedia                 = auth.JimengMedia
	JimengMediaRequest          = auth.JimengMediaRequest
	JimengResolvedMedia         = auth.JimengResolvedMedia
)

type authHost struct {
	svc *Service
}

func (h authHost) RequireAdmin(user *model.User) error {
	if h.svc == nil {
		return nil
	}
	return h.svc.RequireAdmin(user)
}

func (h authHost) EncryptSecret(value string) (string, error) {
	if h.svc == nil {
		return value, nil
	}
	return h.svc.encryptSettingSecret(value)
}

func (h authHost) DecryptSecret(value string) (string, error) {
	if h.svc == nil {
		return value, nil
	}
	return h.svc.decryptSettingSecret(value)
}

func (h authHost) SettingsEncryptionKey() ([]byte, error) {
	if h.svc == nil {
		return nil, nil
	}
	return h.svc.settingsEncryptionKey()
}

func (h authHost) BrandName() string {
	if h.svc == nil {
		return auth.DefaultBrandName
	}
	return h.svc.appearanceBrandName()
}

// PublicBaseURL 用于拼装第三方登录回调地址。优先取管理员在存储设置里配置的
// 公网访问地址，其次取环境变量；两者都没有时返回空，由调用方退化为相对路径。
func (h authHost) PublicBaseURL() string {
	if h.svc == nil {
		return ""
	}
	if _, setting, err := h.svc.readOSSSetting(); err == nil {
		if value := strings.TrimSpace(setting.PublicBaseURL); value != "" {
			return strings.TrimRight(value, "/")
		}
	}
	return strings.TrimRight(strings.TrimSpace(os.Getenv("CANVAS_PUBLIC_BASE_URL")), "/")
}

func (h authHost) EnsureSignupBonus(userID string) error {
	if h.svc == nil {
		return nil
	}
	return h.svc.ensureSignupBonus(userID)
}

// EnsureMerchantAssignment 注册后把用户归属到平台自营商户（多商户栈）。
// 代理子域注册走的是另一条路径，归属到对应代理商户。
func (h authHost) EnsureMerchantAssignment(userID string, sourceSiteID string) error {
	if h.svc == nil {
		return nil
	}
	_, err := h.svc.repo.AssignUserToPlatformMerchant(nil, userID, sourceSiteID)
	return err
}

// BindReferral 绑定推广关系（主线推广中心）。
func (h authHost) BindReferral(inviteeID string, code string) {
	if h.svc == nil {
		return
	}
	h.svc.bindReferral(inviteeID, code)
}
func (h authHost) RecordActivity(userID string, event string, count int) {
	if h.svc == nil {
		return
	}
	h.svc.recordActivity(userID, event, count)
}

func (h authHost) AllowRequest(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	if h.svc == nil {
		return true, nil
	}
	return h.svc.AllowRequest(ctx, key, limit, window)
}

func (h authHost) RequestRetryAfter(ctx context.Context, key string, window time.Duration) time.Duration {
	if h.svc == nil {
		return 0
	}
	return h.svc.RequestRetryAfter(ctx, key, window)
}

func (s *Service) authDomain() *auth.Service {
	if s == nil {
		return auth.New(nil, nil, nil)
	}
	if s.auth != nil {
		return s.auth
	}
	domain := auth.New(s.repo, authHost{svc: s}, nil)
	domain.SetSMSDelivery(s.smsDomain())
	return domain
}

func (s *Service) PublicAuthSettings() (*PublicAuthSettings, error) {
	return s.authDomain().PublicAuthSettings()
}

func (s *Service) Register(req RegisterRequest) (*AuthSessionResult, error) {
	return s.authDomain().Register(req)
}

func (s *Service) Login(req LoginRequest) (*AuthSessionResult, error) {
	return s.authDomain().Login(req)
}

func (s *Service) LoginRateLimitSubject(account string) (string, error) {
	return s.authDomain().LoginRateLimitSubject(account)
}

func (s *Service) Logout(cookieValue string, contexts ...LoginContext) error {
	return s.authDomain().Logout(cookieValue, contexts...)
}

func (s *Service) LogoutForExpectedUser(cookieValue, expectedUserID string, contexts ...LoginContext) error {
	return s.authDomain().LogoutForExpectedUser(cookieValue, expectedUserID, contexts...)
}

func (s *Service) CurrentUser(cookieValue string) (*model.User, error) {
	return s.authDomain().CurrentUser(cookieValue)
}

func (s *Service) PublicAuthUser(user *model.User) (AuthUser, error) {
	return s.authDomain().PublicAuthUser(user)
}

func (s *Service) AdminRegistrationSetting(actor *model.User) (*PublicRegistrationSetting, error) {
	return s.authDomain().AdminRegistrationSetting(actor)
}

func (s *Service) UpdateRegistrationSetting(actor *model.User, req RegistrationSettingRequest) (*PublicRegistrationSetting, error) {
	return s.authDomain().UpdateRegistrationSetting(actor, req)
}

func (s *Service) AdminCaptchaSetting(actor *model.User) (*PublicCaptchaSetting, error) {
	return s.authDomain().AdminCaptchaSetting(actor)
}

func (s *Service) UpdateCaptchaSetting(actor *model.User, req CaptchaSettingRequest) (*PublicCaptchaSetting, error) {
	return s.authDomain().UpdateCaptchaSetting(actor, req)
}

func (s *Service) RegistrationEnabled() (bool, error) {
	return s.authDomain().RegistrationEnabled()
}

func (s *Service) SendPasswordResetEmailCode(req EmailCodeRequest) error {
	return s.authDomain().SendPasswordResetEmailCode(req)
}

func (s *Service) ResetPassword(req PasswordResetRequest) error {
	return s.authDomain().ResetPassword(req)
}

func (s *Service) AdminEmailSetting(actor *model.User) (*PublicEmailSetting, error) {
	return s.authDomain().AdminEmailSetting(actor)
}

func (s *Service) UpdateEmailSetting(actor *model.User, req EmailSettingRequest) (*PublicEmailSetting, error) {
	return s.authDomain().UpdateEmailSetting(actor, req)
}

func (s *Service) EmailEnabled() (bool, error) {
	return s.authDomain().EmailEnabled()
}

func (s *Service) SendRegistrationEmailCode(req EmailCodeRequest) error {
	return s.authDomain().SendRegistrationEmailCode(req)
}

// AgentApprovedEmailBodyForApp / AgentRejectedEmailBodyForApp 代理审核通知邮件正文。
func AgentApprovedEmailBodyForApp(brandName string, applicantName string, domain string, vipBps int64) string {
	return auth.AgentApprovedEmailBody(brandName, applicantName, domain, vipBps)
}

func AgentRejectedEmailBodyForApp(brandName string, applicantName string, reason string) string {
	return auth.AgentRejectedEmailBody(brandName, applicantName, reason)
}

func (s *Service) VerifyRegistrationEmailCode(email string, rawCode string) (*model.EmailVerificationCode, error) {
	return s.authDomain().VerifyRegistrationEmailCode(email, rawCode)
}

func (s *Service) AdminLinuxDOSetting(actor *model.User) (*PublicLinuxDOSetting, error) {
	return s.authDomain().AdminLinuxDOSetting(actor)
}

func (s *Service) UpdateLinuxDOSetting(actor *model.User, req LinuxDOSettingRequest) (*PublicLinuxDOSetting, error) {
	return s.authDomain().UpdateLinuxDOSetting(actor, req)
}

func (s *Service) LinuxDOEnabled() bool {
	return s.authDomain().LinuxDOEnabled()
}

func (s *Service) BeginLinuxDOLogin(nextPath string, acceptedTerms bool, sourceSiteID string) (string, error) {
	return s.authDomain().BeginLinuxDOLogin(nextPath, acceptedTerms, sourceSiteID)
}

func (s *Service) CompleteLinuxDOLogin(stateValue string, code string, cookieValue string, contexts ...LoginContext) (*LinuxDOCallbackResult, error) {
	return s.authDomain().CompleteLinuxDOLogin(stateValue, code, cookieValue, contexts...)
}

func (s *Service) BeginOIDCLogin(ctx context.Context, next string, acceptedTerms bool) (string, string, error) {
	return s.authDomain().BeginOIDCLogin(ctx, next, acceptedTerms)
}

func (s *Service) CompleteOIDCLogin(ctx context.Context, state, code string, login LoginContext) (*auth.OAuthCallbackResult, error) {
	return s.authDomain().CompleteOIDCLogin(ctx, state, code, login)
}

func (s *Service) AdminWeChatSetting(actor *model.User) (*PublicWeChatSetting, error) {
	return s.authDomain().AdminWeChatSetting(actor)
}

func (s *Service) UpdateWeChatSetting(actor *model.User, req WeChatSettingRequest) (*PublicWeChatSetting, error) {
	return s.authDomain().UpdateWeChatSetting(actor, req)
}

func (s *Service) WeChatEnabled() bool {
	return s.authDomain().WeChatEnabled()
}

func (s *Service) BeginWeChatLogin(ctx context.Context, nextPath string, acceptedTerms bool, sourceSiteID string) (*WeChatQRCode, error) {
	return s.authDomain().BeginWeChatLogin(ctx, nextPath, acceptedTerms, sourceSiteID)
}

func (s *Service) WeChatLoginStatus(ctx context.Context, loginToken string, contexts ...LoginContext) (*WeChatLoginStatus, error) {
	return s.authDomain().WeChatLoginStatus(ctx, loginToken, contexts...)
}

func (s *Service) VerifyWeChatSignature(signature, timestamp, nonce, echostr string) (string, error) {
	return s.authDomain().VerifyWeChatSignature(signature, timestamp, nonce, echostr)
}

func (s *Service) HandleWeChatEvent(ctx context.Context, raw []byte) error {
	return s.authDomain().HandleWeChatEvent(ctx, raw)
}

func (s *Service) AdminGoogleSetting(actor *model.User) (*PublicGoogleSetting, error) {
	return s.authDomain().AdminGoogleSetting(actor)
}

func (s *Service) UpdateGoogleSetting(actor *model.User, req GoogleSettingRequest) (*PublicGoogleSetting, error) {
	return s.authDomain().UpdateGoogleSetting(actor, req)
}

func (s *Service) GoogleEnabled() bool {
	return s.authDomain().GoogleEnabled()
}

func (s *Service) BeginGoogleLogin(nextPath string, acceptedTerms bool, sourceSiteID string) (string, error) {
	return s.authDomain().BeginGoogleLogin(nextPath, acceptedTerms, sourceSiteID)
}

func (s *Service) CompleteGoogleLogin(ctx context.Context, stateValue, code string, contexts ...LoginContext) (*GoogleCallbackResult, error) {
	return s.authDomain().CompleteGoogleLogin(ctx, stateValue, code, contexts...)
}

func (s *Service) AdminLibTVSetting(actor *model.User) (*PublicLibTVSetting, error) {
	return s.authDomain().AdminLibTVSetting(actor)
}

func (s *Service) UpdateLibTVSetting(actor *model.User, req LibTVSettingRequest) (*PublicLibTVSetting, error) {
	return s.authDomain().UpdateLibTVSetting(actor, req)
}

func (s *Service) TestLibTV(actor *model.User, projectUUID string) error {
	return s.authDomain().TestLibTV(actor, projectUUID)
}

func (s *Service) ImportLibTV(userID, canvasProjectID, projectUUID string) (*LibTVImportResult, error) {
	return s.authDomain().ImportLibTV(userID, canvasProjectID, projectUUID)
}

func (s *Service) StartLibTVOAuth(actor *model.User, req LibTVConnectStartRequest) (*LibTVConnectStartResult, error) {
	return s.authDomain().StartLibTVOAuth(actor, req)
}

func (s *Service) CompleteLibTVOAuth(actor *model.User, req LibTVConnectCompleteRequest) (*PublicLibTVSetting, error) {
	return s.authDomain().CompleteLibTVOAuth(actor, req)
}

func (s *Service) CompleteLibTVOAuthCallback(code, state, errorCode, errorDescription string) (string, int, error) {
	return s.authDomain().CompleteLibTVOAuthCallback(code, state, errorCode, errorDescription)
}

func (s *Service) DisconnectLibTV(actor *model.User) (*PublicLibTVSetting, error) {
	return s.authDomain().DisconnectLibTV(actor)
}

func (s *Service) ImportTapNow(userID, canvasProjectID, shareID string) (*TapNowImportResult, error) {
	return s.authDomain().ImportTapNow(userID, canvasProjectID, shareID)
}

func (s *Service) ImportJimeng(userID, canvasProjectID, projectID string) (*JimengImportResult, error) {
	return s.authDomain().ImportJimeng(userID, canvasProjectID, projectID)
}

func (s *Service) ResolveJimengMedia(userID, canvasProjectID, projectID string, resourceIDs []string) ([]JimengResolvedMedia, error) {
	return s.authDomain().ResolveJimengMedia(userID, canvasProjectID, projectID, resourceIDs)
}

func hashPassword(password string) (string, error) {
	return auth.HashPassword(password)
}

func normalizeUsername(value string) string {
	return auth.NormalizeUsername(value)
}

func normalizeEmail(value string) string {
	return auth.NormalizeEmail(value)
}

func normalizeDisplayName(value string, fallback string) string {
	return auth.NormalizeDisplayName(value, fallback)
}

func validateUsername(value string) error {
	return auth.ValidateUsername(value)
}

func validatePassword(value string) error {
	return auth.ValidatePassword(value)
}

func validateEmail(value string) error {
	return auth.ValidateEmail(value)
}

func hashToken(token string) string {
	return auth.HashToken(token)
}

// UserByID 按主键读取用户，供 MCP Bearer 鉴权把令牌归属还原为账号。
// 只返回启用状态的账号；禁用账号等同于鉴权失败。
func (s *Service) UserByID(userID string) (*model.User, error) {
	if userID == "" {
		return nil, kernel.Unauthorized("缺少用户标识")
	}
	user, err := s.repo.User(userID)
	if err != nil {
		return nil, kernel.Unauthorized("账号不存在")
	}
	if user.Status != model.UserStatusActive {
		return nil, kernel.Forbidden("该账号已被禁用")
	}
	return user, nil
}

// UserFromCookie 用平台会话 Cookie 还原用户，供 OAuth 授权页复用登录态。
func (s *Service) UserFromCookie(cookieValue string) (*model.User, error) {
	return s.CurrentUser(cookieValue)
}

func randomToken() string {
	return auth.RandomToken()
}

func (s *Service) AdminEmailLogs(actor *model.User, query EmailLogQuery, page, pageSize int) (*EmailLogPage, error) {
	return s.authDomain().AdminEmailLogs(actor, query, page, pageSize)
}

func (s *Service) SendTestEmail(actor *model.User, recipient string) error {
	return s.authDomain().SendTestEmail(actor, recipient)
}
