import { App, Button, Input, Skeleton, Spin, Tag, Upload } from "antd";
import {
    Download,
    ImagePlus,
    LibraryBig,
    ListChecks,
    Loader2,
    RefreshCw,
    ScanEye,
    Sparkles,
    Trash2,
    UserRoundCheck,
    Wand2,
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";

import { resourceFileUrl } from "@/services/api/resources";
import {
    deletePortraitStudioItem,
    describePortraitLibraryItem,
    generatePortraitLibraryVariants,
    listPortraitLibraryVariants,
    listPortraitStudioItems,
    portraitLibraryFileUrl,
    promotePortraitStudioItem,
    renderPortraitLibraryItem,
    savePortraitStudioTaskAsset,
    uploadPortraitStudioItem,
    PORTRAIT_LIBRARY_AGES,
    PORTRAIT_LIBRARY_SHOTS,
    type AdminPortraitLibraryItem,
    type PortraitLibraryPromptVariant,
} from "@/services/api/portrait-library";
import { queryGenerationTask, type GenerationTask } from "@/services/api/task-center";
import { Select } from "@/components/ui/base/select";
import { Callout } from "@/pages/admin/ui/controls";
import { AdminPageFrame } from "../components/admin-shell";

/**
 * 模特衍生工作区（/admin/portrait-studio）。
 *
 * 独立加工页，按参考产品四段式流程实现：
 *   左列：原图（上传或选库内模特）+ 标题 + 性别/拍摄风格/年龄段 + 模型信息。
 *   右列：① 反推描述 → ② 相似提示词 N 方案 → ③ 原子提示词出图 → ④ 场景衍生。
 *   每张出图结果：下载 / 存为临时资产 / 存为模特资产。
 *   中间产物默认只进「临时资产」，人工确认后才进模特库（转正）。
 *
 * 与模特库页面的边界：模特库只管定稿资产；这里管理未定稿的加工过程。
 * 临时资产 = sourceKey=studio 且 enabled=false，模特库列表已排除，不会混杂。
 */

const POLL_INTERVAL_MS = 2000;
const POLL_TIMEOUT_MS = 15 * 60 * 1000;

type Phase = "idle" | "describing" | "deriving" | "rendering" | "saving";
type RenderSlot = {
    key: string;
    task: GenerationTask | null;
    taskId: string;
    variantId: string;
    prompt: string;
};
/** 一张结果的去向动作：下载 / 存为临时资产 / 存为模特资产。 */
type SaveTarget = "temp" | "model";

let slotSeq = 0;
function newSlot(taskId: string, variantId: string, prompt: string): RenderSlot {
    slotSeq += 1;
    return { key: `slot-${slotSeq}`, task: null, taskId, variantId, prompt };
}

/** 中文序号：参考产品用「方案一 / 方案二」标号，卡片宽度压到 1/5 时靠它区分。 */
const VARIANT_ORDINALS = ["一", "二", "三", "四", "五", "六", "七", "八", "九", "十", "十一", "十二"];
function variantOrdinal(index: number) {
    return VARIANT_ORDINALS[index] ?? String(index + 1);
}

export default function PortraitStudioPage() {
    const { message } = App.useApp();

    /* ------------------------------ 原图（左列） ------------------------------ */
    const [origin, setOrigin] = useState<AdminPortraitLibraryItem | null>(null);
    const [originName, setOriginName] = useState("");
    const [originGender, setOriginGender] = useState("女");
    const [originShot, setOriginShot] = useState("全身");
    const [originAge, setOriginAge] = useState("成人");
    const [uploading, setUploading] = useState(false);

    /* ------------------------------- 流程状态 ------------------------------- */
    const [phase, setPhase] = useState<Phase>("idle");
    const [description, setDescription] = useState("");
    const [describeModel, setDescribeModel] = useState("");
    const [variants, setVariants] = useState<PortraitLibraryPromptVariant[]>([]);
    const [variantsModel, setVariantsModel] = useState("");
    const [count, setCount] = useState(5);
    const [hint, setHint] = useState("");
    const [selectedID, setSelectedID] = useState("");
    const [editingPrompt, setEditingPrompt] = useState("");
    const [slots, setSlots] = useState<RenderSlot[]>([]);
    const [savingTask, setSavingTask] = useState<string | null>(null);

    /* ------------------------------ 临时资产区 ------------------------------ */
    const [tempItems, setTempItems] = useState<AdminPortraitLibraryItem[]>([]);
    const [tempTotal, setTempTotal] = useState(0);
    const [tempLoading, setTempLoading] = useState(false);

    const abortRef = useRef<AbortController | null>(null);
    const originID = origin?.id || "";

    /* --------------------------- 加载工作区临时资产 --------------------------- */
    const loadTempItems = useCallback(async (signal?: AbortSignal) => {
        setTempLoading(true);
        try {
            const result = await listPortraitStudioItems({ page: 1, pageSize: 50 }, signal);
            setTempItems(result.items || []);
            setTempTotal(result.total || 0);
        } catch {
            // 列表失败不打断主流程，操作后的错误由各自动作提示。
        } finally {
            setTempLoading(false);
        }
    }, []);

    useEffect(() => {
        const controller = new AbortController();
        void loadTempItems(controller.signal);
        return () => controller.abort();
    }, [loadTempItems]);

    /** 换加工起点就重置右列，防止上一个模特的描述和变体串场。 */
    const resetFlow = useCallback(() => {
        abortRef.current?.abort();
        abortRef.current = null;
        setPhase("idle");
        setDescription("");
        setDescribeModel("");
        setVariants([]);
        setVariantsModel("");
        setSelectedID("");
        setEditingPrompt("");
        setSlots([]);
        setHint("");
    }, []);

    /** 选库内模特做加工起点：把身份档案带进左列表单。 */
    const pickExisting = useCallback(
        (item: AdminPortraitLibraryItem) => {
            setOrigin(item);
            setOriginName(item.name);
            setOriginGender(item.gender || "女");
            setOriginShot(item.shot || "全身");
            setOriginAge(item.age || "成人");
            resetFlow();
            if (item.description) {
                setDescription(item.description);
                setDescribeModel(item.descriptionModel || "");
            }
            let alive = true;
            listPortraitLibraryVariants(item.id)
                .then((result) => {
                    if (!alive) return;
                    setVariants(result.variants || []);
                    setVariantsModel(result.item?.variantsModel || "");
                })
                .catch(() => undefined);
            return () => {
                alive = false;
            };
        },
        [resetFlow],
    );

    /* ------------------------------ 上传原图 ------------------------------ */
    const runUpload = async (file: File) => {
        setUploading(true);
        try {
            const result = await uploadPortraitStudioItem({
                file,
                name: originName.trim() || file.name.replace(/\.[^.]+$/, ""),
                age: originAge,
                gender: originGender,
                shot: originShot,
            });
            message.success("原图已进工作区");
            setOrigin(result.item);
            resetFlow();
            void loadTempItems();
        } catch (error) {
            message.error(error instanceof Error ? error.message : "上传失败");
        } finally {
            setUploading(false);
        }
    };

    /* --------------------------- 能力①：反推描述 --------------------------- */
    const runDescribe = async () => {
        if (!originID) return;
        setPhase("describing");
        try {
            const result = await describePortraitLibraryItem(originID);
            setDescription(result.description);
            setDescribeModel(result.model);
            setVariants([]);
            setVariantsModel("");
            setSelectedID("");
            setEditingPrompt("");
            message.success("已生成身份描述");
        } catch (error) {
            message.error(error instanceof Error ? error.message : "反推失败");
        } finally {
            setPhase("idle");
        }
    };

    /* ------------------------ 能力②：相似提示词 N 方案 ------------------------ */
    const runVariants = async () => {
        if (!originID) return;
        if (!description.trim()) {
            message.warning("请先反推描述");
            return;
        }
        setPhase("deriving");
        try {
            const result = await generatePortraitLibraryVariants(originID, { count, hint: hint.trim() });
            setVariants(result.variants || []);
            setVariantsModel(result.model);
            message.success(`已生成 ${result.variants?.length || 0} 条相似提示词`);
        } catch (error) {
            message.error(error instanceof Error ? error.message : "衍生失败");
        } finally {
            setPhase("idle");
        }
    };

    /* ----------------------- 能力③：原子提示词出图 ----------------------- */
    const runRender = async (prompt: string, variantId?: string) => {
        if (!originID) return;
        const text = prompt.trim();
        if (!text) {
            message.warning("请先选择一条原子提示词");
            return;
        }
        const slot = newSlot("", variantId || "", text);
        // 用 slot.key 做稳定标识：一旦 setSlots 里换成新对象（补 taskId），
        // 对象引用比较就会全部失效，导致轮询结果永远写不回卡片。
        const slotKey = slot.key;
        setSlots((prev) => [slot, ...prev].slice(0, 12));
        setPhase("rendering");
        try {
            const submitted = await renderPortraitLibraryItem(originID, { variantId: slot.variantId || undefined, prompt: text });
            setSlots((prev) => prev.map((entry) => (entry.key === slotKey ? { ...entry, taskId: submitted.taskId } : entry)));
            const controller = new AbortController();
            abortRef.current = controller;
            const startedAt = Date.now();
            while (Date.now() - startedAt < POLL_TIMEOUT_MS) {
                if (controller.signal.aborted) return;
                const task = await queryGenerationTask(submitted.taskId, { signal: controller.signal });
                setSlots((prev) => prev.map((entry) => (entry.key === slotKey ? { ...entry, task } : entry)));
                if (task.status === "succeeded" || task.status === "failed" || task.status === "cancelled") {
                    setPhase("idle");
                    return;
                }
                await new Promise((resolve) => setTimeout(resolve, POLL_INTERVAL_MS));
            }
            setPhase("idle");
        } catch (error) {
            if (error instanceof DOMException && error.name === "AbortError") return;
            message.error(error instanceof Error ? error.message : "出图失败");
            setSlots((prev) => prev.filter((entry) => entry.key !== slotKey));
            setPhase("idle");
        }
    };

    /* ------------------------- 产物去向：下载 / 收编 ------------------------- */
    const download = (url: string, filename: string) => {
        const anchor = document.createElement("a");
        anchor.href = url;
        anchor.download = filename;
        anchor.target = "_blank";
        anchor.rel = "noopener";
        document.body.appendChild(anchor);
        anchor.click();
        anchor.remove();
    };

    const saveAsset = async (slot: RenderSlot, target: SaveTarget) => {
        const task = slot.task;
        if (!task || task.status !== "succeeded") return;
        setSavingTask(slot.taskId);
        try {
            const result = await savePortraitStudioTaskAsset({
                originId: originID || undefined,
                taskId: slot.taskId,
                variantId: slot.variantId || undefined,
                shot: originShot,
                model: target === "model",
            });
            message.success(target === "model" ? `已存为模特资产：${result.item.name}` : "已存为临时资产");
            void loadTempItems();
        } catch (error) {
            message.error(error instanceof Error ? error.message : "保存失败");
        } finally {
            setSavingTask(null);
        }
    };

    /* --------------------------- 临时资产：转正/删除 --------------------------- */
    const promoteTemp = async (item: AdminPortraitLibraryItem) => {
        try {
            const result = await promotePortraitStudioItem(item.id, {
                name: item.name,
                age: item.age,
                gender: item.gender,
                shot: item.shot || undefined,
            });
            message.success(`已转正进模特库：${result.item.name}`);
            void loadTempItems();
        } catch (error) {
            message.error(error instanceof Error ? error.message : "转正失败");
        }
    };

    const removeTemp = async (item: AdminPortraitLibraryItem) => {
        try {
            await deletePortraitStudioItem(item.id);
            void loadTempItems();
        } catch (error) {
            message.error(error instanceof Error ? error.message : "删除失败");
        }
    };

    const canDescribe = Boolean(origin) && origin?.status === "ready" && phase === "idle";
    const selectedVariant = useMemo(() => variants.find((entry) => entry.id === selectedID), [variants, selectedID]);

    return (
        <AdminPageFrame
            title="模特衍生工作区"
            description="上传原图或选库内模特 → 反推 → 相似提示词 → 出图，满意再入库。中间产物存临时资产，不污染模特库。"
            scroll
        >
            <div className="grid gap-4 xl:grid-cols-[320px_1fr]">
                {/* ============================== 左列：原图与档案 ============================== */}
                {/* 参考产品左栏固定不动、右栏独立滚动：这里用 sticky + 自身滚动贴近该行为。 */}
                <aside className="min-w-0 space-y-3 xl:sticky xl:top-0 xl:max-h-[calc(100dvh-140px)] xl:overflow-y-auto xl:pr-1">
                    <section className="rounded-[var(--card-radius)] bg-[var(--library-surface)] p-3">
                        <div className="flex items-center gap-2 text-sm font-medium">
                            <ImagePlus className="size-4" /> 加工原图
                        </div>
                        <div className="mt-2 overflow-hidden rounded-[var(--radius-sm)] bg-[var(--library-cover-surface)]">
                            {origin && origin.status === "ready" ? (
                                <img className="w-full object-cover" src={portraitLibraryFileUrl(origin, "thumb")} alt={origin.name} />
                            ) : (
                                <div className="grid aspect-[3/4] place-items-center px-4 text-center text-xs text-[var(--text-tertiary)]">
                                    {origin ? "图片未同步，请先在模特库同步原图" : "上传一张原图，或从下方临时资产/模特库选择"}
                                </div>
                            )}
                        </div>
                        <Input
                            className="mt-2"
                            size="small"
                            value={originName}
                            maxLength={160}
                            placeholder="标题（如：浅金短发少女）"
                            onChange={(event) => setOriginName(event.target.value)}
                        />
                        <div className="mt-2 grid grid-cols-3 gap-2">
                            <label className="flex flex-col gap-1 text-[11px] text-[var(--text-secondary)]">
                                性别
                                <Select
                                    ariaLabel="性别"
                                    value={originGender}
                                    options={["女", "男", "女童", "男童"].map((value) => ({ value, label: value }))}
                                    onChange={(value: string) => setOriginGender(value)}
                                />
                            </label>
                            <label className="flex flex-col gap-1 text-[11px] text-[var(--text-secondary)]">
                                拍摄风格
                                <Select
                                    ariaLabel="拍摄风格"
                                    value={originShot}
                                    options={PORTRAIT_LIBRARY_SHOTS.slice(0, 6).map((value) => ({ value, label: value }))}
                                    onChange={(value: string) => setOriginShot(value)}
                                />
                            </label>
                            <label className="flex flex-col gap-1 text-[11px] text-[var(--text-secondary)]">
                                年龄段
                                <Select
                                    ariaLabel="年龄段"
                                    value={originAge}
                                    options={PORTRAIT_LIBRARY_AGES.map((value) => ({ value, label: value }))}
                                    onChange={(value: string) => setOriginAge(value)}
                                />
                            </label>
                        </div>
                        <Upload
                            accept="image/*"
                            showUploadList={false}
                            disabled={uploading}
                            beforeUpload={(file) => {
                                void runUpload(file);
                                return false;
                            }}
                        >
                            <Button type="primary" size="small" block className="mt-2" icon={<ImagePlus className="size-3.5" />} loading={uploading}>
                                上传原图进工作区
                            </Button>
                        </Upload>
                        {origin?.id ? (
                            <Button
                                size="small"
                                block
                                type="text"
                                className="mt-1"
                                icon={<RefreshCw className="size-3.5" />}
                                onClick={() => {
                                    setOrigin(null);
                                    resetFlow();
                                }}
                            >
                                换一张原图
                            </Button>
                        ) : null}
                    </section>

                    {/* 模型信息：参考产品在左栏底部标出本次用的文本/生图模型，便于复现失败样本 */}
                    {variantsModel || describeModel ? (
                        <section className="rounded-[var(--card-radius)] bg-[var(--library-surface)] px-3 py-2 text-[11px] text-[var(--text-secondary)]">
                            {describeModel ? (
                                <div className="flex items-center gap-2">
                                    <span className="shrink-0 text-[var(--text-tertiary)]">识图模型</span>
                                    <span className="truncate">{describeModel}</span>
                                </div>
                            ) : null}
                            {variantsModel ? (
                                <div className="mt-1 flex items-center gap-2">
                                    <span className="shrink-0 text-[var(--text-tertiary)]">文本模型</span>
                                    <span className="truncate">{variantsModel}</span>
                                </div>
                            ) : null}
                        </section>
                    ) : null}

                    {/* 临时资产区：本页加工过程的暂存与转正入口 */}
                    <section className="rounded-[var(--card-radius)] bg-[var(--library-surface)] p-3">
                        <div className="flex items-center gap-2 text-sm font-medium">
                            <LibraryBig className="size-4" /> 临时资产
                            <Tag bordered={false} className="ml-auto">
                                {tempTotal}
                            </Tag>
                        </div>
                        <p className="mt-1 text-[11px] leading-relaxed text-[var(--text-secondary)]">
                            出图结果先暂存在这里，点「转正」才进模特库。
                        </p>
                        {tempLoading ? (
                            <Skeleton active paragraph={{ rows: 2 }} title={false} className="mt-2" />
                        ) : tempItems.length ? (
                            <ul className="mt-2 max-h-96 space-y-2 overflow-y-auto pr-1">
                                {tempItems.map((item) => (
                                    <li key={item.id} className="flex gap-2 rounded-[var(--radius-sm)] border border-[var(--border)] p-1.5">
                                        <button
                                            type="button"
                                            className="size-12 shrink-0 overflow-hidden rounded-[var(--radius-sm)] bg-[var(--library-cover-surface)]"
                                            onClick={() => pickExisting(item)}
                                            title="选为加工原图"
                                        >
                                            {item.status === "ready" ? (
                                                <img className="size-full object-cover" src={portraitLibraryFileUrl(item)} alt={item.name} />
                                            ) : null}
                                        </button>
                                        <div className="min-w-0 flex-1">
                                            <p className="truncate text-xs font-medium">{item.name}</p>
                                            <p className="truncate text-[11px] text-[var(--text-tertiary)]">
                                                {[item.gender, item.shot, item.age].filter(Boolean).join(" · ")}
                                            </p>
                                            <div className="mt-1 flex gap-1">
                                                <Button size="small" type="text" className="h-6 px-1.5 text-[11px]" icon={<UserRoundCheck className="size-3" />} onClick={() => void promoteTemp(item)}>
                                                    转正
                                                </Button>
                                                <Button
                                                    size="small"
                                                    type="text"
                                                    className="h-6 px-1.5 text-[11px]"
                                                    icon={<Download className="size-3" />}
                                                    onClick={() => item.status === "ready" && download(portraitLibraryFileUrl(item, "image"), `${item.name}.jpg`)}
                                                >
                                                    下载
                                                </Button>
                                                <Button size="small" type="text" className="h-6 px-1.5 text-[11px] text-[var(--state-danger)]" icon={<Trash2 className="size-3" />} onClick={() => void removeTemp(item)}>
                                                    删除
                                                </Button>
                                            </div>
                                        </div>
                                    </li>
                                ))}
                            </ul>
                        ) : (
                            <p className="mt-2 text-xs text-[var(--text-tertiary)]">暂无临时资产。</p>
                        )}
                    </section>
                </aside>

                {/* ============================== 右列：四段式流程 ============================== */}
                <div className="min-w-0 space-y-4">
                    {!origin ? (
                        <Callout tone="info">先在左侧上传原图或选一张临时资产作为加工起点。</Callout>
                    ) : (
                        <>
                            {/* ① 反推描述 */}
                            <StepCard
                                index={1}
                                title="反推描述"
                                icon={<ScanEye className="size-4" />}
                                hint="读原图产出身份条款（脸型、五官、肤色、发色、年龄、性别、机位），是后续所有衍生与出图的地基。"
                                actions={
                                    <Button type="primary" size="small" icon={<ScanEye className="size-3.5" />} loading={phase === "describing"} disabled={!canDescribe} onClick={() => void runDescribe()}>
                                        {description ? "重新反推" : "开始反推"}
                                    </Button>
                                }
                            >
                                {description ? (
                                    <Input.TextArea value={description} readOnly autoSize={{ minRows: 3, maxRows: 8 }} className="text-xs" />
                                ) : (
                                    <p className="text-xs text-[var(--text-secondary)]">还没有描述。{origin.status !== "ready" ? "原图未同步，先回模特库同步。" : "点「开始反推」。"}</p>
                                )}
                            </StepCard>

                            {/* ② 相似提示词方案 */}
                            <StepCard
                                index={2}
                                title="相似提示词"
                                icon={<Wand2 className="size-4" />}
                                hint="身份条款不动，按方案数生成多条不同发型/服装/场景的候选词。方案数量与补充意愿会影响衍生方向。"
                                actions={
                                    <Button type="primary" size="small" icon={<Wand2 className="size-3.5" />} loading={phase === "deriving"} disabled={phase !== "idle" || !description} onClick={() => void runVariants()}>
                                        {variants.length ? "重新生成方案" : "生成方案"}
                                    </Button>
                                }
                            >
                                <div className="flex flex-wrap items-end gap-2">
                                    <label className="flex items-center gap-1.5 text-xs">
                                        方案数量
                                        <Select
                                            ariaLabel="方案数量"
                                            className="w-20"
                                            value={count}
                                            options={[1, 2, 3, 4, 5, 6, 8].map((value) => ({ value, label: `${value} 张` }))}
                                            onChange={(value: number) => setCount(value)}
                                        />
                                    </label>
                                    <Input className="min-w-40 flex-1" size="small" value={hint} maxLength={300} placeholder="补充意愿（可选），例如：夏装、户外草地、半身" onChange={(event) => setHint(event.target.value)} />
                                </div>
                                {variants.length ? (
                                    <div className="mt-3 space-y-2">
                                        <div className="flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--text-secondary)]">
                                            {variantsModel ? <Tag bordered={false}>{variantsModel}</Tag> : null}
                                            共 {variants.length} 条方案
                                        </div>
                                        {/* 参考产品是等宽横排：卡片按 180px 下限自动填充，宽屏下自然排成 5 列。 */}
                                        <div className="grid grid-cols-[repeat(auto-fill,minmax(180px,1fr))] items-start gap-2">
                                            {variants.map((variant, index) => {
                                                const pending = slots.some(
                                                    (entry) => entry.variantId === variant.id && (!entry.task || entry.task.status === "queued" || entry.task.status === "running"),
                                                );
                                                const active = selectedID === variant.id;
                                                return (
                                                    <div
                                                        key={variant.id}
                                                        className={`flex flex-col overflow-hidden rounded-[var(--radius-sm)] border bg-[var(--library-surface)] ${active ? "border-[var(--accent)]" : "border-[var(--border)]"}`}
                                                    >
                                                        <div className="flex items-center gap-1.5 border-b border-[var(--border)] px-2 py-1.5">
                                                            <span className="grid size-4 shrink-0 place-items-center rounded-full bg-[var(--accent)] text-[10px] font-medium text-[var(--accent-foreground)]">
                                                                {variantOrdinal(index)}
                                                            </span>
                                                            <span className="truncate text-xs font-medium">
                                                                方案{variantOrdinal(index)}：{variant.title || variant.shot || variant.id}
                                                            </span>
                                                        </div>
                                                        <p className="max-h-40 flex-1 overflow-y-auto px-2 py-1.5 text-[11px] leading-relaxed text-[var(--text-secondary)]">{variant.prompt}</p>
                                                        <div className="flex gap-1 border-t border-[var(--border)] px-1.5 py-1.5">
                                                            <Button
                                                                size="small"
                                                                type="primary"
                                                                className="h-6 flex-1 px-1.5 text-[11px]"
                                                                icon={<Sparkles className="size-3" />}
                                                                disabled={pending}
                                                                loading={pending}
                                                                onClick={() => void runRender(variant.prompt, variant.id)}
                                                            >
                                                                生成图片
                                                            </Button>
                                                            <Button
                                                                size="small"
                                                                className="h-6 shrink-0 px-1.5 text-[11px]"
                                                                icon={<ListChecks className="size-3" />}
                                                                onClick={() => {
                                                                    setSelectedID(variant.id);
                                                                    setEditingPrompt(variant.prompt);
                                                                }}
                                                            >
                                                                用作原子词
                                                            </Button>
                                                        </div>
                                                    </div>
                                                );
                                            })}
                                        </div>
                                    </div>
                                ) : (
                                    <p className="mt-2 text-xs text-[var(--text-secondary)]">还没有方案。</p>
                                )}
                            </StepCard>

                            {/* ③ 原子提示词出图 */}
                            <StepCard
                                index={3}
                                title="原子提示词出图"
                                icon={<ListChecks className="size-4" />}
                                hint="从方案里选一条（或手写）作为出图提示词，用自己的原图做参考图建任务。产物不自动入库。"
                                actions={
                                    phase === "rendering" ? (
                                        <span className="flex items-center gap-1.5 text-xs text-[var(--text-secondary)]">
                                            <Loader2 className="size-3.5 animate-spin" /> 出图中
                                        </span>
                                    ) : (
                                        <Button type="primary" size="small" icon={<ListChecks className="size-3.5" />} disabled={!editingPrompt.trim()} onClick={() => void runRender(editingPrompt, selectedID || undefined)}>
                                            生成图片
                                        </Button>
                                    )
                                }
                            >
                                <Input.TextArea
                                    value={editingPrompt}
                                    onChange={(event) => {
                                        setEditingPrompt(event.target.value);
                                        if (selectedID) setSelectedID("");
                                    }}
                                    autoSize={{ minRows: 3, maxRows: 8 }}
                                    className="text-xs"
                                    placeholder="点方案卡「用作原子词」填入，或直接写提示词"
                                />
                                <p className="mt-1.5 flex flex-wrap items-center gap-2 text-[11px] text-[var(--text-secondary)]">
                                    {selectedVariant ? <Tag bordered={false}>已选：{selectedVariant.title}</Tag> : null}
                                    <span>出图消耗图片额度，词不过关别提交。</span>
                                </p>
                            </StepCard>

                            {/* ④ 出图结果 */}
                            {slots.length ? (
                                <section className="rounded-[var(--card-radius)] bg-[var(--library-surface)] p-3">
                                    <div className="text-sm font-medium">出图结果</div>
                                    <div className="mt-2 grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                                        {slots.map((slot) => (
                                            <ResultCard
                                                key={slot.key}
                                                slot={slot}
                                                saving={savingTask === slot.taskId}
                                                onDownload={() => {
                                                    const task = slot.task;
                                                    const url = task?.previewUrl || (task ? taskResourceID(task) : "");
                                                    if (url) download(url.startsWith("http") ? url : resourceFileUrl(taskResourceID(task!)), `studio-${slot.taskId.slice(0, 8)}.png`);
                                                }}
                                                onSaveTemp={() => void saveAsset(slot, "temp")}
                                                onSaveModel={() => void saveAsset(slot, "model")}
                                            />
                                        ))}
                                    </div>
                                </section>
                            ) : null}
                        </>
                    )}
                </div>
            </div>
        </AdminPageFrame>
    );
}

