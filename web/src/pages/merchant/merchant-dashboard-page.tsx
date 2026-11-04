import { Alert, Button, Card, Descriptions, Input, Space, Table, Tabs, Tag, message } from "antd";
import { useCallback, useEffect, useState } from "react";

import { EmptyState } from "@/components/ui/product/empty-state";

// M5：商户后台（收益 / 佣金 / 客户）。
//
// 数据来源全部是 /api/merchant/*，商户身份由 Host 解析（MerchantSiteMiddleware），
// 前端不传商户 ID——传了也不生效，隔离在服务端强制。
//
// 入口可见性：GET /api/merchant/self 成功才认为当前域名属于某个商户；
// 平台自营域名下普通用户会拿到平台自营商户信息但无成员身份，接口返回 403，
// 此时页面显示「当前域名不是商户后台」。

interface Merchant {
    id: string;
    name: string;
    slug: string;
    kind: string;
    status: string;
    commissionBps?: number;
}

interface RevenueSummary {
    merchantId: string;
    orderCount: number;
    activeCount: number;
    reversedCount: number;
    grossSaleMicrocredits: number;
    grossSupplyMicrocredits: number;
    grossCommissionMicrocredits: number;
    netIncomeMicrocredits: number;
    pendingManualHandling: number;
}

interface CommissionLedger {
    id: string;
    billingOrderId: string;
    settlementRound: number;
    model?: string;
    capability?: string;
    actualAmountMicrocredits: number;
    cashCreditsUsedMicrocredits: number;
    supplyPriceMicrocredits: number;
    salePriceMicrocredits: number;
    commissionBps: number;
    commissionMicrocredits: number;
    platformNetMicrocredits: number;
    status: string;
    reversalOfId?: string;
    settledAt: string;
}

interface CustomerAssignment {
    userId: string;
    merchantId: string;
    version: number;
    assignedAt: string;
}

// M5 追加：商户站点（子域名 + 自有域名）。
// kind=subdomain 为平台下发；kind=custom 为商户申请，需管理员人工审核。
interface MerchantSiteView {
    id: string;
    kind: string;
    domain: string;
    status: string;
    verifyToken?: string;
    cnameTarget?: string;
    applicantNote?: string;
    reviewNote?: string;
    requestedAt?: string | null;
    verifiedAt?: string | null;
    createdAt: string;
}

interface CustomDomainSubmitResult {
    site: MerchantSiteView;
    cnameTarget: string;
    verifyToken: string;
    certStatus: string;
}

// request 统一请求：与其他页面一致用本地 fetch，不引入共享请求层。
//
// 后端错误响应体是 {code, data, msg, reason?}，错误文案在 msg 字段（不是
// message）。这里两个都读，避免不同接口的文案丢失。状态码始终写进错误
// 消息，前端判断 403 不依赖文案内容。
async function request<T>(url: string, init?: RequestInit): Promise<T> {
    const res = await fetch(url, { credentials: "include", ...init });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
        const text = body.msg || body.message || "请求失败";
        throw new Error(`${text}（${res.status}）`);
    }
    return body.data as T;
}

async function apiGet<T>(url: string): Promise<T> {
    return request<T>(url);
}

async function apiPost<T = unknown>(url: string, payload?: unknown, method: "POST" | "DELETE" = "POST"): Promise<T> {
    return request<T>(url, {
        method,
        headers: payload === undefined || payload === null ? undefined : { "Content-Type": "application/json" },
        body: payload === undefined || payload === null ? undefined : JSON.stringify(payload),
    });
}

// 微积分 → 元（整数运算，避免浮点误差）。
function microToYuan(value: number): string {
    const negative = value < 0;
    const abs = Math.abs(Math.trunc(value));
    const intPart = Math.floor(abs / 1_000_000);
    const fracPart = String(abs % 1_000_000).padStart(6, "0").replace(/0+$/, "");
    const body = fracPart ? `${intPart}.${fracPart}` : String(intPart);
    return negative ? `-${body}` : body;
}

const statusTag = (status: string) => {
    const map: Record<string, { color: string; label: string }> = {
        active: { color: "green", label: "正常" },
        reversed: { color: "orange", label: "已冲正" },
    };
    const hit = map[status] ?? { color: "default", label: status };
    return <Tag color={hit.color}>{hit.label}</Tag>;
};

