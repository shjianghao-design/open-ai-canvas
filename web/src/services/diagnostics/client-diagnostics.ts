import { type AxiosError, type AxiosRequestConfig } from "axios";

import { apiClient } from "@/services/api/request";

export type ClientDiagnosticLevel = "info" | "warning" | "error";
export type ClientDiagnosticCategory = "navigation" | "action" | "request" | "runtime" | "task" | "plugin";

export type ClientDiagnosticEvent = {
    id: string;
    timestamp: string;
    level: ClientDiagnosticLevel;
    category: ClientDiagnosticCategory;
    code?: string;
    message: string;
    route?: string;
    durationMs?: number;
    httpStatus?: number;
    requestId?: string;
    traceId?: string;
    taskId?: string;
    projectId?: string;
    canvasId?: string;
    nodes_before?: number;
    nodes_after?: number;
    stack?: string;
};

type DiagnosticEventInput = Omit<ClientDiagnosticEvent, "id" | "timestamp"> & { timestamp?: string };
type RequestDiagnosticMeta = { startedAt: number; traceId: string };

const maxEvents = 500;
const events: ClientDiagnosticEvent[] = [];
const requestMeta = new WeakMap<object, RequestDiagnosticMeta>();
let initialized = false;
let scopedUserId = "";
let activeTraceId = createDiagnosticId("trace");

export function initializeClientDiagnostics() {
    if (initialized || typeof window === "undefined") return;
    initialized = true;
    window.addEventListener("error", (event) => {
        recordDiagnosticEvent({
            level: "error",
            category: "runtime",
            message: event.message || "页面运行异常",
            stack: event.error instanceof Error ? event.error.stack : undefined,
        });
    });
    window.addEventListener("unhandledrejection", (event) => {
        const reason = event.reason instanceof Error ? event.reason : new Error(String(event.reason || "未处理的 Promise 异常"));
        recordDiagnosticEvent({ level: "error", category: "runtime", message: reason.message, stack: reason.stack });
    });

    apiClient.interceptors.request.use(
        (config) => {
            const route = normalizeRoute(config.url);
            if (config.method?.toLowerCase() === "post" && route === "/tasks") {
                activeTraceId = createDiagnosticId("trace");
            }
            const traceId = activeTraceId;
            setTraceHeader(config, traceId);
            // 桌面端每个请求带上客户端版本，后端据此判断是否过旧并返回 426。
            // 只在桌面环境设置：Web 端不带这个头，后端就完全跳过版本协商，
            // 保证现有网页用户行为零变化。
            const desktopApi = typeof window !== "undefined" ? window.yingceDesktop : undefined;
            const desktopVersion = normalizeDesktopVersion(desktopApi?.version);
            if (desktopVersion) {
                config.headers = config.headers ?? {};
                (config.headers as Record<string, string>)["X-Desktop-Version"] = desktopVersion;
            }
            requestMeta.set(config, { startedAt: performance.now(), traceId });
            return config;
        },
        (error) => {
            recordDiagnosticEvent({ level: "error", category: "request", message: "请求发送前失败" });
            return Promise.reject(error);
        },
    );
    apiClient.interceptors.response.use(
        (response) => {
            const config = response.config;
            const meta = requestMeta.get(config);
            const route = normalizeRoute(config.url);
            const status = response.status;
            const businessCode = response.data && typeof response.data === "object" && "code" in response.data ? Number(response.data.code) : 0;
            const requestId = readHeader(response.headers, "x-request-id");
            recordDiagnosticEvent({
                level: status >= 400 || businessCode !== 0 ? "error" : "info",
                category: "request",
                code: businessCode !== 0 ? String(businessCode) : undefined,
                message: String(config.method || "GET").toUpperCase() + " " + route,
                route,
                durationMs: meta ? Math.max(0, Math.round(performance.now() - meta.startedAt)) : undefined,
                httpStatus: status,
                requestId,
                traceId: meta?.traceId,
            });
            return response;
        },
        (error: AxiosError) => {
            const config = error.config;
            const meta = config ? requestMeta.get(config) : undefined;
            const response = error.response;
            const body = response?.data && typeof response.data === "object" ? (response.data as { code?: number; msg?: string; reason?: string }) : undefined;
            const route = normalizeRoute(config?.url);
            recordDiagnosticEvent({
                level: "error",
                category: "request",
                code: body?.code !== undefined ? String(body.code) : response?.status ? "HTTP_" + response.status : "NETWORK_ERROR",
                message: body?.msg || String(config?.method || "GET").toUpperCase() + " " + route + " 请求失败",
                route,
                durationMs: meta ? Math.max(0, Math.round(performance.now() - meta.startedAt)) : undefined,
                httpStatus: response?.status,
                requestId: response ? readHeader(response.headers, "x-request-id") : undefined,
                traceId: meta?.traceId,
            });
            // 桌面端版本过低：后端返回 426，触发强制升级。
            // 必须放在这里（统一请求出口），否则每个接口都要各自处理一遍，
            // 漏一处就会让老客户端在某个页面上静默失败。
            if (response?.status === 426) {
                handleDesktopUpgradeRequired(response.headers);
            }
            // 登录态失效：401 必须在这里统一兜底，否则会变成页面上的业务错误。
            // 典型表现（真实工单）：会话过期后打开画布列表，页面显示
            // 「画布列表读取失败」+ 后端原文「请先登录」，用户完全不知道该做什么，
            // 点「重试」也只会再失败一次。正确做法是回到登录流程。
            if (response?.status === 401) {
                handleUnauthorized(body?.reason, route);
            }
            return Promise.reject(error);
        },
    );
}