/** 出图结果卡：图 + 下载 / 存为临时资产 / 存为模特资产。 */
function ResultCard({
    slot,
    saving,
    onDownload,
    onSaveTemp,
    onSaveModel,
}: {
    slot: RenderSlot;
    saving: boolean;
    onDownload: () => void;
    onSaveTemp: () => void;
    onSaveModel: () => void;
}) {
    const task = slot.task;
    const succeeded = task?.status === "succeeded";
    const preview = succeeded ? task?.previewUrl || "" : "";
    const resourceID = task && succeeded ? taskResourceID(task) : "";
    const imageSrc = preview || (resourceID ? resourceFileUrl(resourceID) : "");
    const running = Boolean(task) && (task!.status === "running" || task!.status === "queued");
    return (
        <div className="rounded-[var(--radius-sm)] border border-[var(--border)] p-2">
            <div className="aspect-[3/4] overflow-hidden rounded-[var(--radius-sm)] bg-[var(--library-cover-surface)]">
                {imageSrc ? (
                    <img className="size-full object-cover" src={imageSrc} alt="出图结果" />
                ) : running || !task ? (
                    <div className="grid size-full place-items-center gap-1 text-xs text-[var(--text-secondary)]">
                        <Spin size="small" /> {taskStatusLabel(task?.status || "queued")}
                    </div>
                ) : (
                    <div className="grid size-full place-items-center px-2 text-center text-xs text-[var(--state-danger)]">
                        {task?.error || taskStatusLabel(task?.status || "failed")}
                    </div>
                )}
            </div>
            <div className="mt-1.5 flex flex-wrap gap-1">
                <Button size="small" type="text" className="h-6 px-1.5 text-[11px]" icon={<Download className="size-3" />} disabled={!succeeded} onClick={onDownload}>
                    下载
                </Button>
                <Button size="small" type="text" className="h-6 px-1.5 text-[11px]" icon={<LibraryBig className="size-3" />} loading={saving} disabled={!succeeded} onClick={onSaveTemp}>
                    存为临时资产
                </Button>
                <Button size="small" type="text" className="h-6 px-1.5 text-[11px]" icon={<UserRoundCheck className="size-3" />} disabled={!succeeded} onClick={onSaveModel}>
                    存为模特资产
                </Button>
            </div>
        </div>
    );
}

