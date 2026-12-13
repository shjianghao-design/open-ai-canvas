/**
 * 同源本地静态服务。
 *
 * 背景：本站会话是 HttpOnly Cookie（Domain 放宽到 topapis.cn、SameSite=Lax），
 * 因此渲染进程的 origin 必须恒为 https://app.topapis.cn。任何改成 file:// 或
 * app:// 的方案都会让 credentials:"include" 的请求丢失 Cookie，登录态直接失效。
 *
 * 做法与 OiiOii Desktop 一致：用 protocol.handle 接管整个 https scheme，
 * 同源静态资源从本地 asar 读取，其余一律原样转给 net.fetch。
 *
 * 三个必须遵守的约束（每一条都对应一次真实故障）：
 *   1. 必须传 bypassCustomProtocolHandlers: true，否则 net.fetch 回到本处理器形成无限递归。
 *   2. /api 与 /auth 绝不能缓冲响应体。本站实时通道是 fetch + SSE（agent.ts / task-center.ts），
 *      一旦把 body 读完再返回，流式输出会变成一次性到达。
 *   3. 无扩展名的导航请求要回落 index.html。前端用 createBrowserRouter（History 模式），
 *      深链接刷新只有 SPA fallback 才能活。
 */

import { app, net, protocol, session } from "electron";
import { createReadStream, existsSync, statSync } from "node:fs";
import { extname, join, normalize, resolve, sep } from "node:path";
import { Readable } from "node:stream";

import { API_ORIGIN, APP_ORIGIN, IS_DEV } from "./config";
import {
	absorbCrossBorderCookies,
	CROSSBORDER_ORIGIN,
	crossBorderCookieHeader,
	recordCrossBorderFailure,
	recordCrossBorderSuccess,
	shouldRouteCrossBorder,
} from "./route-selector";

/**
 * 本地静态根目录。
 *
 * 打包后 web-dist 位于 asar **内部**（electron-builder files 含 "web-dist/**​/*"），
 * 因此基准是 app.getAppPath()（指向 app.asar），而不是它的父目录。
 * Electron 对 asar 打了 fs 补丁，statSync / createReadStream 都能直接读 asar 内文件。
 *
 * 但 getAppPath() 会随启动方式变化（`electron .` / `electron script.js` / 打包运行
 * 三者各不相同），所以这里用候选列表逐个探测，取第一个真正含 index.html 的目录。
 * 这一步不做，测试环境与生产环境就会读到不同路径，出现「测试通过、线上白屏」。
 */
function resolveStaticRoot(): string {
	const appPath = app.getAppPath();
	const candidates = [
		// 打包 / `electron .`：appPath 为 desktop 或 app.asar
		resolve(appPath, "web-dist"),
		// 直接运行 dist/main/xxx.cjs 时的回退
		resolve(appPath, "..", "web-dist"),
		// 从 __dirname 回溯（dist/main → desktop）
		resolve(__dirname, "..", "..", "web-dist"),
		resolve(__dirname, "..", "web-dist"),
	];
	for (const candidate of candidates) {
		try {
			if (existsSync(join(candidate, "index.html"))) return candidate;
		} catch {
			// asar 内某些路径探测可能抛错，忽略并继续下一个候选
		}
	}
	// 全部未命中时返回首选路径，让后续错误信息里能看到实际尝试的位置。
	return candidates[0];
}

const STATIC_ROOT = resolveStaticRoot();

/**
 * 需要原样透传给服务端的路径前缀。
 * 判定必须按「路径段」匹配，不能用 includes —— 否则 /apiary 之类会被误伤。
 */
const PASSTHROUGH_PREFIXES = ["/api", "/auth", "/oauth"];

/** 内容类型表。刻意不引入 mime 依赖，桌面端资源类型是有限集合。 */
const MIME: Record<string, string> = {
	".html": "text/html; charset=utf-8",
	".js": "text/javascript; charset=utf-8",
	".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".svg": "image/svg+xml",
	".png": "image/png",
	".jpg": "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif": "image/gif",
	".ico": "image/x-icon",
	".woff": "font/woff",
	".woff2": "font/woff2",
	".ttf": "font/ttf",
	".otf": "font/otf",
	".wasm": "application/wasm",
	".mp4": "video/mp4",
	".webm": "video/webm",
	".mp3": "audio/mpeg",
	".wav": "audio/wav",
	".glb": "model/gltf-binary",
	".gltf": "model/gltf+json",
	".hdr": "application/octet-stream",
	".txt": "text/plain; charset=utf-8",
	".map": "application/json; charset=utf-8",
};

