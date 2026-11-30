import { Alert, Button, Card, Form, Input, Modal, Popconfirm, Select, Space, Table, Tabs, Tag, message } from "antd";
import { useCallback, useEffect, useState } from "react";

import { AdminPageFrame } from "./components/admin-shell";
import {
    AssignmentHistoryList,
    MerchantAuditTab,
    MerchantCommissionTab,
    MerchantRateTab,
    MerchantSitesTab,
    ReconciliationTab,
    formattedSiteTime,
    type MerchantSiteView,
} from "./merchant-detail-tabs";

// M2 最小商户管理页：商户列表 + 新建 + 详情（域名/成员/客户/转属）。
// 仅平台管理员可访问（后端服务层强制判定，前端不做权限假设）。

interface Merchant {
    id: string;
    name: string;
    slug: string;
    kind: string;
    status: string;
    note?: string;
    commissionBps?: number;
}

interface MerchantMember {
    id: string;
    userId: string;
    role: string;
    status: string;
}

interface CustomerAssignment {
    userId: string;
    merchantId: string;
    version: number;
    assignedAt: string;
}

// 后端错误响应体是 {code, data:null, msg, reason?}，文案字段叫 msg 不是 message。
// 只读 message 会把「驳回必须填理由」这类业务提示全部吞成「请求失败（400）」，
// 审核人拿不到可操作的错误原因，因此 msg 优先、message 兜底。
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

async function apiPost<T>(url: string, payload: unknown): Promise<T> {
    return request<T>(url, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
    });
}

const statusTag = (status: string) => {
    const map: Record<string, { color: string; text: string }> = {
        active: { color: "green", text: "启用" },
        disabled: { color: "red", text: "停用" },
        verified: { color: "green", text: "已验证" },
        pending: { color: "orange", text: "待验证" },
        owner: { color: "blue", text: "Owner" },
        manager: { color: "cyan", text: "Manager" },
        platform_self: { color: "purple", text: "平台自营" },
        resident: { color: "geekblue", text: "入驻" },
    };
    const item = map[status] || { color: "default", text: status };
    return <Tag color={item.color}>{item.text}</Tag>;
};

