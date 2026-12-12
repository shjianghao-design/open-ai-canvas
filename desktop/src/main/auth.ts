/**
 * 登录与会话。
 *
 * 采用内嵌登录窗口，不使用系统浏览器 + PKCE loopback。理由：
 * 本站会话载体是 HttpOnly Cookie（open_ai_canvas_session），Cookie 由渲染进程所属
 * 的 Chromium 网络栈写入 Electron 持久化 cookie store。内嵌窗口与主窗口共用同一
 * session.partition，登录完成后 Cookie 天然共享，后端零改动。
 * 走系统浏览器则需要新增 /auth/desktop/exchange 换取接口，多一个待审计的攻击面。
 *
 * 必须处理的已知坑：后端在 Domain 放宽（Domain=topapis.cn）与 host-only 两种作用域下
 * 都下发过同名 Cookie。两者共存时请求会带两条同名值，后端只取第一条，表现为
 * 「登录成功但立刻未登录」。线上 nginx 已清 host-only，但桌面端是全新 cookie jar，
 * 这里仍做一次兜底清理。
 */

import { BrowserWindow, session, shell } from "electron";
import { EventEmitter } from "node:events";

import { API_ORIGIN, APP_ORIGIN, SESSION_COOKIE } from "./config";
import { installAuthWindowGuard } from "./guard";

const AUTH_PARTITION = "persist:yingce"; // 与主窗口共用同一持久化分区

export function appSession() {
	return session.fromPartition(AUTH_PARTITION);
}

/** 读取当前会话 Cookie 值，未登录返回 null。 */
export async function readSessionCookie(): Promise<string | null> {
	const cookies = await appSession().cookies.get({ name: SESSION_COOKIE });
	// 同名多条时优先取带 Domain 的那一条（后端放宽后写入的有效项）。
	const preferred =
		cookies.find(cookie => cookie.domain?.startsWith(".")) ?? cookies[0] ?? null;
	const value = preferred?.value?.trim();
	return value ? value : null;
}

/**
 * 清理重复 / 失效的同名 Cookie。
 *
 * 规则：
 *   - 存在 Domain 作用域的有效项时，删除 host-only 同名项；
 *   - 全部为空值时全部清掉。
 */
export async function normalizeSessionCookies(): Promise<void> {
	const target = appSession();
	const cookies = await target.cookies.get({ name: SESSION_COOKIE });
	if (cookies.length === 0) return;

	const domainScoped = cookies.filter(
		cookie => cookie.domain?.startsWith(".") && cookie.value?.trim(),
	);
	const hostOnly = cookies.filter(cookie => !cookie.domain?.startsWith("."));

	for (const cookie of hostOnly) {
		if (domainScoped.length > 0) {
			// 有放宽作用域的有效会话，host-only 项一定来自历史版本，删掉。
			await removeCookie(cookie.domain ?? "", cookie.path ?? "/", cookie.name, cookie.secure ?? true);
		}
	}

	// 全部为空的同名项属于残留，清掉以免后端读到空值。
	if (domainScoped.length === 0) {
		for (const cookie of cookies) {
			if (!cookie.value?.trim()) {
				await removeCookie(cookie.domain ?? "", cookie.path ?? "/", cookie.name, cookie.secure ?? true);
			}
		}
	}
}

async function removeCookie(
	domain: string,
	path: string,
	name: string,
	secure: boolean,
): Promise<void> {
	const host = domain.replace(/^\./, "");
	const url = `${secure ? "https" : "http"}://${host}${path}`;
	try {
		await appSession().cookies.remove(url, name);
	} catch (error) {
		console.warn("[auth] 清理 Cookie 失败", url, error);
	}
}

export type LoginStatus = "idle" | "waiting" | "success" | "cancelled" | "timeout" | "error";

/**
 * 登录流程控制器。
 *
 * 事件：
 *   status   状态变化
 *   changed  会话发生变化（登录 / 登出），主窗口据此重载
 */
export class AuthController extends EventEmitter {
	private loginWindow: BrowserWindow | null = null;
	private pollTimer: NodeJS.Timeout | null = null;
	private deadline = 0;
	private lastStatus: LoginStatus = "idle";

	get status(): LoginStatus {
		return this.lastStatus;
	}

	private setStatus(status: LoginStatus): void {
		this.lastStatus = status;
		this.emit("status", status);
	}

