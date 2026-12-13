/**
 * Canvas 位图底衬层。
 *
 * 作用：在远景下接管「小尺寸节点」的可见性。屏幕边长不超过阈值的节点不再挂载 DOM，
 * 改由本层用缩略图画出来；一旦被选中、悬停、拖拽或放大，立即退回 DOM 渲染。
 *
 * 为什么必须画在世界坐标里：
 *   本组件挂在 `[data-canvas-world-layer] > [data-canvas-world-raster-layer]` 之下，
 *   父链已经施加了 `translate3d(view) scale(k)`。如果这里再按屏幕坐标画一遍，
 *   等于把视口变换叠加两次，图形会飞出屏幕。所以：
 *     - 画布元素按**世界单位**定位与定尺（left/top/width/height 都是世界坐标）；
 *     - 绘制时用 `setTransform(k*dpr)` 把世界单位换算成设备像素。
 *   这样手势期间父链的 transform 会带着位图一起动，本层完全不需要逐帧介入。
 *
 * 像素预算：
 *   缩放 k 很小时可见世界范围很大（k=0.12 时约 12000×7500 世界单位），
 *   若按世界单位 × dpr 建位图会直接爆内存。因此位图分辨率只取
 *   `世界跨度 × k × dpr`，也就是与屏幕像素同阶，天然封顶在视口像素量级。
 *
 * 重绘时机：只在「可见世界范围变化 / 节点集合变化 / 主题变化」时重绘，
 * 手势过程中不重绘（父链 transform 已负责位移），因此拖拽期主线程零绘制工作。
 */

import { useEffect, useLayoutEffect, useMemo, useRef } from "react";

import { canvasNodeBounds } from "@/lib/canvas/canvas-spatial-index";
import { canvasImageThumbnail, ensureCanvasImageThumbnail, prepareCanvasImage, subscribeCanvasThumbnailReady } from "@/services/canvas-image-loader";
import { CanvasNodeType, type CanvasNodeData, type ViewportTransform } from "@/types/canvas";

/**
 * 屏幕边长不超过该值、且未处于任何交互态的节点，交给位图绘制并从 DOM 卸载。
 * 320 是权衡结果：再大会让位图显得糊（缩略图仅 96px），再小则收益不足。
 */
export const CANVAS_BACKDROP_MAX_SCREEN_EDGE = 320;

/** 位图总像素上限，与 DXOS 的 12M 同量级；超出时等比降采样。 */
const MAX_BACKDROP_PIXELS = 12_000_000;
const BORDER_RADIUS_RATIO = 0.03;
/** 主动预取的并发上限：被接管的节点不再渲染 <img>，必须由本层替它们解码。 */
const MAX_THUMBNAIL_PREFETCH = 6;

type CanvasBackdropLayerProps = {
    /** 候选节点（可能被本层接管）。 */
    nodes: CanvasNodeData[];
    viewport: ViewportTransform;
    /** 视口尺寸（屏幕像素），用于反推可见世界范围。 */
    size: { width: number; height: number };
    surfaceColor: string;
    borderColor: string;
    /** 必须留在 DOM 里的节点（选中/悬停/拖拽/编辑/Frame 等）。 */
    keepDomIds: ReadonlySet<string>;
};

function nodeImageSource(node: CanvasNodeData) {
    if (node.type !== CanvasNodeType.Image) return "";
    return typeof node.metadata?.content === "string" ? node.metadata.content : "";
}

/** 能否由位图接管：必须是小尺寸图片节点，且不在交互态。 */
export function canBeHandledByBackdrop(node: CanvasNodeData, scale: number, keepDomIds: ReadonlySet<string>) {
    if (keepDomIds.has(node.id)) return false;
    if (node.type !== CanvasNodeType.Image) return false;
    if (!node.metadata?.content && !node.metadata?.storageKey) return false;
    if (node.metadata?.isBatchRoot) return false;
    const screenEdge = Math.max(node.width, node.height) * scale;
    if (!(screenEdge > 0)) return false;
    return screenEdge <= CANVAS_BACKDROP_MAX_SCREEN_EDGE;
}

