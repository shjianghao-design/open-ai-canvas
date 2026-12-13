/**
 * API 线路择优（大陆 / 跨境 双入口自动选择）。
 *
 * 背景：服务源站在大陆。用户如果开了系统代理 / TUN（"梯子"），访问大陆域名会先绕到
 * 境外再回来，实测首字节 2.6~4.3s；而走 Cloudflare 的跨境入口只要 0.8~0.9s。
 * 反过来，未开代理时大陆域名 0.09~0.22s，CF 入口要 1.3~2.4s。
 *
 * 因此没有任何单一固定域名在两种网络下都快，必须按当前实际链路择优。
 *
 * 设计约束（每一条都对应现有代码的真实限制）：
 *   1. **只切 API，不切页面 origin**。页面静态资源全在 asar 内，会话 Cookie 的
 *      Domain 是 topapis.cn，换 origin 会让 credentials:"include" 直接 401。
 *   2. **Cookie 必须显式搬运**。请求 creart.vip 时浏览器不会带上 topapis.cn 的 Cookie，
 *      故手动注入 Cookie 头；响应里的 Set-Cookie 由主进程吸收后写回原域 cookie jar，
 *      否则登录 / 续期会在跨域线路上静默失效。
 *   3. **判定必须基于真实连接**，不能检测"是否开了 VPN"——代理形态太多（系统代理、
 *      TUN、分应用代理），进程检测既不可靠又容易误判。
 *   4. **必须有熔断**。线路一旦劣化要自动退回大陆入口，不能让用户卡在坏线路上。
 */

import { app, net, session } from "electron";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { SESSION_COOKIE, SESSION_PARTITION } from "./config";

export type RouteId = "mainland" | "crossborder";

/**
 * off        完全不探测，固定走大陆入口
 * shadow     只探测和记录，实际流量仍走大陆入口（灰度 / 排查用）
 * auto       探测后择优（默认）
 * mainland   强制大陆
 * crossborder 强制跨境
 */
export type RouteMode = "off" | "shadow" | "auto" | "mainland" | "crossborder";

export interface RouteCandidate {
	id: RouteId;
	label: string;
	origin: string;
}

interface RouteState {
	routeId: RouteId;
	measuredAt: number;
	mainlandMs: number | null;
	crossborderMs: number | null;
}

/** 探测路径：未登录时也返回 200，能真实反映后端可用性与首字节延迟。 */
const PROBE_PATH = "/api/auth/session";

/** 单次探测超时。超过这个时间说明该线路对用户已经没有价值。 */
const PROBE_TIMEOUT_MS = 5000;

/** 每条线路采样次数，取中位数抗抖动。 */
const PROBE_SAMPLES = 3;

/** 结果缓存时长。期间不重复探测，避免每次请求都测速。 */
const STATE_TTL_MS = 15 * 60 * 1000;

/** 跨境线路只有在比大陆快这么多（倍率）时才值得切。 */
const CROSSBORDER_GAIN_RATIO = 0.75;

/** 连续失败多少次判定跨境线路不可用。 */
const FAILURE_THRESHOLD = 2;

/** 熔断冷却时长。 */
const PENALTY_MS = 5 * 60 * 1000;

function env(name: string): string | undefined {
	const value = process.env[name]?.trim();
	return value ? value : undefined;
}

const MAINLAND_ORIGIN = (env("YINGCE_API_ORIGIN") ?? "https://app.topapis.cn").replace(/\/+$/, "");
export const CROSSBORDER_ORIGIN = (
	env("YINGCE_CROSSBORDER_ORIGIN") ?? "https://www.creart.vip"
).replace(/\/+$/, "");

export const ROUTE_MODE: RouteMode = (env("YINGCE_ROUTE_MODE") as RouteMode) ?? "auto";

/**
 * 候选线路。跨境入口与大陆入口相同时视为未配置，自动降级为单线路，
 * 避免"择优"在两个完全相同的目标之间空转。
 */
