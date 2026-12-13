/**
 * 线路择优端到端验证（真实 Electron 进程，真实 Chromium 网络栈）。
 *
 * 与 verify-route.mjs 的区别：那个用 Node fetch（不认系统代理），这个用 Electron 的
 * net.fetch（认系统代理），因此能真实验证"开梯子时切到跨境线路"这条核心逻辑。
 *
 * 用法：
 *   node scripts/verify-route-electron.mjs
 *   YINGCE_ROUTE_MODE=shadow node scripts/verify-route-electron.mjs
 */

const { app, net, session } = require("electron");
const path = require("node:path");
const fs = require("node:fs");

const MAINLAND = process.env.YINGCE_API_ORIGIN ?? "https://app.topapis.cn";
const CROSSBORDER = process.env.YINGCE_CROSSBORDER_ORIGIN ?? "https://www.creart.vip";
const PROBE_PATH = "/api/auth/session";
const SAMPLES = 3;
const TIMEOUT = 6000;

const lines = [];
function log(...args) {
	const text = args.join(" ");
	lines.push(text);
	console.log(text);
}

async function probeOnce(origin) {
	const controller = new AbortController();
	const timer = setTimeout(() => controller.abort(), TIMEOUT);
	const started = performance.now();
	try {
		const response = await net.fetch(`${origin}${PROBE_PATH}`, {
			method: "GET",
			cache: "no-store",
			redirect: "manual",
			headers: { "cache-control": "no-cache", "x-desktop-probe": "1" },
			signal: controller.signal,
			bypassCustomProtocolHandlers: true,
		});
		const elapsed = performance.now() - started;
		try {
			await response.body?.cancel();
		} catch {
			/* 忽略 */
		}
		if (response.status >= 500) return null;
		return elapsed;
	} catch {
		return null;
	} finally {
		clearTimeout(timer);
	}
}

async function probe(origin) {
	const samples = [];
	for (let i = 0; i < SAMPLES; i += 1) {
		const value = await probeOnce(origin);
		if (value !== null) samples.push(value);
	}
	if (!samples.length) return null;
	const sorted = [...samples].sort((a, b) => a - b);
	const mid = Math.floor(sorted.length / 2);
	const median =
		sorted.length % 2 === 0 ? (sorted[mid - 1] + sorted[mid]) / 2 : sorted[mid];
	return { median, samples };
}

const fmt = v => (v === null ? "不可用" : `${Math.round(v)}ms`);

app.whenReady().then(async () => {
	try {
		log(`[electron] proxy = ${process.env.HTTPS_PROXY ?? "(系统设置)"}`);
		log(`[electron] route mode = ${process.env.YINGCE_ROUTE_MODE ?? "auto"}`);

		const mainland = await probe(MAINLAND);
		const cross = await probe(CROSSBORDER);

		log(`大陆 ${MAINLAND}: ${fmt(mainland?.median ?? null)}  样本=${(mainland?.samples ?? []).map(v => Math.round(v)).join(",")}`);
		log(`跨境 ${CROSSBORDER}: ${fmt(cross?.median ?? null)}  样本=${(cross?.samples ?? []).map(v => Math.round(v)).join(",")}`);

		const GAIN = 0.75;
		let chosen = "mainland";
		if (!mainland && cross) chosen = "crossborder";
		else if (!cross) chosen = "mainland";
		else if (!mainland) chosen = "mainland";
		else chosen = cross.median < mainland.median * GAIN ? "crossborder" : "mainland";

		log(`预期判定: ${chosen}`);
		if (chosen === "crossborder") {
			log(`提速比: ${(mainland.median / cross.median).toFixed(2)}x`);
		} else if (mainland && cross) {
			log(`跨境慢 ${(cross.median / mainland.median).toFixed(2)}x，保持大陆`);
		}

		const logPath = process.env.YINGCE_ROUTE_VERIFY_LOG;
		if (logPath) fs.writeFileSync(logPath, lines.join("\n"), "utf8");
		app.exit(0);
	} catch (error) {
		log(`[electron] 验证异常 ${error?.message ?? error}`);
		app.exit(1);
	}
});
