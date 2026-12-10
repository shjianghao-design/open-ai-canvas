import { App, Button, Input } from "antd";
import { keepPreviousData, useInfiniteQuery } from "@tanstack/react-query";
import { Check, ImageOff, Maximize2, Search, UserRound, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { type InsertAssetPayload } from "@/components/canvas/asset-picker-modal";
import { WorkspaceErrorState, WorkspaceNoResultsState, WorkspaceState } from "@/components/layout/workspace-state";
import { SegmentedControl } from "@/components/ui/base/segmented-control";
import { AppModal } from "@/components/ui/product/app-modal";
import { useDebouncedValue } from "@/hooks/use-debounced-value";
import {
    copyPortraitLibraryItems,
    listPortraitLibrary,
    PORTRAIT_LIBRARY_MAX_USE,
    portraitLibraryFileUrl,
    type PortraitLibraryFacet,
    type PortraitLibraryItem,
    type PortraitLibraryPortrait,
} from "@/services/api/portrait-library";
import { resourceFileUrl, resourceStorageKey } from "@/services/api/resources";
import { useUserStore } from "@/stores/use-user-store";

import "./canvas-portrait-library-modal.css";

const PAGE_SIZE = 24;
const ALL = "";
const SKELETON_CARDS = 12;

type Picked = { item: PortraitLibraryItem; portrait: PortraitLibraryPortrait };

/**
 * 模特库：浏览站点导入的模特（人像）参考图，多选后复制成当前用户的资源并插入画布。
 * 图片来自本站数据目录，弹窗不访问任何第三方站点，也不展示素材来源。
 */
export function CanvasPortraitLibraryModal({ open, onClose, onInsert }: { open: boolean; onClose: () => void; onInsert: (payloads: InsertAssetPayload[]) => Promise<unknown> }) {
    const { message } = App.useApp();
    const isAdmin = useUserStore((state) => state.user?.role === "admin");
    const userId = useUserStore((state) => state.user?.id);
    const [keyword, setKeyword] = useState("");
    const [age, setAge] = useState(ALL);
    const [gender, setGender] = useState(ALL);
    const [shot, setShot] = useState(ALL);
    const [picked, setPicked] = useState<Map<string, Picked>>(() => new Map());
    const [shownShots, setShownShots] = useState<Record<string, string>>({});
    const [preview, setPreview] = useState<Picked | null>(null);
    const [inserting, setInserting] = useState(false);
    const debouncedKeyword = useDebouncedValue(keyword.trim(), 250);
    const bodyRef = useRef<HTMLDivElement>(null);
    const sentinelRef = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (open) return;
        setPicked(new Map());
        setPreview(null);
    }, [open]);

    const query = useInfiniteQuery({
        queryKey: ["portrait-library", userId, debouncedKeyword, age, gender, shot],
        initialPageParam: 1,
        queryFn: ({ pageParam, signal }) =>
            listPortraitLibrary({ keyword: debouncedKeyword || undefined, age: age || undefined, gender: gender || undefined, shot: shot || undefined, page: pageParam, pageSize: PAGE_SIZE }, signal),
        getNextPageParam: (last) => (last.page * last.pageSize < last.total ? last.page + 1 : undefined),
        // 切换筛选时保留上一屏内容与侧栏计数，避免整块闪成空白。
        placeholderData: keepPreviousData,
        enabled: open,
    });
    const firstPage = query.data?.pages[0];
    const portraits = useMemo(() => query.data?.pages.flatMap((page) => page.portraits) || [], [query.data]);
    const facets = firstPage?.facets;
    const ageTotal = facets?.ages.reduce((sum, item) => sum + item.count, 0) || 0;
    const filtered = Boolean(debouncedKeyword || age || gender || shot);
    const libraryEmpty = Boolean(firstPage) && !query.isPlaceholderData && ageTotal === 0;

    useEffect(() => {
        bodyRef.current?.scrollTo({ top: 0 });
    }, [debouncedKeyword, age, gender, shot]);

    useEffect(() => {
        const sentinel = sentinelRef.current;
        if (!sentinel || !query.hasNextPage) return;
        const observer = new IntersectionObserver(
            (entries) => {
                if (entries.some((entry) => entry.isIntersecting) && !query.isFetchingNextPage) void query.fetchNextPage();
            },
            { root: bodyRef.current, rootMargin: "480px" },
        );
        observer.observe(sentinel);
        return () => observer.disconnect();
    }, [query.hasNextPage, query.isFetchingNextPage, query.fetchNextPage, portraits.length]);

    const resetFilters = () => {
        setKeyword("");
        setAge(ALL);
        setGender(ALL);
        setShot(ALL);
    };

    const shownItem = (portrait: PortraitLibraryPortrait) => {
        const preferred = shownShots[portrait.key] || shot;
        return portrait.items.find((item) => item.shot === preferred) || portrait.items[0];
    };

    const showShot = (portrait: PortraitLibraryPortrait, item: PortraitLibraryItem) => setShownShots((current) => ({ ...current, [portrait.key]: item.shot }));

    const toggle = (portrait: PortraitLibraryPortrait, item: PortraitLibraryItem) => {
        setPicked((current) => {
            const next = new Map(current);
            if (next.has(item.id)) next.delete(item.id);
            else if (next.size >= PORTRAIT_LIBRARY_MAX_USE) {
                message.warning(`一次最多选择 ${PORTRAIT_LIBRARY_MAX_USE} 张模特图`);
                return current;
            } else next.set(item.id, { item, portrait });
            return next;
        });
    };

    const insert = async () => {
        const selection = Array.from(picked.values());
        if (!selection.length) return;
        setInserting(true);
        let payloads: InsertAssetPayload[];
        try {
            // 先由后端把原图复制成当前用户的资源，画布节点和生成任务只引用自己的资源。
            const copies = await copyPortraitLibraryItems(selection.map(({ item }) => item.id));
            payloads = copies.map((copy) => ({
                kind: "image",
                dataUrl: resourceFileUrl(copy.resource.id),
                storageKey: resourceStorageKey(copy.resource.id),
                width: copy.resource.width,
                height: copy.resource.height,
                bytes: copy.resource.size,
                mimeType: copy.resource.mimeType,
                title: `模特参考·${copy.name}·${copy.age}${copy.gender ? `·${copy.gender}` : ""}`,
            }));
        } catch (error) {
            message.error(error instanceof Error ? error.message : "模特图复制失败");
            setInserting(false);
            return;
        }
        try {
            await onInsert(payloads);
            setPicked(new Map());
            onClose();
        } catch {
            // onInsert 已经提示了插入失败的原因，保留选择方便重试。
        } finally {
            setInserting(false);
        }
    };

    const shotOptions = [{ value: ALL, label: "全部取景" }, ...(facets?.shots || []).map((item) => ({ value: item.name, label: item.name }))];
    const scopeLabel = [age || "全部年龄段", gender].filter(Boolean).join(" · ");
    const selection = Array.from(picked.values());

    let content;
    if (query.isError && !portraits.length) {
        content = <WorkspaceErrorState compact title="模特库读取失败" description={query.error instanceof Error ? query.error.message : undefined} onRetry={() => void query.refetch()} />;
    } else if (query.isPending) {
        content = (
            <div className="portrait-grid" aria-busy="true" aria-label="正在读取模特库">
                {Array.from({ length: SKELETON_CARDS }, (_, index) => (
                    <PortraitCardSkeleton key={index} />
                ))}
            </div>
        );
    } else if (libraryEmpty) {
        content = (
            <WorkspaceState
                compact
                title="模特库还没有内容"
                description={isAdmin ? "在后台「模特库」导入模特数据并同步图片后，就能在这里选用。" : "站点管理员添加模特后即可在这里选用。"}
                action={
                    isAdmin ? (
                        <Button type="primary" href="/admin/portrait-library" target="_blank" rel="noopener">
                            前往后台管理
                        </Button>
                    ) : undefined
                }
            />
        );
    } else if (!portraits.length) {
        content = <WorkspaceNoResultsState compact query={debouncedKeyword} onClear={filtered ? resetFilters : undefined} />;
    } else {
        content = (
            <>
                <div className="portrait-grid" data-refreshing={query.isPlaceholderData || undefined}>
                    {portraits.map((portrait) => {
                        const item = shownItem(portrait);
                        return <PortraitCard key={portrait.key} portrait={portrait} item={item} picked={picked} onToggle={toggle} onShowShot={showShot} onPreview={(next) => setPreview({ portrait, item: next })} />;
                    })}
                    {query.isFetchingNextPage ? Array.from({ length: 6 }, (_, index) => <PortraitCardSkeleton key={`more-${index}`} />) : null}
                </div>
                <div ref={sentinelRef} className="portrait-grid-end">
                    {!query.hasNextPage && portraits.length > PAGE_SIZE ? `已显示全部 ${firstPage?.total || 0} 个模特` : null}
                </div>
            </>
        );
    }

    return (
        <>
            <AppModal open={open} title={null} footer={null} centered width="min(1240px, calc(100vw - 32px))" onCancel={() => (inserting ? undefined : onClose())} rootClassName="portrait-library-modal" flush>
                <div className="portrait-library" data-canvas-no-zoom>
                    <header className="portrait-header">
                        <span className="portrait-header-icon" aria-hidden>
                            <UserRound className="size-[18px]" />
                        </span>
                        <div className="min-w-0">
                            <h2 className="portrait-header-title">模特库</h2>
                            <p className="portrait-header-subtitle">挑选模特参考图插入画布，连到生图节点后按这个人物形象生成</p>
                        </div>
                        {libraryEmpty ? null : (
                            <Input
                                allowClear
                                className="portrait-header-search"
                                prefix={<Search className="size-4 text-[var(--text-tertiary)]" />}
                                value={keyword}
                                placeholder="搜索模特名称、年龄段或编号"
                                aria-label="搜索模特"
                                onChange={(event) => setKeyword(event.target.value)}
                            />
                        )}
                    </header>

                    <div className="portrait-layout" data-empty={libraryEmpty || undefined}>
                        {libraryEmpty ? null : (
                            <nav className="portrait-side" aria-label="模特筛选">
                                <PortraitSideGroup
                                    label="年龄段"
                                    allLabel="全部年龄段"
                                    allCount={ageTotal}
                                    facets={facets?.ages}
                                    value={age}
                                    onChange={(next) => {
                                        setAge(next);
                                        setGender(ALL);
                                    }}
                                />
                                <PortraitSideGroup label="性别" allLabel="全部性别" facets={facets?.genders} value={gender} onChange={setGender} />
                            </nav>
                        )}

                        <section className="portrait-main">
                            {libraryEmpty ? null : (
                                <div className="portrait-toolbar">
                                    <div className="portrait-toolbar-scope">
                                        <span className="truncate">{scopeLabel}</span>
                                        {firstPage ? <span className="portrait-toolbar-count">{firstPage.total} 个模特</span> : null}
                                        {filtered ? (
                                            <button type="button" className="portrait-toolbar-reset" onClick={resetFilters}>
                                                清除筛选
                                            </button>
                                        ) : null}
                                    </div>
                                    {facets?.shots.length ? <SegmentedControl size="sm" ariaLabel="取景" value={shot} options={shotOptions} onChange={setShot} className="portrait-toolbar-shots" /> : null}
                                </div>
                            )}
                            <div ref={bodyRef} className="portrait-body" data-canvas-wheel-scroll>
                                {content}
                            </div>
                        </section>
                    </div>

                    <footer className="portrait-dock">
                        <div className="portrait-dock-tray" aria-label="已选模特">
                            {selection.length ? (
                                selection.map(({ item, portrait }) => (
                                    <button key={item.id} type="button" className="portrait-dock-item" title={`移除 ${portrait.name}（${item.shot}）`} aria-label={`移除 ${portrait.name} ${item.shot}`} onClick={() => toggle(portrait, item)}>
                                        <PortraitImage src={portraitLibraryFileUrl(item)} alt="" />
                                        <span className="portrait-dock-remove">
                                            <X className="size-3" strokeWidth={2.5} />
                                        </span>
                                    </button>
                                ))
                            ) : (
                                <span className="portrait-dock-hint">点击卡片选择模特，可以切换取景多选，一次最多 {PORTRAIT_LIBRARY_MAX_USE} 张</span>
                            )}
                        </div>
                        <span className="portrait-dock-count">
                            已选 <strong>{selection.length}</strong> / {PORTRAIT_LIBRARY_MAX_USE}
                        </span>
                        {selection.length ? (
                            <Button type="text" disabled={inserting} onClick={() => setPicked(new Map())}>
                                清空
                            </Button>
                        ) : null}
                        <Button type="primary" loading={inserting} disabled={!selection.length} onClick={() => void insert()}>
                            插入画布
                        </Button>
                    </footer>
                </div>
            </AppModal>

            <AppModal open={Boolean(preview)} title={null} footer={null} centered width="min(960px, calc(100vw - 32px))" onCancel={() => setPreview(null)} rootClassName="portrait-library-modal" flush>
                {preview ? (
                    <div className="portrait-preview" data-canvas-no-zoom>
                        <div className="portrait-preview-stage">
                            <PortraitImage key={preview.item.id} src={portraitLibraryFileUrl(preview.item, "image")} alt={`${preview.portrait.name}（${preview.item.shot}）`} placeholder={portraitLibraryFileUrl(preview.item)} />
                        </div>
                        <aside className="portrait-preview-panel">
                            <div>
                                {preview.portrait.code ? <span className="portrait-preview-code">{preview.portrait.code}</span> : null}
                                <h3 className="portrait-preview-title">{preview.portrait.name}</h3>
                                <p className="portrait-preview-meta">
                                    {[preview.portrait.age, preview.portrait.gender].filter(Boolean).join(" · ")}
                                </p>
                            </div>
                            {preview.portrait.items.length > 1 ? (
                                <div>
                                    <div className="portrait-preview-label">取景</div>
                                    <div className="portrait-preview-shots">
                                        {preview.portrait.items.map((option) => (
                                            <button
                                                key={option.id}
                                                type="button"
                                                className="portrait-preview-shot"
                                                aria-pressed={option.id === preview.item.id}
                                                data-picked={picked.has(option.id) || undefined}
                                                onClick={() => setPreview({ portrait: preview.portrait, item: option })}
                                            >
                                                <PortraitImage src={portraitLibraryFileUrl(option)} alt="" />
                                                <span>{option.shot}</span>
                                            </button>
                                        ))}
                                    </div>
                                </div>
                            ) : null}
                            <div className="portrait-preview-actions">
                                <Button block type={picked.has(preview.item.id) ? "default" : "primary"} icon={picked.has(preview.item.id) ? undefined : <Check className="size-4" />} onClick={() => toggle(preview.portrait, preview.item)}>
                                    {picked.has(preview.item.id) ? "取消选择" : `选择${preview.item.shot}`}
                                </Button>
                                <Button block type="text" onClick={() => setPreview(null)}>
                                    返回列表
                                </Button>
                            </div>
                        </aside>
                    </div>
                ) : null}
            </AppModal>
        </>
    );
}

