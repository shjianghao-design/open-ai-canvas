/**
 * 导航与安全护栏。
 *
 * 目标：把渲染进程锁死在 app.topapis.cn 之内，同时保留第三方登录所需的授权域。
 * 判定顺序很重要——先放行授权域，再拦截站内禁区，最后才兜底外链外部打开。
 */

import { shell, type WebContents } from "electron";

import { APP_ORIGIN, BLOCKED_PATH_PREFIXES, TRUSTED_AUTH_HOSTS } from "./config";

function hostOf(url: string): string | null {
	try {
		return new URL(url).hostname.toLowerCase();
	} catch {
		return null;
	}
}

function originOf(url: string): string | null {
	try {
		return new URL(url).origin;
	} catch {
		return null;
	}
}

/** 是否为本站域名（含其子域）。 */
function isSameSite(host: string): boolean {
	const appHost = new URL(APP_ORIGIN).hostname.toLowerCase();
	return host === appHost || host.endsWith(`.${appHost.replace(/^www\./, "")}`);
}

/** 是否命中桌面端禁止访问的后台路径。 */
export function isBlockedPath(url: string): boolean {
	try {
		const { pathname } = new URL(url);
		return BLOCKED_PATH_PREFIXES.some(
			prefix => pathname === prefix || pathname.startsWith(`${prefix}/`),
		);
	} catch {
		return false;
	}
}

/**
 * 判断外部 URL 是否可以交给系统浏览器打开。
 * 只放行 https —— 防止 file:// / javascript: / ms-* 之类的协议被诱导执行。
 */
export function canOpenExternally(url: string): boolean {
	if (!url) return false;
	try {
		const parsed = new URL(url);
		if (parsed.protocol !== "https:") return false;
		// 本地回环地址对外部打开无意义，且可能是 OAuth 回调残留。
		return !["localhost", "127.0.0.1", "::1"].includes(parsed.hostname);
	} catch {
		return false;
	}
}

/**
 * 安装导航护栏。
 *
 * 三类行为：
 *   - 站内导航：放行，但 /admin 强制回首页。
 *   - 授权域（Google / GitHub / 微信 / LinuxDO）：在应用内放行，登录流程需要同 session 的 Cookie。
 *   - 其他外链：交给系统浏览器，应用内不加载。
 */
export function installNavigationGuard(contents: WebContents, homeUrl: string): void {
	contents.on("will-navigate", (event, url) => {
		const host = hostOf(url);
		if (!host) return;

		if (isSameSite(host)) {
			if (isBlockedPath(url)) {
				event.preventDefault();
				void contents.loadURL(homeUrl);
			}
			return;
		}

		if (TRUSTED_AUTH_HOSTS.some(trusted => host === trusted || host.endsWith(`.${trusted}`))) {
			return;
		}

		// 站外一律不接管，改由系统浏览器处理。
		event.preventDefault();
		if (canOpenExternally(url)) void shell.openExternal(url);
	});

	/**
	 * window.open / target="_blank" 的处理。
	 * 返回 { action: "deny" } 时必须同时手工 openExternal，否则链接点了没反应。
	 */
	contents.setWindowOpenHandler(({ url }) => {
		const host = hostOf(url);
		if (host && isSameSite(host) && !isBlockedPath(url)) {
			// 站内链接（如 /admin/portrait-library）在桌面端不允许开新窗口，
			// 直接在同窗口导航，保持单一窗口模型。
			void contents.loadURL(url);
			return { action: "deny" };
		}
		if (canOpenExternally(url)) void shell.openExternal(url);
		return { action: "deny" };
	});

	// 授权域内的重定向若落到未知站点，同样踢到外部浏览器，避免内嵌窗口被塞入任意页面。
	contents.on("will-redirect", (event, url) => {
		const host = hostOf(url);
		if (!host) return;
		if (isSameSite(host)) return;
		if (TRUSTED_AUTH_HOSTS.some(trusted => host === trusted || host.endsWith(`.${trusted}`))) return;
		event.preventDefault();
		if (canOpenExternally(url)) void shell.openExternal(url);
	});
}

/** 供登录窗口使用：允许授权域自由跳转，但不允许离开授权域与本站。 */
export function installAuthWindowGuard(contents: WebContents): void {
	contents.setWindowOpenHandler(({ url }) => {
		if (canOpenExternally(url)) void shell.openExternal(url);
		return { action: "deny" };
	});
}

export { originOf };