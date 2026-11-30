import { Button, Card, Descriptions, Drawer, Input, Modal, Popconfirm, Space, Table, Tabs, Tag, Typography, message } from "antd";
import { useCallback, useEffect, useState } from "react";

import { AdminPageFrame } from "./components/admin-shell";
import {
    addReservedSubdomain,
    approveMerchantApplication,
    listMerchantApplications,
    listReservedSubdomains,
    rejectMerchantApplication,
    removeReservedSubdomain,
    type MerchantApplication,
    type ReservedSubdomain,
} from "@/services/api/merchant-agent";

// 代理申请审核（/admin/merchant-applications）。
//
// 两个 Tab：
//   1. 申请审核：按状态筛选，通过时可改子域名（运营可拒绝申请人填的、给一个更合适的）
//   2. 保留词：内置词不可删（删了也不生效，代码有兜底），这里只管理运营自定义词
//
// 审核通过是重操作（建商户 + 建成员 + 登记站点），因此通过前弹确认框，
// 并把「将下发的完整域名」显示清楚，避免误点。

const { Text, Paragraph } = Typography;

const STATUS_TAG: Record<string, { text: string; color: string }> = {
    pending: { text: "待审核", color: "processing" },
    approved: { text: "已通过", color: "success" },
    rejected: { text: "已拒绝", color: "error" },
    withdrawn: { text: "已撤回", color: "default" },
};