export function AdminMerchantsPage() {
    const [merchants, setMerchants] = useState<Merchant[]>([]);
    const [total, setTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [loading, setLoading] = useState(false);
    const [createOpen, setCreateOpen] = useState(false);
    const [detail, setDetail] = useState<Merchant | null>(null);
    const [queueOpen, setQueueOpen] = useState(false);
    const [createForm] = Form.useForm();

    const load = useCallback(async (targetPage: number) => {
        setLoading(true);
        try {
            const data = await apiGet<{ items: Merchant[]; total: number }>(`/api/admin/merchants?page=${targetPage}&limit=20`);
            setMerchants(data.items);
            setTotal(data.total);
            setPage(targetPage);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载失败");
        } finally {
            setLoading(false);
        }
    }, []);

    useEffect(() => {
        void load(1);
    }, [load]);

    const openDetail = async (merchantId: string) => {
        try {
            const fresh = await apiGet<Merchant>(`/api/admin/merchants/${merchantId}`);
            setDetail(fresh);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载失败");
        }
    };

    const submitCreate = async () => {
        try {
            const values = await createForm.validateFields();
            await apiPost("/api/admin/merchants", values);
            message.success("商户已创建");
            setCreateOpen(false);
            createForm.resetFields();
            void load(1);
        } catch (err) {
            if (err instanceof Error) message.error(err.message);
        }
    };

    const toggleStatus = async (merchant: Merchant) => {
        const next = merchant.status === "active" ? "disabled" : "active";
        try {
            await apiPost(`/api/admin/merchants/${merchant.id}/status`, { status: next });
            message.success(next === "active" ? "已启用" : "已停用");
            void load(page);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "操作失败");
        }
    };

    return (
        <AdminPageFrame
            title="商户管理"
            description="平台自营与入驻商户；站点域名、成员与客户归属在详情内管理"
            actions={
                <Space>
                    <Button onClick={() => setQueueOpen(true)}>域名审核队列</Button>
                    <Button type="primary" onClick={() => setCreateOpen(true)}>
                        新建商户
                    </Button>
                </Space>
            }
        >
            <Table<Merchant>
                rowKey="id"
                loading={loading}
                dataSource={merchants}
                pagination={{ current: page, total, pageSize: 20, onChange: (p) => void load(p) }}
                columns={[
                    { title: "名称", dataIndex: "name" },
                    { title: "标识", dataIndex: "slug" },
                    { title: "类型", dataIndex: "kind", render: (v: string) => statusTag(v) },
                    { title: "状态", dataIndex: "status", render: (v: string) => statusTag(v) },
                    {
                        title: "操作",
                        render: (_, record) => (
                            <Space>
                                <Button size="small" onClick={() => void openDetail(record.id)}>
                                    详情
                                </Button>
                                {record.kind !== "platform_self" && (
                                    <Popconfirm title={record.status === "active" ? "确认停用该商户？" : "确认启用该商户？"} onConfirm={() => void toggleStatus(record)}>
                                        <Button size="small" danger={record.status === "active"}>
                                            {record.status === "active" ? "停用" : "启用"}
                                        </Button>
                                    </Popconfirm>
                                )}
                            </Space>
                        ),
                    },
                ]}
            />
            <Modal title="新建入驻商户" open={createOpen} onOk={() => void submitCreate()} onCancel={() => setCreateOpen(false)} destroyOnHidden>
                <Form form={createForm} layout="vertical">
                    <Form.Item name="name" label="商户名称" rules={[{ required: true, message: "请输入商户名称" }]}>
                        <Input maxLength={120} />
                    </Form.Item>
                    <Form.Item name="slug" label="标识（小写字母/数字/中划线）" rules={[{ required: true, message: "请输入商户标识" }]}>
                        <Input maxLength={60} placeholder="例如 resident-jia" />
                    </Form.Item>
                    <Form.Item name="note" label="备注">
                        <Input.TextArea rows={2} maxLength={500} />
                    </Form.Item>
                </Form>
            </Modal>
            {detail && <MerchantDetailModal merchant={detail} onClose={() => setDetail(null)} />}
            {queueOpen && (
                <SiteReviewQueueModal
                    onClose={() => setQueueOpen(false)}
                    onOpenMerchant={(merchantId) => {
                        setQueueOpen(false);
                        void openDetail(merchantId);
                    }}
                />
            )}
        </AdminPageFrame>
    );
}

// ── 域名审核队列（只列待审自有域名） ──────────────────────────
//
// 为什么单独做队列而不是只靠商户详情里的页签：商户详情必须知道商户 ID 才能进去，
// 待审域名散在几十个商户里，审核人无法知道该点开哪一个。队列反查商户名并
// 提供跳转，把「谁在等审核」变成一屏可见。
//
// 队列本身不做审核动作：审核需要理由输入 + 令牌/说明核验上下文，详情页签里
// 已经完整具备，两处实现必然产生行为分叉，因此队列只负责发现与跳转。
interface QueueRow extends MerchantSiteView {
    merchantName: string;
    merchantSlug: string;
}

