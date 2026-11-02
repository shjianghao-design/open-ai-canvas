import { Button, Card, Descriptions, Empty, Input, Modal, Select, Space, Table, Tag, message } from "antd";
import { useCallback, useEffect, useState } from "react";

// M5：管理端商户详情 Tab 组件集。
// 费率 / VIP / 订单佣金追踪 / 对账扫描 / 审计轨迹。
// 全部走 /api/admin/merchants 下已有接口，前端不做权限假设（服务层强制判定）。

export interface MerchantCommissionLedger {
    id: string;
    billingOrderId: string;
    settlementRound: number;
    merchantId: string;
    userId: string;
    model?: string;
    capability?: string;
    actualAmountMicrocredits: number;
    bonusCreditsUsedMicrocredits: number;
    cashCreditsUsedMicrocredits: number;
    supplyPriceMicrocredits: number;
    salePriceMicrocredits: number;
    vipBps: number;
    commissionBps: number;
    commissionMicrocredits: number;
    platformNetMicrocredits: number;
    status: string;
    reversalOfId?: string;
    note?: string;
    settledAt: string;
}

export interface RevenueSummary {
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

export interface ReconciliationRun {
    id: string;
    trigger: string;
    scopeMerchantId?: string;
    status: string;
    identityCount: number;
    negativeCount: number;
    duplicateCount: number;
    missingCount: number;
    regressionCount: number;
    totalCount: number;
    errorMessage?: string;
    startedAt: string;
    finishedAt?: string | null;
}

export interface ReconciliationIssue {
    id: string;
    runId: string;
    kind: string;
    billingOrderId?: string;
    issueType?: string;
    detail?: string;
    createdAt: string;
}

export interface AuditEvent {
    id: string;
    actorUserId: string;
    action: string;
    targetType: string;
    targetId: string;
    summary: string;
    metadataJson?: string;
    createdAt: string;
}

export interface OrderTrace {
    order: Record<string, unknown> | null;
    creditEntries: Array<Record<string, unknown>>;
    commissions: MerchantCommissionLedger[];
    auditEvents: AuditEvent[];
    chainComplete: boolean;
    chainNotes: string[];
}

// 微积分 → 元（6 位小数，整数运算避免浮点误差）。
export function microToYuan(value: number): string {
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
        done: { color: "green", label: "完成" },
        running: { color: "blue", label: "进行中" },
        failed: { color: "red", label: "失败" },
        scheduled: { color: "default", label: "定时" },
        manual: { color: "purple", label: "手动" },
    };
    const hit = map[status] ?? { color: "default", label: status };
    return <Tag color={hit.color}>{hit.label}</Tag>;
};

interface ApiHelpers {
    apiGet: <T>(url: string) => Promise<T>;
    apiPost: <T>(url: string, payload: unknown) => Promise<T>;
}

