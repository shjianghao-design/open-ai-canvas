import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";

export const CANVAS_MAX_RENDERED_NODES = 720;
export const CANVAS_MAX_RENDERED_CONNECTIONS = 5000;

/**
 * 单节点渲染成本权重。
 *
 * 为什么不能按「个数」计预算：一个图片节点和一个脚本/表格节点的挂载代价差一个数量级。
 * 图片节点只是 <img> 加一层容器；脚本节点要挂编辑器、表格要挂虚拟滚动、视频要挂解码器。
 * 按个数算，一帧里塞进 8 个重节点会直接掉帧，而 8 个图片节点毫元压力。
 *
 * 权重取值参考实测的相对挂载耗时（图片 1 为基准）：
 *   图片 / 音频封面 / 连线      1
 *   文本 / 绘图 / 分镜表格      2 ～ 3
 *   视频 / 全景 / 调色 / 转换    4
 *   脚本 / 配置面板（带编辑器）  8
 *   Frame（内部递归渲染子节点） 8
 *
 * 未列出的插件节点类型按 2 计：多数插件节点是「面板 + 少量 DOM」的形态，
 * 比图片重但远不到编辑器的量级。判高比判低更安全 —— 判低会掉帧且难以归因。
 */
const NODE_COST: Partial<Record<string, number>> = {
    [CanvasNodeType.Image]: 1,
    [CanvasNodeType.Audio]: 1,
    [CanvasNodeType.Text]: 2,
    [CanvasNodeType.Drawing]: 3,
    [CanvasNodeType.BatchTable]: 3,
    [CanvasNodeType.Video]: 4,
    [CanvasNodeType.Panorama]: 4,
    [CanvasNodeType.ColorGrade]: 4,
    [CanvasNodeType.MediaConversion]: 4,
    [CanvasNodeType.Script]: 8,
    [CanvasNodeType.Config]: 8,
    [CanvasNodeType.Frame]: 8,
};

const DEFAULT_NODE_COST = 2;

/** 插件节点与未知类型的成本。导出以便测试与诊断对齐。 */
export function canvasNodeCostOf(node: Pick<CanvasNodeData, "type">) {
    return NODE_COST[node.type] ?? DEFAULT_NODE_COST;
}

/**
 * 视口预算。返回值是「成本额度」而非「节点个数」——
 * 一个脚本节点（8）等于八个图片节点，调用方必须按成本累加。
 *
 * 缩放越小、同屏节点越多，额度随之收紧：远视图不需要完整保真，
 * 收紧额度让底图尽早接管，避免在景观视图上把 DOM 撑爆。
 */
export function canvasNodeRenderBudget(scale: number) {
    if (scale < 0.14) return 280;
    if (scale < 0.28) return 420;
    return CANVAS_MAX_RENDERED_NODES;
}

export function canvasNodeRenderPadding(previouslyRendered: boolean) {
    return previouslyRendered ? 384 : 192;
}