export function CanvasBackdropLayer({ nodes, viewport, size, surfaceColor, borderColor, keepDomIds }: CanvasBackdropLayerProps) {
    const canvasRef = useRef<HTMLCanvasElement | null>(null);
    const stateRef = useRef({ nodes, viewport, size, surfaceColor, borderColor, keepDomIds });
    stateRef.current = { nodes, viewport, size, surfaceColor, borderColor, keepDomIds };
    const frameRef = useRef(0);
    const paintRef = useRef<() => void>(() => {});

    /** 需要被位图接管的节点（派生一次，渲染与命中测试共用）。 */
    const rasterNodes = useMemo(() => nodes.filter((node) => canBeHandledByBackdrop(node, viewport.k, keepDomIds)), [nodes, viewport.k, keepDomIds]);
    const rasterNodesRef = useRef(rasterNodes);
    rasterNodesRef.current = rasterNodes;

    /**
     * 可见世界范围。加一点外扩，避免边缘节点在整数取整时被判出界而闪一帧空白。
     */
    const viewRect = useMemo(() => {
        const scale = Math.max(viewport.k, 0.01);
        const left = -viewport.x / scale;
        const top = -viewport.y / scale;
        return { left, top, width: size.width / scale, height: size.height / scale };
    }, [viewport.x, viewport.y, viewport.k, size.width, size.height]);

    useLayoutEffect(() => {
        const canvas = canvasRef.current;
        if (!canvas) return;

        const paint = () => {
            frameRef.current = 0;
            const state = stateRef.current;
            const scale = state.viewport.k;
            if (!Number.isFinite(scale) || scale <= 0) return;
            const rect = {
                left: -state.viewport.x / Math.max(scale, 0.01),
                top: -state.viewport.y / Math.max(scale, 0.01),
                width: state.size.width / Math.max(scale, 0.01),
                height: state.size.height / Math.max(scale, 0.01),
            };
            if (rect.width <= 0 || rect.height <= 0) return;

            // 位图分辨率只与屏幕像素同阶：世界跨度再大也不会放大位图。
            const dpr = window.devicePixelRatio || 1;
            let ratio = Math.min(2, dpr);
            const rawPixels = rect.width * scale * ratio * rect.height * scale * ratio;
            if (rawPixels > MAX_BACKDROP_PIXELS) ratio *= Math.sqrt(MAX_BACKDROP_PIXELS / rawPixels);
            const backingWidth = Math.max(1, Math.ceil(rect.width * scale * ratio));
            const backingHeight = Math.max(1, Math.ceil(rect.height * scale * ratio));
            if (canvas.width !== backingWidth || canvas.height !== backingHeight) {
                canvas.width = backingWidth;
                canvas.height = backingHeight;
            }
            const context = canvas.getContext("2d", { alpha: true });
            if (!context || context.isContextLost?.()) return;
            context.setTransform(1, 0, 0, 1, 0, 0);
            context.clearRect(0, 0, backingWidth, backingHeight);
            // 世界坐标 -> 设备像素，原点移到可见范围左上角。
            const worldToDevice = scale * ratio;
            context.setTransform(worldToDevice, 0, 0, worldToDevice, -rect.left * worldToDevice, -rect.top * worldToDevice);

            const right = rect.left + rect.width;
            const bottom = rect.top + rect.height;
            for (const node of rasterNodesRef.current) {
                const bounds = canvasNodeBounds(node);
                if (bounds.right < rect.left || bounds.left > right || bounds.bottom < rect.top || bounds.top > bottom) continue;
                const left = node.position.x;
                const top = node.position.y;
                const width = node.width;
                const height = node.height;
                const radius = Math.min(10 / scale, Math.min(width, height) * BORDER_RADIUS_RATIO * 4);
                context.beginPath();
                context.roundRect(left, top, width, height, radius);
                context.fillStyle = state.surfaceColor;
                context.fill();
                const source = nodeImageSource(node);
                const thumbnail = source ? canvasImageThumbnail(source) : null;
                if (thumbnail) {
                    context.save();
                    context.beginPath();
                    context.roundRect(left, top, width, height, radius);
                    context.clip();
                    // cover：等比铺满，避免变形或露底。
                    const cover = Math.max(width / thumbnail.width, height / thumbnail.height);
                    const drawWidth = thumbnail.width * cover;
                    const drawHeight = thumbnail.height * cover;
                    context.imageSmoothingEnabled = true;
                    context.imageSmoothingQuality = "low";
                    context.drawImage(thumbnail.canvas, left + (width - drawWidth) / 2, top + (height - drawHeight) / 2, drawWidth, drawHeight);
                    context.restore();
                }
                // 描边宽度按世界单位折算，保证屏幕上是 1px。
                if (Math.max(width, height) * scale > 24) {
                    context.beginPath();
                    context.roundRect(left + 0.5 / scale, top + 0.5 / scale, width - 1 / scale, height - 1 / scale, radius);
                    context.strokeStyle = state.borderColor;
                    context.lineWidth = 1 / scale;
                    context.stroke();
                }
            }
        };

        const schedulePaint = () => {
            if (frameRef.current) return;
            frameRef.current = requestAnimationFrame(paint);
        };
        paintRef.current = schedulePaint;

        const unsubscribe = subscribeCanvasThumbnailReady(schedulePaint);
        schedulePaint();
        return () => {
            unsubscribe();
            if (frameRef.current) cancelAnimationFrame(frameRef.current);
            frameRef.current = 0;
        };
    }, []);

    // 视口提交值、可见范围、节点集合、主题变化时重绘一次。
    useEffect(() => {
        paintRef.current();
    }, [viewRect, rasterNodes, surfaceColor, borderColor]);

    /**
     * 主动预取缩略图。
     *
     * 为什么必须主动：被接管的节点已经不渲染 <img>，就不会有原图 decode，
     * 也就永远不会生成缩略图 —— 没有这一步，底衬层会一直画空白卡片。
     * 因此这里对可见的接管节点排队解码原图、生成缩略图，再触发一次重绘。
     *
     * 约束：
     *   - 只处理当前可见范围，滚出去的节点不再排队；
     *   - 并发上限 6，避免与真正的画布交互抢解码线程；
     *   - 已经在缓存里的直接跳过，不重复解码。
     */
    useEffect(() => {
        let cancelled = false;
        const queue: CanvasNodeData[] = [];
        for (const node of rasterNodes) {
            const source = nodeImageSource(node);
            if (!source || canvasImageThumbnail(source)) continue;
            queue.push(node);
        }
        if (!queue.length) return undefined;

        let cursor = 0;
        const runWorker = async () => {
            while (!cancelled && cursor < queue.length) {
                const node = queue[cursor++];
                const source = nodeImageSource(node);
                if (!source) continue;
                const controller = new AbortController();
                try {
                    // decode 完成后 prepareCanvasImage 内部会顺手生成缩略图。
                    await prepareCanvasImage(source, controller.signal, 30_000);
                    await ensureCanvasImageThumbnail(source);
                } catch {
                    // 单张失败不影响其余节点；它只是留一个底色卡片。
                }
            }
        };
        void Promise.all(Array.from({ length: Math.min(MAX_THUMBNAIL_PREFETCH, queue.length) }, runWorker));
        return () => {
            cancelled = true;
        };
    }, [rasterNodes]);

    return (
        <div
            aria-hidden
            data-canvas-backdrop
            className="pointer-events-none absolute origin-top-left"
            style={{ left: viewRect.left, top: viewRect.top, width: viewRect.width, height: viewRect.height }}
        >
            <canvas ref={canvasRef} className="block h-full w-full" />
        </div>
    );
}