// ── 费率与 VIP ────────────────────────────────────────────────
export function MerchantRateTab({ merchantId, commissionBps, api, onChanged }: {
    merchantId: string;
    commissionBps: number;
    api: ApiHelpers;
    onChanged: () => void;
}) {
    const [rate, setRate] = useState(String(commissionBps));
    const [vipUserId, setVipUserId] = useState("");
    const [vipLevel, setVipLevel] = useState(0);
    const [saving, setSaving] = useState(false);

    const saveRate = async () => {
        const parsed = Number(rate);
        if (!Number.isInteger(parsed) || parsed < 0 || parsed > 10000) {
            message.warning("费率必须是 0–10000 的整数（万分比，500 = 5%）");
            return;
        }
        setSaving(true);
        try {
            await api.apiPost(`/api/admin/merchants/${merchantId}/commission-rate`, { commissionBps: parsed });
            message.success("佣金费率已更新（只影响新订单）");
            onChanged();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "保存失败");
        } finally {
            setSaving(false);
        }
    };

    const saveVip = async () => {
        if (!vipUserId.trim()) {
            message.warning("请输入用户 ID");
            return;
        }
        try {
            await api.apiPost(`/api/admin/merchants/users/${vipUserId.trim()}/vip-level`, { level: vipLevel });
            message.success(`用户 ${vipUserId} VIP 档位已设为 ${vipLevel}`);
            setVipUserId("");
        } catch (err) {
            message.error(err instanceof Error ? err.message : "设置失败");
        }
    };

    return (
        <Space direction="vertical" style={{ width: "100%" }} size={12}>
            <Card size="small" title="佣金费率（按商户售价比例，万分比）">
                <Space>
                    <Input
                        style={{ width: 160 }}
                        value={rate}
                        onChange={(e) => setRate(e.target.value)}
                        addonAfter="bps"
                    />
                    <span style={{ color: "#888" }}>
                        当前 {commissionBps} bps（{(commissionBps / 100).toFixed(2)}%）→ 改为 {Number(rate) || 0} bps（{((Number(rate) || 0) / 100).toFixed(2)}%）
                    </span>
                    <Button type="primary" loading={saving} onClick={() => void saveRate()}>
                        保存费率
                    </Button>
                </Space>
                <div style={{ marginTop: 8, color: "#888", fontSize: 12 }}>
                    0 = 不计佣；修改只影响此后新结算订单，已入账佣金不变。
                </div>
            </Card>
            <Card size="small" title="VIP 档位（一期平台手工指定）">
                <Space wrap>
                    <Input
                        style={{ width: 260 }}
                        placeholder="用户 ID"
                        value={vipUserId}
                        onChange={(e) => setVipUserId(e.target.value)}
                    />
                    <Select
                        style={{ width: 180 }}
                        value={vipLevel}
                        onChange={setVipLevel}
                        options={[
                            { value: 0, label: "0 · 无档位无折扣" },
                            { value: 1, label: "1 · VIP1" },
                            { value: 2, label: "2 · VIP2" },
                            { value: 3, label: "3 · VIP3" },
                        ]}
                    />
                    <Button onClick={() => void saveVip()}>设置 VIP</Button>
                </Space>
                <div style={{ marginTop: 8, color: "#888", fontSize: 12 }}>
                    折扣率取该用户归属商户的 VIP 规则（10000 = 无折扣）。一期不做自动升级。
                </div>
            </Card>
        </Space>
    );
}