/** 防止一屏并发请求各自触发一次升级检查。 */
let upgradePrompted = false;

/** 防止并发 401（一个页面通常同时发十几个请求）反复打开登录弹窗。 */
let unauthorizedHandling = false;

/**
 * 登录态失效（401）的统一处理。
 *
 * 为什么必须集中处理：页面各自 catch 只会把后端的「请先登录」原样渲染成
 * 业务错误（历史上表现为画布页「画布列表读取失败」，用户点重试仍然失败，
 * 因为根因是会话没了而不是网络）。这里统一做三件事：
 *   1. 清掉本地会话缓存与用户态，避免继续用失效身份发请求；
 *   2. 清空查询缓存，防止旧账号数据残留在内存里被渲染；
 *   3. 拉起登录流程，让用户有明确可执行的下一步。
 *
 * 三种情况要跳过，否则会打断正常流程：
 *   - 认证接口自身（登录密码错误也会是 401，不能再弹一次登录框）；
 *   - 已经在登录页/登录弹窗打开时，避免无限重入；
 *   - 本来就是匿名访客访问公开接口（后端约定这些接口返回 200 + user:null，
 *     真出 401 说明接口需登录，此时拉登录框仍是正确行为，故不排除）。
 */
function handleUnauthorized(reason?: string, route?: string) {
    if (unauthorizedHandling) return;
    if (typeof window === "undefined") return;
    // 认证接口自身失败（账号密码错误、验证码错误等）交给表单就地提示。
    if (route && route.includes("/auth/")) return;
    if (window.location.pathname.startsWith("/login")) return;

    unauthorizedHandling = true;
    recordDiagnosticEvent({
        level: "warning",
        category: "runtime",
        code: "auth.session_expired",
        message: reason === "unauthorized" ? "登录状态已失效，请重新登录" : "登录状态已失效，请重新登录",
    });

    void (async () => {
        try {
            const [{ invalidateAuthSessionCache }, { applyUserSession }, { useAuthDialogStore }, { appQueryClient }] = await Promise.all([
                import("@/services/api/auth"),
                import("@/lib/user-session"),
                import("@/stores/use-auth-dialog-store"),
                import("@/lib/query-client"),
            ]);
            invalidateAuthSessionCache();
            appQueryClient.clear();
            // 只清本地身份：服务端会话已经失效，再调 /auth/logout 只会再拿一个 401。
            await applyUserSession({ user: null });
            useAuthDialogStore.getState().openDialog("login", window.location.pathname + window.location.search);
        } catch {
            // 兜底：清态失败也不能把用户卡死在错误页，至少给一次硬刷新入口。
            recordDiagnosticEvent({ level: "error", category: "runtime", code: "auth.session_reset_failed", message: "清理失效登录态失败" });
        } finally {
            // 留出窗口，避免同一批并发请求在清理完成前重复进入。
            window.setTimeout(() => {
                unauthorizedHandling = false;
            }, 1500);
        }
    })();
}

