/**
 * 全局配置。
 *
 * 环境变量优先级高于内置默认值，便于测试环境 / 灰度调试时复用同一份安装包。
 * 注意：APP_ORIGIN 一旦变更，会话 Cookie 的 Domain 语义随之变化，必须同步确认后端
 * sessionCookieDomain() 的放宽规则，否则会出现「登录成功立刻未登录」。
 */

function env(name: string): string | undefined {
	const value = process.env[name]?.trim();
	return value ? value : undefined;
}

/** 站点主 origin。桌面端所有同源资源均从此 origin 提供服务。 */
export const APP_ORIGIN = env("YINGCE_APP_ORIGIN") ?? "https://app.topapis.cn";

/** API 基址。当前与站点同源；若未来拆分独立 API 域，仅需改此处。 */
export const API_ORIGIN = env("YINGCE_API_ORIGIN") ?? APP_ORIGIN;

/** 会话 Cookie 名，须与 backend/internal/auth/auth.go 保持一致。 */
export const SESSION_COOKIE = "open_ai_canvas_session";

/**
 * 主窗口与登录窗口共用的持久化 partition。
 *
 * 抽成常量是因为线路择优模块也要用它读写 cookie jar（跨域线路需要手动搬运会话
 * Cookie）。若两处各写一份字面量，任何一次改动都可能让择路模块读到另一个空 jar，
 * 表现为「切到跨境线路后登录态消失」。
 */
export const SESSION_PARTITION = "persist:yingce";

/** 开发模式：跳过本地静态服务，直接连 Vite dev server。 */
export const IS_DEV = process.env.YINGCE_DESKTOP_DEV === "1";

/**
 * 更新源。刻意不指向 cdn.topapis.cn —— 该域走 Cloudflare 隧道，
 * 历史实测 TTFB 3~6.5s，用于更新包分发会导致下载体验不可控。
 */
export const UPDATE_BASE_URL =
	env("YINGCE_UPDATE_URL") ?? `${APP_ORIGIN}/desktop/releases/`;

/** 后端版本协商请求头，服务端据此决定是否下发 426 强制升级。 */
export const VERSION_HEADER = "X-Desktop-Version";

/** 当前客户端版本（构建期由 scripts/build-main.mjs 注入 define）。 */
export const APP_VERSION = process.env.YINGCE_BUILD_VERSION ?? "0.0.0-dev";

/** 判定为「导航到外部网页」需放行的第三方授权域。 */
export const TRUSTED_AUTH_HOSTS = [
	"accounts.google.com",
	"accounts.youtube.com",
	"github.com",
	"open.weixin.qq.com",
	"long.open.weixin.qq.com",
	"res.wx.qq.com",
	"connect.linux.do",
	"linux.do",
	"challenges.cloudflare.com",
	"www.google.com",
	"recaptcha.net",
	"www.recaptcha.net",
];

/** 禁止在桌面端访问的后台路径前缀。 */
export const BLOCKED_PATH_PREFIXES = ["/admin"];