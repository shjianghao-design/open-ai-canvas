/**
 * 主进程入口。
 *
 * 启动顺序（顺序错误会导致白屏或登录态丢失）：
 *   1. 单实例锁（必须在任何窗口创建前）
 *   2. app.whenReady()
 *   3. 注册 https 协议处理器（必须在 loadURL 之前，否则首个请求走网络）
 *   4. 装载下载接管 / 更新器
 *   5. 创建主窗口并 loadURL(APP_ORIGIN)
 *
 * macOS 预留：所有平台差异收敛到 PLATFORM 常量与 hideOnClose 判定，
 * 后期接入只需补 darwin 分支（dock 菜单、激活事件、无窗口时重建）。
 */

import {
	app,
	BrowserWindow,
	clipboard,
	dialog,
	ipcMain,
	Menu,
	net,
	shell,
	Tray,
} from "electron";
import { appendFileSync, existsSync } from "node:fs";
import { join } from "node:path";

import { AuthController, appSession, normalizeSessionCookies, readSessionCookie } from "./auth";
import { APP_ORIGIN, APP_VERSION, IS_DEV } from "./config";
import { defaultDownloadRoot, ensureDownloadDir, installDownloadManager } from "./downloads";
import { installNavigationGuard } from "./guard";
import { registerLocalProtocol } from "./protocol";
import { initRouteSelection, routeSnapshot, selectRoute } from "./route-selector";
import { checkForUpdates, currentVersion, initUpdater, requireUpgrade } from "./updater";
import { loadWindowState, saveWindowState, type WindowState } from "./window-state";

const PLATFORM = process.platform;
const IS_MAC = PLATFORM === "darwin";
const IS_WIN = PLATFORM === "win32";

const HOME_URL = `${APP_ORIGIN}/`;
const PRELOAD = join(__dirname, "../preload/index.cjs");
// 打包后 build/ 位于 asar 内部，必须相对 app.getAppPath()（即 app.asar）取，
// 写成 "../build" 会落到 resources/build 这个不存在的位置，导致托盘与窗口图标为空。
const ICON = join(app.getAppPath(), "build", IS_WIN ? "icon.ico" : "icon.png");

let mainWindow: BrowserWindow | null = null;
let tray: Tray | null = null;
let auth: AuthController | null = null;
let forceQuit = false;
let downloadRoot = defaultDownloadRoot();

const gotLock = app.requestSingleInstanceLock();
if (!gotLock) {
	// 第二个实例直接退出，由第一个实例接管激活。
	app.quit();
}

// 启动诊断：把关键路径与实际解析出的根目录写到临时文件。
// 打包后 exe 属于 GUI 子系统没有控制台，出问题只能靠落盘定位。
function traceStartup(note: string): void {
	const logPath = process.env.YINGCE_SELF_TEST_LOG;
	if (!logPath) return;
	try {
		appendFileSync(
			logPath,
			`[startup] ${note} | appPath=${app.getAppPath()} | packaged=${app.isPackaged} | lock=${gotLock}\n`,
			"utf8",
		);
	} catch {
		/* 诊断失败不应影响启动 */
	}
}
traceStartup("entry");

// ---------------------------------------------------------------------------
// 窗口
// ---------------------------------------------------------------------------

