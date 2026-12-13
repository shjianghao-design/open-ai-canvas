/**
 * 线路择优验证脚本（纯 Node，不起 Electron）。
 *
 * 目的：在打包前验证两件事
 *   1. 两条候选线路的实测延迟差异是否真实存在（决定择路阈值是否合理）
 *   2. 跨域请求手动注入会话 Cookie 后，后端是否真的认这个会话
 *
 * 用法：
 *   node scripts/verify-route.mjs                     # 只测延迟
 *   SESSION=<cookie值> node scripts/verify-route.mjs   # 连会话一起验证
 */

const MAINLAND = process.env.YINGCE_API_ORIGIN ?? "https://app.topapis.cn";
const CROSSBORDER = process.env.YINGCE_CROSSBORDER_ORIGIN ?? "https://www.creart.vip";
const PROBE_PATH = "/api/auth/session";
const SAMPLES = 3;
const TIMEOUT = 5000;

/**
 * Node 的全局 fetch（undici）**不会**读取 HTTP_PROXY/HTTPS_PROXY 环境变量，
 * 而 Electron 的 net.fetch 走 Chromium 网络栈、会遵循系统代理。
 * 两者行为不一致会让脚本得出与客户端相反的结论（实测中曾因此连续两次都测成"直连"）。
 *
 * 处理方式：代理模式用 Node 22 内置的 NODE_USE_ENV_PROXY=1 驱动 fetch 遵循环境变量，
 * 由调用方设置，脚本这里只做提示，不额外引入 undici 依赖。
 */
const PROXY_URL = process.env.HTTPS_PROXY?.trim() || process.env.HTTP_PROXY?.trim() || "";
const PROXY_ACTIVE = process.env.NODE_USE_ENV_PROXY === "1" && Boolean(PROXY_URL);
console.log(
	PROXY_ACTIVE
		? `[代理模式] ${PROXY_URL}`
		: "[直连模式]（如需模拟开梯子：NODE_USE_ENV_PROXY=1 HTTPS_PROXY=http://127.0.0.1:7897）",
);

async function probeOnce(origin) {
	const controller = new AbortController();
	const timer = setTimeout(() => controller.abort(), TIMEOUT);
	const started = performance.now();
	try {
		const response = await fetch(`${origin}${PROBE_PATH}`, {
			method: "GET",
			cache: "no-store",
			redirect: "manual",
			headers: { "cache-control": "no-cache", "x-desktop-probe": "1" },
			signal: controller.signal,
		});
		const elapsed = performance.now() - started;
		await response.body?.cancel();
		if (response.status >= 500) return null;
		return elapsed;
	} catch {
		return null;
	} finally {
		clearTimeout(timer);
	}
}

function median(values) {
	if (!values.length) return null;
	const sorted = [...values].sort((a, b) => a - b);
	const mid = Math.floor(sorted.length / 2);
	return sorted.length % 2 === 0 ? (sorted[mid - 1] + sorted[mid]) / 2 : sorted[mid];
}

async function probe(origin) {
	const samples = [];
	for (let i = 0; i < SAMPLES; i += 1) {
		const value = await probeOnce(origin);
		if (value !== null) samples.push(value);
	}
	return { median: median(samples), samples };
}

function fmt(value) {
	return value === null ? "不可用" : `${Math.round(value)}ms`;
}

const mainland = await probe(MAINLAND);
const crossborder = await probe(CROSSBORDER);

console.log("=== 线路实测（中位数） ===");
console.log(`大陆 ${MAINLAND}: ${fmt(mainland.median)}  样本=${mainland.samples.map(v => Math.round(v)).join(",")}`);
console.log(`跨境 ${CROSSBORDER}: ${fmt(crossborder.median)}  样本=${crossborder.samples.map(v => Math.round(v)).join(",")}`);

const GAIN = 0.75;
let chosen = "mainland";
if (mainland.median === null && crossborder.median !== null) chosen = "crossborder";
else if (crossborder.median === null) chosen = "mainland";
else if (mainland.median === null) chosen = "mainland";
else chosen = crossborder.median < mainland.median * GAIN ? "crossborder" : "mainland";

console.log(`判定结果: ${chosen}`);

// 会话跨域验证：注入 Cookie 后请求需要鉴权的接口，比对两侧返回是否一致。
const session = process.env.SESSION?.trim();
if (!session) {
	console.log("\n(未提供 SESSION 环境变量，跳过跨域会话验证)");
} else {
	console.log("\n=== 跨域会话验证 ===");
	for (const [label, origin] of [
		["大陆", MAINLAND],
		["跨境", CROSSBORDER],
	]) {
		try {
			const response = await fetch(`${origin}/api/auth/session`, {
				headers: { cookie: `open_ai_canvas_session=${session}` },
				redirect: "manual",
			});
			const body = await response.text();
			let user = null;
			try {
				user = JSON.parse(body)?.data?.user ?? null;
			} catch {
				/* 非 JSON 响应 */
			}
			console.log(
				`${label}: status=${response.status} user=${user?.email ?? user?.id ?? "null"} len=${body.length}`,
			);
		} catch (error) {
			console.log(`${label}: 请求失败 ${error.message}`);
		}
	}
}