/**
 * 处理桌面端版本过低（426）。
 *
 * 只在桌面客户端里生效：Web 版本刷新即更新，不存在版本落后问题，
 * 若把这段逻辑也跑在浏览器里，会误弹一个用户无法处理的升级提示。
 *
 * 只触发一次：一个页面通常并发发起十几个请求，全部返回 426 时
 * 如果每个都去调升级检查，会打出一串重复对话框。
 */
function handleDesktopUpgradeRequired(headers: unknown) {
    if (upgradePrompted) return;
    const api = typeof window !== "undefined" ? window.yingceDesktop : undefined;
    if (!api) return; // Web 环境直接忽略
    upgradePrompted = true;

    const minVersion = readHeader(headers, "x-desktop-min-version") ?? "";
    recordDiagnosticEvent({
        level: "error",
        category: "runtime",
        message: minVersion
            ? `客户端版本过低，需要升级到 ${minVersion}`
            : "客户端版本过低，需要升级",
    });

    // requireUpgrade 会禁用应用内操作并拉起更新流程；
    // 失败时桌面端主进程会给出「前往官网下载」的兜底出口。
    void api.updater.requireUpgrade().catch(() => {
        // 升级流程本身出错不应再抛到业务代码里，避免掩盖原始的 426。
        upgradePrompted = false;
    });
}

export function setDiagnosticUserScope(userId: string) {
    const next = userId.trim();
    if (next === scopedUserId) return;
    const preserveStartupEvents = !scopedUserId && Boolean(next);
    scopedUserId = next;
    if (!preserveStartupEvents) events.length = 0;
    activeTraceId = createDiagnosticId("trace");
}

export function recordDiagnosticEvent(input: DiagnosticEventInput) {
    const event: ClientDiagnosticEvent = {
        id: createDiagnosticId("event"),
        timestamp: input.timestamp || new Date().toISOString(),
        level: input.level,
        category: input.category,
        code: redactClientText(input.code),
        message: redactClientText(input.message) || "未命名诊断事件",
        route: normalizeRoute(input.route || browserLocation()?.pathname || ""),
        durationMs: input.durationMs === undefined ? undefined : clampNumber(input.durationMs, 0, 86_400_000),
        httpStatus: input.httpStatus === undefined ? undefined : clampNumber(input.httpStatus, 0, 599),
        requestId: safeDiagnosticId(input.requestId),
        traceId: safeDiagnosticId(input.traceId || activeTraceId),
        taskId: safeDiagnosticId(input.taskId),
        projectId: safeDiagnosticId(input.projectId),
        canvasId: safeDiagnosticId(input.canvasId),
        nodes_before: input.nodes_before === undefined ? undefined : clampNumber(input.nodes_before, 0, 10_000_000),
        nodes_after: input.nodes_after === undefined ? undefined : clampNumber(input.nodes_after, 0, 10_000_000),
        stack: redactClientText(input.stack, 4000),
    };
    events.push(event);
    if (events.length > maxEvents) events.splice(0, events.length - maxEvents);
}

export function getClientDiagnosticEvents(range?: { from?: Date; to?: Date }) {
    const from = range?.from?.getTime() ?? Number.NEGATIVE_INFINITY;
    const to = range?.to?.getTime() ?? Number.POSITIVE_INFINITY;
    return events
        .filter((event) => {
            const timestamp = Date.parse(event.timestamp);
            return Number.isFinite(timestamp) && timestamp >= from && timestamp <= to;
        })
        .map((event) => ({ ...event }));
}

