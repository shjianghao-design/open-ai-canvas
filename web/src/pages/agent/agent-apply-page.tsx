import { Alert, Button, Card, Descriptions, Form, Input, Space, Steps, Tag, Typography, message } from "antd";
import { useCallback, useEffect, useState } from "react";

import {
    checkSubdomain,
    getAgentStatus,
    submitAgentApplication,
    withdrawAgentApplication,
    type AgentStatus,
    type SubmitApplicationInput,
} from "@/services/api/merchant-agent";

// 代理加盟页（/agent）。
//
// 三种状态互斥展示：
//   1. 已是代理 → 展示专属域名 + 折扣 + 入口
//   2. 审核中   → 展示提交内容 + 撤回按钮
//   3. 未申请 / 被拒 / 已撤回 → 展示申请表单（被拒时先显示拒绝原因）
//
// 子域名输入做防抖预检：失焦时调 /agent/subdomain/check，
// 把「格式不对 / 保留词 / 已占用」三类原因直接显示在输入框下方，
// 避免用户填完表单提交才被打回。

const { Paragraph, Text } = Typography;

const STATUS_LABEL: Record<string, { text: string; color: string }> = {
    pending: { text: "审核中", color: "processing" },
    approved: { text: "已通过", color: "success" },
    rejected: { text: "未通过", color: "error" },
    withdrawn: { text: "已撤回", color: "default" },
};