function mimeOf(file: string): string {
	return MIME[extname(file).toLowerCase()] ?? "application/octet-stream";
}

/**
 * 把 URL 路径安全地映射到本地文件路径。
 * 必须做「解析后前缀校验」，否则 ../%2f 之类的编码穿越可读取任意文件。
 */
function safeResolve(pathname: string): string | null {
	let decoded: string;
	try {
		decoded = decodeURIComponent(pathname);
	} catch {
		// 非法百分号编码直接拒绝，不要放宽成原始字符串继续尝试。
		return null;
	}
	if (decoded.includes("\0")) return null;

	const candidate = resolve(join(STATIC_ROOT, normalize(decoded)));
	// 加 sep 是为了避免 /web-dis 与 /web-dist 这类前缀误判。
	if (candidate !== STATIC_ROOT && !candidate.startsWith(STATIC_ROOT + sep)) return null;
	return candidate;
}

function isPassthrough(pathname: string): boolean {
	return PASSTHROUGH_PREFIXES.some(
		prefix => pathname === prefix || pathname.startsWith(`${prefix}/`),
	);
}

/** 把 Node 流包装成 Web Response，避免整文件读入内存（wasm 单个 31MB）。 */
function streamFile(file: string, headers: Record<string, string>, status = 200): Response {
	const stream = createReadStream(file);
	return new Response(Readable.toWeb(stream) as ReadableStream, { status, headers });
}

function staticResponse(file: string, immutable: boolean): Response {
	const info = statSync(file);
	return streamFile(
		file,
		{
			"Content-Type": mimeOf(file),
			"Content-Length": String(info.size),
			// 本地命中标记。诊断时用它区分「读到 asar」与「回源到了线上」——
			// 两者都可能 200，唯一的区别就是这个头。
			"X-Desktop-Source": "local",
			// assets 目录带内容哈希，可长期缓存；其余一律短缓存，避免发版后拿到旧文件。
			"Cache-Control": immutable
				? "public, max-age=31536000, immutable"
				: "public, max-age=0, must-revalidate",
		},
	);
}

/** 网络请求一律绕开自定义协议处理器，防止协议递归。 */
function fetchNetwork(request: Request): Promise<Response> {
	const headers = new Headers(request.headers);
	headers.set("X-Desktop-Client", "1");
	return net.fetch(request, { bypassCustomProtocolHandlers: true, headers } as never);
}

/**
 * 走跨境线路转发 /api 请求。
 *
 * 与 fetchNetwork 的三点差异（每条都是跨主域必须处理的）：
 *   1. **改写到跨境 origin**，路径与查询串保持不变。
 *   2. **手动注入会话 Cookie**：浏览器不会把 topapis.cn 的 Cookie 带到 creart.vip，
 *      不注入则所有鉴权接口一律 401。
 *   3. **吸收响应的 Set-Cookie**：登录 / 续期下发的会话 Cookie 属于 topapis.cn，
 *      Chromium 会按域名不匹配丢弃，必须写回原域 jar。
 *
 * 请求体必须转发（POST 的 JSON body 丢掉会变成 400），且不能缓冲响应 ——
 * SSE 实时通道也走这里，读整体会退化成一次性输出。
 */
async function fetchCrossBorder(request: Request): Promise<Response> {
	const target = new URL(request.url);
	target.protocol = "https:";
	target.host = new URL(CROSSBORDER_ORIGIN).host;

	const headers = new Headers(request.headers);
	headers.set("X-Desktop-Client", "1");
	// 目标已换域，Host 由 net.fetch 按 URL 重算，这里清掉可能残留的旧值。
	headers.delete("host");

	const cookie = await crossBorderCookieHeader();
	if (cookie) headers.set("cookie", cookie);
	else headers.delete("cookie");

	const hasBody = request.method !== "GET" && request.method !== "HEAD";
	let response: Response;
	try {
		response = await net.fetch(target.toString(), {
			method: request.method,
			headers,
			body: hasBody ? request.body : undefined,
			// 双 half duplex：请求体是流，不声明会让 net.fetch 直接报错。
			duplex: hasBody ? "half" : undefined,
			redirect: "manual",
			bypassCustomProtocolHandlers: true,
		} as never);
	} catch (error) {
		recordCrossBorderFailure();
		throw error;
	}

	// 5xx 视为线路故障；4xx 是业务语义，不能算线路坏了。
	if (response.status >= 500) recordCrossBorderFailure();
	else recordCrossBorderSuccess();

	// 登录 / 续期会在这里下发会话 Cookie，同步写回大陆域 jar。
	void absorbCrossBorderCookies(response).catch(() => {
		/* 搬运失败不影响本次响应 */
	});

	return response;
}

