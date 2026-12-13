import { getActiveUserScope } from "@/lib/user-scope";

const MAX_ACTIVE_IMAGE_PREPARATIONS = 4;
const IMAGE_PREPARATION_TIMEOUT_MS = 60_000;
const MAX_CACHED_IMAGES = 48;
const MAX_CACHED_PIXELS = 16_000_000;
const IMAGE_CACHE_TTL_MS = 60_000;

/**
 * 缩略图缓存参数。
 *
 * 为什么要把缩略图和原图分开缓存：preparedImages 存的是**全尺寸** HTMLImageElement，
 * 单张 4096×4096 就占 64MB 解码内存，所以只能缓存 48 张 / 1600 万像素。
 * 而远视图（景观视图）和 canvas 底衬层需要的只是「一张能看出是什么图的小图」，
 * 96px 的边长足够辨认，一张只占几十 KB。
 *
 * 拆开之后两者各自独立：
 *   - 近景交互（拖拽、编辑）走 preparedImages，保证清晰度；
 *   - 远景铺满（上千张同屏）走 thumbnails，保证数量。
 * 若共用一份缓存，要么远景糊不了几张，要么近景被迫降质。
 */
const THUMBNAIL_EDGE = 96;
const MAX_CACHED_THUMBNAILS = 512;
const THUMBNAIL_TTL_MS = 5 * 60_000;

type SharedPreparation = { controller: AbortController; promise: Promise<HTMLImageElement>; consumers: number };
const preparations = new Map<string, SharedPreparation>();
const preparedImages = new Map<string, { image: HTMLImageElement; pixels: number; expiresAt: number }>();
let preparedPixels = 0;
let preparationScope = "";

type ThumbnailEntry = { canvas: HTMLCanvasElement; width: number; height: number; expiresAt: number };
const thumbnails = new Map<string, ThumbnailEntry>();
/** 正在生成缩略图的地址，避免同一张图并发重复绘制。 */
const thumbnailJobs = new Map<string, Promise<CanvasImageThumbnail | null>>();
/** 缩略图就绪通知：底衬层据此在下一帧重绘，而不是轮询。 */
const thumbnailListeners = new Set<() => void>();

export type CanvasImageThumbnail = { canvas: HTMLCanvasElement; width: number; height: number };

function notifyThumbnailReady() {
    thumbnailListeners.forEach((listener) => listener());
}

/** 订阅「有新缩略图可用」。返回取消订阅函数。 */
export function subscribeCanvasThumbnailReady(listener: () => void) {
    thumbnailListeners.add(listener);
    return () => {
        thumbnailListeners.delete(listener);
    };
}

function sweepThumbnails(now = Date.now()) {
    for (const [key, entry] of thumbnails) {
        if (entry.expiresAt > now) continue;
        thumbnails.delete(key);
    }
}

/**
 * 同步读取已就绪的缩略图。未命中返回 null —— 调用方（canvas 底衬层）必须
 * 容忍这一点：它可以先画占位底色，等 subscribeCanvasThumbnailReady 触发后补画。
 * 刻意不做同步阻塞加载：底衬层的重绘在帧内，任何同步 I/O 都会直接变成掉帧。
 */
export function canvasImageThumbnail(src: string): CanvasImageThumbnail | null {
    if (!src) return null;
    const entry = thumbnails.get(src);
    if (!entry) return null;
    if (entry.expiresAt <= Date.now()) {
        thumbnails.delete(src);
        return null;
    }
    // LRU：命中后移到队尾。Map 的插入顺序即淘汰顺序。
    thumbnails.delete(src);
    thumbnails.set(src, entry);
    return { canvas: entry.canvas, width: entry.width, height: entry.height };
}

function renderThumbnail(image: HTMLImageElement): CanvasImageThumbnail | null {
    const naturalWidth = image.naturalWidth;
    const naturalHeight = image.naturalHeight;
    if (!naturalWidth || !naturalHeight) return null;
    const scale = Math.min(1, THUMBNAIL_EDGE / Math.max(naturalWidth, naturalHeight));
    const width = Math.max(1, Math.round(naturalWidth * scale));
    const height = Math.max(1, Math.round(naturalHeight * scale));
    const canvas = document.createElement("canvas");
    canvas.width = width;
    canvas.height = height;
    const context = canvas.getContext("2d", { alpha: false });
    if (!context) return null;
    context.imageSmoothingEnabled = true;
    context.imageSmoothingQuality = "low";
    context.drawImage(image, 0, 0, width, height);
    return { canvas, width, height };
}

function storeThumbnail(src: string, thumbnail: CanvasImageThumbnail) {
    thumbnails.set(src, { ...thumbnail, expiresAt: Date.now() + THUMBNAIL_TTL_MS });
    while (thumbnails.size > MAX_CACHED_THUMBNAILS) {
        const oldest = thumbnails.keys().next().value;
        if (oldest === undefined) break;
        const entry = thumbnails.get(oldest);
        if (entry) {
            // 显式释放 backing store，避免 512 张小画布在长时间会话里累积。
            entry.canvas.width = 0;
            entry.canvas.height = 0;
        }
        thumbnails.delete(oldest);
    }
}