export function AgentApplyPage() {
    const [status, setStatus] = useState<AgentStatus | null>(null);
    const [loading, setLoading] = useState(true);
    const [submitting, setSubmitting] = useState(false);
    const [error, setError] = useState<string>("");
    const [subdomainState, setSubdomainState] = useState<{ checking: boolean; available?: boolean; reason?: string; domain?: string }>({ checking: false });
    const [form] = Form.useForm<SubmitApplicationInput>();

    const load = useCallback(async () => {
        setLoading(true);
        setError("");
        try {
            const data = await getAgentStatus();
            setStatus(data);
            if (data.suggestedSubdomain) {
                form.setFieldValue("requestedSubdomain", data.suggestedSubdomain);
            }
        } catch (err) {
            setError(err instanceof Error ? err.message : "加载失败");
        } finally {
            setLoading(false);
        }
    }, [form]);

    useEffect(() => {
        void load();
    }, [load]);

    const handleSubdomainBlur = useCallback(async (value: string) => {
        const sub = value?.trim().toLowerCase();
        if (!sub) {
            setSubdomainState({ checking: false });
            return;
        }
        setSubdomainState({ checking: true });
        try {
            const result = await checkSubdomain(sub);
            setSubdomainState({ checking: false, available: result.available, reason: result.reason, domain: result.domain });
        } catch (err) {
            setSubdomainState({ checking: false, reason: err instanceof Error ? err.message : "校验失败" });
        }
    }, []);

    const handleSubmit = useCallback(
        async (values: SubmitApplicationInput) => {
            setSubmitting(true);
            try {
                await submitAgentApplication({ ...values, requestedSubdomain: values.requestedSubdomain.trim().toLowerCase() });
                message.success("申请已提交，请等待审核");
                await load();
            } catch (err) {
                message.error(err instanceof Error ? err.message : "提交失败");
            } finally {
                setSubmitting(false);
            }
        },
        [load],
    );

    const handleWithdraw = useCallback(
        async (id: string) => {
            try {
                await withdrawAgentApplication(id);
                message.success("已撤回申请");
                await load();
            } catch (err) {
                message.error(err instanceof Error ? err.message : "撤回失败");
            }
        },
        [load],
    );

    if (loading) {
        return <Card loading bordered={false} />;
    }
    if (error) {
        return <Alert type="error" showIcon message="加载代理信息失败" description={error} />;
    }

    // 1. 已是代理
    if (status?.agentMerchant) {
        const sub = status.subdomain;
        return (
            <Space direction="vertical" size="large" style={{ width: "100%" }}>
                <Card title="你已是代理商" bordered={false}>
                    <Descriptions column={1} size="small">
                        <Descriptions.Item label="代理名称">{status.agentMerchant.name}</Descriptions.Item>
                        <Descriptions.Item label="专属域名">
                            {sub ? (
                                <a href={`https://${sub.domain}`} target="_blank" rel="noreferrer">
                                    {sub.domain}
                                </a>
                            ) : (
                                <Text type="secondary">待配置（请联系平台运营）</Text>
                            )}
                        </Descriptions.Item>
                        <Descriptions.Item label="代理折扣">
                            {status.application?.grantedVipBps ? `${(status.application.grantedVipBps / 1000).toFixed(2)} 折` : "八五折"}
                        </Descriptions.Item>
                    </Descriptions>
                    <Paragraph type="secondary" style={{ marginTop: 16, marginBottom: 0 }}>
                        把专属域名分享给客户，客户在该域名注册后会归属到你名下，你在商户后台可以看到客户与收益。
                    </Paragraph>
                    <Space style={{ marginTop: 16 }}>
                        <Button type="primary" href="/merchant">
                            进入商户后台
                        </Button>
                    </Space>
                </Card>
            </Space>
        );
    }

    const app = status?.application;

    // 2. 审核中
    if (app?.status === "pending") {
        return (
            <Card title="申请审核中" bordered={false}>
                <Steps
                    size="small"
                    current={1}
                    items={[{ title: "提交申请" }, { title: "平台审核" }, { title: "开通" }]}
                    style={{ marginBottom: 24 }}
                />
                <Descriptions column={1} size="small" bordered>
                    <Descriptions.Item label="申请人">{app.applicantName}</Descriptions.Item>
                    <Descriptions.Item label="联系电话">{app.contactPhone || "—"}</Descriptions.Item>
                    <Descriptions.Item label="联系邮箱">{app.contactEmail || "—"}</Descriptions.Item>
                    <Descriptions.Item label="申请子域名">{app.requestedSubdomain}</Descriptions.Item>
                    <Descriptions.Item label="提交时间">{new Date(app.createdAt).toLocaleString()}</Descriptions.Item>
                </Descriptions>
                <Button danger style={{ marginTop: 16 }} onClick={() => void handleWithdraw(app.id)}>
                    撤回申请
                </Button>
            </Card>
        );
    }

    // 3. 申请表单（未申请 / 被拒 / 已撤回）
    return (
        <Space direction="vertical" size="large" style={{ width: "100%" }}>
            {app?.status === "rejected" && (
                <Alert
                    type="warning"
                    showIcon
                    message="上次申请未通过"
                    description={app.reviewNote ? `原因：${app.reviewNote}` : "你可以修改资料后重新提交。"}
                />
            )}
            <Card title="申请成为代理商" bordered={false}>
                <Paragraph type="secondary">
                    成为代理商后，你会获得一个专属子域名和八五折的进货折扣。把域名分享给客户，客户在专属域名注册即归属你名下。
                </Paragraph>
                <Form form={form} layout="vertical" onFinish={handleSubmit} requiredMark>
                    <Form.Item name="applicantName" label="申请人姓名" rules={[{ required: true, message: "请填写姓名" }]}>
                        <Input placeholder="真实姓名或称呼" maxLength={80} />
                    </Form.Item>
                    <Form.Item name="contactPhone" label="联系电话" rules={[{ required: true, message: "请填写联系电话" }]}>
                        <Input placeholder="便于审核联系" maxLength={32} />
                    </Form.Item>
                    <Form.Item
                        name="contactEmail"
                        label="联系邮箱"
                        rules={[
                            { required: true, message: "请填写邮箱" },
                            { type: "email", message: "邮箱格式不正确" },
                        ]}
                    >
                        <Input placeholder="审核结果会发到这里" maxLength={160} />
                    </Form.Item>
                    <Form.Item name="company" label="公司 / 团队（选填）">
                        <Input maxLength={160} />
                    </Form.Item>
                    <Form.Item
                        name="requestedSubdomain"
                        label="想要的子域名"
                        extra={
                            subdomainState.checking
                                ? "校验中…"
                                : subdomainState.available === true
                                  ? `可用：${subdomainState.domain}`
                                  : subdomainState.reason
                                    ? subdomainState.reason
                                    : "5-20 位小写字母、数字或连字符，不能以连字符开头或结尾"
                        }
                        validateStatus={subdomainState.available === false && !subdomainState.checking ? "error" : undefined}
                        rules={[
                            { required: true, message: "请填写子域名" },
                            { pattern: /^[a-z0-9][a-z0-9-]{3,18}[a-z0-9]$/, message: "5-20 位小写字母、数字或连字符，首尾不能是连字符" },
                        ]}
                    >
                        <Input placeholder="例如 xiaowang" maxLength={20} onBlur={(e) => void handleSubdomainBlur(e.target.value)} addonAfter=".你的站点域名" />
                    </Form.Item>
                    <Form.Item name="reason" label="申请说明" rules={[{ required: true, message: "请简单说明你的推广计划" }]}>
                        <Input.TextArea rows={4} maxLength={1000} showCount placeholder="例如：我有 2000 人的设计社群，计划通过专属链接推广" />
                    </Form.Item>
                    <Button type="primary" htmlType="submit" loading={submitting}>
                        提交申请
                    </Button>
                </Form>
            </Card>
        </Space>
    );
}