const CANDIDATES: RouteCandidate[] =
	CROSSBORDER_ORIGIN === MAINLAND_ORIGIN
		? [{ id: "mainland", label: "大陆直连", origin: MAINLAND_ORIGIN }]
		: [
				{ id: "mainland", label: "大陆直连", origin: MAINLAND_ORIGIN },
				{ id: "crossborder", label: "跨境加速", origin: CROSSBORDER_ORIGIN },
			];

export const CROSSBORDER_ENABLED = CANDIDATES.length > 1;

/** 当前生效的 API origin。未启用择优时恒为大陆入口。 */
let activeRoute: RouteId = "mainland";
/** 跨境线路熔断截止时间戳。 */
let penalizedUntil = 0;
/** 跨境线路连续失败计数。 */
let crossborderFailures = 0;
/** 最近一次探测结果，供诊断使用。 */
let lastState: RouteState | null = null;
/** 启动探测是否已完成，未完成前不切线路。 */
let selectionReady = false;

function stateFile(): string {
	return join(app.getPath("userData"), "route-state.json");
}

function readCachedState(): RouteState | null {
	try {
		const file = stateFile();
		if (!existsSync(file)) return null;
		const parsed = JSON.parse(readFileSync(file, "utf8")) as RouteState;
		if (typeof parsed?.measuredAt !== "number") return null;
		if (Date.now() - parsed.measuredAt > STATE_TTL_MS) return null;
		return parsed;
	} catch {
		// 缓存损坏不应影响启动，退化为重新探测。
		return null;
	}
}

function writeCachedState(state: RouteState): void {
	try {
		writeFileSync(stateFile(), JSON.stringify(state), "utf8");
	} catch (error) {
		console.warn("[route] 缓存探测结果失败", error);
	}
}

function median(values: number[]): number | null {
	if (values.length === 0) return null;
	const sorted = [...values].sort((a, b) => a - b);
	const mid = Math.floor(sorted.length / 2);
	return sorted.length % 2 === 0 ? (sorted[mid - 1] + sorted[mid]) / 2 : sorted[mid];
}

/** 单次探测：返回首字节耗时（毫秒），失败返回 null。 */
async function probeOnce(candidate: RouteCandidate): Promise<number | null> {
	const controller = new AbortController();
	const timer = setTimeout(() => controller.abort(), PROBE_TIMEOUT_MS);
	const started = performance.now();
	try {
		const response = await net.fetch(`${candidate.origin}${PROBE_PATH}`, {
			method: "GET",
			cache: "no-store",
			// 不跟随跳转：creart.vip 的非 /api/ 路径是 301，跟随会掩盖真实链路。
			redirect: "manual",
			headers: {
				"cache-control": "no-cache",
				"x-desktop-probe": "1",
			},
			signal: controller.signal,
			bypassCustomProtocolHandlers: true,
		} as never);
		const elapsed = performance.now() - started;
		// 释放响应体，避免长时间探测占用连接。
		try {
			await response.body?.cancel();
		} catch {
			/* 忽略取消异常 */
		}
		// 5xx 说明该线路后端不可用，视为失败；401/404 说明链路是通的。
		if (response.status >= 500) return null;
		return elapsed;
	} catch {
		return null;
	} finally {
		clearTimeout(timer);
	}
}

async function probeCandidate(candidate: RouteCandidate): Promise<number | null> {
	const samples: number[] = [];
	for (let i = 0; i < PROBE_SAMPLES; i += 1) {
		const value = await probeOnce(candidate);
		if (value !== null) samples.push(value);
	}
	return median(samples);
}

/** 根据两侧中位延迟决定线路。任何一侧缺失都退回大陆入口。 */
function decide(mainlandMs: number | null, crossborderMs: number | null): RouteId {
	if (!CROSSBORDER_ENABLED) return "mainland";
	if (mainlandMs === null && crossborderMs !== null) return "crossborder";
	if (crossborderMs === null) return "mainland";
	if (mainlandMs === null) return "mainland";
	return crossborderMs < mainlandMs * CROSSBORDER_GAIN_RATIO ? "crossborder" : "mainland";
}

function applyRoute(route: RouteId): void {
	activeRoute = route;
}

/**
 * 执行一次择优。两条线路并行探测，结果写入缓存。
 * 失败不会抛错：任何异常都保持当前线路不变。
 */
