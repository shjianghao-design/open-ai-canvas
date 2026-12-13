import { canvasNodeCostOf } from "@/lib/canvas/canvas-render-budget";
import { canvasNodeBounds, type CanvasSpatialBounds, type CanvasSpatialIndex } from "@/lib/canvas/canvas-spatial-index";
import type { CanvasNodeData } from "@/types/canvas";

export const intersectsCanvasBounds = (a: CanvasSpatialBounds, b: CanvasSpatialBounds) => a.right > b.left && a.left < b.right && a.bottom > b.top && a.top < b.bottom;

/**
 * 按视口挑选要挂载的节点。
 *
 * 两条不可违背的语义（改动前请先读）：
 *   1. 屏内节点与 forced（选中/拖拽中）节点永不裁剪。预算只能裁减屏外预加载。
 *      否则用户会看到「明明在屏幕里，节点却是空白」——这比掉帧更难接受。
 *   2. 预算按**成本**累加，不按个数。see canvas-render-budget.ts 的权重说明。
 *
 * 屏外节点按 distance 升序填充剩余额度。distance 由 index.query 的返回顺序
 * 天然近似（均匀网格由近及远），这里不再额外排序以避免每个查询帧多一次 O(n log n)。
 */
export function selectCanvasVisibleNodes({
    index, nodeById, view, enter, retain, hiddenIds, retainedIds, forcedIds, budget,
}: {
    index: CanvasSpatialIndex<string>;
    nodeById: ReadonlyMap<string, CanvasNodeData>;
    view: CanvasSpatialBounds;
    enter: CanvasSpatialBounds;
    retain: CanvasSpatialBounds;
    hiddenIds: ReadonlySet<string>;
    retainedIds: ReadonlySet<string>;
    forcedIds: ReadonlySet<string>;
    budget: number;
}) {
    // 先做语义过滤再预算；折叠子图和屏外缓冲区不能抢占真正可见节点的名额。
    const ids = new Set([...index.query(retain), ...forcedIds]);
    const visible: CanvasNodeData[] = [];
    const overscan: CanvasNodeData[] = [];
    for (const id of ids) {
        const node = nodeById.get(id);
        if (!node || hiddenIds.has(id)) continue;
        const bounds = canvasNodeBounds(node);
        if (forcedIds.has(id) || intersectsCanvasBounds(bounds, view)) visible.push(node);
        else if (retainedIds.has(id) || intersectsCanvasBounds(bounds, enter)) overscan.push(node);
    }
    // 屏内节点已占用一部分额度；剩余额度按成本填充屏外节点，装不下就停在边界处，
    // 不做「预算-已用」的个数差（成本为 8 的节点会让该差值失真）。
    let remaining = budget;
    for (const node of visible) remaining -= canvasNodeCostOf(node);
    const selected = [...visible];
    for (const node of overscan) {
        const cost = canvasNodeCostOf(node);
        if (cost > remaining) break;
        remaining -= cost;
        selected.push(node);
    }
    return selected;
}