export function AdminMerchantApplicationsPage() {
    const [status, setStatus] = useState<string>("pending");
    const [items, setItems] = useState<MerchantApplication[]>([]);
    const [total, setTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [loading, setLoading] = useState(false);
    const [detail, setDetail] = useState<MerchantApplication | null>(null);
    const [approving, setApproving] = useState<MerchantApplication | null>(null);
    const [approveSubdomain, setApproveSubdomain] = useState("");
    const [approveNote, setApproveNote] = useState("");
    const [rejecting, setRejecting] = useState<MerchantApplication | null>(null);
    const [rejectNote, setRejectNote] = useState("");
    const [busy, setBusy] = useState(false);

    const [reserved, setReserved] = useState<ReservedSubdomain[]>([]);
    const [newWord, setNewWord] = useState("");
    const [newNote, setNewNote] = useState("");

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const data = await listMerchantApplications({ status, page, limit: 20 });
            setItems(data.items ?? []);
            setTotal(data.total ?? 0);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载失败");
        } finally {
            setLoading(false);
        }
    }, [status, page]);

    const loadReserved = useCallback(async () => {
        try {
            const data = await listReservedSubdomains();
            setReserved(data.items ?? []);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载保留词失败");
        }
    }, []);

    useEffect(() => {
        void load();
    }, [load]);

    useEffect(() => {
        void loadReserved();
    }, [loadReserved]);

    const doApprove = useCallback(async () => {
        if (!approving) return;
        setBusy(true);
        try {
            await approveMerchantApplication(approving.id, {
                subdomain: approveSubdomain.trim().toLowerCase(),
                reviewNote: approveNote.trim(),
            });
            message.success("已通过，代理商户与站点已创建");
            setApproving(null);
            setApproveSubdomain("");
            setApproveNote("");
            await load();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "审核失败");
        } finally {
            setBusy(false);
        }
    }, [approving, approveSubdomain, approveNote, load]);

    const doReject = useCallback(async () => {
        if (!rejecting) return;
        if (!rejectNote.trim()) {
            message.warning("请填写拒绝原因");
            return;
        }
        setBusy(true);
        try {
            await rejectMerchantApplication(rejecting.id, rejectNote.trim());
            message.success("已拒绝");
            setRejecting(null);
            setRejectNote("");
            await load();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "操作失败");
        } finally {
            setBusy(false);
        }
    }, [rejecting, rejectNote, load]);

    const columns = [
        { title: "申请人", dataIndex: "applicantName", width: 120 },
        { title: "联系邮箱", dataIndex: "contactEmail", width: 200 },
        { title: "联系电话", dataIndex: "contactPhone", width: 140 },
        { title: "申请子域名", dataIndex: "requestedSubdomain", width: 160 },
        {
            title: "状态",
            dataIndex: "status",
            width: 100,
            render: (value: string) => {
                const tag = STATUS_TAG[value] ?? { text: value, color: "default" };
                return <Tag color={tag.color}>{tag.text}</Tag>;
            },
        },
        {
            title: "提交时间",
            dataIndex: "createdAt",
            width: 180,
            render: (value: string) => new Date(value).toLocaleString(),
        },
        {
            title: "操作",
            width: 220,
            render: (_: unknown, row: MerchantApplication) => (
                <Space size="small">
                    <Button size="small" onClick={() => setDetail(row)}>
                        详情
                    </Button>
                    {row.status === "pending" && (
                        <>
                            <Button
                                size="small"
                                type="primary"
                                onClick={() => {
                                    setApproving(row);
                                    setApproveSubdomain(row.requestedSubdomain);
                                    setApproveNote("");
                                }}
                            >
                                通过
                            </Button>
                            <Button size="small" danger onClick={() => setRejecting(row)}>
                                拒绝
                            </Button>
                        </>
                    )}
                </Space>
            ),
        },
    ];

    return (
        <AdminPageFrame title="代理商审核">
            <Tabs
                items={[
                    {
                        key: "applications",
                        label: "申请审核",
                        children: (
                            <Card bordered={false}>
                                <Space style={{ marginBottom: 16 }}>
                                    {["pending", "approved", "rejected", "withdrawn", ""].map((value) => (
                                        <Button
                                            key={value || "all"}
                                            type={status === value ? "primary" : "default"}
                                            onClick={() => {
                                                setStatus(value);
                                                setPage(1);
                                            }}
                                        >
                                            {value ? STATUS_TAG[value]?.text ?? value : "全部"}
                                        </Button>
                                    ))}
                                </Space>
                                <Table
                                    rowKey="id"
                                    size="small"
                                    loading={loading}
                                    columns={columns}
                                    dataSource={items}
                                    pagination={{
                                        current: page,
                                        pageSize: 20,
                                        total,
                                        onChange: setPage,
                                        showTotal: (n) => `共 ${n} 条`,
                                    }}
                                />
                            </Card>
                        ),
                    },
                    {
                        key: "reserved",
                        label: "子域名保留词",
                        children: (
                            <Card bordered={false}>
                                <Paragraph type="secondary">
                                    保留词不可被代理申请。系统内置词（www / api / admin 等）由代码兜底，即使这里删掉也依然生效；
                                    这里管理的是运营自定义的额外保留词。
                                </Paragraph>
                                <Space style={{ marginBottom: 16 }}>
                                    <Input placeholder="保留词，如 brandname" value={newWord} onChange={(e) => setNewWord(e.target.value)} style={{ width: 220 }} />
                                    <Input placeholder="备注（选填）" value={newNote} onChange={(e) => setNewNote(e.target.value)} style={{ width: 220 }} />
                                    <Button
                                        type="primary"
                                        onClick={async () => {
                                            if (!newWord.trim()) return;
                                            try {
                                                await addReservedSubdomain(newWord.trim().toLowerCase(), newNote.trim());
                                                setNewWord("");
                                                setNewNote("");
                                                await loadReserved();
                                                message.success("已添加");
                                            } catch (err) {
                                                message.error(err instanceof Error ? err.message : "添加失败");
                                            }
                                        }}
                                    >
                                        添加
                                    </Button>
                                </Space>
                                <Table
                                    rowKey="word"
                                    size="small"
                                    dataSource={reserved}
                                    pagination={{ pageSize: 30, showTotal: (n) => `共 ${n} 个` }}
                                    columns={[
                                        { title: "保留词", dataIndex: "word", width: 200 },
                                        { title: "备注", dataIndex: "note" },
                                        {
                                            title: "操作",
                                            width: 100,
                                            render: (_: unknown, row: ReservedSubdomain) => (
                                                <Popconfirm
                                                    title="删除这个保留词？"
                                                    description="内置词删除后依然生效。"
                                                    onConfirm={async () => {
                                                        try {
                                                            await removeReservedSubdomain(row.word);
                                                            await loadReserved();
                                                            message.success("已删除");
                                                        } catch (err) {
                                                            message.error(err instanceof Error ? err.message : "删除失败");
                                                        }
                                                    }}
                                                >
                                                    <Button size="small" danger>
                                                        删除
                                                    </Button>
                                                </Popconfirm>
                                            ),
                                        },
                                    ]}
                                />
                            </Card>
                        ),
                    },
                ]}
            />

            <Drawer title="申请详情" open={!!detail} onClose={() => setDetail(null)} width={520}>
                {detail && (
                    <Descriptions column={1} size="small" bordered>
                        <Descriptions.Item label="申请编号">{detail.id}</Descriptions.Item>
                        <Descriptions.Item label="申请人">{detail.applicantName}</Descriptions.Item>
                        <Descriptions.Item label="用户 ID">{detail.userId}</Descriptions.Item>
                        <Descriptions.Item label="联系电话">{detail.contactPhone || "—"}</Descriptions.Item>
                        <Descriptions.Item label="联系邮箱">{detail.contactEmail || "—"}</Descriptions.Item>
                        <Descriptions.Item label="公司 / 团队">{detail.company || "—"}</Descriptions.Item>
                        <Descriptions.Item label="申请子域名">{detail.requestedSubdomain}</Descriptions.Item>
                        <Descriptions.Item label="申请说明">{detail.reason || "—"}</Descriptions.Item>
                        <Descriptions.Item label="状态">
                            <Tag color={STATUS_TAG[detail.status]?.color}>{STATUS_TAG[detail.status]?.text ?? detail.status}</Tag>
                        </Descriptions.Item>
                        {detail.grantedSubdomain && <Descriptions.Item label="下发子域名">{detail.grantedSubdomain}</Descriptions.Item>}
                        {detail.merchantId && <Descriptions.Item label="代理商户 ID">{detail.merchantId}</Descriptions.Item>}
                        {detail.reviewNote && <Descriptions.Item label="审核备注">{detail.reviewNote}</Descriptions.Item>}
                        <Descriptions.Item label="提交时间">{new Date(detail.createdAt).toLocaleString()}</Descriptions.Item>
                    </Descriptions>
                )}
            </Drawer>

            <Modal
                title="通过申请"
                open={!!approving}
                onCancel={() => setApproving(null)}
                onOk={() => void doApprove()}
                confirmLoading={busy}
                okText="确认通过"
            >
                <Space direction="vertical" style={{ width: "100%" }}>
                    <Text>将创建代理商户并下发专属域名：</Text>
                    <Input value={approveSubdomain} onChange={(e) => setApproveSubdomain(e.target.value)} addonAfter=".子域名后缀" />
                    <Text type="secondary">代理折扣固定为八五折。供货价请通过后在商户详情里配置。</Text>
                    <Input.TextArea placeholder="审核备注（选填）" value={approveNote} onChange={(e) => setApproveNote(e.target.value)} rows={3} />
                </Space>
            </Modal>

            <Modal
                title="拒绝申请"
                open={!!rejecting}
                onCancel={() => setRejecting(null)}
                onOk={() => void doReject()}
                confirmLoading={busy}
                okText="确认拒绝"
                okButtonProps={{ danger: true }}
            >
                <Input.TextArea placeholder="拒绝原因（必填，会通知申请人）" value={rejectNote} onChange={(e) => setRejectNote(e.target.value)} rows={4} />
            </Modal>
        </AdminPageFrame>
    );
}