export async function selectRoute(reason = "manual"): Promise<RouteState | null> {
	if (!CROSSBORDER_ENABLED || ROUTE_MODE === "off") {
		applyRoute("mainland");
		selectionReady = true;
		return null;
	}
	if (ROUTE_MODE === "mainland" || ROUTE_MODE === "crossborder") {
		applyRoute(ROUTE_MODE);
		selectionReady = true;
		return null;
	}

	const [mainlandMs, crossborderMs] = await Promise.all([
		probeCandidate(CANDIDATES[0]),
		probeCandidate(CANDIDATES[1]),
	]);

	const chosen = decide(mainlandMs, crossborderMs);
	const state: RouteState = {
		routeId: chosen,
		measuredAt: Date.now(),
		mainlandMs,
		crossborderMs,
	};
	lastState = state;
	writeCachedState(state);

	// shadow 模式只记录不生效，用于上线前观察判定是否正确。
	if (ROUTE_MODE === "shadow") {
		console.info(
			`[route] shadow 判定=${chosen} 大陆=${fmt(mainlandMs)} 跨境=${fmt(crossborderMs)} 触发=${reason}`,
		);
		applyRoute("mainland");
	} else {
		applyRoute(chosen);
		console.info(
			`[route] 选中=${chosen} 大陆=${fmt(mainlandMs)} 跨境=${fmt(crossborderMs)} 触发=${reason}`,
		);
	}

	// 换到跨境线路时重置熔断计数，避免历史失败影响新线路。
	if (chosen === "crossborder") {
		crossborderFailures = 0;
		penalizedUntil = 0;
	}
	selectionReady = true;
	return state;
}

function fmt(value: number | null): string {
	return value === null ? "不可用" : `${Math.round(value)}ms`;
}

/** 当前应使用的 API origin。未完成首次选择前保持大陆入口，避免启动期抖动。 */
export function activeApiOrigin(): string {
	if (!selectionReady) return MAINLAND_ORIGIN;
	if (activeRoute === "crossborder" && Date.now() >= penalizedUntil) return CROSSBORDER_ORIGIN;
	if (activeRoute === "crossborder" && Date.now() < penalizedUntil) return MAINLAND_ORIGIN;
	return MAINLAND_ORIGIN;
}

/** 当前实际生效的线路（考虑熔断）。 */
export function activeRouteId(): RouteId {
	return activeApiOrigin() === MAINLAND_ORIGIN ? "mainland" : "crossborder";
}

/** 请求是否应改写到跨境入口。只对 /api 段生效。 */
export function shouldRouteCrossBorder(url: URL): boolean {
	if (!CROSSBORDER_ENABLED || ROUTE_MODE === "off" || ROUTE_MODE === "shadow") return false;
	if (ROUTE_MODE === "mainland") return false;
	if (ROUTE_MODE === "crossborder") return url.pathname.startsWith("/api");
	return activeApiOrigin() === CROSSBORDER_ORIGIN && url.pathname.startsWith("/api");
}

/** 记录跨境线路请求失败，连续失败达到阈值后熔断一段时间。 */
export function recordCrossBorderFailure(): void {
	crossborderFailures += 1;
	if (crossborderFailures >= FAILURE_THRESHOLD) {
		penalizedUntil = Date.now() + PENALTY_MS;
		console.warn(`[route] 跨境线路连续失败 ${crossborderFailures} 次，熔断 ${PENALTY_MS / 1000}s`);
		crossborderFailures = 0;
	}
}

export function recordCrossBorderSuccess(): void {
	crossborderFailures = 0;
}

/** 读取会话 Cookie 值，供跨域请求手动注入。 */
async function sessionCookieValue(): Promise<string | null> {
	try {
		const jar = session.fromPartition(SESSION_PARTITION);
		const cookies = await jar.cookies.get({ name: SESSION_COOKIE });
		// Domain 放宽的条目才是有效会话，优先它。
		const preferred = cookies.find(cookie => cookie.domain?.startsWith(".")) ?? cookies[0];
		const value = preferred?.value?.trim();
		return value ? value : null;
	} catch (error) {
		console.warn("[route] 读取会话 Cookie 失败", error);
		return null;
	}
}