/**
 * 确保某张图的缩略图已就绪。已有缓存时同步命中并返回。
 *
 * 生成时机放在原图 decode 完成之后：此时位图已在内存里，绘制 96px 只需几十微秒，
 * 不需要额外的网络或解码开销。这也是「缩略图不作为独立下载」的原因 ——
 * 多一次请求就要多一次鉴权、重定向和链路往返，而这张小图本来可以从已加载的原图得到。
 */
export function ensureCanvasImageThumbnail(src: string): Promise<CanvasImageThumbnail | null> {
    if (!src) return Promise.resolve(null);
    const cached = canvasImageThumbnail(src);
    if (cached) return Promise.resolve(cached);
    const running = thumbnailJobs.get(src);
    if (running) return running;
    const cachedImage = preparedImages.get(src)?.image;
    if (!cachedImage) return Promise.resolve(null);
    const job = Promise.resolve()
        .then(() => {
            const thumbnail = renderThumbnail(cachedImage);
            if (!thumbnail) return null;
            storeThumbnail(src, thumbnail);
            notifyThumbnailReady();
            return thumbnail;
        })
        .catch(() => null)
        .finally(() => {
            thumbnailJobs.delete(src);
        });
    thumbnailJobs.set(src, job);
    return job;
}

/** 诊断用：底衬层与远视图的实际缓存水位。 */
export function canvasImageThumbnailStats() {
    return { cached: thumbnails.size, limit: MAX_CACHED_THUMBNAILS, edge: THUMBNAIL_EDGE, generating: thumbnailJobs.size };
}


/** Share work across nodes and LOD remounts without letting one consumer cancel the others. */
export function prepareCanvasImage(src: string, signal: AbortSignal, timeoutMs = IMAGE_PREPARATION_TIMEOUT_MS): Promise<HTMLImageElement> {
    if (signal.aborted) return Promise.reject(abortError());
    const scope = getActiveUserScope();
    if (scope !== preparationScope) {
        preparationScope = scope;
        preparedImages.clear();
        preparedPixels = 0;
        for (const pending of preparations.values()) pending.controller.abort();
        preparations.clear();
        // 缩略图同样属于用户数据：换账号必须清空，否则上一个账号的图片会残留在底衬层。
        for (const entry of thumbnails.values()) {
            entry.canvas.width = 0;
            entry.canvas.height = 0;
        }
        thumbnails.clear();
        thumbnailJobs.clear();
    }
    for (const [key, value] of preparedImages) {
        if (value.expiresAt <= Date.now()) {
            preparedPixels -= value.pixels;
            preparedImages.delete(key);
        }
    }
    const cached = preparedImages.get(src);
    if (cached) {
        preparedImages.delete(src);
        preparedImages.set(src, cached);
        return Promise.resolve(cached.image);
    }
    let pending = preparations.get(src);
    if (!pending) {
        const controller = new AbortController();
        const entry: SharedPreparation = { controller, consumers: 0, promise: enqueueCanvasImage(src, controller.signal, timeoutMs) };
        entry.promise = entry.promise
            .then((image) => {
                if (controller.signal.aborted || scope !== getActiveUserScope() || preparations.get(src) !== entry) throw abortError();
                const pixels = image.naturalWidth * image.naturalHeight;
                if (pixels > 0 && pixels <= MAX_CACHED_PIXELS && !src.startsWith("blob:")) {
                    while (preparedImages.size >= MAX_CACHED_IMAGES || preparedPixels + pixels > MAX_CACHED_PIXELS) {
                        const oldest = preparedImages.keys().next().value;
                        if (oldest === undefined) break;
                        preparedPixels -= preparedImages.get(oldest)!.pixels;
                        preparedImages.delete(oldest);
                    }
                    preparedImages.set(src, { image, pixels, expiresAt: Date.now() + IMAGE_CACHE_TTL_MS });
                    preparedPixels += pixels;
                    // 原图刚解码完，位图已在内存：此刻顺手生成 96px 缩略图几乎无成本，
                    // 而底衬层与远视图马上就会用到。blob: 地址跳过 —— 它属于临时预览对象，
                    // 生命周期由创建方控制，缓存到全局表里会留下悬挂条目。
                    // 用实时作用域判断而非 preparationScope：.then 是异步的，
                    // 期间可能已经切换账号，此时不应把旧账号的图写进缩略图缓存。
                    if (getActiveUserScope() === scope) void ensureCanvasImageThumbnail(src);
                }
                return image;
            })
            .finally(() => {
                if (preparations.get(src) === entry) preparations.delete(src);
            });
        pending = entry;
        preparations.set(src, pending);
    }
    const shared = pending;
    shared.consumers += 1;
    return new Promise((resolve, reject) => {
        let settled = false;
        const finish = (image?: HTMLImageElement, error?: unknown) => {
            if (settled) return;
            settled = true;
            signal.removeEventListener("abort", onAbort);
            shared.consumers -= 1;
            if (error !== undefined) reject(error);
            else resolve(image!);
        };
        const onAbort = () => {
            finish(undefined, abortError());
            // React can immediately remount the same image. Allow that consumer
            // to join before cancelling an otherwise unreferenced job.
            queueMicrotask(() => {
                if (shared.consumers === 0 && preparations.get(src) === shared) {
                    preparations.delete(src);
                    shared.controller.abort();
                }
            });
        };
        signal.addEventListener("abort", onAbort, { once: true });
        shared.promise.then(
            (image) => finish(image),
            (error) => finish(undefined, error),
        );
    });
}

