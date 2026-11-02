import { Button, Card, Form, Input, Modal, Popconfirm, Select, Space, Table, Tabs, Tag, message } from "antd";
import { useCallback, useEffect, useState } from "react";

import { AdminPageFrame } from "./components/admin-shell";
import {
    AssignmentHistoryList,
    MerchantAuditTab,
    MerchantCommissionTab,
    MerchantRateTab,
    ReconciliationTab,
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

interface MerchantSite {
    id: string;
    domain: string;
    status: string;
    verifiedAt?: string | null;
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

async function apiGet<T>(url: string): Promise<T> {
    const res = await fetch(url, { credentials: "include" });
    if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.message || `请求失败（${res.status}）`);
    }
    const body = await res.json();
    return body.data as T;
}

async function apiPost<T>(url: string, payload: unknown): Promise<T> {
    const res = await fetch(url, {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
    });
    if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.message || `请求失败（${res.status}）`);
    }
    const body = await res.json();
    return body.data as T;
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

    const openDetail = async (merchant: Merchant) => {
        try {
            const fresh = await apiGet<Merchant>(`/api/admin/merchants/${merchant.id}`);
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
                <Button type="primary" onClick={() => setCreateOpen(true)}>
                    新建商户
                </Button>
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
                                <Button size="small" onClick={() => void openDetail(record)}>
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
        </AdminPageFrame>
    );
}

function MerchantDetailModal({ merchant, onClose }: { merchant: Merchant; onClose: () => void }) {
    const [sites, setSites] = useState<MerchantSite[]>([]);
    const [members, setMembers] = useState<MerchantMember[]>([]);
    const [customers, setCustomers] = useState<CustomerAssignment[]>([]);
    const [allMerchants, setAllMerchants] = useState<Merchant[]>([]);
    const [domain, setDomain] = useState("");
    const [reassign, setReassign] = useState<{ userId: string; version: number; currentMerchantId?: string; toMerchantId?: string } | null>(null);
    const [reassignReason, setReassignReason] = useState("");

    const loadAll = useCallback(async () => {
        try {
            const [siteList, memberList, customerPage, merchantPage] = await Promise.all([
                apiGet<MerchantSite[]>(`/api/admin/merchants/${merchant.id}/sites`),
                apiGet<MerchantMember[]>(`/api/admin/merchants/${merchant.id}/members`),
                apiGet<{ items: CustomerAssignment[] }>(`/api/admin/merchants/${merchant.id}/customers?limit=50`),
                apiGet<{ items: Merchant[] }>(`/api/admin/merchants?limit=200`),
            ]);
            setSites(siteList);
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

    const registerSite = async () => {
        if (!domain.trim()) {
            message.warning("请输入域名");
            return;
        }
        try {
            await apiPost("/api/admin/merchants/sites", { merchantId: merchant.id, domain });
            message.success("域名已登记（待验证）");
            setDomain("");
            void loadAll();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "登记失败");
        }
    };

    const setSiteStatus = async (site: MerchantSite, status: string) => {
        try {
            await apiPost(`/api/admin/merchants/sites/${site.id}/status`, { status });
            message.success("站点状态已更新");
            void loadAll();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "操作失败");
        }
    };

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
            <Card size="small" title="站点域名" style={{ marginBottom: 12 }}>
                <Space.Compact style={{ width: "100%", marginBottom: 8 }}>
                    <Input value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="shop.example.com" />
                    <Button onClick={() => void registerSite()}>登记</Button>
                </Space.Compact>
                <Table<MerchantSite>
                    rowKey="id"
                    size="small"
                    pagination={false}
                    dataSource={sites}
                    columns={[
                        { title: "域名", dataIndex: "domain" },
                        { title: "状态", dataIndex: "status", render: (v: string) => statusTag(v) },
                        {
                            title: "操作",
                            render: (_, record) => (
                                <Space>
                                    {record.status !== "verified" && (
                                        <Button size="small" type="link" onClick={() => void setSiteStatus(record, "verified")}>
                                            标记已验证
                                        </Button>
                                    )}
                                    {record.status !== "disabled" && (
                                        <Button size="small" type="link" danger onClick={() => void setSiteStatus(record, "disabled")}>
                                            停用
                                        </Button>
                                    )}
                                </Space>
                            ),
                        },
                    ]}
                />
            </Card>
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
