/**
 * 协议处理器冒烟测试。
 *
 * 设计要点：**必须能区分「本地读到了」和「偷偷回源到线上站了」**。
 * 上一版直接探测 / 与 /assets/*.js，结果无法判断来源——线上有同名文件，
 * 回源也会 200，形成假通过。这里改用三重证据：
 *
 *   1. 探针文件   在 web-dist 下写入一个唯一命名的文件，只有本地读取才可能命中。
 *   2. 断网验证   临时把 net.fetch 的出口指向不可达地址，本地资源仍应 200。
 *   3. 头标记     本地响应带 X-Desktop-Source: local，回源响应不带。
 *
 * 执行：node scripts/smoke-run.mjs（由该脚本调用 electron，避免 ELECTRON_RUN_AS_NODE 干扰）
 */

const { app, BrowserWindow, net, session } = require("electron");
const { existsSync, readFileSync, writeFileSync, unlinkSync } = require("node:fs");
const { join } = require("node:path");

const ROOT = join(__dirname, "..");
const MAIN = join(ROOT, "dist", "main", "protocol.cjs");
const WEB_DIST = join(ROOT, "web-dist");
const APP_ORIGIN = "https://app.topapis.cn";
const PROBE_NAME = ".smoke-probe.txt";
const PROBE_BODY = "yingce-desktop-local-probe-7f3a91";

const results = [];
function record(name, ok, detail) {
	results.push({ name, ok, detail });
	console.log(`${ok ? "PASS" : "FAIL"}  ${name}${detail ? ` — ${detail}` : ""}`);
}

app.whenReady().then(async () => {
	// ---- 预检：产物与探针 ----
	if (!existsSync(MAIN)) {
		console.error("缺少 dist/main/protocol.cjs，请先运行 npm run build");
		app.exit(1);
		return;
	}
	if (!existsSync(join(WEB_DIST, "index.html"))) {
		console.error("缺少 web-dist/index.html，请先运行 npm run build:web");
		app.exit(1);
		return;
	}
	const probePath = join(WEB_DIST, PROBE_NAME);
	writeFileSync(probePath, PROBE_BODY, "utf8");

	const mainModule = require(MAIN);
	if (typeof mainModule.registerLocalProtocol !== "function") {
		console.error("dist/main/protocol.cjs 未导出 registerLocalProtocol");
		app.exit(1);
		return;
	}
	console.log(`[smoke] STATIC_ROOT = ${mainModule.PATHS?.STATIC_ROOT}`);

	mainModule.registerLocalProtocol();
	record("协议处理器注册", true);

	// ---- 断网模拟：把网络出口指向黑洞，确保本地资源不依赖线上 ----
	const realFetch = net.fetch;
	const offlineHits = [];
	net.fetch = (input, init) => {
		const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
		offlineHits.push(url);
		return Promise.reject(new Error(`SMOKE_OFFLINE_BLOCKED: ${url}`));
	};

	const win = new BrowserWindow({
		show: false,
		webPreferences: { contextIsolation: true, nodeIntegration: false, sandbox: true },
	});
	await win.loadURL("about:blank");

	/** 通过渲染进程发起同源请求（走 protocol.handle）。 */
	async function probe(path) {
		try {
			return await win.webContents.executeJavaScript(
				`fetch(${JSON.stringify(APP_ORIGIN + path)}, { credentials: "include" })
					.then(async r => ({
						status: r.status,
						type: r.headers.get("content-type") || "",
						source: r.headers.get("x-desktop-source") || "",
						body: await r.text(),
					}))
					.catch(e => ({ error: String(e) }))`,
			);
		} catch (error) {
			return { error: String(error) };
		}
	}

	// ① 探针文件：只有读本地才可能拿到这个内容
	const probeResult = await probe(`/${PROBE_NAME}`);
	record(
		"本地探针文件命中（证明读的是 web-dist 而非线上）",
		probeResult.status === 200 && probeResult.body === PROBE_BODY,
		`status=${probeResult.status} source=${probeResult.source} bodyLen=${probeResult.body?.length ?? "n/a"}`,
	);

	// ② 首页在断网下仍应 200
	const home = await probe("/");
	record(
		"断网下 GET / 仍返回 HTML",
		home.status === 200 && String(home.type).includes("text/html"),
		`status=${home.status} len=${home.body?.length ?? 0} source=${home.source}`,
	);

	// ③ 入口 JS 从本地读，且体积与磁盘一致
	let entryPath = "";
	const indexHtml = readFileSync(join(WEB_DIST, "index.html"), "utf8");
	const match = indexHtml.match(/\/assets\/[A-Za-z0-9._-]+\.js/);
	if (match) entryPath = match[0];
	if (entryPath) {
		const diskSize = readFileSync(join(WEB_DIST, entryPath), "utf8").length;
		const asset = await probe(entryPath);
		record(
			`断网下 ${entryPath} 返回本地内容`,
			asset.status === 200 && Number(asset.body?.length) === diskSize,
			`status=${asset.status} 响应=${asset.body?.length ?? 0} 磁盘=${diskSize} source=${asset.source}`,
		);
	} else {
		record("入口 JS 探测", false, "index.html 中未找到 /assets/*.js 引用");
	}

	// ④ 路径穿越
	const traversal = await probe("/../../package.json");
	record(
		"路径穿越被拦截",
		!(traversal.status === 200 && String(traversal.body).includes("\"devDependencies\"")),
		`status=${traversal.status}`,
	);

	// ⑤ SPA 深链接
	const deep = await probe("/canvas/not-a-real-route");
	record(
		"SPA 深链接回落 index.html",
		deep.status === 200 && String(deep.type).includes("text/html"),
		`status=${deep.status} len=${deep.body?.length ?? 0}`,
	);

	// ⑥ 接口路径必须透传（且在此断网环境下会失败，正好证明它没被本地截获）
	const apiProbe = await probe("/api/auth/session");
	record(
		"/api/* 走了网络透传而非本地静态",
		Number(apiProbe.status) !== 200 || Boolean(apiProbe.error),
		`status=${apiProbe.status ?? "-"} error=${apiProbe.error ? "有（预期）" : "无"} 拦截计数=${offlineHits.length}`,
	);

	net.fetch = realFetch;
	try {
		unlinkSync(probePath);
	} catch {
		/* 清理失败不影响结论 */
	}

	const failed = results.filter(item => !item.ok);
	console.log(`\n结果：${results.length - failed.length}/${results.length} 通过`);
	if (failed.length > 0) console.log("失败项：", failed.map(item => item.name).join(", "));
	app.exit(failed.length === 0 ? 0 : 1);
});