export function MerchantDashboardPage() {
    const [merchant, setMerchant] = useState<Merchant | null>(null);
    const [denied, setDenied] = useState(false);
    const [checking, setChecking] = useState(true);
    // 当前访问域名：只读展示，前端不做任何归属判断（服务端才是权威）。
    const [currentHost] = useState(() => (typeof window === "undefined" ? "" : window.location.hostname));

    useEffect(() => {
        let alive = true;
        (async () => {
            try {
                const data = await apiGet<Merchant>("/api/merchant/self");
                if (alive) setMerchant(data);
            } catch {
                if (alive) setDenied(true);
            } finally {
                if (alive) setChecking(false);
            }
        })();
        return () => {
            alive = false;
        };
    }, []);

    if (checking) {
        return <div style={{ padding: 48, color: "#888" }}>正在识别当前站点所属商户…</div>;
    }
    if (denied || !merchant) {
        return (
            <div style={{ padding: 48 }}>
                <Alert
                    type="info"
                    showIcon
                    message="当前域名不是商户后台"
                    description="商户后台只能在已登记并验证通过的商户域名下访问。若你是商户成员，请用商户域名登录。"
                />
            </div>
        );
    }

    return (
        <div style={{ padding: 24, maxWidth: 1280, margin: "0 auto" }}>
            <Space direction="vertical" style={{ width: "100%" }} size={16}>
                <Card>
                    <Space split="|">
                        <strong style={{ fontSize: 18 }}>{merchant.name}</strong>
                        <span style={{ color: "#888" }}>{merchant.slug}</span>
                        <Tag color={merchant.kind === "platform_self" ? "purple" : "geekblue"}>
                            {merchant.kind === "platform_self" ? "平台自营" : "入驻商户"}
                        </Tag>
                        <Tag color={merchant.status === "active" ? "green" : "red"}>
                            {merchant.status === "active" ? "启用" : "停用"}
                        </Tag>
                        <span style={{ color: "#888" }}>佣金费率 {(merchant.commissionBps ?? 0) / 100}%</span>
                    </Space>
                </Card>
                <Tabs
                    defaultActiveKey="revenue"
                    items={[
                        { key: "revenue", label: "收益总览", children: <RevenuePane /> },
                        { key: "commissions", label: "佣金明细", children: <CommissionPane /> },
                        { key: "customers", label: "我的客户", children: <CustomerPane /> },
                        { key: "sites", label: "站点与域名", children: <SitesPane currentHost={currentHost} /> },
                    ]}
                />
            </Space>
        </div>
    );
}

function RevenuePane() {
    const [summary, setSummary] = useState<RevenueSummary | null>(null);
    const [loading, setLoading] = useState(true);

    useEffect(() => {
        let alive = true;
        (async () => {
            try {
                const data = await apiGet<RevenueSummary>("/api/merchant/revenue-summary");
                if (alive) setSummary(data);
            } catch (err) {
                message.error(err instanceof Error ? err.message : "加载失败");
            } finally {
                if (alive) setLoading(false);
            }
        })();
        return () => {
            alive = false;
        };
    }, []);

    if (loading) return <Card loading />;
    if (!summary) return <EmptyState description="暂无收益数据" />;

    return (
        <Card
            title="收益汇总"
            extra={
                <Button size="small" href="/api/merchant/commissions/export.csv" target="_blank">
                    导出佣金明细 CSV
                </Button>
            }
        >
            <Descriptions bordered column={3} size="small">
                <Descriptions.Item label="明细笔数">{summary.orderCount}</Descriptions.Item>
                <Descriptions.Item label="正常">{summary.activeCount}</Descriptions.Item>
                <Descriptions.Item label="已冲正">{summary.reversedCount}</Descriptions.Item>
                <Descriptions.Item label="售价合计">¥{microToYuan(summary.grossSaleMicrocredits)}</Descriptions.Item>
                <Descriptions.Item label="供货价合计">¥{microToYuan(summary.grossSupplyMicrocredits)}</Descriptions.Item>
                <Descriptions.Item label="佣金合计">¥{microToYuan(summary.grossCommissionMicrocredits)}</Descriptions.Item>
                <Descriptions.Item label="净收益" span={2}>
                    <strong style={{ fontSize: 16, color: summary.netIncomeMicrocredits < 0 ? "#cf1322" : "#3f8600" }}>
                        ¥{microToYuan(summary.netIncomeMicrocredits)}
                    </strong>
                </Descriptions.Item>
                <Descriptions.Item label="待人工处理">
                    {summary.pendingManualHandling > 0 ? (
                        <Tag color="orange">{summary.pendingManualHandling} 笔</Tag>
                    ) : (
                        "0 笔"
                    )}
                </Descriptions.Item>
            </Descriptions>
            <div style={{ marginTop: 12, color: "#888", fontSize: 12 }}>
                净收益 = 售价合计 − 供货价合计 − 佣金合计（未扣税）。款项线下发放，系统不做提现或自动结算。
                「待人工处理」为已冲正、需线下核对的笔数。
            </div>
        </Card>
    );
}