/** 一个步骤卡片：编号 + 标题 + 说明 + 右上动作。 */
function StepCard({ index, title, icon, hint, actions, children }: { index: number; title: string; icon: ReactNode; hint: string; actions?: ReactNode; children?: ReactNode }) {
    return (
        <section className="rounded-[var(--card-radius)] bg-[var(--library-surface)] p-3">
            <div className="flex flex-wrap items-start gap-2">
                <span className="mt-0.5 grid size-5 shrink-0 place-items-center rounded-full bg-[var(--accent)] text-[11px] font-medium text-[var(--accent-foreground)]">{index}</span>
                <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 text-sm font-medium">
                        {icon}
                        {title}
                    </div>
                    <p className="mt-0.5 text-[11px] leading-relaxed text-[var(--text-secondary)]">{hint}</p>
                </div>
                <div className="shrink-0">{actions}</div>
            </div>
            <div className="mt-2.5">{children}</div>
        </section>
    );
}

function taskStatusLabel(status: GenerationTask["status"]) {
    return { queued: "排队中", running: "生成中", succeeded: "已完成", failed: "失败", cancelled: "已取消" }[status] || status;
}

function taskResourceID(task: GenerationTask) {
    const assetID = task.outputs?.find((output) => output.materializedAssetId)?.materializedAssetId;
    if (assetID) return assetID;
    const raw = task.resultJson || "";
    // 产物登记与未登记两种形态都要认：已登记是 resource:<id>，
    // 未登记时 resultJson.images[].resourceId 是裸 ID（canvas_image 任务默认如此）。
    const storageMatched = raw.match(/resource:([0-9a-zA-Z_-]+)/);
    if (storageMatched) return storageMatched[1];
    try {
        const parsed = JSON.parse(raw) as { images?: Array<{ resourceId?: string }> };
        const images = Array.isArray(parsed?.images) ? parsed.images : [];
        for (const image of images) {
            const id = (image?.resourceId || "").trim();
            if (id) return id;
        }
    } catch {
        // resultJson 不是合法 JSON 时保持空串，由卡片显示失败态。
    }
    return "";
}