export function getDiagnosticRuntime() {
    return {
        appVersion: String(import.meta.env.VITE_APP_VERSION || "dev"),
        buildCommit: String(import.meta.env.VITE_BUILD_COMMIT || "unknown"),
        buildTime: String(import.meta.env.VITE_BUILD_TIME || "unknown"),
        browser: typeof navigator !== "undefined" ? navigator.userAgent : "",
        os: typeof navigator !== "undefined" ? navigator.platform : "",
        timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || "",
    };
}

export function getDiagnosticTraceId() {
    return activeTraceId;
}

function setTraceHeader(config: AxiosRequestConfig, traceId: string) {
    if (!config.headers) config.headers = {};
    if (typeof config.headers.set === "function") config.headers.set("X-Canvas-Trace-ID", traceId);
    else config.headers["X-Canvas-Trace-ID"] = traceId;
}

function readHeader(headers: unknown, key: string) {
    if (!headers || typeof headers !== "object") return undefined;
    const candidate = headers as { get?: (name: string) => string | null; [name: string]: unknown };
    if (typeof candidate.get === "function") return candidate.get(key) || undefined;
    const value = candidate[key] ?? candidate[key.toLowerCase()];
    return typeof value === "string" ? value : undefined;
}

/**
 * 校验并规范化桌面端上报的版本号。
 *
 * preload 若把 version 暴露成 Promise（异步取值写在字面量里就会这样），
 * 直接塞进请求头会变成 "[object Promise]"。后端解析版本失败时按「无法比较」
 * 处理并放行，于是强制升级静默失效 —— 排查时只能看到一串正常请求。
 * 因此这里只接受形如 1.2.3 / 1.2.3-beta.1 的语义化版本，其余一律不带头。
 */
function normalizeDesktopVersion(value: unknown): string {
    if (typeof value !== "string") return "";
    const trimmed = value.trim();
    if (!/^\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$/.test(trimmed)) return "";
    return trimmed;
}

// 诊断只在真实浏览器里有地址。测试与 SSR 环境里 `window` 可能存在但 `window.location` 不存在
// （bun test 就是这样），所以两个都要探测，不能只看 typeof window。
function browserLocation(): Location | undefined {
    return typeof window !== "undefined" && window.location ? window.location : undefined;
}

function normalizeRoute(value?: string) {
    const raw = String(value || "").trim();
    if (!raw) return browserLocation()?.pathname || "/";
    try {
        const parsed = new URL(raw, browserLocation()?.origin || "http://localhost");
        return parsed.pathname || "/";
    } catch {
        return raw.split(/[?#]/, 1)[0] || "/";
    }
}

function safeDiagnosticId(value?: string) {
    const normalized = String(value || "").trim();
    return /^[A-Za-z0-9._:-]{1,96}$/.test(normalized) ? normalized : undefined;
}

function redactClientText(value?: string, maxLength = 1200) {
    let text = String(value || "").trim();
    if (!text) return "";
    text = text.replace(/(authorization|cookie|set-cookie|api[_-]?key|secret[_-]?key|password|token)\s*[:=]\s*[^\s,;]+/gi, "$1=[REDACTED]");
    text = text.replace(/https?:\/\/[^\s"'<>]+/gi, (url) => {
        try {
            const parsed = new URL(url);
            parsed.search = "";
            parsed.hash = "";
            return parsed.toString();
        } catch {
            return url.split(/[?#]/, 1)[0];
        }
    });
    return text.slice(0, maxLength);
}

function clampNumber(value: number, min: number, max: number) {
    return Math.max(min, Math.min(max, Math.round(Number.isFinite(value) ? value : min)));
}

function createDiagnosticId(prefix: string) {
    if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") return prefix + "-" + crypto.randomUUID().replaceAll("-", "").slice(0, 24);
    return prefix + "-" + Date.now().toString(36) + "-" + Math.random().toString(36).slice(2, 12);
}
