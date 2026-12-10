import { App, AutoComplete, Button, Form, Input, Progress } from "antd";
import type { ColumnsType } from "antd/es/table";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { CloudDownload, FileJson, Pencil, Plus, RefreshCw, RotateCcw, Search, Sparkles, Square, Trash2, Upload } from "lucide-react";
import { useMemo, useRef, useState } from "react";

import { Select } from "@/components/ui/base/select";
import { useDebouncedValue } from "@/hooks/use-debounced-value";
import {
    bulkPortraitLibraryItems,
    createPortraitLibraryItem,
    deletePortraitLibraryItem,
    importPortraitLibrary,
    listAdminPortraitLibrary,
    portraitLibraryFileUrl,
    previewPortraitLibraryPack,
    syncPortraitLibraryImages,
    updatePortraitLibraryItem,
    PORTRAIT_LIBRARY_AGES,
    PORTRAIT_LIBRARY_SHOTS,
    type AdminPortraitLibraryAge,
    type AdminPortraitLibraryItem,
    type PortraitLibraryBulkAction,
    type PortraitLibraryPackPreview,
    type PortraitLibraryStats,
} from "@/services/api/portrait-library";
import { AdminPageFrame } from "../components/admin-shell";
import { AdminSearchInput } from "../components/admin-search-input";
import { AdminDataTable, AdminRowActions, AdminStatTile, AdminStatusBadge, AdminTableEmpty, PaginationBar } from "../components/admin-ui";
import { AdminModal } from "../ui/overlays";
import { AdminCheckbox, AdminSwitch, Callout } from "../ui/controls";
import { PortraitLibraryStudio } from "./portrait-library-studio";

const SYNC_BATCH = 12;
const statusLabels: Record<AdminPortraitLibraryItem["status"], { label: string; tone: "success" | "warning" | "error" }> = {
    ready: { label: "已同步", tone: "success" },
    pending: { label: "待同步", tone: "warning" },
    failed: { label: "同步失败", tone: "error" },
};

type SyncProgress = { running: boolean; succeeded: number; failed: number; lastError?: string };

/** 年龄段数量会随导入增长；折叠并在展开时限高，避免把下方筛选和模特列表挤出屏幕。 */
export function PortraitLibraryAges({ ages, sourceName, onBulk }: { ages: AdminPortraitLibraryAge[]; sourceName: Map<string, string>; onBulk: (action: PortraitLibraryBulkAction, target: AdminPortraitLibraryAge) => void }) {
    return (
        <section className="rounded-[var(--card-radius)] bg-[var(--library-surface)] p-4">
            <details className="portrait-library-ages">
                <summary className="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-1 text-sm font-medium">
                    <span>按年龄段管理</span>
                    <span className="text-xs font-normal text-[var(--text-secondary)]">
                        {ages.length} 个年龄段 · 共 {ages.reduce((sum, item) => sum + item.total, 0)} 条 · 已启用 {ages.reduce((sum, item) => sum + item.enabled, 0)} 条
                    </span>
                </summary>
                <div className="mt-2 max-h-60 overflow-y-auto pr-1">
                    <div className="divide-y divide-[var(--border)]">
                        {ages.map((item) => (
                            <div key={`${item.sourceKey}:${item.age}`} className="flex flex-wrap items-center gap-3 py-2">
                                <div className="min-w-0 flex-1">
                                    <div className="truncate text-sm">{item.age}</div>
                                    <div className="text-xs text-[var(--text-secondary)]">
                                        {sourceName.get(item.sourceKey) || item.sourceKey} · 共 {item.total} · 已同步 {item.ready} · 启用 {item.enabled}
                                    </div>
                                </div>
                                <Button size="small" disabled={item.enabled === item.total} onClick={() => onBulk("enable", item)}>
                                    全部启用
                                </Button>
                                <Button size="small" disabled={item.enabled === 0} onClick={() => onBulk("disable", item)}>
                                    全部停用
                                </Button>
                                {item.sourceKey !== "custom" ? (
                                    <Button size="small" title="数据目录丢失或来源图片更新后，放回待同步再点「同步图片」" onClick={() => onBulk("resync", item)}>
                                        重新同步
                                    </Button>
                                ) : null}
                                <Button size="small" danger onClick={() => onBulk("delete", item)}>
                                    删除
                                </Button>
                            </div>
                        ))}
                    </div>
                </div>
            </details>
        </section>
    );
}

