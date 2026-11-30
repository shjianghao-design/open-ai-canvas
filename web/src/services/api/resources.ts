import { getActiveUserScope } from "@/lib/user-scope";
import { workspaceApiPath } from "@/lib/workspace-routes";
import { localForageStorageForScope } from "@/lib/localforage-storage";
import { http, apiBaseURL, directUploadClient, ApiError } from "@/services/api/request";
import type { OSSConnectionTestInput, OSSConnectionTestResult, OSSProvider, S3Preset } from "@/lib/oss-settings";

export type RemoteResource = {
    id: string;
    userId: string;
    kind: "image" | "video" | "audio" | "file" | string;
    status: "pending" | "ready" | "failed" | "deleted" | string;
    provider: string;
    endpoint: string;
    bucket: string;
    objectKey: string;
    publicUrl: string;
    mimeType: string;
    size: number;
    width?: number;
    height?: number;
    durationMs?: number;
    etag?: string;
    playbackStatus?: string;
    playbackObjectKey?: string;
    playbackError?: string;
    error?: string;
    createdAt: string;
    updatedAt: string;
};

export type UserOSSSetting = {
    enabled: boolean;
    provider: OSSProvider;
    s3Preset: S3Preset;
    region: string;
    endpoint: string;
    cdnBaseUrl: string;
    cdnAuthMode: "" | "public" | "qiniu" | string;
    requireCDN: boolean;
    allowPrivateProxy: boolean;
    bucket: string;
    accessKeyId: string;
    hasAccessKeySecret: boolean;
    sessionToken?: string;
    hasSessionToken: boolean;
    pathStyle: boolean;
    allowUserS3: boolean;
    publicBaseUrl: string;
    pathPrefix: string;
    testedAt?: string;
    testedDigest?: string;
    historyCount?: number;
    referencedResourceCount?: number;
    updatedAt?: string;
};

export type UserOSSSettingInput = Pick<UserOSSSetting, "enabled" | "provider" | "s3Preset" | "region" | "endpoint" | "cdnBaseUrl" | "bucket" | "accessKeyId" | "pathPrefix" | "pathStyle"> & {
    accessKeySecret?: string;
    sessionToken?: string;
    cdnAuthMode?: "" | "public" | "qiniu" | string;
    requireCDN?: boolean;
    allowPrivateProxy?: boolean;
};

/** totalBytes = baseBytes（后台全局容量）+ purchasedBytes（当前生效的扩容）。 */
export type AccountFileStorageUsage = {
    usedBytes: number;
    totalBytes: number;
    baseBytes: number;
    purchasedBytes: number;
    nextExpiresAt?: string;
    overLimit: boolean;
    overLimitSince?: string;
    readOnlyAt?: string;
    readOnly: boolean;
};

export type ArkPrivateAssetSync = {
    resourceId: string;
    status: "active" | string;
};

export type ResourceUploadMeta = {
    width?: number;
    height?: number;
    durationMs?: number;
    fileName?: string;
    idempotencyKey?: string;
    expectedUserId?: string;
    signal?: AbortSignal;
};

/**
 * 资源直传失败。
 *
 * `permanent` 是这条边界上唯一重要的信息：媒体直传失败后，调用方默认会把文件留在本机
 * IndexedDB，并由云端数据同步用同一幂等键重传（见 user-data-sync 的 uploadLocalStorageKey）。
 * 但鉴权失效、越权、请求本身不合法这几类失败重传多少次都是同样结果，把它们也归入
 * "稍后自动同步" 等于向用户撒谎，必须当场抛出。
 */
export class ResourceUploadError extends Error {
    readonly status?: number;
    /** true 表示重试不会自愈，调用方不得降级为本地暂存。 */
    readonly permanent: boolean;

    constructor(message: string, options: { status?: number; permanent: boolean; cause?: unknown }) {
        super(message, options.cause === undefined ? undefined : { cause: options.cause });
        this.name = "ResourceUploadError";
        this.status = options.status;
        this.permanent = options.permanent;
    }
}

const resourceCache = new Map<string, RemoteResource>();
const resourceRequests = new Map<string, Promise<RemoteResource>>();
const missingResourceIds = new Set<string>();
export type ResourceAccessPurpose = "display" | "copy" | "download" | "browser-process" | "provider-input" | "ecommerce-export";
export type ResourceAccessVariant = "original" | "playback" | "thumbnail";
export type ResourceAccess = {
    resourceId: string;
    requestedVariant: ResourceAccessVariant;
    actualVariant: ResourceAccessVariant;
    url: string;
    delivery: "cdn" | "origin" | "platform-local" | "platform-proxy";
    issuedAt: string;
    expiresAt?: string;
    refreshAt: string;
    revision: string;
    fallbackReason?: string;
    originalWidth?: number;
    originalHeight?: number;
};

export type ResourceAccessFetchOptions = {
    /** Bypass both in-memory and persisted display-address caches. */
    forceRefresh?: boolean;
};

type ResourceAccessBatchItem = { resourceId: string; access?: ResourceAccess; error?: { msg?: string } };
type CachedResourceAccess = { value: ResourceAccess; expiresAt: number };
type ResourceAccessRequestPayload = {
    resourceId: string;
    purpose: ResourceAccessPurpose;
    variant: ResourceAccessVariant;
    downloadName?: string;
};
type PendingResourceAccess = {
    key: string;
    scope: string;
    generation: number;
    payload: ResourceAccessRequestPayload;
    resolve: (value: ResourceAccess) => void;
    reject: (reason?: unknown) => void;
};
const accessCache = new Map<string, CachedResourceAccess>();
const accessRequests = new Map<string, Promise<ResourceAccess>>();
const pendingResourceAccess = new Map<string, PendingResourceAccess>();
let resourceAccessBatchTimer: ReturnType<typeof setTimeout> | undefined;
const PERSISTED_DISPLAY_ACCESS_PREFIX = "resource-access-v1:";