function CommissionPane() {
    const [items, setItems] = useState<CommissionLedger[]>([]);
    const [total, setTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [loading, setLoading] = useState(false);

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const data = await apiGet<{ items: CommissionLedger[]; total: number }>(
                `/api/merchant/commissions?page=${page}&limit=20`,
            );
            setItems(data.items ?? []);
            setTotal(data.total ?? 0);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载失败");
        } finally {
            setLoading(false);
        }
    }, [page]);

    useEffect(() => {
        void load();
    }, [load]);

    return (
        <Card
            title="佣金明细"
            extra={
                <Button size="small" href="/api/merchant/commissions/export.csv" target="_blank">
                    导出 CSV
                </Button>
            }
        >
            <Table<CommissionLedger>
                rowKey="id"
                size="small"
                loading={loading}
                dataSource={items}
                pagination={{ current: page, pageSize: 20, total, onChange: setPage, showSizeChanger: false }}
                scroll={{ x: 1000 }}
                columns={[
                    { title: "订单", dataIndex: "billingOrderId", width: 150, ellipsis: true },
                    { title: "轮次", dataIndex: "settlementRound", width: 70 },
                    { title: "模型", dataIndex: "model", width: 120, ellipsis: true },
                    { title: "实际消费", dataIndex: "actualAmountMicrocredits", width: 100, render: (v: number) => `¥${microToYuan(v)}` },
                    { title: "售价", dataIndex: "salePriceMicrocredits", width: 100, render: (v: number) => `¥${microToYuan(v)}` },
                    { title: "供货价", dataIndex: "supplyPriceMicrocredits", width: 100, render: (v: number) => `¥${microToYuan(v)}` },
                    { title: "佣金", dataIndex: "commissionMicrocredits", width: 100, render: (v: number) => `¥${microToYuan(v)}` },
                    {
                        title: "净收益",
                        dataIndex: "platformNetMicrocredits",
                        width: 100,
                        render: (v: number) => <span style={{ color: v < 0 ? "#cf1322" : undefined }}>¥{microToYuan(v)}</span>,
                    },
                    { title: "状态", dataIndex: "status", width: 90, render: (v: string) => statusTag(v) },
                ]}
            />
        </Card>
    );
}