function SiteReviewQueueModal({
    onClose,
    onOpenMerchant,
}: {
    onClose: () => void;
    onOpenMerchant: (merchantId: string) => void;
}) {
    const [rows, setRows] = useState<QueueRow[]>([]);
    const [total, setTotal] = useState(0);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState<string | null>(null);

    const load = useCallback(async () => {
        setLoading(true);
        try {
            // 只看 kind=custom：子域名由平台自动下发，没有待审状态，
            // 不加这个条件会把所有平台子域名也拉回来。
            const data = await apiGet<{ items: QueueRow[]; total: number }>(
                "/api/admin/merchant-sites?kind=custom&status=pending&limit=100",
            );
            setRows(Array.isArray(data.items) ? data.items : []);
            setTotal(data.total ?? 0);
            setError(null);
        } catch (err) {
            setError(err instanceof Error ? err.message : "加载失败");
            setRows([]);
        } finally {
            setLoading(false);
        }
    }, []);

    useEffect(() => {
        void load();
    }, [load]);

    return (
        <Modal
            title={`域名审核队列（待审 ${total} 个）`}
            open
            onCancel={onClose}
            footer={null}
            width={1000}
            destroyOnHidden
        >
            {error ? (
                <Alert
                    type="error"
                    showIcon
                    message="审核队列加载失败"
                    description={error}
                    action={
                        <Button size="small" onClick={() => void load()}>
                            重试
                        </Button>
                    }
                />
            ) : (
                <Table<QueueRow>
                    rowKey="id"
                    size="small"
                    loading={loading}
                    dataSource={rows}
                    pagination={false}
                    scroll={{ x: 900 }}
                    locale={{ emptyText: "当前没有待审核的自有域名申请" }}
                    columns={[
                        {
                            title: "商户",
                            width: 220,
                            render: (_, record) => (
                                <Space direction="vertical" size={0}>
                                    <span>{record.merchantName || "—"}</span>
                                    <span style={{ color: "#999", fontSize: 12 }}>{record.merchantSlug}</span>
                                </Space>
                            ),
                        },
                        { title: "域名", dataIndex: "domain", width: 220, ellipsis: true },
                        {
                            title: "验证令牌",
                            dataIndex: "verifyToken",
                            width: 180,
                            render: (value?: string) =>
                                value ? <code style={{ fontSize: 12 }}>{value}</code> : <span style={{ color: "#bbb" }}>—</span>,
                        },
                        {
                            title: "申请说明",
                            dataIndex: "applicantNote",
                            ellipsis: true,
                            render: (value?: string) => value || <span style={{ color: "#bbb" }}>—</span>,
                        },
                        {
                            title: "提交时间",
                            dataIndex: "requestedAt",
                            width: 170,
                            render: (value: string | null | undefined, record) => formattedSiteTime(value ?? record.createdAt),
                        },
                        {
                            title: "操作",
                            width: 110,
                            render: (_, record) => (
                                <Button
                                    size="small"
                                    type="link"
                                    disabled={!record.merchantId}
                                    onClick={() => record.merchantId && onOpenMerchant(record.merchantId)}
                                >
                                    查看商户
                                </Button>
                            ),
                        },
                    ]}
                />
            )}
        </Modal>
    );
}

