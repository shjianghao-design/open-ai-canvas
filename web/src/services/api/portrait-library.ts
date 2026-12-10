import { apiBaseURL, compactApiParams, http } from "./request";
import type { RemoteResource } from "./resources";

/** 一次插入画布的模特图上限，与后端 portraitlibrary.MaxUseItems 一致。 */
export const PORTRAIT_LIBRARY_MAX_USE = 16;
/** 年龄段筛选项固定顺序，与后端 ageOrder 一致。 */
export const PORTRAIT_LIBRARY_AGES = ["0-1岁", "0-3岁", "3-10岁", "10-16岁", "成人"] as const;
/** 取景筛选项固定顺序，与后端 shotOrder 一致。 */
export const PORTRAIT_LIBRARY_SHOTS = ["全身", "半身", "坐姿", "特写", "侧面", "背面", "爬行", "扶站学步", "趴卧", "亲子抱抱"] as const;
/** 影策通用模特包格式标识。 */
export const PORTRAIT_LIBRARY_PACK_FORMAT = "yingce-portrait-library";

export type PortraitLibraryFacet = { name: string; count: number };

export type PortraitLibraryItem = { id: string; shot: string; width: number; height: number; version: number };

export type PortraitLibraryPortrait = {
    key: string;
    code: string;
    name: string;
    age: string;
    gender: string;
    sourceKey: string;
    items: PortraitLibraryItem[];
};

export type PortraitLibraryCatalog = {
    portraits: PortraitLibraryPortrait[];
    total: number;
    page: number;
    pageSize: number;
    facets: { ages: PortraitLibraryFacet[]; genders: PortraitLibraryFacet[]; shots: PortraitLibraryFacet[] };
};

export type PortraitLibraryCatalogParams = { keyword?: string; age?: string; gender?: string; shot?: string; page?: number; pageSize?: number };

export type PortraitLibraryUseResult = {
    itemId: string;
    name: string;
    age: string;
    gender: string;
    shot: string;
    resource: RemoteResource;
};

export type PortraitLibraryStatus = "pending" | "ready" | "failed";

/** 一条变体：身份条款固定，只换发型／服装／场景／机位。 */
export type PortraitLibraryPromptVariant = {
    id: string;
    title: string;
    hairStyle?: string;
    outfit?: string;
    scene?: string;
    shot?: string;
    prompt: string;
};

/** 条目来源：空或 custom 为人工上传，derived 为出图产出。 */
export type PortraitLibraryOrigin = "" | "custom" | "derived";

export type AdminPortraitLibraryItem = {
    id: string;
    sourceKey: string;
    externalKey: string;
    groupKey: string;
    code: string;
    age: string;
    gender: string;
    shot: string;
    name: string;
    sortOrder: number;
    enabled: boolean;
    status: PortraitLibraryStatus;
    error?: string;
    remoteThumb?: string;
    remoteImage?: string;
    imageMime?: string;
    imageBytes: number;
    width: number;
    height: number;
    /** 能力①产物：身份描述。变体与出图都以它为身份条款。 */
    description?: string;
    descriptionModel?: string;
    descriptionTaskId?: string;
    describedAt?: string;
    /** 能力②产物：变体清单存在 prompt_variants_json（json:"-"），改由接口显式返回。 */
    variantsModel?: string;
    variantsTaskId?: string;
    variantsGeneratedAt?: string;
    /** 谱系：derived 条目记录母版与出图任务，便于回溯与批量清理。 */
    origin?: PortraitLibraryOrigin;
    parentId?: string;
    renderTaskId?: string;
    variantId?: string;
    syncedAt?: string;
    createdAt: string;
    updatedAt: string;
    version: number;
};

export type PortraitLibraryStats = { total: number; ready: number; pending: number; failed: number; disabled: number };

export type AdminPortraitLibrarySource = { key: string; name: string; attribution: string; homepage: string; baseUrl: string; createdAt: string; updatedAt: string };

export type AdminPortraitLibraryAge = { sourceKey: string; age: string; total: number; ready: number; enabled: number };

export type AdminPortraitLibraryPage = {
    items: AdminPortraitLibraryItem[];
    total: number;
    page: number;
    pageSize: number;
    stats: PortraitLibraryStats;
    sources: AdminPortraitLibrarySource[];
    ages: AdminPortraitLibraryAge[];
};

export type AdminPortraitLibraryParams = { keyword?: string; source?: string; age?: string; status?: string; page?: number; pageSize?: number };

export type PortraitLibraryImportResult = {
    source: AdminPortraitLibrarySource;
    format: string;
    total: number;
    created: number;
    updated: number;
    skipped: number;
    invalid?: string[];
    ages: { name: string; count: number; imported: boolean }[];
};

export type PortraitLibrarySyncResult = {
    processed: number;
    succeeded: number;
    failed: number;
    failures?: { id: string; name: string; message: string }[];
    stats: PortraitLibraryStats;
};