function PortraitSideGroup({ label, allLabel, allCount, facets, value, onChange }: { label: string; allLabel: string; allCount?: number; facets?: PortraitLibraryFacet[]; value: string; onChange: (value: string) => void }) {
    if (!facets?.length) return null;
    return (
        <div className="portrait-side-group" role="group" aria-label={label}>
            <div className="portrait-side-label">{label}</div>
            <button type="button" className="portrait-side-item" aria-pressed={value === ALL} onClick={() => onChange(ALL)}>
                <span className="truncate">{allLabel}</span>
                {allCount !== undefined ? <span className="portrait-side-count">{allCount}</span> : null}
            </button>
            {facets.map((facet) => (
                <button key={facet.name} type="button" className="portrait-side-item" aria-pressed={value === facet.name} title={facet.name} onClick={() => onChange(facet.name)}>
                    <span className="truncate">{facet.name}</span>
                    <span className="portrait-side-count">{facet.count}</span>
                </button>
            ))}
        </div>
    );
}

function PortraitCard({
    portrait,
    item,
    picked,
    onToggle,
    onShowShot,
    onPreview,
}: {
    portrait: PortraitLibraryPortrait;
    item: PortraitLibraryItem;
    picked: Map<string, Picked>;
    onToggle: (portrait: PortraitLibraryPortrait, item: PortraitLibraryItem) => void;
    onShowShot: (portrait: PortraitLibraryPortrait, item: PortraitLibraryItem) => void;
    onPreview: (item: PortraitLibraryItem) => void;
}) {
    const selected = picked.has(item.id);
    const pickedShots = portrait.items.filter((option) => picked.has(option.id)).length;
    return (
        <article className="portrait-card" data-selected={selected || undefined}>
            <div className="portrait-card-media">
                <button type="button" className="portrait-card-hit" aria-pressed={selected} aria-label={`${selected ? "取消选择" : "选择"} ${portrait.name} ${item.shot}`} onClick={() => onToggle(portrait, item)}>
                    <PortraitImage src={portraitLibraryFileUrl(item)} alt={`${portrait.name}（${item.shot}）`} />
                </button>
                {portrait.code ? <span className="portrait-card-code">{portrait.code}</span> : null}
                <span className="portrait-card-check" aria-hidden>
                    <Check className="size-3.5" strokeWidth={3} />
                </span>
                <button type="button" className="portrait-card-zoom" aria-label={`查看 ${portrait.name} 大图`} title="查看大图" onClick={() => onPreview(item)}>
                    <Maximize2 className="size-3.5" />
                </button>
            </div>
            <div className="portrait-card-info">
                <div className="portrait-card-name" title={portrait.name}>
                    {portrait.name}
                </div>
                <div className="portrait-card-meta">
                    <span className="truncate">{[portrait.age, portrait.gender].filter(Boolean).join(" · ")}</span>
                    <span className="portrait-card-shot">
                        {item.shot}
                        {pickedShots > 1 ? ` · 已选 ${pickedShots}` : ""}
                    </span>
                </div>
            </div>
            {portrait.items.length > 1 ? (
                <div className="portrait-card-shots" role="group" aria-label={`${portrait.name} 取景`}>
                    {portrait.items.map((option) => (
                        <button
                            key={option.id}
                            type="button"
                            className="portrait-card-shot-thumb"
                            aria-pressed={option.id === item.id}
                            aria-label={option.shot}
                            title={option.shot}
                            data-picked={picked.has(option.id) || undefined}
                            onClick={() => onShowShot(portrait, option)}
                        >
                            <PortraitImage src={portraitLibraryFileUrl(option)} alt="" />
                        </button>
                    ))}
                </div>
            ) : null}
        </article>
    );
}