function CustomerPane() {
    const [items, setItems] = useState<CustomerAssignment[]>([]);
    const [total, setTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [keyword, setKeyword] = useState("");
    const [loading, setLoading] = useState(false);

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const data = await apiGet<{ items: CustomerAssignment[]; total: number }>(
                `/api/merchant/customers?page=${page}&limit=20`,
            );
            setItems(data.items ?? []);
            setTotal(data.total ?? 0);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载失败");
        } finally {
            setLoading(false);
        }
    }, [page]);

    useEffect(() => {
        void load();
    }, [load]);

    // 前端过滤仅作用于当前页（服务端分页），避免误导。
    const filtered = keyword.trim()
        ? items.filter((item) => item.userId.toLowerCase().includes(keyword.trim().toLowerCase()))
        : items;

    return (
        <Card
            title="我的客户"
            extra={
                <Input.Search
                    style={{ width: 240 }}
                    placeholder="在当前页按用户 ID 过滤"
                    value={keyword}
                    onChange={(e) => setKeyword(e.target.value)}
                    allowClear
                />
            }
        >
            <Table<CustomerAssignment>
                rowKey="userId"
                size="small"
                loading={loading}
                dataSource={filtered}
                pagination={{ current: page, pageSize: 20, total, onChange: setPage, showSizeChanger: false }}
                columns={[
                    { title: "用户 ID", dataIndex: "userId" },
                    { title: "归属版本", dataIndex: "version", width: 120 },
                    { title: "归属时间", dataIndex: "assignedAt", width: 200 },
                ]}
            />
            <div style={{ marginTop: 8, color: "#888", fontSize: 12 }}>
                只显示当前归属本商户的客户。客户转属后不再出现在此列表；你无法查看其个人作品。
            </div>
        </Card>
    );
}