function createMainWindow(): BrowserWindow {
	const userData = app.getPath("userData");
	const state = loadWindowState(userData);

	const window = new BrowserWindow({
		width: state.width,
		height: state.height,
		x: state.x,
		y: state.y,
		minWidth: 1100,
		minHeight: 720,
		show: false,
		backgroundColor: "#0f0f11",
		title: "影策",
		icon: existsSync(ICON) ? ICON : undefined,
		// 无边框 + 自绘标题栏：画布类应用需要把纵向空间全部让给内容。
		// macOS 后期接入改为 titleBarStyle: "hiddenInset" 即可保留红绿灯按钮。
		frame: IS_MAC,
		titleBarStyle: IS_MAC ? "hiddenInset" : "default",
		trafficLightPosition: IS_MAC ? { x: 16, y: 18 } : undefined,
		webPreferences: {
			preload: PRELOAD,
			partition: "persist:yingce",
			contextIsolation: true,
			nodeIntegration: false,
			sandbox: true,
			webSecurity: true,
			spellcheck: true,
			// 画布需要渲染大体量图片/视频，禁用后台节流避免切走窗口后动画与任务卡住。
			backgroundThrottling: false,
		},
	});

	// 首帧就绪后再显示，避免白屏闪烁。
	window.once("ready-to-show", () => {
		if (state.maximized) window.maximize();
		window.show();
	});

	// 关闭行为：Windows/Linux 收进托盘继续跑任务；macOS 隐藏窗口保留 dock。
	window.on("close", event => {
		if (forceQuit) return;
		event.preventDefault();
		window.hide();
		if (!IS_MAC && !tray) {
			// 没有托盘时不能让窗口彻底消失，否则用户无法找回（兜底为直接退出确认）。
			const choice = dialog.showMessageBoxSync(window, {
				type: "question",
				title: "退出应用",
				message: "关闭窗口将退出影策，正在进行的生成任务会中断。",
				buttons: ["最小化到后台", "退出"],
				defaultId: 0,
				cancelId: 1,
				noLink: true,
			});
			if (choice === 1) {
				forceQuit = true;
				window.close();
			}
		}
	});

	const persist = () => {
		if (window.isDestroyed()) return;
		const bounds = window.getNormalBounds();
		const next: WindowState = {
			width: bounds.width,
			height: bounds.height,
			x: bounds.x,
			y: bounds.y,
			maximized: window.isMaximized(),
		};
		saveWindowState(userData, next);
	};
	window.on("resize", persist);
	window.on("move", persist);
	window.on("maximize", () => {
		persist();
		window.webContents.send("desktop:window-maximize-changed", true);
	});
	window.on("unmaximize", () => {
		persist();
		window.webContents.send("desktop:window-maximize-changed", false);
	});

	installNavigationGuard(window.webContents, HOME_URL);

	// 加载失败时给可读提示，而不是让用户对着白屏。
	window.webContents.on("did-fail-load", (_event, code, description, url, isMainFrame) => {
		if (!isMainFrame || code === -3 /* ABORTED，导航被替代时正常发生 */) return;
		console.error("[window] 加载失败", code, description, url);
		const offline = !net.isOnline();
		void window.loadURL(
			`data:text/html;charset=utf-8,${encodeURIComponent(
				renderFailurePage(code, description, offline),
			)}`,
		);
	});

	window.webContents.on("render-process-gone", (_event, details) => {
		console.error("[window] 渲染进程崩溃", details.reason);
		if (details.reason === "clean-exit") return;
		void window.loadURL(HOME_URL);
	});

	return window;
}