export default function PortraitLibraryAdminPage() {
    const { message, modal } = App.useApp();
    const [keyword, setKeyword] = useState("");
    const [source, setSource] = useState("");
    const [age, setAge] = useState("");
    const [status, setStatus] = useState("");
    const [page, setPage] = useState(1);
    const [pageSize, setPageSize] = useState(50);
    const debouncedKeyword = useDebouncedValue(keyword.trim(), 250);
    const [importOpen, setImportOpen] = useState(false);
    const [createOpen, setCreateOpen] = useState(false);
    const [editing, setEditing] = useState<AdminPortraitLibraryItem | null>(null);
    const [studioItem, setStudioItem] = useState<AdminPortraitLibraryItem | null>(null);
    const [sync, setSync] = useState<SyncProgress | null>(null);
    const [liveStats, setLiveStats] = useState<PortraitLibraryStats | null>(null);
    const syncAbortRef = useRef<AbortController | null>(null);
    const filtered = Boolean(debouncedKeyword || source || age || status);

    const query = useQuery({
        queryKey: ["admin", "portrait-library", debouncedKeyword, source, age, status, page, pageSize],
        queryFn: ({ signal }) => listAdminPortraitLibrary({ keyword: debouncedKeyword || undefined, source: source || undefined, age: age || undefined, status: status || undefined, page, pageSize }, signal),
        placeholderData: keepPreviousData,
    });
    const data = query.data;
    const stats = (sync?.running ? liveStats : null) || data?.stats;
    const ages = data?.ages || [];
    const sources = data?.sources || [];
    const sourceName = useMemo(() => new Map(sources.map((item) => [item.key, item.name])), [sources]);
    const reload = () => void query.refetch();

    const runSync = async (retryFailed: boolean) => {
        const controller = new AbortController();
        syncAbortRef.current = controller;
        const progress: SyncProgress = { running: true, succeeded: 0, failed: 0 };
        setSync({ ...progress });
        let retry = retryFailed;
        try {
            for (;;) {
                const result = await syncPortraitLibraryImages({ limit: SYNC_BATCH, retryFailed: retry }, controller.signal);
                retry = false;
                progress.succeeded += result.succeeded;
                progress.failed += result.failed;
                if (result.failures?.length) progress.lastError = `${result.failures[0].name}：${result.failures[0].message}`;
                setLiveStats(result.stats);
                setSync({ ...progress });
                if (result.processed === 0 || result.stats.pending === 0) break;
            }
            message.success(`同步完成：成功 ${progress.succeeded} 张${progress.failed ? `，失败 ${progress.failed} 张` : ""}`);
        } catch (error) {
            if (!controller.signal.aborted) message.error(error instanceof Error ? error.message : "图片同步失败");
        } finally {
            syncAbortRef.current = null;
            setSync({ ...progress, running: false });
            reload();
        }
    };

    const runBulk = (action: PortraitLibraryBulkAction, target: AdminPortraitLibraryAge) => {
        const verb = { enable: "启用", disable: "停用", delete: "删除", resync: "放回待同步" }[action];
        const execute = async () => {
            try {
                const result = await bulkPortraitLibraryItems({ action, sourceKey: target.sourceKey, age: target.age });
                message.success(`已${verb} ${result.affected} 条`);
                reload();
            } catch (error) {
                message.error(error instanceof Error ? error.message : `批量${verb}失败`);
            }
        };
        if (action !== "delete") return void execute();
        modal.confirm({
            title: `删除「${target.age}」的 ${target.total} 张模特图？`,
            content: "会同时删除本站已同步的图片文件；用户已插入画布的模特图是各自的副本，不受影响。需要时可重新导入。",
            okText: "确认删除",
            okButtonProps: { danger: true },
            cancelText: "取消",
            onOk: execute,
        });
    };

    const toggleEnabled = async (item: AdminPortraitLibraryItem, enabled: boolean) => {
        try {
            await updatePortraitLibraryItem(item.id, { enabled });
            reload();
        } catch (error) {
            message.error(error instanceof Error ? error.message : "更新失败");
        }
    };

    const remove = async (item: AdminPortraitLibraryItem) => {
        try {
            await deletePortraitLibraryItem(item.id);
            message.success("模特已删除");
            reload();
        } catch (error) {
            message.error(error instanceof Error ? error.message : "删除失败");
        }
    };

    const columns: ColumnsType<AdminPortraitLibraryItem> = [
        {
            title: "图片",
            width: 76,
            render: (_, item) =>
                item.status === "ready" ? (
                    <img className="h-14 w-[42px] rounded-[var(--radius-sm)] bg-[var(--library-cover-surface)] object-cover" src={portraitLibraryFileUrl(item)} alt={item.name} loading="lazy" />
                ) : (
                    <span className="grid h-14 w-[42px] place-items-center rounded-[var(--radius-sm)] bg-[var(--library-cover-surface)] text-[var(--fs-label)] text-[var(--text-tertiary)]">—</span>
                ),
        },
        {
            title: "模特",
            render: (_, item) => (
                <div className="min-w-0">
                    <div className="truncate font-medium">
                        {item.code ? <span className="mr-2 font-mono text-xs text-[var(--text-tertiary)]">{item.code}</span> : null}
                        {item.name}
                    </div>
                    <div className="mt-1 truncate text-xs text-[var(--text-secondary)]">
                        {item.age} · {item.gender} · {sourceName.get(item.sourceKey) || item.sourceKey}
                    </div>
                </div>
            ),
        },
        { title: "取景", dataIndex: "shot", width: 80, align: "center" },
        {
            title: "档案",
            width: 96,
            align: "center",
            // 只有「已反推」的条目才能衍生变体，列表里必须能一眼看出哪些已具备条件。
            render: (_, item) =>
                item.description ? (
                    <AdminStatusBadge label="已反推" tone="success" title={item.description.slice(0, 200)} />
                ) : (
                    <AdminStatusBadge label="未反推" tone="warning" title="尚未生成身份描述，不能衍生变体" />
                ),
        },
        {
            title: "同步",
            width: 110,
            align: "center",
            render: (_, item) => <AdminStatusBadge label={statusLabels[item.status]?.label || item.status} tone={statusLabels[item.status]?.tone} title={item.error || undefined} />,
        },
        { title: "启用", width: 80, align: "center", render: (_, item) => <AdminSwitch size="sm" checked={item.enabled} aria-label={`启用 ${item.name}`} onChange={(checked) => void toggleEnabled(item, checked)} /> },
        {
            title: "操作",
            width: 210,
            align: "center",
            render: (_, item) => (
                <AdminRowActions
                    primary={{ label: "加工", icon: <Sparkles className="size-3.5" />, onClick: () => setStudioItem(item) }}
                    actions={[
                        {
                            key: "edit",
                            label: "编辑",
                            icon: <Pencil className="size-3.5" />,
                            onClick: () => setEditing(item),
                        },
                        {
                            key: "delete",
                            label: "删除",
                            icon: <Trash2 className="size-3.5" />,
                            danger: true,
                            confirm: { title: `删除「${item.name}（${item.shot}）」？`, description: "本站保存的图片一并删除，用户画布里已插入的副本不受影响。", okText: "确认删除" },
                            onClick: () => remove(item),
                        },
                    ]}
                />
            ),
        },
    ];

    const readyPercent = stats?.total ? Math.round((stats.ready / stats.total) * 100) : 0;
    return (
        <AdminPageFrame
            title="模特库"
            description="画布「模特库」的数据来源。代码仓库不带任何模特图片：站长导入模特元数据后，把图片同步到本站数据目录。"
            actions={
                <div className="flex flex-wrap gap-2">
                    <Button icon={<RefreshCw className="size-4" />} loading={query.isFetching && !sync?.running} onClick={reload}>
                        刷新
                    </Button>
                    <Button icon={<Plus className="size-4" />} onClick={() => setCreateOpen(true)}>
                        新增模特
                    </Button>
                    <Button type="primary" icon={<FileJson className="size-4" />} onClick={() => setImportOpen(true)}>
                        导入数据
                    </Button>
                </div>
            }
        >
            <section className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                <AdminStatTile label="模特图总数" value={stats?.total ?? "—"} detail={stats?.disabled ? `${stats.disabled} 张已停用` : undefined} />
                <AdminStatTile label="已同步" value={stats?.ready ?? "—"} detail={stats?.total ? `${readyPercent}%` : undefined} />
                <AdminStatTile label="待同步" value={stats?.pending ?? "—"} />
                <AdminStatTile label="同步失败" value={stats?.failed ?? "—"} />
            </section>

            <section className="rounded-[var(--card-radius)] bg-[var(--library-surface)] p-4">
                <div className="flex flex-wrap items-center gap-3">
                    <div className="min-w-0 flex-1">
                        <div className="text-sm font-medium">图片同步</div>
                        <p className="mt-1 text-xs text-[var(--text-secondary)]">服务器按导入时填写的来源地址下载缩略图和原图，保存到数据目录 portrait-library/。每批 {SYNC_BATCH} 条，可随时停止，下次继续。</p>
                    </div>
                    {sync?.running ? (
                        <Button icon={<Square className="size-3.5" />} onClick={() => syncAbortRef.current?.abort()}>
                            停止
                        </Button>
                    ) : (
                        <>
                            {stats?.failed ? (
                                <Button icon={<RotateCcw className="size-4" />} onClick={() => void runSync(true)}>
                                    重试失败（{stats.failed}）
                                </Button>
                            ) : null}
                            <Button type="primary" icon={<CloudDownload className="size-4" />} disabled={!stats?.pending} onClick={() => void runSync(false)}>
                                同步图片{stats?.pending ? `（${stats.pending}）` : ""}
                            </Button>
                        </>
                    )}
                </div>
                {stats?.total ? (
                    <div className="mt-3">
                        <Progress percent={readyPercent} status={sync?.running ? "active" : undefined} format={() => `${stats.ready}/${stats.total}`} />
                    </div>
                ) : null}
                {sync ? (
                    <p className="mt-2 text-xs text-[var(--text-secondary)]">
                        {sync.running ? "同步中" : "上次同步"}：成功 {sync.succeeded}，失败 {sync.failed}
                        {sync.lastError ? ` · 最近错误：${sync.lastError}` : ""}
                    </p>
                ) : null}
            </section>

            {ages.length ? <PortraitLibraryAges ages={ages} sourceName={sourceName} onBulk={runBulk} /> : null}

            <AdminDataTable<AdminPortraitLibraryItem>
                toolbar={
                    <AdminSearchInput
                        allowClear
                        className="app-list-search"
                        prefix={<Search className="size-4 text-foreground/40" />}
                        value={keyword}
                        placeholder="搜索名称、年龄段或编号"
                        aria-label="搜索模特"
                        onValueChange={(value) => {
                            setKeyword(value);
                            setPage(1);
                        }}
                    />
                }
                toolbarActive={filtered}
                toolbarFilters={
                    <>
                        <Select
                            ariaLabel="来源"
                            className="w-52"
                            value={source}
                            options={[{ value: "", label: "全部来源" }, ...sources.map((item) => ({ value: item.key, label: item.name }))]}
                            onChange={(value: string) => {
                                setSource(value);
                                setPage(1);
                            }}
                        />
                        <Select
                            ariaLabel="年龄段"
                            className="w-44"
                            value={age}
                            options={[{ value: "", label: "全部年龄段" }, ...Array.from(new Set(ages.map((item) => item.age))).map((name) => ({ value: name, label: name }))]}
                            onChange={(value: string) => {
                                setAge(value);
                                setPage(1);
                            }}
                        />
                        <Select
                            ariaLabel="同步状态"
                            className="w-32"
                            value={status}
                            options={[
                                { value: "", label: "全部状态" },
                                { value: "ready", label: "已同步" },
                                { value: "pending", label: "待同步" },
                                { value: "failed", label: "同步失败" },
                            ]}
                            onChange={(value: string) => {
                                setStatus(value);
                                setPage(1);
                            }}
                        />
                    </>
                }
                onReset={() => {
                    setKeyword("");
                    setSource("");
                    setAge("");
                    setStatus("");
                    setPage(1);
                }}
                empty={<AdminTableEmpty filtered={filtered} title={filtered ? "没有匹配的模特" : "还没有导入模特"} description={filtered ? "调整筛选条件后重试。" : "点击右上角「导入数据」，上传影策通用模特包（format: yingce-portrait-library）。"} />}
                footer={
                    <PaginationBar
                        alwaysShow
                        current={page}
                        pageSize={pageSize}
                        total={data?.total || 0}
                        onChange={(next, size) => {
                            setPage(size !== pageSize ? 1 : next);
                            setPageSize(size);
                        }}
                    />
                }
                table={{ rowKey: "id", dataSource: data?.items || [], columns, loading: query.isLoading, pagination: false, size: "small", scroll: { x: 860 } }}
            />

            <PortraitLibraryImportModal
                open={importOpen}
                onClose={() => setImportOpen(false)}
                onImported={() => {
                    setImportOpen(false);
                    reload();
                }}
            />
            <PortraitLibraryItemModal
                open={createOpen}
                ages={ages}
                onClose={() => setCreateOpen(false)}
                onSaved={() => {
                    setCreateOpen(false);
                    reload();
                }}
            />
            <PortraitLibraryItemModal
                open={Boolean(editing)}
                item={editing || undefined}
                ages={ages}
                onClose={() => setEditing(null)}
                onSaved={() => {
                    setEditing(null);
                    reload();
                }}
            />
            <PortraitLibraryStudio item={studioItem} open={Boolean(studioItem)} onClose={() => setStudioItem(null)} onCommitted={reload} />
        </AdminPageFrame>
    );
}