	/** 打开登录窗口并开始轮询会话 Cookie。 */
	async start(parent: BrowserWindow | null): Promise<void> {
		if (this.loginWindow && !this.loginWindow.isDestroyed()) {
			this.loginWindow.focus();
			return;
		}
		await this.stop({ keepStatus: true });

		const window = new BrowserWindow({
			width: 520,
			height: 760,
			parent: parent ?? undefined,
			modal: false,
			show: false,
			autoHideMenuBar: true,
			title: `登录 ${new URL(APP_ORIGIN).hostname}`,
			backgroundColor: "#0f0f11",
			webPreferences: {
				partition: AUTH_PARTITION,
				contextIsolation: true,
				nodeIntegration: false,
				sandbox: true,
				// 登录窗口与主窗口必须共享 Cookie store，因此不能开独立 session。
				webSecurity: true,
			},
		});

		this.loginWindow = window;
		installAuthWindowGuard(window.webContents);

		window.once("ready-to-show", () => window.show());

		// 用户在窗口内自行关闭 → 视为取消，主窗口需要恢复可交互。
		window.on("closed", () => {
			if (this.loginWindow === window) this.loginWindow = null;
			if (this.lastStatus === "waiting") this.setStatus("cancelled");
			this.clearTimer();
		});

		this.setStatus("waiting");
		await window.loadURL(`${APP_ORIGIN}/login`).catch(error => {
			console.error("[auth] 登录页加载失败", error);
			this.setStatus("error");
		});

		this.startPolling();
	}

	private startPolling(): void {
		this.clearTimer();
		// 5 分钟未完成即超时，避免窗口长期挂起占用内存。轮询间隔 700ms，
		// 足够让用户在完成登录后 1 秒内看到主界面，也不会明显增加 CPU。
		this.deadline = Date.now() + 5 * 60 * 1000;
		this.pollTimer = setInterval(() => {
			void this.tick();
		}, 700);
	}

	private async tick(): Promise<void> {
		if (Date.now() > this.deadline) {
			this.setStatus("timeout");
			await this.closeLoginWindow();
			return;
		}
		const value = await readSessionCookie();
		if (!value) return;

		// 拿到 Cookie 后还要确认它真的能换到用户信息，否则可能读到一条过期项。
		const valid = await this.verifySession();
		if (!valid) return;

		await normalizeSessionCookies();
		this.setStatus("success");
		await this.closeLoginWindow();
		this.emit("changed");
	}

	/** 用 Cookie 请求一次 /api/auth/session 校验有效性。 */
	private async verifySession(): Promise<boolean> {
		try {
			const response = await appSession().fetch(`${API_ORIGIN}/api/auth/session`, {
				method: "GET",
				credentials: "include",
				headers: { Accept: "application/json" },
			});
			if (!response.ok) return false;
			// 后端统一响应格式为 { code, data, msg }（handler/response.go:17）。
			// /api/auth/session 在未登录时返回 data.user = null，登录后为 PublicAuthUser。
			const payload = (await response.json().catch(() => null)) as
				| { code?: string; data?: { user?: Record<string, unknown> | null } }
				| null;
			// 只判定 user 是否非空对象，不绑定具体字段名，避免后端字段演进导致误判未登录。
			const user = payload?.data?.user;
			return Boolean(user && typeof user === "object" && Object.keys(user).length > 0);
		} catch (error) {
			// 网络异常不应判定为登录失败，继续轮询即可。
			console.warn("[auth] 会话校验异常", error);
			return false;
		}
	}

	private clearTimer(): void {
		if (this.pollTimer) {
			clearInterval(this.pollTimer);
			this.pollTimer = null;
		}
	}

	private async closeLoginWindow(): Promise<void> {
		this.clearTimer();
		const window = this.loginWindow;
		this.loginWindow = null;
		if (window && !window.isDestroyed()) window.close();
	}

	/** 中断登录流程。 */
	async stop(options: { keepStatus?: boolean } = {}): Promise<void> {
		await this.closeLoginWindow();
		if (!options.keepStatus) this.setStatus("idle");
	}

	/** 登出：调用后端清 Cookie，再清本地会话。 */
	async logout(): Promise<void> {
		try {
			await appSession().fetch(`${API_ORIGIN}/api/auth/logout`, {
				method: "POST",
				credentials: "include",
			});
		} catch (error) {
			console.warn("[auth] 登出请求失败，继续清理本地会话", error);
		}
		await appSession().clearStorageData({ storages: ["cookies"] });
		this.setStatus("idle");
		this.emit("changed");
	}

	/** 手动打开注册 / 找回密码等页面，走系统浏览器。 */
	openExternalPath(path: string): boolean {
		if (!path.startsWith("/")) return false;
		const url = new URL(path, APP_ORIGIN);
		if (url.origin !== APP_ORIGIN) return false;
		void shell.openExternal(url.href);
		return true;
	}
}