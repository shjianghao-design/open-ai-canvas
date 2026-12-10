import { App, Button, Input, Skeleton, Spin, Tag } from "antd";
import { ListChecks, Loader2, ScanEye, Trash2, Wand2 } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { resourceFileUrl } from "@/services/api/resources";
import {
    commitPortraitLibraryRender,
    describePortraitLibraryItem,
    generatePortraitLibraryVariants,
    listPortraitLibraryVariants,
    portraitLibraryFileUrl,
    renderPortraitLibraryItem,
    PORTRAIT_LIBRARY_SHOTS,
    type AdminPortraitLibraryItem,
    type PortraitLibraryPromptVariant,
} from "@/services/api/portrait-library";
import { queryGenerationTask, type GenerationTask } from "@/services/api/task-center";
import { Select } from "@/components/ui/base/select";
import { AdminDrawer } from "@/pages/admin/ui/overlays";
import { Callout } from "@/pages/admin/ui/controls";

/**
 * 模特库工作台：L2 三个能力的分步操作面。
 *
 * 刻意不做「一键出图」：反推和衍生都要真实消耗文本模型额度，
 * 出图消耗图片额度。三步分开展示，管理员可以只跑反推看看词对不对，
 * 确认没问题再花钱出图。这是成本控制功能，不是操作负担。
 *
 * 状态机：
 *   idle → describing（反推中）→ described（有描述、无变体）
 *   → deriving（衍生中）→ derived（有变体）
 *   → rendering（出图中，等任务）→ rendered（任务成功、待收编）
 *   → committing（收编中）→ 回到 idle，母版条目刷新
 */

const POLL_INTERVAL_MS = 2000;
const POLL_TIMEOUT_MS = 15 * 60 * 1000;

type StudioProps = {
    item: AdminPortraitLibraryItem | null;
    /** 备用：列表行数据可能不带 description（老数据），这里用详情兜底。 */
    open: boolean;
    onClose: () => void;
    /** 收编成功后通知列表刷新。 */
    onCommitted: () => void;
};

type Phase = "idle" | "describing" | "deriving" | "rendering" | "committing";