function PortraitLibraryImportModal({ open, onClose, onImported }: { open: boolean; onClose: () => void; onImported: () => void }) {
    const { message } = App.useApp();
    const inputRef = useRef<HTMLInputElement>(null);
    const [file, setFile] = useState<File | null>(null);
    const [preview, setPreview] = useState<PortraitLibraryPackPreview | null>(null);
    const [selected, setSelected] = useState<Set<string>>(new Set());
    const [baseUrl, setBaseUrl] = useState("");
    const [error, setError] = useState("");
    const [importing, setImporting] = useState(false);

    const reset = () => {
        setFile(null);
        setPreview(null);
        setSelected(new Set());
        setBaseUrl("");
        setError("");
        if (inputRef.current) inputRef.current.value = "";
    };

    const choose = async (next: File | undefined) => {
        setError("");
        setPreview(null);
        setFile(next || null);
        if (!next) return;
        try {
            const parsed = previewPortraitLibraryPack(await next.text());
            setPreview(parsed);
            setSelected(new Set(parsed.ages.map((item) => item.name)));
            setBaseUrl(parsed.baseUrl || "");
        } catch (cause) {
            setError(cause instanceof Error ? cause.message : "文件无法解析");
        }
    };

    const submit = async () => {
        if (!file || !preview || !selected.size) return;
        setImporting(true);
        try {
            const result = await importPortraitLibrary({ file, baseUrl, ages: Array.from(selected) });
            message.success(`导入完成：新增 ${result.created}，更新 ${result.updated}${result.skipped ? `，跳过 ${result.skipped}` : ""}。接下来点击「同步图片」。`);
            if (result.invalid?.length) message.warning(result.invalid.join("；"));
            reset();
            onImported();
        } catch (cause) {
            message.error(cause instanceof Error ? cause.message : "导入失败");
        } finally {
            setImporting(false);
        }
    };

    const selectedCount = preview?.ages.filter((item) => selected.has(item.name)).reduce((sum, item) => sum + item.count, 0) || 0;
    const close = () => {
        if (importing) return;
        reset();
        onClose();
    };
    return (
        <AdminModal
            title="导入模特数据"
            open={open}
            centered
            width="min(640px, calc(100vw - 32px))"
            keyboard={!importing}
            mask={{ closable: !importing }}
            styles={{ body: { maxHeight: "calc(100dvh - 220px)", overflowY: "auto" } }}
            cancelText="取消"
            cancelButtonProps={{ disabled: importing }}
            okText={selectedCount ? `导入 ${selectedCount} 条` : "导入"}
            okButtonProps={{ disabled: !preview || !selected.size || !baseUrl.trim() }}
            confirmLoading={importing}
            onOk={() => void submit()}
            onCancel={close}
        >
            <div className="space-y-4">
                <Callout title="导入影策通用模特包">
                    <ol className="list-decimal space-y-1 pl-4">
                        <li>选择 format 为 yingce-portrait-library 的 JSON 文件（只有元数据，不含图片）。</li>
                        <li>勾选要导入的年龄段。0–3 岁与 3–10 岁是童模的主要档位。</li>
                        <li>导入后回到列表点「同步图片」，服务器把图片下载到本站数据目录。</li>
                    </ol>
                </Callout>

                <div>
                    <input ref={inputRef} type="file" accept="application/json,.json" className="hidden" onChange={(event) => void choose(event.target.files?.[0])} />
                    <Button icon={<Upload className="size-4" />} onClick={() => inputRef.current?.click()}>
                        {file ? "重新选择文件" : "选择 JSON 文件"}
                    </Button>
                    {file ? <span className="ml-3 text-sm text-[var(--text-secondary)]">{file.name}</span> : null}
                    {error ? (
                        <Callout tone="error" className="mt-2">
                            {error}
                        </Callout>
                    ) : null}
                </div>

                {preview ? (
                    <>
                        <div>
                            <div className="text-sm font-medium">{preview.sourceName}</div>
                            <div className="mt-1 text-xs text-[var(--text-secondary)]">共 {preview.total} 条，按年龄段选择：</div>
                            <div className="mt-2 space-y-2">
                                {preview.ages.map((item) => (
                                    <div key={item.name} className="flex items-center gap-2">
                                        <AdminCheckbox
                                            checked={selected.has(item.name)}
                                            onChange={(event) =>
                                                setSelected((current) => {
                                                    const next = new Set(current);
                                                    if (event.target.checked) next.add(item.name);
                                                    else next.delete(item.name);
                                                    return next;
                                                })
                                            }
                                        >
                                            {item.name}（{item.count}）
                                        </AdminCheckbox>
                                    </div>
                                ))}
                            </div>
                        </div>
                        <div>
                            <div className="mb-1 text-sm font-medium">图片来源地址</div>
                            <Input value={baseUrl} placeholder="https://example.com/portrait-library/" onChange={(event) => setBaseUrl(event.target.value)} />
                            <p className="mt-1 text-xs text-[var(--text-secondary)]">JSON 里的相对路径会拼在这个地址后面下载。建议把模特图放到本站对象存储或已备案的静态站，再填那个地址。</p>
                        </div>
                    </>
                ) : null}
            </div>
        </AdminModal>
    );
}

