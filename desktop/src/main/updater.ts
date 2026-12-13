/**
 * 自动更新。
 *
 * 使用 electron-updater + generic provider（更新源为 APP_ORIGIN/desktop/releases/）。
 * 不用 Squirrel.Windows：其 delta 在中文路径与国产杀软环境下失败率偏高，且强制行为不透明。
 *
 * 关键行为：
 *   - 启动后延迟检查，避免与首屏加载抢网络。
 *   - 静默下载，下载完成后由用户点击「重启并更新」，不在编辑画布时强制重启。
 *   - 低于服务端要求的最低版本时（426），走强制升级路径，禁用「稍后」。
 */

import { app, dialog, net, BrowserWindow } from "electron";
import { autoUpdater, type UpdateInfo } from "electron-updater";

import { UPDATE_BASE_URL, APP_VERSION } from "./config";

const CHECK_DELAY_MS = 8_000;
const CHECK_INTERVAL_MS = 4 * 60 * 60 * 1000; // 4 小时

export interface UpdaterHooks {
	/** 通知渲染层更新状态，用于标题栏角标。 */
	onState: (state: { status: string; version?: string; percent?: number }) => void;
	/** 获取当前主窗口，用于挂载对话框。 */
	getWindow: () => BrowserWindow | null;
	/** 强制升级时禁用应用内操作。 */
	onForced: () => void;
}

let hooks: UpdaterHooks | null = null;
let forced = false;

/**
 * 更新源可用性预检。
 *
 * 为什么必须先探一次：发版目录未部署时，站点会把 /desktop/releases/latest.yml
 * 交给 SPA fallback，返回 200 + index.html。electron-updater 拿到 HTML 后
 * 用 js-yaml 解析，抛出一大段 YAMLException，日志被严重污染，且真实原因被掩盖。
 *
 * 这里只判断「是不是 YAML」，不是就静默跳过本轮，既不打日志也不报错：
 * 未配置发版目录是完全合法的中间状态。
 */
async function updateFeedReady(): Promise<boolean> {
	const url = `${UPDATE_BASE_URL.replace(/\/$/, "")}/latest.yml`;
	try {
		const response = await net.fetch(url, {
			headers: { accept: "text/yaml,text/plain,*/*" },
			cache: "no-store",
		});
		if (!response.ok) return false;
		const body = await response.text();
		// 有效 latest.yml 一定以 version: 开头；HTML 一定是 <!doctype 或 <html。
		return /^\s*version\s*:/i.test(body);
	} catch {
		return false;
	}
}

/** 更新包下载完成后的重启提示。 */
function showRestartPrompt(info: UpdateInfo): void {
	const window = hooks?.getWindow() ?? null;
	const buttons = forced ? ["立即重启更新", "退出"] : ["立即重启更新", "稍后"];
	const result = dialog.showMessageBoxSync(window ?? undefined!, {
		type: "info",
		title: "更新已就绪",
		message: `新版本 ${info.version} 已下载完成`,
		detail: forced
			? "当前版本已不再受支持，需要更新后才能继续使用。"
			: "重启应用即可使用新版本，当前编辑内容会自动保存。",
		buttons,
		defaultId: 0,
		cancelId: 1,
		noLink: true,
	});
	if (result === 0) {
		autoUpdater.quitAndInstall(false, true);
	} else if (forced) {
		app.quit();
	}
}

export function initUpdater(updaterHooks: UpdaterHooks): void {
	hooks = updaterHooks;

	// 开发环境不检查更新（未打包时 electron-updater 会直接抛错）。
	if (!app.isPackaged) {
		console.info("[updater] 开发模式，跳过自动更新");
		return;
	}

	autoUpdater.setFeedURL({ provider: "generic", url: UPDATE_BASE_URL });
	autoUpdater.autoDownload = true;
	autoUpdater.autoInstallOnAppQuit = true;
	// 允许降级：服务端回滚版本时老客户端能跟上。
	autoUpdater.allowDowngrade = true;
	/**
	 * 关闭差分（blockmap）更新，始终全量下载。
	 *
	 * 原因：electron-builder 生成 .blockmap 与 latest.yml 都在 signtool 签名**之前**，
	 * 而签名会往 PE 尾部追加证书与时间戳（本包实测体积 +8557 字节）。
	 * 于是线上的 blockmap 与真实安装包对不上，客户端按差分拉取后会在校验阶段失败，
	 * 用户看到的是「下载完成但更新失败」，且必须重下一次全量包 —— 体验比直接全量更差。
	 * 安装包约 97MB，全量下载在当前带宽下代价可接受，换取确定性。
	 */
	autoUpdater.disableDifferentialDownload = true;

	autoUpdater.on("checking-for-update", () => hooks?.onState({ status: "checking" }));
	autoUpdater.on("update-available", info => {
		hooks?.onState({ status: "available", version: info.version });
	});
	autoUpdater.on("update-not-available", () => hooks?.onState({ status: "idle" }));
	autoUpdater.on("download-progress", progress => {
		hooks?.onState({
			status: "downloading",
			percent: Math.round(progress.percent),
		});
	});
	autoUpdater.on("update-downloaded", info => {
		hooks?.onState({ status: "ready", version: info.version });
		showRestartPrompt(info);
	});
	autoUpdater.on("error", error => {
		// 更新失败不阻塞使用，只记日志。
		console.warn("[updater] 更新失败", error?.message ?? error);
		hooks?.onState({ status: "error" });
	});

	const check = async () => {
		// 先确认更新源真的返回 YAML，避免把 SPA fallback 的 HTML 交给 js-yaml。
		if (!(await updateFeedReady())) {
			console.info("[updater] 更新源未就绪（发版目录未部署），本轮跳过");
			hooks?.onState({ status: "idle" });
			return;
		}
		autoUpdater.checkForUpdates().catch(error => {
			console.warn("[updater] 检查更新失败", error?.message ?? error);
		});
	};

	setTimeout(check, CHECK_DELAY_MS);
	setInterval(check, CHECK_INTERVAL_MS).unref?.();
}

/**
 * 服务端返回 426 时调用：立刻检查并进入强制升级态。
 * 由渲染层通过 IPC 上报（fetch 拦截器捕获 426 后调用）。
 */
export function requireUpgrade(): void {
	forced = true;
	hooks?.onForced();
	hooks?.onState({ status: "forced" });
	if (!app.isPackaged) return;
	autoUpdater.checkForUpdates().catch(error => {
		console.warn("[updater] 强制升级检查失败", error?.message ?? error);
		// 连检查都失败时给用户一个可操作的出口，而不是静默卡死。
		const window = hooks?.getWindow() ?? null;
		dialog.showMessageBox(window ?? undefined!, {
			type: "warning",
			title: "需要更新",
			message: "当前版本已停止服务",
			detail: "自动更新检查失败，请前往官网下载最新版本。",
			buttons: ["知道了"],
			noLink: true,
		});
	});
}

export function currentVersion(): string {
	return app.isPackaged ? app.getVersion() : APP_VERSION;
}

/** 手动触发一次检查（由托盘菜单或 IPC 调用）。 */
export async function checkForUpdates(): Promise<void> {
	if (!app.isPackaged) {
		console.info("[updater] 开发模式，跳过手动检查");
		return;
	}
	if (!(await updateFeedReady())) {
		console.info("[updater] 更新源未就绪，手动检查跳过");
		return;
	}
	autoUpdater.checkForUpdates().catch(error => {
		console.warn("[updater] 手动检查失败", error?.message ?? error);
	});
}