// ── 收益汇总 + 佣金流水 ────────────────────────────────────────
export function MerchantCommissionTab({ merchantId, api }: { merchantId: string; api: ApiHelpers }) {
    const [summary, setSummary] = useState<RevenueSummary | null>(null);
    const [items, setItems] = useState<MerchantCommissionLedger[]>([]);
    const [total, setTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [loading, setLoading] = useState(false);
    const [reverseTarget, setReverseTarget] = useState<MerchantCommissionLedger | null>(null);
    const [reverseReason, setReverseReason] = useState("");
    const [traceOrderId, setTraceOrderId] = useState<string | null>(null);

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const [summaryData, pageData] = await Promise.all([
                api.apiGet<RevenueSummary>(`/api/admin/merchants/${merchantId}/revenue-summary`),
                api.apiGet<{ items: MerchantCommissionLedger[]; total: number }>(
                    `/api/admin/merchants/commissions?merchantId=${merchantId}&page=${page}&limit=20`,
                ),
            ]);
            setSummary(summaryData);
            setItems(pageData.items ?? []);
            setTotal(pageData.total ?? 0);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载失败");
        } finally {
            setLoading(false);
        }
    }, [api, merchantId, page]);

    useEffect(() => {
        void load();
    }, [load]);

    const submitReverse = async () => {
        if (!reverseTarget) return;
        if (!reverseReason.trim()) {
            message.warning("请填写冲正理由（写入审计）");
            return;
        }
        try {
            await api.apiPost(`/api/admin/merchants/commissions/${reverseTarget.id}/reverse`, { reason: reverseReason });
            message.success("已冲正（写反向记录，原流水未篡改）");
            setReverseTarget(null);
            setReverseReason("");
            void load();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "冲正失败");
        }
    };

    return (
        <Space direction="vertical" style={{ width: "100%" }} size={12}>
            {summary && (
                <Card size="small" title="收益汇总（与下方明细同源）">
                    <Descriptions size="small" column={3} bordered>
                        <Descriptions.Item label="明细笔数">{summary.orderCount}</Descriptions.Item>
                        <Descriptions.Item label="正常">{summary.activeCount}</Descriptions.Item>
                        <Descriptions.Item label="已冲正">{summary.reversedCount}</Descriptions.Item>
                        <Descriptions.Item label="售价合计">¥{microToYuan(summary.grossSaleMicrocredits)}</Descriptions.Item>
                        <Descriptions.Item label="供货价合计">¥{microToYuan(summary.grossSupplyMicrocredits)}</Descriptions.Item>
                        <Descriptions.Item label="佣金合计">¥{microToYuan(summary.grossCommissionMicrocredits)}</Descriptions.Item>
                        <Descriptions.Item label="净收益" span={2}>
                            <strong style={{ color: summary.netIncomeMicrocredits < 0 ? "#cf1322" : "#3f8600" }}>
                                ¥{microToYuan(summary.netIncomeMicrocredits)}
                            </strong>
                        </Descriptions.Item>
                        <Descriptions.Item label="待人工处理">
                            {summary.pendingManualHandling > 0 ? (
                                <Tag color="orange">{summary.pendingManualHandling} 笔（已冲正，需线下处理）</Tag>
                            ) : (
                                "0 笔"
                            )}
                        </Descriptions.Item>
                    </Descriptions>
                </Card>
            )}
            <Card
                size="small"
                title="佣金流水"
                extra={
                    <Button size="small" href={`/api/admin/merchants/commissions/export.csv?merchantId=${merchantId}`} target="_blank">
                        导出 CSV
                    </Button>
                }
            >
                <Table<MerchantCommissionLedger>
                    rowKey="id"
                    size="small"
                    loading={loading}
                    dataSource={items}
                    pagination={{ current: page, pageSize: 20, total, onChange: setPage, showSizeChanger: false }}
                    scroll={{ x: 1100 }}
                    columns={[
                        { title: "订单", dataIndex: "billingOrderId", width: 140, ellipsis: true },
                        { title: "轮次", dataIndex: "settlementRound", width: 70 },
                        { title: "模型", dataIndex: "model", width: 120, ellipsis: true },
                        { title: "实际消费", dataIndex: "actualAmountMicrocredits", width: 100, render: (v: number) => `¥${microToYuan(v)}` },
                        { title: "现金部分", dataIndex: "cashCreditsUsedMicrocredits", width: 100, render: (v: number) => `¥${microToYuan(v)}` },
                        { title: "佣金", dataIndex: "commissionMicrocredits", width: 100, render: (v: number) => `¥${microToYuan(v)}` },
                        { title: "净收益", dataIndex: "platformNetMicrocredits", width: 100, render: (v: number) => <span style={{ color: v < 0 ? "#cf1322" : undefined }}>¥{microToYuan(v)}</span> },
                        { title: "费率", dataIndex: "commissionBps", width: 80, render: (v: number) => `${(v / 100).toFixed(2)}%` },
                        { title: "状态", dataIndex: "status", width: 90, render: (v: string) => statusTag(v) },
                        {
                            title: "操作",
                            width: 150,
                            render: (_, record) => (
                                <Space size={4}>
                                    <Button size="small" type="link" onClick={() => setTraceOrderId(record.billingOrderId)}>
                                        链路
                                    </Button>
                                    {record.status === "active" && !record.reversalOfId && (
                                        <Button size="small" type="link" danger onClick={() => setReverseTarget(record)}>
                                            冲正
                                        </Button>
                                    )}
                                </Space>
                            ),
                        },
                    ]}
                />
            </Card>

            <Modal
                title={`冲正佣金 ${reverseTarget?.billingOrderId ?? ""}`}
                open={reverseTarget !== null}
                onOk={() => void submitReverse()}
                onCancel={() => setReverseTarget(null)}
                destroyOnHidden
            >
                <Space direction="vertical" style={{ width: "100%" }}>
                    <div>
                        将写入一条反向记录（轮次 -{reverseTarget?.settlementRound}），原流水保留不篡改。
                    </div>
                    <div>
                        冲正金额：<strong>¥{microToYuan(-(reverseTarget?.commissionMicrocredits ?? 0))}</strong>
                    </div>
                    <Input.TextArea
                        rows={3}
                        placeholder="冲正理由（必填，写入审计）"
                        value={reverseReason}
                        onChange={(e) => setReverseReason(e.target.value)}
                    />
                </Space>
            </Modal>

            {traceOrderId && <OrderTraceModal orderId={traceOrderId} api={api} onClose={() => setTraceOrderId(null)} />}
        </Space>
    );
}