// M5 追加：站点与域名。
//
// 数据全部来自 /api/merchant/sites（服务端按 Host 解析的商户过滤），前端不传
// 商户 ID。四种状态各有独立 UI：
//   pending   待审核 → 展示 CNAME 指引 + 令牌（一键复制）+ 撤销
//   verified  已通过 → 生效域名 + 解绑入口（提示需管理员处理）
//   disabled  已驳回/已停用 → 驳回理由原文 + 重新申请入口
//   subdomain 平台子域名 → 只读展示，修改入口指向子域名设置
//
// 证书由运维平台侧处理，前端如实显示「证书待运维配置」，不假装已签发。
function SitesPane({ currentHost }: { currentHost: string }) {
    const [sites, setSites] = useState<MerchantSiteView[]>([]);
    const [loading, setLoading] = useState(true);
    const [loadError, setLoadError] = useState<string | null>(null);
    const [forbidden, setForbidden] = useState(false);

    const [domain, setDomain] = useState("");
    const [note, setNote] = useState("");
    const [submitting, setSubmitting] = useState(false);

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const data = await apiGet<MerchantSiteView[]>("/api/merchant/sites");
            setSites(Array.isArray(data) ? data : []);
            setLoadError(null);
            setForbidden(false);
        } catch (err) {
            const text = err instanceof Error ? err.message : "加载失败";
            // 403 单独给文案，避免白屏（无商户权限时页面仍要能说明原因）。
            if (text.includes("403") || text.includes("权限")) {
                setForbidden(true);
            } else {
                setLoadError(text);
            }
            setSites([]);
        } finally {
            setLoading(false);
        }
    }, []);

    useEffect(() => {
        void load();
    }, [load]);

    const customSites = sites.filter((site) => site.kind === "custom");
    const subdomainSites = sites.filter((site) => site.kind !== "custom");
    const activeCustom = customSites.find((site) => site.status !== "disabled") ?? null;
    const rejectedCustom = customSites.filter((site) => site.status === "disabled");
    // 配额 1 个：已有未停用的自有域名就不再展示表单。
    const canApply = activeCustom === null;

    const submit = async () => {
        const value = domain.trim();
        if (!value) {
            message.warning("请填写要绑定的域名");
            return;
        }
        setSubmitting(true);
        try {
            const result = await apiPost<CustomDomainSubmitResult>("/api/merchant/sites/custom", {
                domain: value,
                applicantNote: note,
            });
            message.success("申请已提交，等待平台审核");
            setDomain("");
            setNote("");
            // 申请成功后直接把 CNAME 指引写进提示，商户不必再翻列表。
            if (result?.verifyToken) {
                message.info(`CNAME 指向 ${result.cnameTarget}，验证令牌 ${result.verifyToken}`, 8);
            }
            await load();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "提交失败");
        } finally {
            setSubmitting(false);
        }
    };

    const cancel = async (siteId: string) => {
        try {
            await apiPost(`/api/merchant/sites/${siteId}`, null, "DELETE");
            message.success("已撤销申请");
            await load();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "撤销失败");
        }
    };

    const copy = async (value: string, label: string) => {
        try {
            await navigator.clipboard.writeText(value);
            message.success(`${label}已复制`);
        } catch {
            // 非 HTTPS 或浏览器不授权时 clipboard 不可用，提示手动复制而不是静默失败。
            message.warning(`${label}复制失败，请手动选择文本复制：${value}`);
        }
    };

    if (loading) {
        return <Card loading />;
    }
    if (forbidden) {
        return (
            <Alert
                type="warning"
                showIcon
                message="无权限查看站点与域名"
                description="只有商户 owner 或 manager 可以管理站点域名。请联系商户管理员为你的账号开通权限。"
            />
        );
    }
    if (loadError) {
        return (
            <Alert
                type="error"
                showIcon
                message="站点信息加载失败"
                description={loadError}
                action={
                    <Button size="small" onClick={() => void load()}>
                        重试
                    </Button>
                }
            />
        );
    }

    return (
        <Space direction="vertical" style={{ width: "100%" }} size={16}>
            <Card size="small" title="当前访问域名">
                <Space direction="vertical" size={8} style={{ width: "100%" }}>
                    <Space>
                        <Tag color="blue">{currentHost || "未知"}</Tag>
                        <Button size="small" onClick={() => void copy(currentHost, "域名")} disabled={!currentHost}>
                            复制
                        </Button>
                    </Space>
                    <span style={{ color: "#888", fontSize: 12 }}>
                        当前域名能访问到本后台，说明它已在平台登记且验证通过。未验证的域名会回退到平台首页。
                    </span>
                </Space>
            </Card>

            <Card size="small" title="平台子域名">
                {subdomainSites.length === 0 ? (
                    <EmptyState description="暂无平台下发的子域名。如需开通，请在代理/子域名设置中申请。" />
                ) : (
                    <Table<MerchantSiteView>
                        rowKey="id"
                        size="small"
                        pagination={false}
                        dataSource={subdomainSites}
                        columns={[
                            { title: "域名", dataIndex: "domain" },
                            {
                                title: "状态",
                                dataIndex: "status",
                                width: 110,
                                render: (value: string) => <SiteStatusTag status={value} />,
                            },
                            {
                                title: "生效时间",
                                dataIndex: "verifiedAt",
                                width: 200,
                                render: (value?: string | null) => formattedTime(value),
                            },
                        ]}
                    />
                )}
                <div style={{ marginTop: 8, color: "#888", fontSize: 12 }}>
                    子域名由平台通配符证书承载，创建即生效，不占用自有域名配额。修改走「子域名设置」，不在此页。
                </div>
            </Card>

            <Card size="small" title="自有域名（每商户最多 1 个）">
                {canApply ? (
                    <Space direction="vertical" style={{ width: "100%" }} size={12}>
                        {rejectedCustom.length > 0 && (
                            <Alert
                                type="error"
                                showIcon
                                message="上次申请未通过"
                                description={
                                    <Space direction="vertical" size={4}>
                                        <span>域名：{rejectedCustom[0].domain}</span>
                                        <span>驳回理由：{rejectedCustom[0].reviewNote || "（平台未填写）"}</span>
                                    </Space>
                                }
                            />
                        )}
                        <Space.Compact style={{ width: "100%" }}>
                            <Input
                                value={domain}
                                onChange={(event) => setDomain(event.target.value)}
                                placeholder="shop.example.com（不要带 http:// 与路径）"
                                maxLength={200}
                            />
                            <Button type="primary" loading={submitting} onClick={() => void submit()}>
                                提交申请
                            </Button>
                        </Space.Compact>
                        <Input.TextArea
                            value={note}
                            onChange={(event) => setNote(event.target.value)}
                            placeholder="用途说明（选填）：例如品牌官网、活动落地页。审核时会参考。"
                            rows={2}
                            maxLength={500}
                        />
                        <span style={{ color: "#888", fontSize: 12 }}>
                            提交后由平台管理员人工核验 DNS 与用途，通过前该域名不会生效。
                        </span>
                    </Space>
                ) : (
                    <CustomSiteStatusCard site={activeCustom!} onCancel={cancel} onCopy={copy} />
                )}
            </Card>
        </Space>
    );
}

