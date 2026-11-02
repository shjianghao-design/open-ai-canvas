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

async function apiGet<T>(url: string): Promise<T> {
    const res = await fetch(url, { credentials: "include" });
    if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.message || `请求失败（${res.status}）`);
    }
    const body = await res.json();
    return body.data as T;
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