// ── 订单全链路追踪 ────────────────────────────────────────────
export function OrderTraceModal({ orderId, api, onClose }: { orderId: string; api: ApiHelpers; onClose: () => void }) {
    const [trace, setTrace] = useState<OrderTrace | null>(null);
    const [loading, setLoading] = useState(true);

    useEffect(() => {
        let alive = true;
        (async () => {
            try {
                const data = await api.apiGet<OrderTrace>(`/api/admin/merchants/orders/${orderId}/trace`);
                if (alive) setTrace(data);
            } catch (err) {
                message.error(err instanceof Error ? err.message : "加载链路失败");
            } finally {
                if (alive) setLoading(false);
            }
        })();
        return () => {
            alive = false;
        };
    }, [api, orderId]);

    return (
        <Modal title={`订单链路：${orderId}`} open onCancel={onClose} footer={null} width={900} loading={loading}>
            {trace && (
                <Space direction="vertical" style={{ width: "100%" }} size={12}>
                    <div>
                        链条完整性：
                        {trace.chainComplete ? <Tag color="green">完整</Tag> : <Tag color="red">不完整</Tag>}
                        {trace.chainNotes.map((note) => (
                            <div key={note} style={{ color: "#888", fontSize: 12 }}>
                                · {note}
                            </div>
                        ))}
                    </div>
                    <Card size="small" title={`① 订单快照（${trace.order?.status ?? "-"}）`}>
                        <Descriptions size="small" column={2} bordered>
                            <Descriptions.Item label="订单 ID">{String(trace.order?.id ?? "-")}</Descriptions.Item>
                            <Descriptions.Item label="用户">{String(trace.order?.userId ?? "-")}</Descriptions.Item>
                            <Descriptions.Item label="实际消费">¥{microToYuan(Number(trace.order?.actualAmountMicrocredits ?? 0))}</Descriptions.Item>
                            <Descriptions.Item label="状态">{String(trace.order?.status ?? "-")}</Descriptions.Item>
                            <Descriptions.Item label="供货价快照">¥{microToYuan(Number(trace.order?.merchantSupplyPriceMicrocredits ?? 0))}</Descriptions.Item>
                            <Descriptions.Item label="售价快照">¥{microToYuan(Number(trace.order?.merchantSalePriceMicrocredits ?? 0))}</Descriptions.Item>
                        </Descriptions>
                    </Card>
                    <Card size="small" title={`② 扣款流水（${trace.creditEntries.length} 条）`}>
                        {trace.creditEntries.length === 0 ? (
                            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无扣款流水" />
                        ) : (
                            <Table
                                rowKey="id"
                                size="small"
                                pagination={false}
                                dataSource={trace.creditEntries}
                                columns={[
                                    { title: "类型", dataIndex: "type", width: 120 },
                                    { title: "金额", dataIndex: "amountMicrocredits", render: (v: number) => `¥${microToYuan(v)}` },
                                    { title: "可用余额", dataIndex: "availableAfterMicrocredits", render: (v: number) => `¥${microToYuan(v)}` },
                                    { title: "时间", dataIndex: "createdAt", width: 180 },
                                ]}
                            />
                        )}
                    </Card>
                    <Card size="small" title={`③ 佣金与冲正（${trace.commissions.length} 条）`}>
                        {trace.commissions.length === 0 ? (
                            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无佣金记录" />
                        ) : (
                            <Table<MerchantCommissionLedger>
                                rowKey="id"
                                size="small"
                                pagination={false}
                                dataSource={trace.commissions}
                                columns={[
                                    { title: "轮次", dataIndex: "settlementRound", width: 70 },
                                    { title: "佣金", dataIndex: "commissionMicrocredits", render: (v: number) => `¥${microToYuan(v)}` },
                                    { title: "净收益", dataIndex: "platformNetMicrocredits", render: (v: number) => `¥${microToYuan(v)}` },
                                    { title: "状态", dataIndex: "status", width: 90, render: (v: string) => statusTag(v) },
                                    { title: "冲正自", dataIndex: "reversalOfId", width: 140, ellipsis: true },
                                ]}
                            />
                        )}
                    </Card>
                    <Card size="small" title={`④ 审计轨迹（${trace.auditEvents.length} 条）`}>
                        {trace.auditEvents.length === 0 ? (
                            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无审计事件" />
                        ) : (
                            <Table<AuditEvent>
                                rowKey="id"
                                size="small"
                                pagination={false}
                                dataSource={trace.auditEvents}
                                columns={[
                                    { title: "动作", dataIndex: "action", width: 200 },
                                    { title: "主体", dataIndex: "actorUserId", width: 140 },
                                    { title: "说明", dataIndex: "summary" },
                                    { title: "时间", dataIndex: "createdAt", width: 180 },
                                ]}
                            />
                        )}
                    </Card>
                </Space>
            )}
        </Modal>
    );
}