/**
 * 为跨境请求构造 Cookie 头。
 *
 * 只带会话 Cookie，不转发整份 topapis.cn 的 Cookie jar：
 * 其它 Cookie 可能带 SameSite / 作用域语义，跨主域复制会造成难以排查的串味。
 */
export async function crossBorderCookieHeader(): Promise<string | null> {
	const value = await sessionCookieValue();
	return value ? `${SESSION_COOKIE}=${value}` : null;
}

interface ParsedCookie {
	name: string;
	value: string;
}

function parseSetCookie(line: string): ParsedCookie | null {
	const first = line.split(";")[0]?.trim();
	if (!first) return null;
	const index = first.indexOf("=");
	if (index <= 0) return null;
	const name = first.slice(0, index).trim();
	const value = first.slice(index + 1).trim();
	if (!name) return null;
	return { name, value };
}

/**
 * 吸收跨境响应里的 Set-Cookie，写回大陆域 cookie jar。
 *
 * 必要性：后端下发 Domain=topapis.cn 的会话 Cookie，而响应来自 creart.vip，
 * Chromium 会按域名不匹配直接丢弃。不搬运的话，跨境线路上的登录 / 续期会静默失效，
 * 表现为「请求都成功但一直是未登录」。
 */
export async function absorbCrossBorderCookies(response: Response): Promise<void> {
	const headers = response.headers as Headers & { getSetCookie?: () => string[] };
	let lines: string[] = [];
	try {
		lines = headers.getSetCookie?.() ?? [];
	} catch {
		lines = [];
	}
	if (lines.length === 0) {
		const single = headers.get("set-cookie");
		if (single) lines = [single];
	}
	if (lines.length === 0) return;

	const jar = session.fromPartition(SESSION_PARTITION);
	for (const line of lines) {
		const parsed = parseSetCookie(line);
		if (!parsed) continue;
		// 只关心会话 Cookie；其余（埋点、AB 分桶等）留在原线路，不跨域复制。
		if (parsed.name !== SESSION_COOKIE) continue;
		const expired = /max-age=0/i.test(line);
		try {
			await jar.cookies.set({
				url: `${MAINLAND_ORIGIN}/`,
				name: parsed.name,
				value: expired ? "" : parsed.value,
				domain: ".topapis.cn",
				path: "/",
				secure: true,
				httpOnly: true,
				sameSite: "lax",
			});
		} catch (error) {
			console.warn("[route] 写回会话 Cookie 失败", error);
		}
	}
}

/**
 * 启动时初始化：先用磁盘缓存快速定线路，再后台复测。
 * 这样冷启动不会因为探测而变慢，又能在网络环境变化后自我纠正。
 */
export function initRouteSelection(): void {
	const cached = readCachedState();
	if (cached) {
		lastState = cached;
		// 缓存命中先按旧结论生效，但仍要求一次真实复测的结果才能长期使用。
		if (cached.routeId === "crossborder") applyRoute("crossborder");
		selectionReady = true;
		console.info(
			`[route] 使用缓存 选中=${cached.routeId} 大陆=${fmt(cached.mainlandMs)} 跨境=${fmt(cached.crossborderMs)}`,
		);
	}

	// 后台复测，不阻塞窗口创建。
	void selectRoute(cached ? "startup-revalidate" : "startup");

	// 定期复测：网络环境（开关代理）可能在运行期变化。
	const timer = setInterval(() => {
		void selectRoute("interval");
	}, STATE_TTL_MS);
	// 定时器不应阻止进程退出。
	timer.unref?.();
}

/** 诊断快照，供 IPC / 自助排查使用。 */
export function routeSnapshot(): Record<string, unknown> {
	return {
		mode: ROUTE_MODE,
		active: activeRouteId(),
		mainlandOrigin: MAINLAND_ORIGIN,
		crossborderOrigin: CROSSBORDER_ENABLED ? CROSSBORDER_ORIGIN : null,
		lastState,
		penalized: Date.now() < penalizedUntil,
		ready: selectionReady,
	};
}