function renderFailurePage(code: number, description: string, offline: boolean): string {
	const title = offline ? "网络连接不可用" : "页面加载失败";
	const detail = offline
		? "请检查网络后重试。已加载的本地资源仍可离线使用。"
		: `${description}（${code}）`;
	return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>${title}</title>
<style>
html,body{margin:0;height:100%;background:#0f0f11;color:#f5f5f5;
font:14px/1.7 -apple-system,"Segoe UI","Microsoft YaHei",sans-serif;display:flex;
align-items:center;justify-content:center}
.box{text-align:center;max-width:420px;padding:32px}
h1{font-size:18px;font-weight:600;margin:0 0 12px}
p{color:#a1a1aa;margin:0 0 24px}
button{background:#f5f5f5;color:#0f0f11;border:0;border-radius:8px;
padding:9px 20px;font:inherit;cursor:pointer}
button:hover{background:#fff}
</style></head><body><div class="box"><h1>${title}</h1><p>${detail}</p>
<button onclick="location.replace('${HOME_URL}')">重新加载</button></div></body></html>`;
}

// ---------------------------------------------------------------------------
// 托盘
// ---------------------------------------------------------------------------

function createTray(): void {
	if (tray) return;
	if (!existsSync(ICON)) {
		console.warn("[tray] 图标缺失，跳过托盘创建", ICON);
		return;
	}
	tray = new Tray(ICON);
	tray.setToolTip("影策");
	tray.setContextMenu(
		Menu.buildFromTemplate([
			{ label: "打开影策", click: () => showMainWindow() },
			{ type: "separator" },
			{ label: "下载目录", click: () => void shell.openPath(ensureDownloadDir(downloadRoot)) },
			{
				label: "退出",
				click: () => {
					forceQuit = true;
					app.quit();
				},
			},
		]),
	);
	tray.on("click", () => showMainWindow());
}

function showMainWindow(): void {
	if (!mainWindow || mainWindow.isDestroyed()) {
		mainWindow = createMainWindow();
		void mainWindow.loadURL(HOME_URL);
		return;
	}
	if (mainWindow.isMinimized()) mainWindow.restore();
	mainWindow.show();
	mainWindow.focus();
}

// ---------------------------------------------------------------------------
// IPC
// ---------------------------------------------------------------------------

function senderWindow(event: Electron.IpcMainInvokeEvent | Electron.IpcMainEvent): BrowserWindow | null {
	return BrowserWindow.fromWebContents(event.sender);
}

function registerIpc(): void {
	/**
	 * 客户端版本的同步取值通道，供 preload 在 contextBridge 暴露前调用。
	 *
	 * 必须用 sendSync 而不是 invoke：preload 里 version 是 api 对象的字面量属性，
	 * 在 exposeInMainWorld 那一刻就要求值完成；异步取会拿到 Promise，
	 * 渲染层 `if (api.version)` 会把 Promise 判成真值而通过，随后以
	 * "[object Promise]" 当版本号上报，比缺失更难排查。
	 *
	 * 用 currentVersion() 而不是构建期常量：打包态它返回 app.getVersion()，
	 * 与更新源 latest.yml 的 version 同源，保证「上报给服务端的版本」和
	 * 「更新器比较的版本」永远是同一个数。
	 */
	ipcMain.on("desktop:get-version", event => {
		event.returnValue = currentVersion();
	});

	ipcMain.handle("desktop:window-minimize", event => senderWindow(event)?.minimize());

	ipcMain.handle("desktop:window-toggle-maximize", event => {
		const window = senderWindow(event);
		if (!window) return false;
		if (window.isMaximized()) window.unmaximize();
		else window.maximize();
		return window.isMaximized();
	});

	ipcMain.handle("desktop:window-close", event => senderWindow(event)?.close());

	ipcMain.handle("desktop:window-is-maximized", event => senderWindow(event)?.isMaximized() ?? false);

	ipcMain.handle("desktop:auth-status", () => auth?.status ?? "idle");

	ipcMain.handle("desktop:auth-has-session", async () => Boolean(await readSessionCookie()));

	ipcMain.handle("desktop:auth-login", async () => {
		if (!auth) return false;
		await auth.start(mainWindow);
		return true;
	});

	ipcMain.handle("desktop:auth-cancel", async () => {
		await auth?.stop();
	});

	ipcMain.handle("desktop:auth-logout", async () => {
		await auth?.logout();
	});

	ipcMain.handle("desktop:open-download-dir", async () => {
		const dir = ensureDownloadDir(downloadRoot);
		const error = await shell.openPath(dir);
		return error === "";
	});

	ipcMain.handle("desktop:reveal-file", (_event, path: unknown) => {
		if (typeof path !== "string" || !path) return false;
		// 只允许定位下载根目录之内的文件，避免渲染层借 IPC 探测任意路径是否存在。
		const root = ensureDownloadDir(downloadRoot);
		if (!path.startsWith(root)) return false;
		shell.showItemInFolder(path);
		return true;
	});

	ipcMain.handle("desktop:pick-directory", async event => {
		const window = senderWindow(event);
		const result = await dialog.showOpenDialog(window ?? mainWindow!, {
			properties: ["openDirectory", "createDirectory"],
			title: "选择本地素材目录",
		});
		if (result.canceled || result.filePaths.length === 0) return null;
		return result.filePaths[0];
	});

	ipcMain.handle("desktop:download-root", () => ensureDownloadDir(downloadRoot));

	ipcMain.handle("desktop:update-check", () => {
		checkForUpdates();
	});

	ipcMain.handle("desktop:update-require", () => {
		requireUpgrade();
	});

	ipcMain.handle("desktop:update-state", () => ({ status: "unknown" }));

	ipcMain.handle("desktop:open-external", async (_event, url: unknown) => {
		if (typeof url !== "string") return false;
		let parsed: URL;
		try {
			parsed = new URL(url);
		} catch {
			return false;
		}
		if (parsed.protocol !== "https:") return false;
		await shell.openExternal(parsed.href);
		return true;
	});

	ipcMain.handle("desktop:clipboard-read-image", () => {
		const image = clipboard.readImage();
		if (image.isEmpty()) return null;
		// 统一转 PNG，渲染层可直接构造 Blob 或写入画布节点。
		return new Uint8Array(image.toPNG());
	});

	/** 线路诊断：返回当前线路与最近一次实测延迟，供"网络问题"自助排查。 */
	ipcMain.handle("desktop:network-route", () => routeSnapshot());

	/** 手动重新择优（用户点了"重新测速"，或网络切换后主动重试）。 */
	ipcMain.handle("desktop:network-reprobe", async () => {
		const state = await selectRoute("manual-reprobe");
		return { state, snapshot: routeSnapshot() };
	});
}

// ---------------------------------------------------------------------------
// 生命周期
// ---------------------------------------------------------------------------

app.on("second-instance", () => showMainWindow());

if (IS_MAC) {
	// macOS 预留：点 dock 图标且无窗口时重建。
	app.on("activate", () => {
		if (BrowserWindow.getAllWindows().length === 0) showMainWindow();
		else showMainWindow();
	});
}

app.on("window-all-closed", () => {
	// Windows 上托盘常驻，不退出；macOS 同样保持后台。
	if (forceQuit) app.quit();
});

app.on("before-quit", () => {
	forceQuit = true;
});

void app.whenReady().then(async () => {
	// 自检模式：打包后验证 asar 路径与协议处理器是否真的生效。
	// 用环境变量而非命令行开关——Electron 会把未识别的 --flag 当成 Chromium 非法选项，
	// 进程直接以 code=9 退出，根本走不到这里。
	if (process.env.YINGCE_SELF_TEST === "1") {
		const { runSelfTest } = await import("./self-test");
		await runSelfTest();
		return;
	}

	// 统一 userAgent 后缀，便于后端区分客户端来源做风控与灰度。
	const target = appSession();
	const ua = target.getUserAgent();
	if (!ua.includes("YingceDesktop")) {
		target.setUserAgent(`${ua} YingceDesktop/${currentVersion()}`);
	}

	// 协议处理器必须先注册，否则第一个导航请求会真正走网络。
	registerLocalProtocol();

	// 线路择优：先按磁盘缓存快速定性，再后台复测（不阻塞窗口创建）。
	initRouteSelection();

	downloadRoot = defaultDownloadRoot();
	installDownloadManager(target, state => {
		mainWindow?.webContents.send("desktop:download-state", state);
	});

	auth = new AuthController();
	auth.on("status", status => {
		mainWindow?.webContents.send("desktop:auth-status", status);
	});
	auth.on("changed", () => {
		mainWindow?.webContents.send("desktop:auth-changed");
	});

	registerIpc();
	createTray();

	// 首启兜底清理同名 Cookie 冲突（详见 auth.ts 注释）。
	await normalizeSessionCookies();

	initUpdater({
		getWindow: () => mainWindow,
		onState: state => mainWindow?.webContents.send("desktop:update-state-changed", state),
		onForced: () => {
			mainWindow?.webContents.send("desktop:auth-status", "forced-upgrade");
		},
	});

	mainWindow = createMainWindow();

	// 冷启动：有会话进首页，无会话进登录页（仍走本地包，保证首屏不依赖网络）。
	const hasSession = Boolean(await readSessionCookie());
	const firstUrl = hasSession ? HOME_URL : `${APP_ORIGIN}/login`;
	await mainWindow.loadURL(IS_DEV ? "http://localhost:3000/" : firstUrl).catch(error => {
		console.error("[app] 首次加载失败", error);
	});

	console.info(`[app] 启动完成 v${APP_VERSION} platform=${PLATFORM} packaged=${app.isPackaged}`);
});