// ── 对账扫描历史 ──────────────────────────────────────────────
export function ReconciliationTab({ api }: { api: ApiHelpers }) {
    const [runs, setRuns] = useState<ReconciliationRun[]>([]);
    const [total, setTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [loading, setLoading] = useState(false);
    const [issuesRun, setIssuesRun] = useState<ReconciliationRun | null>(null);

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const data = await api.apiGet<{ items: ReconciliationRun[]; total: number }>(
                `/api/admin/merchants/reconciliation-runs?page=${page}&limit=20`,
            );
            setRuns(data.items ?? []);
            setTotal(data.total ?? 0);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载失败");
        } finally {
            setLoading(false);
        }
    }, [api, page]);

    useEffect(() => {
        void load();
    }, [load]);

    const trigger = async () => {
        try {
            await api.apiPost("/api/admin/merchants/reconciliation-runs", {});
            message.success("已触发一轮扫描");
            void load();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "触发失败");
        }
    };

    return (
        <Space direction="vertical" style={{ width: "100%" }} size={12}>
            <Card
                size="small"
                title="对账与资损扫描"
                extra={
                    <Space>
                        <span style={{ color: "#888", fontSize: 12 }}>默认每小时自动扫描（CANVAS_MERCHANT_RECONCILE_INTERVAL 可配）</span>
                        <Button size="small" type="primary" onClick={() => void trigger()}>
                            立即扫描
                        </Button>
                    </Space>
                }
            >
                <Table<ReconciliationRun>
                    rowKey="id"
                    size="small"
                    loading={loading}
                    dataSource={runs}
                    pagination={{ current: page, pageSize: 20, total, onChange: setPage, showSizeChanger: false }}
                    columns={[
                        { title: "开始时间", dataIndex: "startedAt", width: 180 },
                        { title: "触发", dataIndex: "trigger", width: 80, render: (v: string) => statusTag(v) },
                        { title: "状态", dataIndex: "status", width: 90, render: (v: string) => statusTag(v) },
                        {
                            title: "问题数",
                            dataIndex: "totalCount",
                            width: 100,
                            render: (v: number) => (v > 0 ? <Tag color="red">{v}</Tag> : <Tag color="green">0</Tag>),
                        },
                        {
                            title: "分类",
                            render: (_, r) =>
                                `恒等 ${r.identityCount} / 负佣 ${r.negativeCount} / 重复 ${r.duplicateCount} / 漏记 ${r.missingCount} / 回跳 ${r.regressionCount}`,
                        },
                        {
                            title: "操作",
                            width: 100,
                            render: (_, r) => (
                                <Button size="small" type="link" disabled={r.totalCount === 0} onClick={() => setIssuesRun(r)}>
                                    看明细
                                </Button>
                            ),
                        },
                    ]}
                />
            </Card>
            {issuesRun && <ReconciliationIssuesModal run={issuesRun} api={api} onClose={() => setIssuesRun(null)} />}
        </Space>
    );
}