// CustomSiteStatusCard 已占用配额的那条自有域名记录的状态卡。
function CustomSiteStatusCard({
    site,
    onCancel,
    onCopy,
}: {
    site: MerchantSiteView;
    onCancel: (siteId: string) => Promise<void>;
    onCopy: (value: string, label: string) => Promise<void>;
}) {
    const [cancelling, setCancelling] = useState(false);

    return (
        <Space direction="vertical" style={{ width: "100%" }} size={12}>
            <Descriptions bordered size="small" column={2}>
                <Descriptions.Item label="域名">{site.domain}</Descriptions.Item>
                <Descriptions.Item label="状态">
                    <SiteStatusTag status={site.status} />
                </Descriptions.Item>
                <Descriptions.Item label="提交时间">{formattedTime(site.requestedAt)}</Descriptions.Item>
                <Descriptions.Item label="核验时间">{formattedTime(site.verifiedAt)}</Descriptions.Item>
                {site.applicantNote && (
                    <Descriptions.Item label="申请说明" span={2}>
                        {site.applicantNote}
                    </Descriptions.Item>
                )}
                {site.reviewNote && (
                    <Descriptions.Item label="审核理由" span={2}>
                        <span style={{ color: site.status === "verified" ? undefined : "#cf1322" }}>{site.reviewNote}</span>
                    </Descriptions.Item>
                )}
            </Descriptions>

            {site.status === "pending" && (
                <>
                    <Card size="small" title="DNS 配置指引（待审核，配置后等待人工核验）">
                        <Descriptions bordered size="small" column={1}>
                            <Descriptions.Item label="CNAME 目标">
                                <Space>
                                    <code>{site.cnameTarget || "（平台未配置基域）"}</code>
                                    <Button size="small" onClick={() => void onCopy(site.cnameTarget || "", "CNAME 目标")}>
                                        复制
                                    </Button>
                                </Space>
                            </Descriptions.Item>
                            <Descriptions.Item label="验证令牌">
                                <Space>
                                    <code>{site.verifyToken || "—"}</code>
                                    <Button size="small" onClick={() => void onCopy(site.verifyToken || "", "验证令牌")}>
                                        复制
                                    </Button>
                                </Space>
                            </Descriptions.Item>
                            <Descriptions.Item label="证书状态">
                                <Tag color="orange">待运维配置</Tag>
                            </Descriptions.Item>
                        </Descriptions>
                        <div style={{ marginTop: 8, color: "#888", fontSize: 12 }}>
                            请在域名服务商处把该域名 CNAME 指向上面目标。审核通过后证书由平台运维签发，页面会同步状态。
                        </div>
                    </Card>
                    <Button
                        danger
                        loading={cancelling}
                        onClick={async () => {
                            setCancelling(true);
                            try {
                                await onCancel(site.id);
                            } finally {
                                setCancelling(false);
                            }
                        }}
                    >
                        撤销申请
                    </Button>
                </>
            )}

            {site.status === "verified" && (
                <>
                    <Alert
                        type="success"
                        showIcon
                        message="已通过审核，域名已生效"
                        description={`https://${site.domain} 已指向本商户站点。证书由平台运维配置，如浏览器提示证书异常请联系平台管理员。`}
                    />
                    <Alert
                        type="info"
                        showIcon
                        message="解绑需平台管理员处理"
                        description="已生效的自有域名不支持自助解绑（避免误操作导致站点不可访问）。如需更换域名，请联系平台管理员处理后再提交新申请。"
                    />
                </>
            )}

            {site.status === "disabled" && (
                <Alert
                    type="error"
                    showIcon
                    message="该域名已驳回或已停用"
                    description={site.reviewNote || "平台未填写理由。如需了解原因，请联系平台管理员。"}
                />
            )}
        </Space>
    );
}

function SiteStatusTag({ status }: { status: string }) {
    const map: Record<string, { color: string; label: string }> = {
        pending: { color: "orange", label: "待审核" },
        verified: { color: "green", label: "已验证" },
        disabled: { color: "red", label: "已停用" },
    };
    const hit = map[status] ?? { color: "default", label: status };
    return <Tag color={hit.color}>{hit.label}</Tag>;
}

function formattedTime(value?: string | null): string {
    if (!value) return "—";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return "—";
    return date.toLocaleString("zh-CN", { hour12: false });
}
