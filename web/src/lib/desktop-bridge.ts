/**
 * 桌面端能力适配层。
 *
 * 设计原则：Web 端与桌面端共用同一份代码，桌面端能力通过 window.yingceDesktop
 * 探测后按需启用。所有导出在 Web 环境下必须是安全的空实现，不能抛错、不能改变
 * 现有行为 —— 否则会连带影响线上 Web 版本。
 *
 * 使用方式：
 *   if (isDesktop()) { ...桌面端专属逻辑... }
 * 而不是在顶层直接读 window.yingceDesktop 判断，避免 HMR 与 SSR 时序问题。
 */

export interface DesktopWindowApi {
	minimize(): Promise<void>;
	toggleMaximize(): Promise<boolean>;
	close(): Promise<void>;
	isMaximized(): Promise<boolean>;
	onMaximizeChange(handler: (maximized: boolean) => void): () => void;
}

export interface DesktopApi {
	platform: NodeJS.Platform | string;
	isDesktop: true;
	version: string;
	window: DesktopWindowApi;
	auth: {
		status(): Promise<string>;
		login(): Promise<boolean>;
		cancelLogin(): Promise<void>;
		logout(): Promise<void>;
		hasSession(): Promise<boolean>;
		onChanged(handler: () => void): () => void;
		onStatus(handler: (status: string) => void): () => void;
	};
	paths: {
		openDownloadDir(): Promise<boolean>;
		revealFile(path: string): Promise<boolean>;
		pickDirectory(): Promise<string | null>;
		downloadRoot(): Promise<string>;
	};
	downloads: {
		onState(
			handler: (state: {
				fileName: string;
				receivedBytes: number;
				totalBytes: number;
				state: string;
				savePath: string;
			}) => void,
		): () => void;
	};
	updater: {
		check(): Promise<void>;
		state(): Promise<{ status: string; version?: string; percent?: number }>;
		onState(handler: (state: { status: string; version?: string; percent?: number }) => void): () => void;
		requireUpgrade(): Promise<void>;
	};
	clipboard: {
		readImage(): Promise<Uint8Array | null>;
	};
	system: {
		openExternal(url: string): Promise<boolean>;
	};
}

declare global {
	interface Window {
		yingceDesktop?: DesktopApi;
	}
}

/** 是否为桌面客户端环境。可安全地在模块顶层调用。 */
export function isDesktop(): boolean {
	return typeof window !== "undefined" && Boolean(window.yingceDesktop?.isDesktop);
}

/** 取得桌面端 API；非桌面环境返回 undefined，调用方必须判空。 */
export function desktop(): DesktopApi | undefined {
	return isDesktop() ? window.yingceDesktop : undefined;
}

/** 桌面端版本号，Web 环境返回空串。 */
export function desktopVersion(): string {
	return desktop()?.version ?? "";
}

/**
 * 订阅桌面端会话变化（登录 / 登出）。
 * Web 环境返回一个空的取消函数，调用方无需分支处理。
 */
export function onDesktopAuthChanged(handler: () => void): () => void {
	const api = desktop();
	if (!api) return () => undefined;
	return api.auth.onChanged(handler);
}

/**
 * 请求桌面端打开"下载目录"。
 * 返回 false 表示当前不是桌面端或打开失败，调用方应回落到 Web 行为。
 */
export async function openDesktopDownloadDir(): Promise<boolean> {
	const api = desktop();
	if (!api) return false;
	try {
		return await api.paths.openDownloadDir();
	} catch {
		return false;
	}
}

/**
 * 读取系统剪贴板中的图片。
 * Web 版受浏览器权限限制（需用户手势 + ClipboardItem 支持），桌面端可直接读。
 * 返回 null 表示无图或非桌面环境。
 */
export async function readDesktopClipboardImage(): Promise<Uint8Array | null> {
	const api = desktop();
	if (!api) return null;
	try {
		return await api.clipboard.readImage();
	} catch {
		return null;
	}
}