async function handleRequest(request: Request): Promise<Response> {
	const url = new URL(request.url);

	// ① 非本站 origin：图片 / CDN / 第三方，全部直连，不参与本地裁决。
	if (url.origin !== APP_ORIGIN && url.origin !== API_ORIGIN) {
		return net.fetch(request, { bypassCustomProtocolHandlers: true });
	}

	// ② 接口与授权：无缓冲透传。
	//
	// 择优只作用于 /api 段：/auth、/oauth 是浏览器导航式的第三方回调，
	// 换域会让 OAuth state 与回跳地址不匹配，必须固定走大陆入口。
	if (isPassthrough(url.pathname)) {
		if (shouldRouteCrossBorder(url)) return fetchCrossBorder(request);
		return fetchNetwork(request);
	}

	// ③ 开发模式不读本地包，交给 Vite dev server。
	if (IS_DEV) return net.fetch(request, { bypassCustomProtocolHandlers: true });

	// ④ 静态资源：本地优先。命中即返回，不回源（版本随 App 锁定，避免 chunk 错配）。
	const file = safeResolve(url.pathname);
	if (file && existsSync(file) && statSync(file).isFile()) {
		return staticResponse(file, url.pathname.startsWith("/assets/"));
	}

	// ⑤ 导航请求回落 SPA 入口。
	//
	// 判据组合（任一满足即为导航）：
	//   a) Accept 含 text/html —— 浏览器地址栏导航的典型特征
	//   b) Sec-Fetch-Mode: navigate —— Chromium 对导航请求的标准标记
	//   c) 路径无扩展名 —— SPA 路由（/canvas/xxx）的形态，静态资源都带扩展名
	//
	// 为什么不能只看 (a)：前端某些场景用 fetch 发起页面级请求，默认 Accept 是 */*，
	// 仅凭 accept 判定会把这类请求漏到网络回源，离线时直接 500。
	// 为什么不能对带扩展名的路径也回落：那样 /assets/missing.js 会返回 HTML，
	// 浏览器报 "Unexpected token '<'"，比 404 更难定位。
	const accept = request.headers.get("accept") ?? "";
	const isNavigate =
		accept.includes("text/html") ||
		(request.headers.get("sec-fetch-mode") ?? "") === "navigate" ||
		extname(url.pathname) === "";

	if (request.method === "GET" && isNavigate) {
		const indexHtml = join(STATIC_ROOT, "index.html");
		if (existsSync(indexHtml)) {
			return streamFile(indexHtml, {
				"Content-Type": MIME[".html"],
				"Cache-Control": "no-store",
				"X-Desktop-Source": "local-spa-fallback",
			});
		}
	}

	// ⑥ 其余（大体积数据资源：模型 / 主题 / 样例）回源 CDN，并标记便于诊断。
	return net.fetch(request, { bypassCustomProtocolHandlers: true });
}

/**
 * 注册协议处理器。必须在 app.whenReady() 之后、创建窗口之前调用。
 */
export function registerLocalProtocol(): void {
	const target = session.defaultSession;
	if (!target) throw new Error("defaultSession 不可用");

	protocol.handle("https", request =>
		handleRequest(request).catch(error => {
			// 处理器内抛错会表现为渲染进程白屏且无堆栈，必须自己兜住并返回可读错误。
			console.error("[protocol] 请求失败", request.url, error);
			return new Response(`本地资源加载失败\n${String(error)}`, {
				status: 500,
				headers: { "Content-Type": "text/plain; charset=utf-8" },
			});
		}),
	);
}

/** 供构建脚本与诊断页使用。 */
export const PATHS = { STATIC_ROOT };