function ReconciliationIssuesModal({ run, api, onClose }: { run: ReconciliationRun; api: ApiHelpers; onClose: () => void }) {
    const [items, setItems] = useState<ReconciliationIssue[]>([]);
    const [loading, setLoading] = useState(true);

    useEffect(() => {
        let alive = true;
        (async () => {
            try {
                const data = await api.apiGet<{ items: ReconciliationIssue[] }>(
                    `/api/admin/merchants/reconciliation-runs/${run.id}/issues?limit=200`,
                );
                if (alive) setItems(data.items ?? []);
            } catch (err) {
                message.error(err instanceof Error ? err.message : "加载明细失败");
            } finally {
                if (alive) setLoading(false);
            }
        })();
        return () => {
            alive = false;
        };
    }, [api, run.id]);

    const kindLabel: Record<string, string> = {
        identity: "恒等式差异",
        negative_commission: "负佣金",
        duplicate_rounds: "重复佣金",
        missing_ledger: "漏记",
        amount_regression: "金额回跳",
    };

    return (
        <Modal title={`扫描明细 ${run.id}`} open onCancel={onClose} footer={null} width={860} loading={loading}>
            <Table<ReconciliationIssue>
                rowKey="id"
                size="small"
                dataSource={items}
                pagination={{ pageSize: 20 }}
                columns={[
                    { title: "类别", dataIndex: "kind", width: 120, render: (v: string) => kindLabel[v] ?? v },
                    { title: "订单", dataIndex: "billingOrderId", width: 160, ellipsis: true },
                    { title: "细分", dataIndex: "issueType", width: 180 },
                    { title: "说明", dataIndex: "detail", ellipsis: true },
                ]}
            />
        </Modal>
    );
}

// ── 审计轨迹 ──────────────────────────────────────────────────
export function MerchantAuditTab({ merchantId, api }: { merchantId: string; api: ApiHelpers }) {
    const [events, setEvents] = useState<AuditEvent[]>([]);
    const [total, setTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [loading, setLoading] = useState(false);

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const data = await api.apiGet<{ events: AuditEvent[]; total: number }>(
                `/api/admin/merchants/${merchantId}/audit-events?page=${page}&limit=20`,
            );
            setEvents(data.events ?? []);
            setTotal(data.total ?? 0);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载失败");
        } finally {
            setLoading(false);
        }
    }, [api, merchantId, page]);

    useEffect(() => {
        void load();
    }, [load]);

    return (
        <Card size="small" title="操作审计（主体 / 时间 / 理由）">
            <Table<AuditEvent>
                rowKey="id"
                size="small"
                loading={loading}
                dataSource={events}
                pagination={{ current: page, pageSize: 20, total, onChange: setPage, showSizeChanger: false }}
                columns={[
                    { title: "时间", dataIndex: "createdAt", width: 180 },
                    { title: "主体", dataIndex: "actorUserId", width: 140 },
                    { title: "动作", dataIndex: "action", width: 220 },
                    { title: "说明", dataIndex: "summary" },
                    { title: "对象", dataIndex: "targetId", width: 160, ellipsis: true },
                ]}
            />
        </Card>
    );
}

// ── 转属历史 ──────────────────────────────────────────────────
export interface AssignmentHistory {
    id: string;
    userId: string;
    fromMerchantId?: string;
    toMerchantId: string;
    actorUserId: string;
    reason?: string;
    createdAt: string;
}

export function AssignmentHistoryList({ userId, api }: { userId: string; api: ApiHelpers }) {
    const [items, setItems] = useState<AssignmentHistory[]>([]);
    const [loading, setLoading] = useState(true);

    useEffect(() => {
        let alive = true;
        (async () => {
            try {
                const data = await api.apiGet<{ items: AssignmentHistory[] }>(
                    `/api/admin/merchants/reassign-history/${userId}?limit=50`,
                );
                if (alive) setItems(data.items ?? []);
            } catch {
                if (alive) setItems([]);
            } finally {
                if (alive) setLoading(false);
            }
        })();
        return () => {
            alive = false;
        };
    }, [api, userId]);

    if (loading) return <div style={{ color: "#888" }}>加载转属历史…</div>;
    if (items.length === 0) return <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="无转属历史" />;
    return (
        <Table<AssignmentHistory>
            rowKey="id"
            size="small"
            pagination={false}
            dataSource={items}
            columns={[
                { title: "时间", dataIndex: "createdAt", width: 180 },
                { title: "从", dataIndex: "fromMerchantId", width: 140, ellipsis: true },
                { title: "到", dataIndex: "toMerchantId", width: 140, ellipsis: true },
                { title: "操作人", dataIndex: "actorUserId", width: 140 },
                { title: "理由", dataIndex: "reason" },
            ]}
        />
    );
}
