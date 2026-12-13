/**
 * preload 注入端到端验证。
 *
 * 目的：证明「渲染层真的能拿到 window.yingceDesktop，且版本号等于客户端版本」。
 * 这件事只能在真实 Electron 里证明 —— 单元测试里 preload 与 contextBridge 都不存在，
 * 用 mock 断言等于自己证明自己。
 *
 * 做法：
 *   1. 起一个真实 BrowserWindow，webPreferences 与主进程完全一致（含 sandbox:true）；
 *   2. 加载一段本地 HTML（data: 或直接 loadURL 到内联页面），不依赖线上网络；
 *   3. 在渲染层读取 window.yingceDesktop，回传关键字段由主进程断言。
 *
 * 关键断言：
 *   - 对象存在（contextBridge 生效）
 *   - version 是 package.json 的版本，而不是仓库 VERSION（历史缺陷）
 *   - version 是字符串且形如 x.y.z（不是 Promise / "[object Promise]"）
 *   - ipcRenderer 本体没有被暴露（安全边界未破）
 *   - 16 个语义化方法可调用（先断言存在，不实际触发副作用）
 */

const { app, BrowserWindow } = require("electron");
const { existsSync, readFileSync, writeFileSync } = require("node:fs");
const { join } = require("node:path");

const ROOT = join(__dirname, "..");
const PRELOAD = join(ROOT, "dist", "preload", "index.cjs");

const results = [];
function record(name, ok, detail) {
	results.push({ name, ok, detail });
	console.log(`${ok ? "PASS" : "FAIL"}  ${name}${detail ? ` — ${detail}` : ""}`);
}

function pkgVersion() {
	return JSON.parse(readFileSync(join(ROOT, "package.json"), "utf8")).version;
}

app.whenReady().then(async () => {
	if (!existsSync(PRELOAD)) {
		console.error("缺少 dist/preload/index.cjs，请先运行 npm run build:main");
		app.exit(1);
		return;
	}

	// 主进程侧必须注册同步取值通道，否则 preload 的 resolveVersion 会走兜底。
	const { ipcMain } = require("electron");
	const fallbackVersion = pkgVersion();
	let versionRequested = 0;
	ipcMain.on("desktop:get-version", event => {
		versionRequested += 1;
		event.returnValue = app.isPackaged ? app.getVersion() : fallbackVersion;
	});

	const win = new BrowserWindow({
		show: false,
		width: 900,
		height: 640,
		webPreferences: {
			preload: PRELOAD,
			contextIsolation: true,
			nodeIntegration: false,
			sandbox: true,
		},
	});

	const page = `data:text/html;charset=utf-8,${encodeURIComponent(`
		<!doctype html><html><body>
		<script>
			const api = window.yingceDesktop;
			window.__probe = {
				present: Boolean(api),
				isDesktop: api ? api.isDesktop : null,
				version: api ? api.version : null,
				versionType: api ? typeof api.version : null,
				platform: api ? api.platform : null,
				hasIpcRenderer: typeof window.require !== "undefined" || typeof window.ipcRenderer !== "undefined",
				methods: api ? {
					window: ["minimize","toggleMaximize","close","isMaximized","onMaximizeChange"].filter(k => typeof api.window?.[k] === "function"),
					auth: ["status","login","cancelLogin","logout","hasSession","onChanged","onStatus"].filter(k => typeof api.auth?.[k] === "function"),
					paths: ["openDownloadDir","revealFile","pickDirectory","downloadRoot"].filter(k => typeof api.paths?.[k] === "function"),
					downloads: ["onState"].filter(k => typeof api.downloads?.[k] === "function"),
					updater: ["check","state","onState","requireUpgrade"].filter(k => typeof api.updater?.[k] === "function"),
					clipboard: ["readImage"].filter(k => typeof api.clipboard?.[k] === "function"),
					system: ["openExternal"].filter(k => typeof api.system?.[k] === "function")
				} : null
			};
		</script>
		</body></html>
	`)}`;

	await win.loadURL(page);
	const probe = await win.webContents.executeJavaScript("window.__probe");

	record("window.yingceDesktop 存在", probe.present === true);
	record("isDesktop 为 true", probe.isDesktop === true);
	record("version 为字符串", probe.versionType === "string", `type=${probe.versionType}`);
	record("version 形如 x.y.z", /^\d+\.\d+\.\d+/.test(String(probe.version || "")), `version=${probe.version}`);
	record(
		"version 等于客户端版本（非网站版本）",
		String(probe.version) === String(fallbackVersion),
		`exposed=${probe.version} package.json=${fallbackVersion}`
	);
	record("未暴露 node 能力", probe.hasIpcRenderer === false);
	record("主进程同步取版本通道被调用", versionRequested === 1, `hits=${versionRequested}`);

	const m = probe.methods || {};
	const expect = { window: 5, auth: 7, paths: 4, downloads: 1, updater: 4, clipboard: 1, system: 1 };
	for (const [group, count] of Object.entries(expect)) {
		record(`${group} 方法齐全 (${count})`, (m[group] || []).length === count, `got=${(m[group] || []).length}`);
	}

	const failed = results.filter(r => !r.ok);
	console.log(failed.length === 0 ? "PRELOAD_INJECT_OK" : `PRELOAD_INJECT_FAILED count=${failed.length}`);

	const logPath = process.env.YINGCE_PRELOAD_TEST_LOG;
	if (logPath) {
		try {
			writeFileSync(logPath, results.map(r => `${r.ok ? "OK " : "!! "}${r.name} | ${r.detail || ""}`).join("\n") + "\n", "utf8");
		} catch {}
	}

	win.destroy();
	app.exit(failed.length === 0 ? 0 : 1);
});