type ImagePreparationJob = {
    src: string;
    signal: AbortSignal;
    resolve: (image: HTMLImageElement) => void;
    reject: (error: unknown) => void;
    started: boolean;
    settled: boolean;
    image?: HTMLImageElement;
    timeout?: ReturnType<typeof setTimeout>;
    timeoutMs: number;
    onAbort: () => void;
};

const queue: ImagePreparationJob[] = [];
let activePreparations = 0;

// 正在真正下载/解码的图片地址（受并发上限约束，最多 MAX_ACTIVE_IMAGE_PREPARATIONS 个）。
// 加载骨架只给这些节点播放微光：排队中的上百个节点若同时播放整块尺寸的动画图层，平移缩放会明显掉帧。
const activeSources = new Map<string, number>();
const activeListeners = new Set<() => void>();

function markActiveSource(src: string, delta: 1 | -1) {
    const next = (activeSources.get(src) || 0) + delta;
    if (next > 0) activeSources.set(src, next);
    else activeSources.delete(src);
    activeListeners.forEach((listener) => listener());
}

export function subscribeCanvasImageActivity(listener: () => void) {
    activeListeners.add(listener);
    return () => activeListeners.delete(listener);
}

export function isCanvasImageActive(src: string) {
    return Boolean(src && activeSources.has(src));
}

/** Load and decode one image under a shared concurrency budget. Queued work is cancellable. */
function enqueueCanvasImage(src: string, signal: AbortSignal, timeoutMs: number): Promise<HTMLImageElement> {
    if (signal.aborted) return Promise.reject(abortError());
    return new Promise((resolve, reject) => {
        const job: ImagePreparationJob = { src, signal, resolve, reject, started: false, settled: false, timeoutMs, onAbort: () => {} };
        job.onAbort = () => {
            if (job.settled) return;
            if (!job.started) {
                const index = queue.indexOf(job);
                if (index >= 0) queue.splice(index, 1);
                settle(job, undefined, abortError());
                return;
            }
            job.image?.removeAttribute("src");
            settle(job, undefined, abortError());
        };
        signal.addEventListener("abort", job.onAbort, { once: true });
        queue.push(job);
        pump();
    });
}

export function canvasImagePreparationStats() {
    return { active: activePreparations, queued: queue.length, limit: MAX_ACTIVE_IMAGE_PREPARATIONS };
}

function pump() {
    while (activePreparations < MAX_ACTIVE_IMAGE_PREPARATIONS && queue.length) {
        const job = queue.shift()!;
        if (job.settled || job.signal.aborted) {
            settle(job, undefined, abortError());
            continue;
        }
        job.started = true;
        activePreparations += 1;
        markActiveSource(job.src, 1);
        job.timeout = setTimeout(() => {
            job.image?.removeAttribute("src");
            settle(job, undefined, new Error("图片加载或解码超时"));
        }, job.timeoutMs);

        const image = new Image();
        job.image = image;
        image.decoding = "async";
        image.onload = () => {
            if (job.settled || job.signal.aborted) return;
            image.onload = null;
            void image.decode().then(
                () => settle(job, image),
                (error) => settle(job, undefined, error),
            );
        };
        image.onerror = () => settle(job, undefined, new Error("图片加载失败"));
        image.src = job.src;
        if (image.complete && image.naturalWidth > 0) image.onload?.call(image, new Event("load"));
    }
}

function settle(job: ImagePreparationJob, image?: HTMLImageElement, error?: unknown) {
    if (job.settled) return;
    job.settled = true;
    job.signal.removeEventListener("abort", job.onAbort);
    if (job.timeout) clearTimeout(job.timeout);
    if (job.image) {
        job.image.onload = null;
        job.image.onerror = null;
    }
    if (job.started) {
        activePreparations = Math.max(0, activePreparations - 1);
        markActiveSource(job.src, -1);
        pump();
    }
    if (error !== undefined) job.reject(error);
    else if (image) job.resolve(image);
    else job.reject(new Error("图片准备未完成"));
}

function abortError() {
    return new DOMException("图片准备已取消", "AbortError");
}