export function PortraitLibraryStudio({ item, open, onClose, onCommitted }: StudioProps) {
    const { message } = App.useApp();

    const [phase, setPhase] = useState<Phase>("idle");
    const [description, setDescription] = useState("");
    const [describeModel, setDescribeModel] = useState("");
    const [variants, setVariants] = useState<PortraitLibraryPromptVariant[]>([]);
    const [variantsModel, setVariantsModel] = useState("");
    const [hint, setHint] = useState("");
    const [count, setCount] = useState(4);
    const [selectedID, setSelectedID] = useState("");
    const [editingPrompt, setEditingPrompt] = useState("");
    const [renderTask, setRenderTask] = useState<GenerationTask | null>(null);
    const [renderPrompt, setRenderPrompt] = useState("");
    const [commitName, setCommitName] = useState("");
    const [commitShot, setCommitShot] = useState("");
    const [loadingVariants, setLoadingVariants] = useState(false);
    const abortRef = useRef<AbortController | null>(null);

    const itemID = item?.id || "";

    /** 换条目就重置全部中间状态，避免上一条目残留的变体被误用。 */
    const reset = useCallback(() => {
        abortRef.current?.abort();
        abortRef.current = null;
        setPhase("idle");
        setDescription("");
        setDescribeModel("");
        setVariants([]);
        setVariantsModel("");
        setHint("");
        setCount(4);
        setSelectedID("");
        setEditingPrompt("");
        setRenderTask(null);
        setRenderPrompt("");
        setCommitName("");
        setCommitShot("");
    }, []);

    /** 打开抽屉时先把条目已有的描述和变体读回来，不要求重新反推。 */
    useEffect(() => {
        if (!open || !itemID) return;
        reset();
        if (item?.description) {
            setDescription(item.description);
            setDescribeModel(item.descriptionModel || "");
        }
        setCommitShot(item?.shot || "全身");
        setLoadingVariants(true);
        let alive = true;
        listPortraitLibraryVariants(itemID)
            .then((result) => {
                if (!alive) return;
                setVariants(result.variants || []);
                setVariantsModel(result.item?.variantsModel || "");
                if (result.item?.description) setDescription(result.item.description);
            })
            .catch(() => {
                // 变体读取失败不影响反推和出图，静默即可；真正的错误留给主动操作提示。
            })
            .finally(() => {
                if (alive) setLoadingVariants(false);
            });
        return () => {
            alive = false;
        };
    }, [open, itemID, item?.description, item?.descriptionModel, item?.shot, reset]);

    useEffect(() => {
        if (!open) {
            abortRef.current?.abort();
            abortRef.current = null;
        }
    }, [open]);

    const selectedVariant = useMemo(() => variants.find((entry) => entry.id === selectedID), [variants, selectedID]);

    /* --------------------------- 能力①：图 → 文本 --------------------------- */
    const runDescribe = async () => {
        if (!itemID) return;
        setPhase("describing");
        try {
            const result = await describePortraitLibraryItem(itemID);
            setDescription(result.description);
            setDescribeModel(result.model);
            setVariants([]);
            setVariantsModel("");
            setSelectedID("");
            setEditingPrompt("");
            message.success("已生成身份描述。原有变体已作废，请重新衍生。");
        } catch (error) {
            message.error(error instanceof Error ? error.message : "反推失败");
        } finally {
            setPhase("idle");
        }
    };

    /* ------------------------ 能力②：文本 → N 条变体 ------------------------ */
    const runVariants = async () => {
        if (!itemID) return;
        if (!description.trim()) {
            message.warning("请先反推该模特的描述");
            return;
        }
        setPhase("deriving");
        try {
            const result = await generatePortraitLibraryVariants(itemID, { count, hint: hint.trim() });
            setVariants(result.variants || []);
            setVariantsModel(result.model);
            if (result.variants?.length) {
                setSelectedID(result.variants[0].id);
                setEditingPrompt(result.variants[0].prompt);
            }
            message.success(`已生成 ${result.variants?.length || 0} 条变体`);
        } catch (error) {
            message.error(error instanceof Error ? error.message : "衍生失败");
        } finally {
            setPhase("idle");
        }
    };

    const pickVariant = (variant: PortraitLibraryPromptVariant) => {
        setSelectedID(variant.id);
        setEditingPrompt(variant.prompt);
    };

    /* ----------------------- 能力③：图 + 文本 → 图 ----------------------- */
    const runRender = async () => {
        if (!itemID) return;
        const prompt = editingPrompt.trim();
        if (!prompt) {
            message.warning("请先选择一条变体或填写提示词");
            return;
        }
        setPhase("rendering");
        setRenderTask(null);
        try {
            const submitted = await renderPortraitLibraryItem(itemID, { variantId: selectedID || undefined, prompt });
            setRenderPrompt(submitted.prompt);
            const controller = new AbortController();
            abortRef.current = controller;
            const startedAt = Date.now();
            // 自己不实现轮询：queryGenerationTask 已经汇入全局完成跟踪，
            // 这里只在抽屉内展示进度，避免另起一套超时与退避逻辑。
            while (Date.now() - startedAt < POLL_TIMEOUT_MS) {
                if (controller.signal.aborted) return;
                const task = await queryGenerationTask(submitted.taskId, { signal: controller.signal });
                setRenderTask(task);
                if (task.status === "succeeded" || task.status === "failed" || task.status === "cancelled") {
                    if (task.status === "succeeded") {
                        setPhase("idle");
                        message.success("出图完成，确认后收编入库");
                    } else {
                        setPhase("idle");
                        message.error(task.error || `任务${task.status === "cancelled" ? "已取消" : "失败"}`);
                    }
                    return;
                }
                await new Promise((resolve) => setTimeout(resolve, POLL_INTERVAL_MS));
            }
            setPhase("idle");
            message.warning("任务仍在运行，可稍后在任务中心查看");
        } catch (error) {
            setPhase("idle");
            if (error instanceof DOMException && error.name === "AbortError") return;
            message.error(error instanceof Error ? error.message : "出图失败");
        }
    };

    const stopPolling = () => {
        abortRef.current?.abort();
        abortRef.current = null;
        setPhase("idle");
    };

    /* ------------------------------ 收编入库 ------------------------------ */
    const runCommit = async () => {
        if (!itemID || !renderTask) return;
        setPhase("committing");
        try {
            const result = await commitPortraitLibraryRender(itemID, {
                taskId: renderTask.id,
                variantId: selectedID || undefined,
                name: commitName.trim() || undefined,
                shot: commitShot || undefined,
            });
            message.success(`已入库：${result.item.name}`);
            onCommitted();
            reset();
            onClose();
        } catch (error) {
            message.error(error instanceof Error ? error.message : "收编失败");
        } finally {
            setPhase("idle");
        }
    };

    const renderReady = renderTask?.status === "succeeded";
    const renderPreview = renderTask?.previewUrl ? renderTask.previewUrl : "";
    const renderResourceID = renderTask ? taskResourceID(renderTask) : "";

    return (
        <AdminDrawer
            title={item ? `${item.name} · 模特库工作台` : "模特库工作台"}
            open={open}
            onClose={onClose}
            size="min(1080px, 100vw)"
            rootClassName="admin-drawer"
        >
            {!item ? null : (
                <div className="grid gap-4 lg:grid-cols-[240px_1fr]">
                    {/* 左列：母版图与基本档案 */}
                    <aside className="min-w-0">
                        <div className="overflow-hidden rounded-[var(--card-radius)] bg-[var(--library-cover-surface)]">
                            {item.status === "ready" ? (
                                <img className="w-full object-cover" src={portraitLibraryFileUrl(item)} alt={item.name} />
                            ) : (
                                <div className="grid aspect-[3/4] place-items-center text-xs text-[var(--text-tertiary)]">图片未同步</div>
                            )}
                        </div>
                        <dl className="mt-3 space-y-1.5 text-xs">
                            <Row label="年龄段" value={item.age} />
                            <Row label="性别" value={item.gender} />
                            <Row label="取景" value={item.shot} />
                            {item.code ? <Row label="编号" value={item.code} /> : null}
                            <Row label="来源" value={item.origin === "derived" ? "出图衍生" : item.sourceKey} />
                            {item.parentId ? <Row label="母版" value={<span className="font-mono">{item.parentId.slice(0, 8)}</span>} /> : null}
                        </dl>
                        {item.status !== "ready" ? (
                            <Callout tone="warning" className="mt-3">
                                原图还没同步到本站，反推会读不到图片。先回到列表点「同步图片」。
                            </Callout>
                        ) : null}
                    </aside>

                    {/* 右列：三步能力 */}
                    <div className="min-w-0 space-y-4">
                        {/* 步骤 1 反推 */}
                        <StepCard
                            index={1}
                            title="反推身份档案"
                            icon={<ScanEye className="size-4" />}
                            hint="读原图，产出固定身份条款（脸型、五官、肤色、发色、年龄、性别、机位）。这是后面两条能力的地基。"
                            actions={
                                <Button type="primary" size="small" icon={<ScanEye className="size-3.5" />} loading={phase === "describing"} disabled={phase !== "idle" || item.status !== "ready"} onClick={() => void runDescribe()}>
                                    {description ? "重新反推" : "开始反推"}
                                </Button>
                            }
                        >
                            {description ? (
                                <>
                                    <Input.TextArea value={description} readOnly autoSize={{ minRows: 4, maxRows: 10 }} className="text-xs" />
                                    <div className="mt-1.5 flex flex-wrap items-center gap-2 text-[11px] text-[var(--text-secondary)]">
                                        <Tag bordered={false}>{describeModel || "未知模型"}</Tag>
                                        {item.describedAt ? <span>{formatTime(item.describedAt)}</span> : null}
                                        <span>重新反推会作废现有变体</span>
                                    </div>
                                </>
                            ) : (
                                <p className="text-xs text-[var(--text-secondary)]">还没有描述。先点「开始反推」。</p>
                            )}
                        </StepCard>

                        {/* 步骤 2 衍生 */}
                        <StepCard
                            index={2}
                            title="衍生变体"
                            icon={<Wand2 className="size-4" />}
                            hint="身份条款不动，只换发型、服装、场景与机位。可以在这里逐条改词，词不满意就别进行下一步——出图才烧钱。"
                            actions={
                                <Button type="primary" size="small" icon={<Wand2 className="size-3.5" />} loading={phase === "deriving"} disabled={phase !== "idle" || !description} onClick={() => void runVariants()}>
                                    {variants.length ? "重新衍生" : "生成变体"}
                                </Button>
                            }
                        >
                            <div className="flex flex-wrap items-end gap-2">
                                <label className="flex items-center gap-1.5 text-xs">
                                    条数
                                    <Select
                                        ariaLabel="变体条数"
                                        className="w-20"
                                        value={count}
                                        options={[1, 2, 3, 4, 6, 8, 12].map((value) => ({ value, label: String(value) }))}
                                        onChange={(value: number) => setCount(value)}
                                    />
                                </label>
                                <Input className="min-w-40 flex-1" size="small" value={hint} maxLength={300} placeholder="额外要求（可选），例如：夏装、户外草地、半身" onChange={(event) => setHint(event.target.value)} />
                            </div>
                            {loadingVariants ? (
                                <div className="mt-3">
                                    <Skeleton active paragraph={{ rows: 3 }} title={false} />
                                </div>
                            ) : variants.length ? (
                                <>
                                    <div className="mt-3 flex flex-wrap items-center gap-1.5">
                                        {variantsModel ? <Tag bordered={false}>{variantsModel}</Tag> : null}
                                        <span className="text-[11px] text-[var(--text-secondary)]">共 {variants.length} 条，点一条填进下方出图框</span>
                                    </div>
                                    <div className="mt-2 grid gap-2 sm:grid-cols-2">
                                        {variants.map((variant) => (
                                            <button
                                                key={variant.id}
                                                type="button"
                                                onClick={() => pickVariant(variant)}
                                                className={`rounded-[var(--radius-sm)] border p-2 text-left transition ${
                                                    selectedID === variant.id ? "border-[var(--accent)] bg-[var(--library-surface)]" : "border-[var(--border)] hover:bg-[var(--library-surface)]"
                                                }`}
                                            >
                                                <div className="flex items-center gap-1.5">
                                                    <span className="truncate text-xs font-medium">{variant.title || variant.id}</span>
                                                    {variant.shot ? <Tag bordered={false} className="ml-auto shrink-0">{variant.shot}</Tag> : null}
                                                </div>
                                                <p className="mt-1 line-clamp-3 text-[11px] leading-relaxed text-[var(--text-secondary)]">{variant.prompt}</p>
                                            </button>
                                        ))}
                                    </div>
                                </>
                            ) : (
                                <p className="mt-2 text-xs text-[var(--text-secondary)]">还没有变体。</p>
                            )}
                        </StepCard>

                        {/* 步骤 3 出图 */}
                        <StepCard
                            index={3}
                            title="按词出图"
                            icon={<ListChecks className="size-4" />}
                            hint="以上面的提示词为准，用自己的模特原图做参考图建一次出图任务。产物不会自动进库，需要你确认。"
                            actions={
                                phase === "rendering" ? (
                                    <Button size="small" danger onClick={stopPolling}>
                                        停止等待
                                    </Button>
                                ) : (
                                    <Button type="primary" size="small" icon={<ListChecks className="size-3.5" />} loading={phase === "committing"} disabled={phase !== "idle" || !editingPrompt.trim()} onClick={() => void runRender()}>
                                        提交出图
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
                                placeholder="选择上面的变体自动填入，或直接写提示词"
                            />
                            {phase === "rendering" && !renderTask ? (
                                <p className="mt-2 flex items-center gap-2 text-xs text-[var(--text-secondary)]">
                                    <Spin size="small" /> 正在创建任务…
                                </p>
                            ) : null}
                            {renderTask ? (
                                <div className="mt-3 rounded-[var(--radius-sm)] border border-[var(--border)] p-2">
                                    <div className="flex flex-wrap items-center gap-2 text-[11px]">
                                        <Tag bordered={false} color={renderReady ? "success" : renderTask.status === "failed" ? "error" : "processing"}>
                                            {taskStatusLabel(renderTask.status)}
                                        </Tag>
                                        {typeof renderTask.progress === "number" ? <span>{Math.round(renderTask.progress)}%</span> : null}
                                        <span className="font-mono text-[var(--text-tertiary)]">{renderTask.id.slice(0, 8)}</span>
                                        {renderTask.model ? <span className="text-[var(--text-secondary)]">{renderTask.model}</span> : null}
                                    </div>
                                    {renderTask.status === "running" || renderTask.status === "queued" ? (
                                        <p className="mt-1.5 flex items-center gap-1.5 text-[11px] text-[var(--text-secondary)]">
                                            <Loader2 className="size-3 animate-spin" /> 出图进行中，可离开本页，任务在后台继续
                                        </p>
                                    ) : null}
                                    {renderTask.error ? <p className="mt-1.5 text-[11px] text-[var(--state-danger)]">{renderTask.error}</p> : null}
                                    {renderPreview || renderResourceID ? (
                                        <img
                                            className="mt-2 max-h-80 w-auto rounded-[var(--radius-sm)] bg-[var(--library-cover-surface)] object-contain"
                                            src={renderPreview || resourceFileUrl(renderResourceID)}
                                            alt="出图结果"
                                        />
                                    ) : null}
                                </div>
                            ) : null}

                            {renderReady ? (
                                <div className="mt-3 space-y-2 border-t border-[var(--border)] pt-3">
                                    <div className="text-xs font-medium">确认收编</div>
                                    <p className="text-[11px] text-[var(--text-secondary)]">收编后这张图会成为模特库里的一条新条目，继承母版的身份描述与年龄段，并记录母版和任务号。</p>
                                    <div className="flex flex-wrap items-end gap-2">
                                        <Input className="min-w-40 flex-1" size="small" value={commitName} maxLength={160} placeholder={`名称（默认：${item.name} · ${commitShot || item.shot}）`} onChange={(event) => setCommitName(event.target.value)} />
                                        <Select ariaLabel="收编取景" className="w-32" value={commitShot || item.shot} options={PORTRAIT_LIBRARY_SHOTS.map((value) => ({ value, label: value }))} onChange={(value: string) => setCommitShot(value)} />
                                        <Button type="primary" size="small" loading={phase === "committing"} onClick={() => void runCommit()}>
                                            收编入库
                                        </Button>
                                    </div>
                                </div>
                            ) : null}
                        </StepCard>

                        {/* 危险动作：作废变体 */}
                        {variants.length ? (
                            <div className="flex justify-end">
                                <Button size="small" type="text" icon={<Trash2 className="size-3.5" />} onClick={() => {
                                    setVariants([]);
                                    setSelectedID("");
                                    message.info("已清空本地变体清单；服务端记录在下次衍生时覆盖");
                                }}>
                                    清空本地变体清单
                                </Button>
                            </div>
                        ) : null}
                    </div>
                </div>
            )}
        </AdminDrawer>
    );
}

/** 一个步骤卡片：编号 + 标题 + 说明 + 右上动作。 */
function StepCard({ index, title, icon, hint, actions, children }: { index: number; title: string; icon: React.ReactNode; hint: string; actions?: React.ReactNode; children?: React.ReactNode }) {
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

function Row({ label, value }: { label: string; value: React.ReactNode }) {
    return (
        <div className="flex gap-2">
            <dt className="w-14 shrink-0 text-[var(--text-tertiary)]">{label}</dt>
            <dd className="min-w-0 flex-1 break-all">{value}</dd>
        </div>
    );
}

function taskStatusLabel(status: GenerationTask["status"]) {
    return { queued: "排队中", running: "生成中", succeeded: "已完成", failed: "失败", cancelled: "已取消" }[status] || status;
}

function taskResourceID(task: GenerationTask) {
    const assetID = task.outputs?.find((output) => output.materializedAssetId)?.materializedAssetId;
    if (assetID) return assetID;
    const raw = task.resultJson || "";
    const matched = raw.match(/resource:([0-9a-zA-Z_-]+)/);
    return matched ? matched[1] : "";
}

function formatTime(value: string) {
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return value;
    return date.toLocaleString("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" });
}