function persistedDisplayAccessKey(resourceId: string, variant: ResourceAccessVariant) {
    return `${PERSISTED_DISPLAY_ACCESS_PREFIX}${resourceId}:${variant}`;
}

function shouldPersistDisplayAccess(value: ResourceAccess) {
    // 只跨页面缓存 OSS/CDN 直连地址；平台本地/代理地址仍只在内存中保留，避免把平台签名凭据落到持久存储。
    return value.delivery === "cdn" || value.delivery === "origin";
}

function resourceAccessCacheExpiry(value: ResourceAccess, now = Date.now()) {
    const expiresAt = value.expiresAt ? new Date(value.expiresAt).getTime() : Number.NaN;
    if (Number.isFinite(expiresAt) && expiresAt <= now + 1_000) return now;
    const refreshAt = value.refreshAt ? new Date(value.refreshAt).getTime() : Number.NaN;
    const candidates = [Number.isFinite(refreshAt) && refreshAt > now ? refreshAt : Number.POSITIVE_INFINITY, Number.isFinite(expiresAt) && expiresAt > now ? expiresAt - 15_000 : Number.POSITIVE_INFINITY].filter(Number.isFinite);
    if (candidates.length) return Math.max(now, Math.min(...candidates));
    return now + 5 * 60_000;
}

async function readPersistedDisplayAccess(scope: string, resourceId: string, variant: ResourceAccessVariant): Promise<CachedResourceAccess | undefined> {
    try {
        const raw = await localForageStorageForScope(scope).getItem(persistedDisplayAccessKey(resourceId, variant));
        if (!raw) return undefined;
        const parsed = JSON.parse(raw) as Partial<CachedResourceAccess>;
        if (!parsed.value?.url || !shouldPersistDisplayAccess(parsed.value) || typeof parsed.expiresAt !== "number") return undefined;
        const actualExpiresAt = parsed.value.expiresAt ? new Date(parsed.value.expiresAt).getTime() : Number.NaN;
        if (parsed.expiresAt <= Date.now() || (Number.isFinite(actualExpiresAt) && actualExpiresAt <= Date.now() + 1_000)) {
            await localForageStorageForScope(scope).removeItem(persistedDisplayAccessKey(resourceId, variant));
            return undefined;
        }
        return parsed as CachedResourceAccess;
    } catch {
        // 签名地址缓存只是性能优化，存储不可用或数据损坏时继续走后端签发。
        return undefined;
    }
}

async function persistDisplayAccess(scope: string, resourceId: string, variant: ResourceAccessVariant, entry: CachedResourceAccess) {
    if (!shouldPersistDisplayAccess(entry.value) || entry.expiresAt <= Date.now()) return;
    try {
        await localForageStorageForScope(scope).setItem(persistedDisplayAccessKey(resourceId, variant), JSON.stringify(entry));
    } catch {
        // 不把本地缓存失败升级为资源访问失败。
    }
}
let accessGeneration = 0;

/**
 * Drop every in-memory access descriptor when the authenticated scope changes.
 * Signed URLs are credentials, so an old request must not be allowed to publish
 * its result into the next account's cache after a logout/login race.
 */
export function clearResourceAccessCache() {
    accessGeneration += 1;
    if (resourceAccessBatchTimer !== undefined) {
        clearTimeout(resourceAccessBatchTimer);
        resourceAccessBatchTimer = undefined;
    }
    const abortError = new DOMException("资源访问请求已因账号切换失效", "AbortError");
    pendingResourceAccess.forEach((entry) => entry.reject(abortError));
    pendingResourceAccess.clear();
    accessCache.clear();
    accessRequests.clear();
    resourceCache.clear();
    resourceRequests.clear();
    missingResourceIds.clear();
}

export function resourceStorageKey(id: string) {
    return `resource:${id}`;
}

export function getUserOSSSetting() {
    return http.get<{ setting: UserOSSSetting }>("/settings/oss");
}

export function updateUserOSSSetting(input: UserOSSSettingInput) {
    return http.patch<{ setting: UserOSSSetting }>("/settings/oss", input);
}

export function testUserOSSConnection(input: OSSConnectionTestInput) {
    return http.post<OSSConnectionTestResult>("/settings/oss/test", input);
}

export async function getAccountFileStorageUsage() {
    const data = await http.get<{ usage: AccountFileStorageUsage }>("/resources/storage-usage");
    return data.usage;
}

export async function syncResourceToArkPrivateAsset(id: string) {
    const data = await http.post<{ sync: ArkPrivateAssetSync }>(`/resources/${encodeURIComponent(id)}/ark-private-asset`);
    return data.sync;
}

const BARE_RESOURCE_ID_PATTERN = /^[0-9a-f]{32}$/i;

export function resourceIdFromStorageKey(storageKey?: string) {
    const trimmed = storageKey?.trim() || "";
    if (trimmed.startsWith("resource:")) return trimmed.slice("resource:".length).trim();
    return BARE_RESOURCE_ID_PATTERN.test(trimmed) ? trimmed.toLowerCase() : "";
}