export type PortraitLibraryBulkAction = "enable" | "disable" | "delete" | "resync";

/** 模特图地址带同步版本号：文件更新后地址变化，浏览器缓存不会显示旧图。 */
export function portraitLibraryFileUrl(item: Pick<PortraitLibraryItem, "id" | "version">, variant: "thumb" | "image" = "thumb") {
    const base = String(apiBaseURL).replace(/\/+$/, "");
    return `${base}/portrait-library/items/${encodeURIComponent(item.id)}/${variant}?v=${item.version}`;
}

export function listPortraitLibrary(params: PortraitLibraryCatalogParams, signal?: AbortSignal) {
    return http.get<PortraitLibraryCatalog>("/portrait-library/portraits", { params: compactApiParams(params), signal });
}

/** 把模特原图复制成当前用户的资源；同一张图重复选用会复用已有资源。 */
export async function copyPortraitLibraryItems(ids: string[]) {
    const data = await http.post<{ items: PortraitLibraryUseResult[] }>("/portrait-library/use", { ids });
    return data.items;
}

export function listAdminPortraitLibrary(params: AdminPortraitLibraryParams, signal?: AbortSignal) {
    return http.get<AdminPortraitLibraryPage>("/admin/portrait-library/items", { params: compactApiParams(params), signal });
}

export function importPortraitLibrary(input: { file: File; baseUrl: string; ages: string[] }) {
    const form = new FormData();
    form.append("file", input.file, input.file.name);
    form.append("baseUrl", input.baseUrl.trim());
    form.append("ages", JSON.stringify(input.ages));
    return http.post<PortraitLibraryImportResult>("/admin/portrait-library/import", form);
}

export function syncPortraitLibraryImages(input: { limit?: number; retryFailed?: boolean }, signal?: AbortSignal) {
    return http.post<PortraitLibrarySyncResult>("/admin/portrait-library/sync", input, { signal });
}

export function createPortraitLibraryItem(input: { file: File; name: string; age: string; gender: string; shot: string; code: string }) {
    const form = new FormData();
    form.append("file", input.file, input.file.name);
    form.append("name", input.name.trim());
    form.append("age", input.age.trim());
    form.append("gender", input.gender.trim());
    form.append("shot", input.shot);
    form.append("code", input.code.trim());
    return http.post<{ item: AdminPortraitLibraryItem }>("/admin/portrait-library/items", form);
}

export function updatePortraitLibraryItem(id: string, input: Partial<Pick<AdminPortraitLibraryItem, "name" | "age" | "gender" | "shot" | "code" | "enabled">>) {
    return http.patch<{ item: AdminPortraitLibraryItem }>(`/admin/portrait-library/items/${encodeURIComponent(id)}`, input);
}

export function deletePortraitLibraryItem(id: string) {
    return http.delete<{ ok: boolean }>(`/admin/portrait-library/items/${encodeURIComponent(id)}`);
}

export function bulkPortraitLibraryItems(input: { action: PortraitLibraryBulkAction; ids?: string[]; sourceKey?: string; age?: string }) {
    return http.post<{ affected: number }>("/admin/portrait-library/bulk", input);
}

/* ------------------------------ L2 能力层 ------------------------------ */
/*
 * 三个能力刻意拆成三个独立端点，而不是一个「一键生成」：
 * 反推和衍生都要真实消耗文本模型额度，出图消耗图片额度。
 * 拆开才能实现「先审词、再审图」的成本控制——词不过关就不烧图。
 */

export type PortraitLibraryDescribeResult = {
    itemId: string;
    description: string;
    model: string;
    item: AdminPortraitLibraryItem;
};

export type PortraitLibraryVariantsResult = {
    itemId: string;
    identity: string;
    model: string;
    variants: PortraitLibraryPromptVariant[];
    item: AdminPortraitLibraryItem;
};

export type PortraitLibraryRenderResult = {
    itemId: string;
    taskId: string;
    variantId: string;
    prompt: string;
    channelId: string;
    model: string;
    resourceId: string;
};

/** 能力①：图 → 文本。产物写回条目的 description，并作废旧变体。 */
export function describePortraitLibraryItem(id: string) {
    return http.post<PortraitLibraryDescribeResult>(`/admin/portrait-library/items/${encodeURIComponent(id)}/describe`, {});
}

/** 能力②：文本 → N 条变体。要求条目已有 description，否则后端拒绝。 */
export function generatePortraitLibraryVariants(id: string, input: { count?: number; hint?: string }) {
    return http.post<PortraitLibraryVariantsResult>(`/admin/portrait-library/items/${encodeURIComponent(id)}/variants`, input);
}