function MerchantDetailModal({ merchant, onClose }: { merchant: Merchant; onClose: () => void }) {
    const [members, setMembers] = useState<MerchantMember[]>([]);
    const [customers, setCustomers] = useState<CustomerAssignment[]>([]);
    const [allMerchants, setAllMerchants] = useState<Merchant[]>([]);
    const [reassign, setReassign] = useState<{ userId: string; version: number; currentMerchantId?: string; toMerchantId?: string } | null>(null);
    const [reassignReason, setReassignReason] = useState("");

    // 站点列表已迁到「站点与域名」页签（MerchantSitesTab 自行加载），
    // 概览不再重复拉取——同一份数据两处维护必然出现状态不一致。
    const loadAll = useCallback(async () => {
        try {
            const [memberList, customerPage, merchantPage] = await Promise.all([
                apiGet<MerchantMember[]>(`/api/admin/merchants/${merchant.id}/members`),
                apiGet<{ items: CustomerAssignment[] }>(`/api/admin/merchants/${merchant.id}/customers?limit=50`),
                apiGet<{ items: Merchant[] }>(`/api/admin/merchants?limit=200`),
            ]);
            setMembers(memberList);
            setCustomers(customerPage.items);
            setAllMerchants(merchantPage.items);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载失败");
        }
    }, [merchant.id]);

    useEffect(() => {
        void loadAll();
    }, [loadAll]);

    const submitReassign = async () => {
        if (!reassign || !reassign.toMerchantId) {
            message.warning("请选择目标商户");
            return;
        }
        try {
            await apiPost("/api/admin/merchants/reassign", {
                userId: reassign.userId,
                toMerchantId: reassign.toMerchantId,
                reason: reassignReason,
                expectedVersion: reassign.version,
            });
            message.success("转属成功");
            setReassign(null);
            setReassignReason("");
            void loadAll();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "转属失败");
        }
    };

    const api = { apiGet, apiPost };

    return (
        <Modal title={`商户详情：${merchant.name}（${merchant.slug}）`} open onCancel={onClose} footer={null} width={1000}>
            <Tabs
                defaultActiveKey="overview"
                items={[
                    {
                        key: "overview",
                        label: "概览",
                        children: (
                            <>
            <Card size="small" title="成员" style={{ marginBottom: 12 }}>
                <Table<MerchantMember>
                    rowKey="id"
                    size="small"
                    pagination={false}
                    dataSource={members}
                    columns={[
                        { title: "用户 ID", dataIndex: "userId" },
                        { title: "角色", dataIndex: "role", render: (v: string) => statusTag(v) },
                        { title: "状态", dataIndex: "status", render: (v: string) => statusTag(v) },
                    ]}
                />
            </Card>
            <Card size="small" title="客户归属">
                <Table<CustomerAssignment>
                    rowKey="userId"
                    size="small"
                    pagination={false}
                    dataSource={customers}
                    columns={[
                        { title: "用户 ID", dataIndex: "userId" },
                        { title: "归属版本", dataIndex: "version" },
                        { title: "归属时间", dataIndex: "assignedAt" },
                        {
                            title: "操作",
                            render: (_, record) => (
                                <Button
                                    size="small"
                                    type="link"
                                    onClick={() =>
                                        setReassign({
                                            userId: record.userId,
                                            version: record.version,
                                            currentMerchantId: record.merchantId,
                                            toMerchantId: undefined,
                                        })
                                    }
                                >
                                    转属
                                </Button>
                            ),
                        },
                    ]}
                />
            </Card>
                            </>
                        ),
                    },
                    {
                        key: "sites",
                        label: "站点与域名",
                        children: (
                            <MerchantSitesTab merchantId={merchant.id} api={api} onChanged={() => void loadAll()} />
                        ),
                    },
                    {
                        key: "rate",
                        label: "费率 / VIP",
                        children: (
                            <MerchantRateTab
                                merchantId={merchant.id}
                                commissionBps={merchant.commissionBps ?? 0}
                                api={api}
                                onChanged={() => void loadAll()}
                            />
                        ),
                    },
                    {
                        key: "commissions",
                        label: "收益 / 佣金",
                        children: <MerchantCommissionTab merchantId={merchant.id} api={api} />,
                    },
                    {
                        key: "reconciliation",
                        label: "对账扫描",
                        children: <ReconciliationTab api={api} />,
                    },
                    {
                        key: "audit",
                        label: "审计轨迹",
                        children: <MerchantAuditTab merchantId={merchant.id} api={api} />,
                    },
                ]}
            />
            <Modal
                title={`转属客户 ${reassign?.userId ?? ""}`}
                open={reassign !== null}
                onOk={() => void submitReassign()}
                onCancel={() => setReassign(null)}
                destroyOnHidden
            >
                <Space direction="vertical" style={{ width: "100%" }}>
                    <Select
                        style={{ width: "100%" }}
                        placeholder="目标商户（不能是当前所属商户）"
                        value={reassign?.toMerchantId}
                        onChange={(v) => setReassign((prev) => (prev ? { ...prev, toMerchantId: v } : prev))}
                        options={allMerchants
                            .filter((m) => m.id !== reassign?.currentMerchantId && m.status === "active")
                            .map((m) => ({ value: m.id, label: `${m.name}（${m.slug}${m.kind === "platform_self" ? "，平台自营" : ""}）` }))}
                    />
                    <Input.TextArea value={reassignReason} onChange={(e) => setReassignReason(e.target.value)} placeholder="转属原因（必填，写入审计）" rows={2} />
                    <span>归属版本：{reassign?.version}（并发变更将拒绝提交）</span>
                    {reassign?.userId && (
                        <Card size="small" title="该客户转属历史（验收门槛：转属前后报表正确）">
                            <AssignmentHistoryList userId={reassign.userId} api={api} />
                        </Card>
                    )}
                </Space>
            </Modal>
        </Modal>
    );
}