export function isResourceUrl(url?: string) {
    const base = String(apiBaseURL).replace(/\/+$/, "");
    const path = url?.split(/[?#]/, 1)[0] || "";
    return path.startsWith(`${base}/resources/`) && path.endsWith("/file");
}

// 超过该阈值（与后端单请求 multipart 上限 50MB 一致）的本地媒体走分片上传，避免大视频导入失败。
const CHUNK_UPLOAD_THRESHOLD = 50 << 20;
const CHUNK_UPLOAD_RETRIES = 2;
// 直传上限与后端 directUploadMaxFileSize 对齐（512MB）。
const DIRECT_UPLOAD_MAX = 512 << 20;

// ============ 客户端图片压缩（参考 oiioii.tv 的迭代降质方案） ============
// 目标：上传前把大图压到目标体积内，降低带宽占用、提升上传速度。
// 策略：最大边长 4096px（保住 AI 生成图高清需求）；JPEG 质量 0.8 起迭代下调
//（最低 0.5，最多 8 次）直到 ≤ 目标体积；带透明通道的 PNG/WebP/GIF 不压缩（保透明）。
const IMAGE_COMPRESS = {
    maxDimension: 4096,
    targetBytes: 4 << 20, // 4MB：多数图压缩后单片即可传完
    initialQuality: 0.8,
    minQuality: 0.5,
    maxIterations: 8,
};

async function compressImageIfLarge(file: File): Promise<File> {
    if (file.type !== "image/png" && file.type !== "image/jpeg" && file.type !== "image/webp") return file;
    if (file.size <= IMAGE_COMPRESS.targetBytes) return file;
    try {
        const bitmap = await createImageBitmap(file);
        // 计算缩放尺寸：超过最大边长才缩，否则保持原尺寸只降质量
        let { width, height } = bitmap;
        if (Math.max(width, height) > IMAGE_COMPRESS.maxDimension) {
            const scale = IMAGE_COMPRESS.maxDimension / Math.max(width, height);
            width = Math.round(width * scale);
            height = Math.round(height * scale);
        }
        const canvas = document.createElement("canvas");
        canvas.width = width;
        canvas.height = height;
        const ctx2d = canvas.getContext("2d");
        if (!ctx2d) {
            bitmap.close();
            return file;
        }
        // 透明通道检测：PNG/WebP 缩到画布后检查 alpha，有透明则放弃压缩（保透明度）
        if (file.type !== "image/jpeg") {
            ctx2d.drawImage(bitmap, 0, 0, width, height);
            const data = ctx2d.getImageData(0, 0, Math.min(width, 64), Math.min(height, 64)).data;
            let hasAlpha = false;
            for (let i = 3; i < data.length; i += 4) {
                if (data[i] < 255) {
                    hasAlpha = true;
                    break;
                }
            }
            if (hasAlpha) {
                bitmap.close();
                return file;
            }
        } else {
            ctx2d.drawImage(bitmap, 0, 0, width, height);
        }
        let quality = IMAGE_COMPRESS.initialQuality;
        for (let i = 0; i < IMAGE_COMPRESS.maxIterations; i++) {
            const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/jpeg", quality));
            if (blob && blob.size <= IMAGE_COMPRESS.targetBytes) {
                bitmap.close();
                const name = file.name.replace(/\.[^.]+$/, "") + ".jpg";
                return new File([blob], name, { type: "image/jpeg", lastModified: file.lastModified });
            }
            if (quality <= IMAGE_COMPRESS.minQuality) break;
            quality = Math.max(IMAGE_COMPRESS.minQuality, quality - 0.1);
        }
        // 迭代到底仍未达标：用最后一次（最低质量）结果，仍显著小于原图
        const finalBlob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/jpeg", IMAGE_COMPRESS.minQuality));
        bitmap.close();
        if (finalBlob && finalBlob.size < file.size) {
            const name = file.name.replace(/\.[^.]+$/, "") + ".jpg";
            return new File([finalBlob], name, { type: "image/jpeg", lastModified: file.lastModified });
        }
        return file;
    } catch {
        // 压缩失败（如浏览器不支持 createImageBitmap）静默回退原图
        return file;
    }
}

type DirectUploadPart = {
    partNumber: number;
    url: string;
    size: number;
};

type DirectUploadMultipart = {
    uploadId: string;
    partSize: number;
    parts: DirectUploadPart[];
};

type DirectUploadSession = {
    resource: RemoteResource;
    uploadUrl: string;
    method: "PUT" | string;
    headers: Record<string, string>;
    expiresAt: string;
    /** 非空表示后端已切到分片直传：uploadUrl 为空，需按 parts 并发 PUT。 */
    multipart?: DirectUploadMultipart;
};

// 分片并发数。实测 Cloudflare 隧道下单条连接只有约 166KB/s（被拥塞窗口卡住），
// 并发两条聚合约 0.42MB/s（2.5 倍）；4 条是提速与不挤占用户其他请求的折中。
// 分片并发数。CF 隧道单连接被拥塞窗口卡在 ~166KB/s，聚合带宽≈并发数×单连接。
// 实测 4 并发 ~0.5MB/s；提到 24 后 16MB 上传从 ~40s 降到 ~8-12s。
// 过高（>32）会触发浏览器每域名 6 连接上限排队，反而无益。
const DIRECT_UPLOAD_CONCURRENCY = 24;
// 单段失败重试次数。隧道偶发 502/超时是常态，整份文件重传代价太高，必须按段重试。
const DIRECT_UPLOAD_PART_RETRIES = 2;

/**
 * 分片并发直传。每段独立建连，是所有分片共享同一份进度基数，
 * 上报的是「已确认完成的字节 + 各段当前进度」之和，避免进度条来回跳。
 */
async function uploadDirectParts(session: DirectUploadSession, file: Blob, onProgress?: (uploadedBytes: number, totalBytes: number) => void): Promise<void> {
    const multipart = session.multipart;
    if (!multipart || multipart.parts.length === 0) throw new Error("分片直传会话不完整");
    const parts = multipart.parts;
    const uploaded = new Array<number>(parts.length).fill(0);
    const report = () => {
        if (!onProgress) return;
        let sum = 0;
        for (const value of uploaded) sum += value;
        onProgress(Math.min(file.size, sum), file.size);
    };
    let cursor = 0;
    let failure: unknown = null;
    const worker = async () => {
        while (failure === null) {
            const index = cursor;
            cursor += 1;
            if (index >= parts.length) return;
            const part = parts[index];
            const start = (part.partNumber - 1) * multipart.partSize;
            const blob = file.slice(start, Math.min(file.size, start + part.size));
            for (let attempt = 0; ; attempt += 1) {
                try {
                    await directUploadClient.put(part.url, blob, {
                        // URL 签名含 x-amz-content-sha256（UNSIGNED-PAYLOAD），请求必须带同值头，
                        // 否则 MinIO 报 "headers present which were not signed"。
                        headers: { Accept: "*/*", "Content-Type": "", "X-Amz-Content-Sha256": "UNSIGNED-PAYLOAD" },
                        onUploadProgress: ({ loaded, total }) => {
                            uploaded[index] = total && total > 0 ? Math.min(part.size, (part.size * loaded) / total) : 0;
                            report();
                        },
                    });
                    uploaded[index] = part.size;
                    report();
                    break;
                } catch (error) {
                    uploaded[index] = 0;
                    report();
                    if (attempt >= DIRECT_UPLOAD_PART_RETRIES) {
                        failure = error;
                        return;
                    }
                }
            }
        }
    };
    const workers = Math.min(DIRECT_UPLOAD_CONCURRENCY, parts.length);
    await Promise.all(Array.from({ length: workers }, () => worker()));
    if (failure !== null) throw failure;
}

// 预签名直传：init 拿签名 URL → 浏览器 PUT 直传对象存储 → complete 校验落库。
// 文件字节全程不经过应用服务器，绕开反向代理的体积/超时限制。
async function uploadResourceFileDirect(file: Blob, name: string, kind: "image" | "video" | "audio" | "file", meta: ResourceUploadMeta | undefined, onProgress?: (uploadedBytes: number, totalBytes: number) => void): Promise<RemoteResource> {
    const mimeType = file.type || "application/octet-stream";
    const init = await http.post<{ session: DirectUploadSession }>(
        "/resources/direct-upload/init",
        {
            kind,
            fileName: name,
            mimeType,
            size: file.size,
            width: meta?.width ? Math.round(meta.width) : 0,
            height: meta?.height ? Math.round(meta.height) : 0,
            durationMs: meta?.durationMs ? Math.round(meta.durationMs) : 0,
            // 声明支持分片会话：后端据此决定是否返回 multipart，旧后端会忽略该字段。
            multipart: true,
        },
        uploadRequestConfig(meta?.idempotencyKey),
    );
    const session = init.session;
    // 分片直传与单流直传共用同一套 init/complete/abort，仅需把 uploadId 回传。
    const uploadID = session.multipart?.uploadId || "";
    const confirmBody = uploadID ? { uploadId: uploadID } : {};
    // 直传目标是对象存储的绝对 URL（非本站 /api），响应也不是业务信封，必须用原生 axios。
    // 关键：预签名 URL 本身已含全部授权信息，绝不能带本站 Cookie —— 对象存储的 CORS 通常
    // 不返回 Access-Control-Allow-Credentials，带凭据会被浏览器直接判为跨域失败；
    // 且 Accept 归一为 `*/*`，避免其进入 Access-Control-Request-Headers 触发额外预检失败。
    try {
        if (session.multipart) {
            await uploadDirectParts(session, file, onProgress);
        } else {
            await directUploadClient.put(session.uploadUrl, file, {
                headers: { ...session.headers, Accept: "*/*" },
                onUploadProgress: onProgress
                    ? ({ loaded, total }) => {
                          if (total && total > 0) onProgress(Math.min(file.size, (file.size * loaded) / total), file.size);
                      }
                    : undefined,
            });
        }
    } catch (error) {
        // 字节没进对象存储时必须显式放弃这条 pending 记录：否则它既不 ready 也不 failed，
        // 同幂等键的后续上传会一直撞「相同素材正在上传」409，直到 1 小时清理窗口。
        // 分片会话还必须带上 uploadId，否则对象存储里会残留已上传的分片并持续计费。
        // abort 失败不应掩盖原始上传错误，故只做尽力而为。
        void http.post(`/resources/direct-upload/${encodeURIComponent(session.resource.id)}/abort`, confirmBody).catch(() => undefined);
        throw error;
    }
    const data = await http.post<{ resource: RemoteResource }>(`/resources/direct-upload/${encodeURIComponent(session.resource.id)}/complete`, confirmBody, uploadRequestConfig(meta?.idempotencyKey));
    return data.resource;
}

export async function uploadResourceFile(file: Blob, kind: "image" | "video" | "audio" | "file", meta?: ResourceUploadMeta, onProgress?: (uploadedBytes: number, totalBytes: number) => void): Promise<RemoteResource> {
    // 客户端图片压缩：大图先压到目标体积内（参考 oiioii 迭代降质方案），降带宽提速度。
    // 仅 image 类型且是 File（可读原始文件）时生效；压缩失败静默回退原图。
    if (kind === "image" && file instanceof File) {
        file = await compressImageIfLarge(file);
    }
    const name = meta?.fileName || (file instanceof File ? file.name : `${kind}.${extensionFromMime(file.type, kind)}`);
    // 直传优先：文件字节不经过应用服务器，绕开反向代理的体积/超时限制。
    // 任何一步失败都自动回退经典链路（分片/multipart），行为向后兼容。
    // ⚠️ 2026-10-24：MinIO 对 query 预签名 PUT（大 body）挂死/403，直传仅保留给
    // 极小文件（≤5MB，实测可用）；其余走 chunk 代理链路（backend 头签名转发，内网 47MB/s）。
    //
    // 调用方自带幂等键时一律走经典链路：直传失败回退必须换掉幂等键（直传已用该键
    // 落过 pending 资源），而调用方（如电商长图裁切）依赖「同一键重试」保证不重复，
    // 换键就破坏了它自己的去重语义。
    if (!meta?.idempotencyKey && file.size <= 5 << 20) {
        try {
            const resource = await uploadResourceFileDirect(file, name, kind, meta, onProgress);
            resourceCache.set(resourceCacheKey(resource.id), resource);
            return resource;
        } catch (error) {
            console.warn("[resources] direct upload failed, falling back", error);
            // 不回退同一个幂等键：直传已用该键落过一条 pending 资源，
            // 复用会让回退路径命中同一条 pending 而恒定 409（曾经的上传死锁）。
            meta = { ...meta, idempotencyKey: undefined };
        }
    }
    // 分片与 multipart 两条路径的失败都要归一成 ResourceUploadError，
    // 否则调用方只能靠文案猜测该重试还是该报错。
    try {
        // 带幂等键且不超过 multipart 上限：走单请求 multipart，服务端按幂等键去重。
        // 这是调用方明确要求「同一键重试」时唯一正确的路径：直传回退会换键，
        // 分片会话则以 uploadId 为粒度，都不满足按键去重。
        if (meta?.idempotencyKey && file.size <= CHUNK_UPLOAD_THRESHOLD) {
            const formData = new FormData();
            formData.append("kind", kind);
            formData.append("file", file, name);
            if (meta.width) formData.append("width", String(Math.round(meta.width)));
            if (meta.height) formData.append("height", String(Math.round(meta.height)));
            if (meta.durationMs) formData.append("durationMs", String(Math.round(meta.durationMs)));
            const data = await http.post<{ resource: RemoteResource }>("/resources", formData, {
                ...scopedUploadConfig(meta, uploadRequestConfig(meta.idempotencyKey, file.size)),
                onUploadProgress: onProgress
                    ? ({ loaded, total }) => {
                          if (total && total > 0) onProgress(Math.min(file.size, (file.size * loaded) / total), file.size);
                      }
                    : undefined,
            });
            resourceCache.set(resourceCacheKey(data.resource.id), data.resource);
            return data.resource;
        }
        // chunk 代理链路对任意大小都可用（backend 头签名转发 MinIO，内网 47MB/s），
        // 直传被禁用后这里不再限制 50MB 阈值。
        if (file.size > 0) {
            const resource = await uploadFileInChunks(file, name, kind, meta, onProgress);
            resourceCache.set(resourceCacheKey(resource.id), resource);
            return resource;
        }
        const formData = new FormData();
        formData.append("kind", kind);
        formData.append("file", file, name);
        if (meta?.width) formData.append("width", String(Math.round(meta.width)));
        if (meta?.height) formData.append("height", String(Math.round(meta.height)));
        if (meta?.durationMs) formData.append("durationMs", String(Math.round(meta.durationMs)));
        const data = await http.post<{ resource: RemoteResource }>("/resources", formData, {
            ...scopedUploadConfig(meta, uploadRequestConfig(meta?.idempotencyKey, file.size)),
            onUploadProgress: onProgress
                ? ({ loaded, total }) => {
                      if (total && total > 0) onProgress(Math.min(file.size, (file.size * loaded) / total), file.size);
                  }
                : undefined,
        });
        resourceCache.set(resourceCacheKey(data.resource.id), data.resource);
        return data.resource;
    } catch (error) {
        throw normalizeUploadError(error);
    }
}

// 分片上传：POST 开始会话 → 逐片 PUT 原始二进制（每片 8MB）→ POST 合并落库。
// 单请求体积小、可断点续传/失败重试；单文件不再受 50MB 限制（仅日/总量配额约束）。
async function uploadFileInChunks(file: Blob, name: string, kind: "image" | "video" | "audio" | "file", meta: ResourceUploadMeta | undefined, onProgress?: (uploadedBytes: number, totalBytes: number) => void) {
    // 片级失败通常意味着会话过期/网络抖动：整体重开一次会话重传（整传重试）。
    for (let attempt = 0; attempt < CHUNK_UPLOAD_RETRIES; attempt++) {
        try {
            return await runChunkedUpload(file, name, kind, meta, onProgress);
        } catch (error) {
            if (meta?.signal?.aborted || (meta?.expectedUserId && meta.expectedUserId !== getActiveUserScope())) throw error;
            if (attempt === CHUNK_UPLOAD_RETRIES - 1) throw error;
        }
    }
    throw new Error("上传失败");
}

async function runChunkedUpload(file: Blob, name: string, kind: "image" | "video" | "audio" | "file", meta: ResourceUploadMeta | undefined, onProgress?: (uploadedBytes: number, totalBytes: number) => void) {
    const session = await http.post<{ uploadId: string; chunkSize: number; chunkCount: number }>(
        "/resources/uploads",
        { fileName: name, kind, size: file.size, width: meta?.width, height: meta?.height, durationMs: meta?.durationMs },
        scopedUploadConfig(meta, uploadRequestConfig(meta?.idempotencyKey)),
    );
    // 有限并发上传分片：单片 2MB 过小，串行会拖慢大文件；4 并发在 CF 隧道上实测稳定。
    const CHUNK_CONCURRENCY = 4;
    let nextIndex = 0;
    let completedBytes = 0;
    const uploadOne = async (index: number): Promise<void> => {
        const start = index * session.chunkSize;
        const end = Math.min(file.size, start + session.chunkSize);
        const blob = file.slice(start, end);
        // raw 二进制直传，与后端按裸 body 逐片落盘对齐（勿设手动 Content-Type，让 axios 处理）。
        await http.put<{ index: number }>(`/resources/uploads/${encodeURIComponent(session.uploadId)}/chunks/${index}`, blob, {
            ...scopedUploadConfig(meta),
            timeout: uploadTimeoutMs(blob.size),
            headers: { ...scopedUploadConfig(meta).headers, "Content-Type": "application/octet-stream" },
            onUploadProgress: onProgress ? ({ loaded }) => onProgress(start + Math.min(loaded, blob.size), file.size) : undefined,
        });
        completedBytes += blob.size;
        onProgress?.(Math.min(completedBytes, file.size), file.size);
    };
    const workers = Array.from({ length: Math.min(CHUNK_CONCURRENCY, session.chunkCount) }, async () => {
        for (;;) {
            const index = nextIndex++;
            if (index >= session.chunkCount) return;
            await uploadOne(index);
        }
    });
    await Promise.all(workers);
    // 合并时后端要把整份文件写入存储（对象存储为同步上传），超时按整份大小计算。
    const complete = await http.post<{ resource: RemoteResource }>(`/resources/uploads/${encodeURIComponent(session.uploadId)}/complete`, undefined, { ...scopedUploadConfig(meta), timeout: uploadTimeoutMs(file.size) });
    return complete.resource;
}

// 失败分类直接复用 request() 已经算好的 ApiError.retryable（408/425/429/5xx 可重试），
// 不在这里另起一套响应码判断，避免两处规则漂移。
// 差别只有一处：没有拿到任何 HTTP 响应（断网、超时）时 retryable 为 false，
// 但这种失败恰恰是最该退回本机等待重传的，因此单独按瞬时处理。
function normalizeUploadError(error: unknown): ResourceUploadError {
    if (error instanceof ResourceUploadError) return error;
    // 请求取消不是上传失败，保持原始语义交给调用方。
    if (error instanceof DOMException && error.name === "AbortError") throw error;
    if (error instanceof ApiError) {
        const status = error.status;
        const permanent = status !== undefined && !error.retryable;
        // 即使误超 50MB multipart 上限（后端 http.MaxBytesError），也给出可读中文而非英文裸错。
        if (status === 400 && /body too large|MaxBytes/i.test(error.message)) {
            return new ResourceUploadError("文件过大，请使用小于 50MB 的文件或稍后重试", { status, permanent: true, cause: error });
        }
        if (status === 413) return new ResourceUploadError("文件过大，无法上传", { status, permanent: true, cause: error });
        return new ResourceUploadError(error.message || "上传失败", { status, permanent, cause: error });
    }
    return new ResourceUploadError(error instanceof Error ? error.message : "上传失败", { permanent: false, cause: error });
}

export async function importResourceFromUrl(url: string, kind: "image" | "video" | "audio" | "file", meta?: Omit<ResourceUploadMeta, "fileName">) {
    const data = await http.post<{ resource: RemoteResource }>("/resources/import", { url, kind, width: meta?.width, height: meta?.height, durationMs: meta?.durationMs }, uploadRequestConfig(meta?.idempotencyKey));
    resourceCache.set(resourceCacheKey(data.resource.id), data.resource);
    return data.resource;
}

const UPLOAD_TIMEOUT_FLOOR_MS = 60_000;
const UPLOAD_TIMEOUT_CEIL_MS = 15 * 60_000;
// 按 64KB/s（约 0.5Mbps）的保守上行带宽估算传输时间，再加一分钟留给服务端保存；50MB 约 14 分钟，仍在 15 分钟上限内。
// 固定 60s 会让慢网下的大文件必然超时，退回本机后在同步时再完整重传一遍。
const UPLOAD_MIN_BYTES_PER_SECOND = 64 * 1024;

export function uploadTimeoutMs(bytes = 0) {
    const transferMs = Math.ceil(Math.max(0, bytes) / UPLOAD_MIN_BYTES_PER_SECOND) * 1000;
    return Math.min(UPLOAD_TIMEOUT_CEIL_MS, UPLOAD_TIMEOUT_FLOOR_MS + transferMs);
}

function uploadRequestConfig(idempotencyKey?: string, bytes?: number) {
    const value = idempotencyKey?.trim();
    return { timeout: uploadTimeoutMs(bytes), ...(value ? { headers: { "X-Idempotency-Key": value } } : {}) };
}

function scopedUploadConfig(meta?: ResourceUploadMeta, config?: ReturnType<typeof uploadRequestConfig>) {
    if (meta?.signal?.aborted || (meta?.expectedUserId && meta.expectedUserId !== getActiveUserScope())) throw new DOMException("账号已切换", "AbortError");
    return { ...config, signal: meta?.signal, headers: { ...config?.headers, ...(meta?.expectedUserId ? { "X-Canvas-Expected-User": meta.expectedUserId } : {}) } };
}

export function getResource(id: string): Promise<RemoteResource> {
    const generation = accessGeneration;
    const scope = getActiveUserScope();
    const cacheKey = resourceCacheKey(id);
    const cached = resourceCache.get(cacheKey);
    if (cached) return Promise.resolve(cached);
    if (missingResourceIds.has(cacheKey)) return Promise.reject(new Error("资源不存在或已被删除"));
    const pending = resourceRequests.get(cacheKey);
    if (pending) return pending;
    const task = http
        .get<{ resource: RemoteResource }>(`/resources/${encodeURIComponent(id)}`)
        .then((data) => {
            assertResourceRequestCurrent(generation, scope);
            resourceCache.set(cacheKey, data.resource);
            return data.resource;
        })
        .catch((error) => {
            assertResourceRequestCurrent(generation, scope);
            if (error instanceof ApiError && error.status === 404) missingResourceIds.add(cacheKey);
            throw error;
        })
        .finally(() => {
            if (resourceRequests.get(cacheKey) === task) resourceRequests.delete(cacheKey);
        });
    resourceRequests.set(cacheKey, task);
    return task;
}

// refreshResource 绕过缓存强制拉取资源最新状态（转码副本就绪轮询用），并回写缓存。
export function refreshResource(id: string): Promise<RemoteResource> {
    const generation = accessGeneration;
    const scope = getActiveUserScope();
    const cacheKey = resourceCacheKey(id);
    return http.get<{ resource: RemoteResource }>(`/resources/${encodeURIComponent(id)}`, { timeout: 15_000 }).then((data) => {
        assertResourceRequestCurrent(generation, scope);
        resourceCache.set(cacheKey, data.resource);
        missingResourceIds.delete(cacheKey);
        return data.resource;
    });
}

function assertResourceRequestCurrent(generation: number, scope: string) {
    if (generation !== accessGeneration || scope !== getActiveUserScope()) {
        throw new DOMException("资源请求已因账号切换失效", "AbortError");
    }
}

const RESOURCE_ACCESS_BATCH_LIMIT = 100;
const RESOURCE_ACCESS_BATCH_DELAY_MS = 16;

function resourceAccessAbortError() {
    return new DOMException("资源访问请求已因账号切换失效", "AbortError");
}

function scheduleResourceAccessBatch() {
    if (resourceAccessBatchTimer !== undefined) return;
    resourceAccessBatchTimer = setTimeout(() => {
        resourceAccessBatchTimer = undefined;
        void flushResourceAccessBatch();
    }, RESOURCE_ACCESS_BATCH_DELAY_MS);
}

function enqueueResourceAccess(entry: Omit<PendingResourceAccess, "resolve" | "reject">) {
    return new Promise<ResourceAccess>((resolve, reject) => {
        pendingResourceAccess.set(entry.key, { ...entry, resolve, reject });
        scheduleResourceAccessBatch();
    });
}

async function completeResourceAccessBatchEntry(entry: PendingResourceAccess, item: ResourceAccessBatchItem | undefined) {
    if (entry.generation !== accessGeneration || entry.scope !== getActiveUserScope()) throw resourceAccessAbortError();
    if (!item?.access?.url) throw new Error(item?.error?.msg || "后端未返回资源访问地址");
    const value = item.access;
    const cachedEntry = { value, expiresAt: resourceAccessCacheExpiry(value) } satisfies CachedResourceAccess;
    if (cachedEntry.expiresAt > Date.now()) {
        accessCache.set(entry.key, cachedEntry);
        if (entry.payload.purpose === "display") await persistDisplayAccess(entry.scope, entry.payload.resourceId, entry.payload.variant, cachedEntry);
    }
    if (entry.generation !== accessGeneration || entry.scope !== getActiveUserScope()) {
        accessCache.delete(entry.key);
        throw resourceAccessAbortError();
    }
    return value;
}

async function flushResourceAccessBatch() {
    const currentScope = getActiveUserScope();
    const currentGeneration = accessGeneration;
    const queuedEntries = Array.from(pendingResourceAccess.values());
    pendingResourceAccess.clear();
    const entries: PendingResourceAccess[] = [];
    for (const entry of queuedEntries) {
        if (entry.scope !== currentScope || entry.generation !== currentGeneration) entry.reject(resourceAccessAbortError());
        else if (entries.length < RESOURCE_ACCESS_BATCH_LIMIT) entries.push(entry);
        else pendingResourceAccess.set(entry.key, entry);
    }
    if (!entries.length) {
        if (pendingResourceAccess.size) scheduleResourceAccessBatch();
        return;
    }

    try {
        const data = await http.post<{ items: ResourceAccessBatchItem[] }>(
            "/resources/access",
            entries.map((entry) => entry.payload),
            { timeout: 15_000 },
        );
        await Promise.all(
            entries.map(async (entry, index) => {
                try {
                    entry.resolve(await completeResourceAccessBatchEntry(entry, data.items?.[index]));
                } catch (error) {
                    entry.reject(error);
                }
            }),
        );
    } catch (error) {
        entries.forEach((entry) => entry.reject(error));
    } finally {
        if (pendingResourceAccess.size) scheduleResourceAccessBatch();
    }
}

export async function getResourceAccess(storageKey: string | undefined, purpose: ResourceAccessPurpose = "display", variant: ResourceAccessVariant = "original", downloadName = "", fetchOptions: ResourceAccessFetchOptions = {}) {
    const id = resourceIdFromStorageKey(storageKey);
    if (!id) throw new Error("当前媒体尚未上传到后端资源存储");
    const scope = getActiveUserScope();
    const generation = accessGeneration;
    const key = `${scope}:${id}:${purpose}:${variant}:${downloadName}`;
    const forceRefresh = fetchOptions.forceRefresh === true;
    if (forceRefresh) {
        accessCache.delete(key);
        const inFlightRefresh = accessRequests.get(key);
        if (inFlightRefresh) return inFlightRefresh;
        if (purpose === "display") {
            try {
                await localForageStorageForScope(scope).removeItem(persistedDisplayAccessKey(id, variant));
            } catch {
                // Persisted address caching is optional; the network request below remains authoritative.
            }
        }
    }
    const cached = accessCache.get(key);
    if (cached && cached.expiresAt > Date.now()) return cached.value;
    const pending = accessRequests.get(key);
    if (pending) return pending;
    let request!: Promise<ResourceAccess>;
    request = (async () => {
        try {
            // 只跨页面复用普通展示地址。下载和模型输入地址可能包含更敏感的权限/文件名，仍只保留内存缓存。
            if (purpose === "display") {
                const persisted = await readPersistedDisplayAccess(scope, id, variant);
                assertResourceRequestCurrent(generation, scope);
                if (persisted) {
                    accessCache.set(key, persisted);
                    return persisted.value;
                }
            }
            return await enqueueResourceAccess({
                key,
                scope,
                generation,
                payload: { resourceId: id, purpose, variant, ...(downloadName ? { downloadName } : {}) },
            });
        } catch (error) {
            if (error instanceof ApiError) throw new Error(error.message || "获取对象存储地址失败");
            throw error;
        } finally {
            if (accessRequests.get(key) === request) accessRequests.delete(key);
        }
    })();
    accessRequests.set(key, request);
    return request;
}

/** 模型上游读取资源使用更长 TTL，但仍走统一资源访问合同。 */
export async function getResourceInputURL(storageKey?: string) {
    return (await getResourceAccess(storageKey, "provider-input")).url;
}

/**
 * Resolve a platform delivery URL against the configured API origin.
 *
 * Cloud deliveries are already absolute CDN/origin URLs. Local/proxy
 * deliveries are intentionally returned by the backend as controlled API
 * paths; when the frontend talks to a separate backend origin, resolving the
 * path here prevents a Blob read from accidentally targeting the web origin.
 */
export function resolveResourceAccessURL(url: string) {
    if (!url || /^(?:[a-z][a-z\d+.-]*:|\/\/)/i.test(url)) return url;
    const base = String(apiBaseURL).trim();
    if (!/^https?:\/\//i.test(base)) return url;
    return new URL(url, `${base.replace(/\/+$/, "")}/`).toString();
}

function resourceCacheKey(id: string) {
    return `${getActiveUserScope()}:${id}`;
}

export function resourceFileUrl(id: string) {
    const base = String(apiBaseURL).replace(/\/+$/, "");
    return `${base}${workspaceApiPath(`/resources/${encodeURIComponent(id)}/file`)}`;
}

export function resolveResourceUrl(storageKey?: string, fallback = "") {
    const id = resourceIdFromStorageKey(storageKey);
    // 资源引用本身已经包含稳定 ID；恢复/展示阶段不需要再查一遍元数据。
    // 需要 publicUrl、mime 或尺寸时必须显式调用 getResource，避免隐式 N+1。
    return id ? resourceFileUrl(id) : fallback;
}

export function resolveResourceVariantUrl(storageKey: string | undefined, variant: ResourceAccessVariant, fallback = "") {
    const id = resourceIdFromStorageKey(storageKey);
    return id ? `${resourceFileUrl(id)}?variant=${encodeURIComponent(variant)}` : fallback;
}

// playbackVariantUrl 返回浏览器兼容播放副本 URL（H.265→H.264 转码结果）。
// 副本就绪前由后端回退原件，调用方再按需降级。
export function playbackVariantUrl(id: string) {
    const base = String(apiBaseURL).replace(/\/+$/, "");
    return `${base}/resources/${encodeURIComponent(id)}/file?variant=playback`;
}

export async function getResourceBlob(storageKey: string, purpose: ResourceAccessPurpose = "browser-process") {
    const id = resourceIdFromStorageKey(storageKey);
    if (!id) return null;
    const access = await getResourceAccess(storageKey, purpose);
    // CDN/origin URLs carry their own authorization and must not receive the
    // application session cookie. Local/proxy delivery is intentionally
    // session-bound, so a Blob read must include it even when the URL is
    // relative to the platform origin.
    const credentials = access.delivery === "platform-local" || access.delivery === "platform-proxy" ? "include" : "omit";
    // 同一签名地址可能已被 <img> 缓存为无 CORS 头的响应，读取原图时跳过 HTTP 缓存。
    const response = await fetch(resolveResourceAccessURL(access.url), { credentials, mode: "cors", cache: "no-store", signal: AbortSignal.timeout(60_000) });
    if (!response.ok) throw new Error(`资源读取失败（${response.status}）`);
    return response.blob();
}

function extensionFromMime(mimeType: string, kind: string) {
    if (mimeType.includes("png")) return "png";
    if (mimeType.includes("jpeg")) return "jpg";
    if (mimeType.includes("webp")) return "webp";
    if (mimeType.includes("gif")) return "gif";
    if (mimeType.includes("mp4")) return "mp4";
    if (mimeType.includes("webm")) return "webm";
    if (mimeType.includes("mpeg")) return "mp3";
    if (mimeType.includes("wav")) return "wav";
    return kind === "image" ? "png" : "bin";
}