/** 能力③：图 + 文本 → 图。只建任务，产物通过 commit 才进库。 */
export function renderPortraitLibraryItem(id: string, input: { variantId?: string; prompt?: string }) {
    return http.post<PortraitLibraryRenderResult>(`/admin/portrait-library/items/${encodeURIComponent(id)}/render`, input);
}

/** 把已成功的出图任务收编为新的 derived 条目。 */
export function commitPortraitLibraryRender(id: string, input: { taskId: string; variantId?: string; name?: string; shot?: string }) {
    return http.post<{ item: AdminPortraitLibraryItem }>(`/admin/portrait-library/items/${encodeURIComponent(id)}/render/commit`, input);
}

/** 从条目读取变体清单。条目详情本身不返回变体（json:"-"），需单独取一次。 */
export function listPortraitLibraryVariants(id: string) {
    return http.get<{ item: AdminPortraitLibraryItem; variants: PortraitLibraryPromptVariant[] }>(
        `/admin/portrait-library/items/${encodeURIComponent(id)}/variants`,
    );
}

/* --------------------------- 模特衍生工作区 --------------------------- */
/*
 * 独立加工页：上传/选择原图 → ① 反推描述 → ② 相似提示词 → ③ 出图 →
 * 产物「下载 / 存为临时资产 / 存为模特资产」。
 * 临时资产与模特资产共用条目表（sourceKey=studio 且 enabled=false 为临时），
 * 前端只跟四个工作区端点打交道；①②③直接复用上面的能力端点。
 */

export type AdminPortraitStudioPage = {
    items: AdminPortraitLibraryItem[];
    total: number;
    page: number;
    pageSize: number;
};

export function listPortraitStudioItems(params?: { page?: number; pageSize?: number }, signal?: AbortSignal) {
    return http.get<AdminPortraitStudioPage>("/admin/portrait-studio/items", { params: compactApiParams(params || {}), signal });
}

export function uploadPortraitStudioItem(input: { file: File; name: string; age: string; gender: string; shot: string }) {
    const form = new FormData();
    form.append("file", input.file, input.file.name);
    form.append("name", input.name.trim());
    form.append("age", input.age.trim());
    form.append("gender", input.gender.trim());
    form.append("shot", input.shot);
    return http.post<{ item: AdminPortraitLibraryItem }>("/admin/portrait-studio/items", form);
}

export function deletePortraitStudioItem(id: string) {
    return http.delete<{ ok: boolean }>(`/admin/portrait-studio/items/${encodeURIComponent(id)}`);
}

export function promotePortraitStudioItem(
    id: string,
    input: { name?: string; age?: string; gender?: string; shot?: string } = {},
) {
    return http.post<{ item: AdminPortraitLibraryItem }>(`/admin/portrait-studio/items/${encodeURIComponent(id)}/promote`, input);
}

/** 把一次已成功的出图任务收编：model=false 存为临时资产，model=true 直接转正为模特资产。 */
export function savePortraitStudioTaskAsset(input: {
    originId?: string;
    taskId: string;
    variantId?: string;
    name?: string;
    shot?: string;
    model: boolean;
}) {
    return http.post<{ item: AdminPortraitLibraryItem }>("/admin/portrait-studio/save-task", input);
}

export type PortraitLibraryPackPreview = {
    format: "yingce-portrait-library";
    sourceName: string;
    baseUrl: string;
    total: number;
    ages: { name: string; count: number }[];
};

/**
 * 浏览器端只做导入前预览（格式、年龄段和条数），真正的校验以后端为准。
 * 模特包只支持影策通用格式：字段为 age / gender / shot，不含第三方上游格式。
 */
export function previewPortraitLibraryPack(text: string): PortraitLibraryPackPreview {
    let data: unknown;
    try {
        data = JSON.parse(text.replace(/^\uFEFF/, ""));
    } catch {
        throw new Error("文件不是有效的 JSON");
    }
    const count = (ages: string[]) => {
        const counts = new Map<string, number>();
        for (const age of ages) counts.set(age || "未分类", (counts.get(age || "未分类") || 0) + 1);
        return Array.from(counts, ([name, total]) => ({ name, count: total }));
    };
    const pack = data as { format?: unknown; source?: { name?: unknown; key?: unknown; baseUrl?: unknown }; items?: unknown };
    if (pack && pack.format === PORTRAIT_LIBRARY_PACK_FORMAT && Array.isArray(pack.items)) {
        const items = pack.items as Record<string, unknown>[];
        return {
            format: PORTRAIT_LIBRARY_PACK_FORMAT,
            sourceName: String(pack.source?.name || pack.source?.key || "自定义模特包"),
            baseUrl: typeof pack.source?.baseUrl === "string" ? pack.source.baseUrl : "",
            total: items.length,
            ages: count(items.map((item) => String(item.age || "").trim())),
        };
    }
    throw new Error("无法识别的模特包格式，需要 yingce-portrait-library");
}