function PortraitCardSkeleton() {
    return (
        <div className="portrait-card is-skeleton" aria-hidden>
            <div className="portrait-card-media">
                <span className="portrait-image" data-state="loading" />
            </div>
            <div className="portrait-card-info">
                <span className="portrait-skeleton-line" style={{ width: "72%" }} />
                <span className="portrait-skeleton-line is-sm" style={{ width: "46%" }} />
            </div>
        </div>
    );
}

/**
 * 带加载态的模特图：未加载时显示扫光骨架，加载完成后淡入；失败显示占位图标。
 * src 变化时整体重建，避免旧图的加载结果套到新图上。
 */
function PortraitImage(props: { src: string; alt: string; placeholder?: string }) {
    return <PortraitImageInner key={props.src} {...props} />;
}

function PortraitImageInner({ src, alt, placeholder }: { src: string; alt: string; placeholder?: string }) {
    const [state, setState] = useState<"loading" | "loaded" | "error">("loading");
    // 浏览器缓存命中时 load 事件可能早于 React 绑定，挂载时直接检查 complete。
    const imageRef = useCallback((image: HTMLImageElement | null) => {
        if (image?.complete && image.naturalWidth > 0) setState("loaded");
    }, []);
    return (
        <span className="portrait-image" data-state={state}>
            {/* 大图加载期间先铺一层已缓存的缩略图，原图加载完成后在其上淡入。 */}
            {placeholder ? <img className="portrait-image-placeholder" src={placeholder} alt="" draggable={false} /> : null}
            {state === "error" ? (
                <span className="portrait-image-fallback">
                    <ImageOff className="size-5" />
                </span>
            ) : (
                <img ref={imageRef} src={src} alt={alt} loading="lazy" decoding="async" draggable={false} onLoad={() => setState("loaded")} onError={() => setState("error")} />
            )}
        </span>
    );
}