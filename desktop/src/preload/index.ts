/**
 * Preload：渲染层与主进程之间唯一的通道。
 *
 * 安全原则：
 *   - 只暴露语义化方法，不暴露 ipcRenderer 本体（否则等于关掉沙箱）。
 *   - 所有参数在主进程侧重新校验，preload 的类型声明只是编辑器提示，不构成信任边界。
 *   - 不暴露任何文件系统路径拼接能力，只允许「打开约定的几个目录」。
 */

import { contextBridge, ipcRenderer, type IpcRendererEvent } from "electron";

type Unsubscribe = () => void;

function on(channel: string, handler: (...args: unknown[]) => void): Unsubscribe {
	// 包一层是为了让渲染层拿不到 IpcRendererEvent（其中含 sender，可用于反查主进程）。
	const listener = (_event: IpcRendererEvent, ...args: unknown[]) => handler(...args);
	ipcRenderer.on(channel, listener);
	return () => ipcRenderer.removeListener(channel, listener);
}

/**
 * 客户端版本号的唯一权威来源：主进程。
 *
 * 为什么不在 preload 里直接读 process.env.YINGCE_BUILD_VERSION：
 * 该值由构建期 define 注入，取自仓库根 VERSION（形如 v1.9.2-mc-r1），
 * 而安装包版本由 electron-builder 取 package.json 的 version（0.1.1）。
 * 二者语义不同 —— 前者是网站版本，后者是客户端版本。历史上 preload 用了前者，
 * 导致装到用户机器上的 0.1.1 客户端向服务端上报 1.9.2-mc-r1：
 * 服务端一旦启用 CANVAS_DESKTOP_MIN_VERSION，这个客户端会被判为「版本足够新」
 * 而永远收不到 426，强制升级链路整条失效，且没有任何报错可查。
 *
 * 主进程 updater.currentVersion() 在打包态返回 app.getVersion()，与更新源
 * latest.yml 的 version 同一来源，因此这里改为同步取主进程的值。
 */
function resolveVersion(): string {
	try {
		const value = ipcRenderer.sendSync("desktop:get-version");
		if (typeof value === "string" && value.trim()) return value.trim();
	} catch {
		/* 同步调用失败时退回客户端版本，保证 renderer 不会拿到空串或网站版本 */
	}
	// 兜底用的是 package.json 的版本（0.1.1 这类），不是仓库 VERSION（1.9.2-mc-r1）。
	// 用错会让客户端谎报版本，见上方说明。
	return process.env.YINGCE_DESKTOP_VERSION ?? "0.0.0-dev";
}

const api = {
	/** 运行环境标识，渲染层据此启用桌面端分支（下载路径、剪贴板、快捷键提示等）。 */
	platform: process.platform as NodeJS.Platform,
	isDesktop: true as const,
	version: resolveVersion(),

	window: {
		minimize: () => ipcRenderer.invoke("desktop:window-minimize"),
		toggleMaximize: () => ipcRenderer.invoke("desktop:window-toggle-maximize"),
		close: () => ipcRenderer.invoke("desktop:window-close"),
		isMaximized: () => ipcRenderer.invoke("desktop:window-is-maximized") as Promise<boolean>,
		/** 最大化状态变化（含双击标题栏、系统快捷键，无法只靠点击感知）。 */
		onMaximizeChange: (handler: (maximized: boolean) => void) =>
			on("desktop:window-maximize-changed", value => handler(Boolean(value))),
	},

	auth: {
		status: () => ipcRenderer.invoke("desktop:auth-status") as Promise<string>,
		login: () => ipcRenderer.invoke("desktop:auth-login") as Promise<boolean>,
		cancelLogin: () => ipcRenderer.invoke("desktop:auth-cancel") as Promise<void>,
		logout: () => ipcRenderer.invoke("desktop:auth-logout") as Promise<void>,
		hasSession: () => ipcRenderer.invoke("desktop:auth-has-session") as Promise<boolean>,
		/** 会话变化（登录成功 / 登出），渲染层据此重载数据而不是整页刷新。 */
		onChanged: (handler: () => void) => on("desktop:auth-changed", () => handler()),
		onStatus: (handler: (status: string) => void) =>
			on("desktop:auth-status", status => handler(String(status))),
	},

	paths: {
		/** 打开下载根目录。 */
		openDownloadDir: () => ipcRenderer.invoke("desktop:open-download-dir") as Promise<boolean>,
		/** 在文件管理器中定位某个已下载文件。 */
		revealFile: (path: string) => ipcRenderer.invoke("desktop:reveal-file", path) as Promise<boolean>,
		/** 选择本地素材目录（M3 本地素材库使用）。 */
		pickDirectory: () => ipcRenderer.invoke("desktop:pick-directory") as Promise<string | null>,
		downloadRoot: () => ipcRenderer.invoke("desktop:download-root") as Promise<string>,
	},

	downloads: {
		onState: (
			handler: (state: {
				fileName: string;
				receivedBytes: number;
				totalBytes: number;
				state: string;
				savePath: string;
			}) => void,
		) => on("desktop:download-state", value => handler(value as never)),
	},

	updater: {
		check: () => ipcRenderer.invoke("desktop:update-check") as Promise<void>,
		state: () => ipcRenderer.invoke("desktop:update-state") as Promise<{
			status: string;
			version?: string;
			percent?: number;
		}>,
		onState: (handler: (state: { status: string; version?: string; percent?: number }) => void) =>
			on("desktop:update-state-changed", value => handler(value as never)),
		/** 渲染层捕获 HTTP 426 时上报，进入强制升级流程。 */
		requireUpgrade: () => ipcRenderer.invoke("desktop:update-require") as Promise<void>,
	},

	clipboard: {
		/** 读取系统剪贴板中的图片（PNG），无图片时返回 null。 */
		readImage: () => ipcRenderer.invoke("desktop:clipboard-read-image") as Promise<Uint8Array | null>,
	},

	system: {
		openExternal: (url: string) => ipcRenderer.invoke("desktop:open-external", url) as Promise<boolean>,
	},

	network: {
		/** 当前线路与最近一次实测延迟（诊断用）。 */
		route: () => ipcRenderer.invoke("desktop:network-route") as Promise<Record<string, unknown>>,
		/** 手动触发重新择优。 */
		reprobe: () => ipcRenderer.invoke("desktop:network-reprobe") as Promise<Record<string, unknown>>,
	},
};

export type DesktopApi = typeof api;

contextBridge.exposeInMainWorld("yingceDesktop", api);