type ItemFormValues = { name: string; age: string; gender: string; shot: string; code: string };

function PortraitLibraryItemModal({ open, item, ages, onClose, onSaved }: { open: boolean; item?: AdminPortraitLibraryItem; ages: AdminPortraitLibraryAge[]; onClose: () => void; onSaved: () => void }) {
    const { message } = App.useApp();
    const [form] = Form.useForm<ItemFormValues>();
    const inputRef = useRef<HTMLInputElement>(null);
    const [file, setFile] = useState<File | null>(null);
    const [saving, setSaving] = useState(false);
    const ageOptions = Array.from(new Set([...ages.map((entry) => entry.age), ...PORTRAIT_LIBRARY_AGES])).map((value) => ({ value }));

    const save = async () => {
        const values = await form.validateFields();
        if (!item && !file) {
            message.warning("请选择模特图片");
            return;
        }
        setSaving(true);
        try {
            if (item) await updatePortraitLibraryItem(item.id, values);
            else if (file) await createPortraitLibraryItem({ ...values, file });
            message.success(item ? "模特已更新" : "模特已新增");
            setFile(null);
            onSaved();
        } catch (cause) {
            message.error(cause instanceof Error ? cause.message : "保存失败");
        } finally {
            setSaving(false);
        }
    };

    return (
        <AdminModal
            title={item ? "编辑模特" : "新增模特"}
            open={open}
            okText="保存"
            cancelText="取消"
            confirmLoading={saving}
            onOk={() => void save()}
            onCancel={() => {
                if (saving) return;
                setFile(null);
                onClose();
            }}
            afterOpenChange={(visible) => {
                if (visible) form.setFieldsValue({ name: item?.name || "", age: item?.age || "0-3岁", gender: item?.gender || "女童", shot: item?.shot || "全身", code: item?.code || "" });
            }}
        >
            <Form form={form} layout="vertical" requiredMark={false}>
                {item ? null : (
                    <Form.Item label="模特图片" extra="JPEG / PNG / WebP，20 MB 以内，建议统一棚拍背景全身或半身图；缩略图自动生成。">
                        <input ref={inputRef} type="file" accept="image/png,image/jpeg,image/webp" className="hidden" onChange={(event) => setFile(event.target.files?.[0] || null)} />
                        <Button icon={<Upload className="size-4" />} onClick={() => inputRef.current?.click()}>
                            {file ? file.name : "选择图片"}
                        </Button>
                    </Form.Item>
                )}
                <Form.Item name="name" label="名称" rules={[{ required: true, whitespace: true, message: "请填写名称" }]}>
                    <Input maxLength={160} placeholder="例如：微笑女童-01" />
                </Form.Item>
                <div className="grid gap-3 sm:grid-cols-2">
                    <Form.Item name="age" label="年龄段" rules={[{ required: true, whitespace: true, message: "请填写年龄段" }]}>
                        <AutoComplete options={ageOptions} placeholder="例如：0-3岁" />
                    </Form.Item>
                    <Form.Item name="gender" label="性别" rules={[{ required: true, whitespace: true, message: "请填写性别" }]}>
                        <AutoComplete options={[{ value: "女童" }, { value: "男童" }, { value: "女" }, { value: "男" }]} placeholder="例如：女童" />
                    </Form.Item>
                    <Form.Item name="shot" label="取景">
                        <Select options={PORTRAIT_LIBRARY_SHOTS.map((value) => ({ value, label: value }))} />
                    </Form.Item>
                    <Form.Item name="code" label="编号" extra={item ? undefined : "编号相同的多张图合并为同一模特的不同取景。"}>
                        <Input maxLength={40} placeholder="可选，例如 M001" />
                    </Form.Item>
                </div>
            </Form>
        </AdminModal>
    );
}
