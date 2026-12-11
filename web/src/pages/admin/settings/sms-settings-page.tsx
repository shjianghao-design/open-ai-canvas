import { App, Button, Input } from "antd";
import { AlertCircle, CheckCircle2, Pencil, Plus, RefreshCw, Send, ShieldAlert, Smartphone, Trash2 } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { Select } from "@/components/ui/base/select";
import { fetchPluginRuntimeState } from "@/services/api/plugins";
import {
    createSmsChannel,
    deleteSmsChannel,
    formatSmsDuration,
    listSmsChannels,
    listSmsRecords,
    maskSmsPhone,
    smsChannelBlockers,
    smsPluginIDs,
    smsProviderLabels,
    smsPurposes,
    smsPurposeLabels,
    smsRecordStateLabels,
    smsSceneReady,
    testSmsChannel,
    updateSmsChannel,
    type SmsChannel,
    type SmsChannelInput,
    type SmsProvider,
    type SmsPurpose,
    type SmsRecord,
    type SmsRecordState,
} from "@/services/api/sms";
import { getVerificationPolicy } from "@/services/api/verification";
import { AdminPageFrame } from "@/pages/admin/components/admin-shell";
import { AdminDataTable, AdminRowActions, AdminStatusBadge, AdminTableEmpty, PaginationBar, SettingsSectionCard, type AdminRowAction } from "@/pages/admin/components/admin-ui";

import { SmsChannelDrawer } from "./components/sms-channel-drawer";

const recordStateOptions = [
    { value: "", label: "全部状态" },
    { value: "accepted", label: "已受理" },
    { value: "rejected", label: "已拒绝" },
    { value: "unknown", label: "结果未知" },
];

function formatTime(value: string) {
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? "—" : date.toLocaleString("zh-CN", { hour12: false });
}

/**
 * 短信渠道与发送记录管理页。
 * 页面按“配置 → 试发 → 记录”的顺序排布，因为渠道未就绪时试发与记录都没有意义。
 * 依赖的真实接口见 services/api/sms.ts；设计文档第 10 节的 /sms/routes 尚未落地，选路由 priority 决定。
 */
export default function SmsSettingsPage() {
    const { message, modal } = App.useApp();
    const [channels, setChannels] = useState<SmsChannel[]>([]);
    const [records, setRecords] = useState<SmsRecord[]>([]);
    const [recordTotal, setRecordTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [pageSize, setPageSize] = useState(20);
    const [recordChannel, setRecordChannel] = useState("");
    const [recordState, setRecordState] = useState("");
    const [pluginEnabled, setPluginEnabled] = useState<Record<SmsProvider, boolean>>({ aliyun: false, tencent: false });
    const [loading, setLoading] = useState(true);
    const [refreshing, setRefreshing] = useState(false);
    const [recordsLoading, setRecordsLoading] = useState(false);
    const [loadError, setLoadError] = useState("");
    const [channelError, setChannelError] = useState("");
    const [saving, setSaving] = useState(false);
    const [drawerOpen, setDrawerOpen] = useState(false);
    const [editing, setEditing] = useState<SmsChannel | null>(null);
    const [testTarget, setTestTarget] = useState<SmsChannel | null>(null);
    const [testPhone, setTestPhone] = useState("");
    const [testPurpose, setTestPurpose] = useState<SmsPurpose>("register");
    const [testing, setTesting] = useState(false);
    const requestVersionRef = useRef(0);

    const load = useCallback(async (initial = false, announce = false) => {
        const requestVersion = ++requestVersionRef.current;
        if (initial) setLoading(true);
        else setRefreshing(true);
        setLoadError("");
        try {
            const [channelList, pluginState] = await Promise.all([listSmsChannels(), fetchPluginRuntimeState().catch(() => null)]);
            if (requestVersion !== requestVersionRef.current) return null;
            setChannels(channelList);
            // /plugins/status 的 statuses 是 "enabled"|"disabled" 字符串，不是对象。
            const statuses = pluginState?.statuses ?? {};
            setPluginEnabled({
                aliyun: statuses[smsPluginIDs.aliyun] === "enabled",
                tencent: statuses[smsPluginIDs.tencent] === "enabled",
            });
            if (announce) message.success("已刷新短信渠道状态");
            return channelList;
        } catch (error) {
            if (requestVersion !== requestVersionRef.current) return null;
            setLoadError(error instanceof Error ? error.message : "短信渠道读取失败");
            return null;
        } finally {
            if (requestVersion === requestVersionRef.current) {
                setLoading(false);
                setRefreshing(false);
            }
        }
    }, [message]);

    const loadRecords = useCallback(async () => {
        setRecordsLoading(true);
        setChannelError("");
        try {
            const result = await listSmsRecords({ channelId: recordChannel, state: recordState, page, size: pageSize });
            setRecords(result.items ?? []);
            setRecordTotal(result.total ?? 0);
        } catch (error) {
            setRecords([]);
            setRecordTotal(0);
            setChannelError(error instanceof Error ? error.message : "发送记录读取失败");
        } finally {
            setRecordsLoading(false);
        }
    }, [page, pageSize, recordChannel, recordState]);

    useEffect(() => {
        void load(true);
    }, [load]);

    useEffect(() => {
        void loadRecords();
    }, [loadRecords]);

    /** 存在“启用且插件就绪且含该场景模板”的渠道，才算该场景可用；与后端 sms.Available 口径一致。 */
    const sceneReady = useMemo(() => Object.fromEntries(smsPurposes.map((purpose) => [purpose, smsSceneReady(channels, purpose)])) as Record<SmsPurpose, boolean>, [channels]);

    const anyPluginEnabled = pluginEnabled.aliyun || pluginEnabled.tencent;
    const channelOptions = useMemo(() => [{ value: "", label: "全部渠道" }, ...channels.map((channel) => ({ value: channel.id, label: channel.name }))], [channels]);

    const submitChannel = async (input: SmsChannelInput) => {
        setSaving(true);
        try {
            if (editing) {
                await updateSmsChannel(editing.id, input);
                message.success("已保存渠道");
            } else {
                await createSmsChannel(input);
                message.success("已创建渠道");
            }
            setDrawerOpen(false);
            setEditing(null);
            await load();
        } catch (error) {
            message.error(error instanceof Error ? error.message : "保存渠道失败");
        } finally {
            setSaving(false);
        }
    };

    const removeChannel = (channel: SmsChannel) => {
        modal.confirm({
            title: `删除渠道「${channel.name}」`,
            content: "删除后发送记录仍会保留。启用中的渠道需先停用才能删除。",
            okText: "删除",
            cancelText: "取消",
            okButtonProps: { danger: true },
            onOk: async () => {
                try {
                    await deleteSmsChannel(channel.id);
                    message.success("渠道已删除");
                    await load();
                } catch (error) {
                    message.error(error instanceof Error ? error.message : "删除失败");
                }
            },
        });
    };

    const toggleChannel = async (channel: SmsChannel, enabled: boolean) => {
        if (enabled && !channel.pluginEnabled) {
            message.warning(`请先在插件管理启用「${smsProviderLabels[channel.provider]}」，否则无法启用渠道`);
            return;
        }
        try {
            await updateSmsChannel(channel.id, {
                name: channel.name,
                provider: channel.provider,
                enabled,
                priority: channel.priority,
                dailyLimit: channel.dailyLimit,
                signName: channel.signName,
                appId: channel.appId,
                // 编辑态留空表示保留原密钥；后端要求 ID 与密钥同时为空或同时填写。
                accessId: "",
                accessKey: "",
                templates: channel.templates,
                version: channel.version,
            });
            message.success(enabled ? "渠道已启用" : "渠道已停用");
            const next = await load();
            if (next) warnPolicyWithoutChannel(next);
        } catch (error) {
            message.error(error instanceof Error ? error.message : "操作失败");
        }
    };

    /**
     * 渠道变更后现有策略可能失去发送能力，导致登录/注册页的短信入口点了就失败。
     * 只提示不自动改策略：是否关闭已开放的登录/注册方式，必须由管理员决定。
     */
    const warnPolicyWithoutChannel = (nextChannels: SmsChannel[]) => {
        void getVerificationPolicy()
            .then((policy) => {
                const affected: string[] = [];
                if ((policy.smsRegistration || policy.smsAndEmailRegistration) && !smsSceneReady(nextChannels, "register")) affected.push("手机号注册");
                if (policy.smsLogin && !smsSceneReady(nextChannels, "login")) affected.push("短信验证码登录");
                if (affected.length) {
                    message.warning(`策略中仍开启${affected.join("、")}，但已无可用渠道，相关入口会发送失败。请到「登录与注册」调整。`, 8);
                }
            })
            .catch(() => {
                // 策略读取失败不影响渠道操作结果，错误由登录注册页自行暴露。
            });
    };

    const runTest = async () => {
        if (!testTarget) return;
        const masked = maskSmsPhone(testPhone);
        if (!masked) {
            message.warning("请输入中国大陆手机号（支持 +86）");
            return;
        }
        setTesting(true);
        try {
            const record = await testSmsChannel(testTarget.id, { phone: testPhone, purpose: testPurpose });
            if (record.state === "accepted") message.success(`已提交给服务商，发往 ${masked}`);
            else if (record.state === "rejected") message.error(`服务商拒绝发送：${record.errorCode || "未返回错误码"}`);
            else message.warning("受理结果未知，请勿立即重复发送，可在记录中查看");
            setTestTarget(null);
            setTestPhone("");
            setPage(1);
            await loadRecords();
        } catch (error) {
            message.error(error instanceof Error ? error.message : "试发失败");
            await loadRecords();
        } finally {
            setTesting(false);
        }
    };

    const columns = useMemo(
        () => [
            {
                title: "渠道",
                dataIndex: "name",
                render: (_: unknown, channel: SmsChannel) => (
                    <div className="sms-channel-cell">
                        <strong>{channel.name}</strong>
                        <span>{smsProviderLabels[channel.provider]} · 签名 {channel.signName}</span>
                    </div>
                ),
            },
            {
                title: "状态",
                dataIndex: "enabled",
                width: 168,
                render: (_: unknown, channel: SmsChannel) => {
                    const blockers = smsChannelBlockers(channel);
                    if (channel.enabled && blockers.length === 0) return <AdminStatusBadge label="启用中" tone="success" />;
                    return <AdminStatusBadge label={blockers[0] ?? "已停用"} tone={channel.pluginEnabled ? "neutral" : "warning"} />;
                },
            },
            {
                title: "场景模板",
                dataIndex: "templates",
                render: (_: unknown, channel: SmsChannel) =>
                    channel.templates.length ? (
                        <div className="sms-template-tags">
                            {channel.templates.map((template) => (
                                <span key={template.purpose} className="sms-template-tag">
                                    {smsPurposeLabels[template.purpose] ?? template.purpose} · {template.templateId}
                                </span>
                            ))}
                        </div>
                    ) : (
                        <span className="text-muted-foreground">未配置</span>
                    ),
            },
            { title: "优先级", dataIndex: "priority", width: 90 },
            { title: "日限额", dataIndex: "dailyLimit", width: 100 },
            {
                title: "更新于",
                dataIndex: "updatedAt",
                width: 176,
                render: (value: string) => formatTime(value),
            },
            {
                title: "操作",
                key: "actions",
                width: 220,
                render: (_: unknown, channel: SmsChannel) => {
                    const actions: AdminRowAction[] = [
                        {
                            key: "test",
                            label: "试发",
                            icon: <Send className="size-3.5" />,
                            disabled: !channel.enabled || !channel.pluginEnabled,
                            onClick: () => {
                                setTestTarget(channel);
                                setTestPurpose(channel.templates[0]?.purpose ?? "register");
                            },
                        },
                        {
                            key: "toggle",
                            label: channel.enabled ? "停用" : "启用",
                            icon: channel.enabled ? <ShieldAlert className="size-3.5" /> : <CheckCircle2 className="size-3.5" />,
                            onClick: () => toggleChannel(channel, !channel.enabled),
                        },
                        {
                            key: "delete",
                            label: "删除",
                            icon: <Trash2 className="size-3.5" />,
                            danger: true,
                            disabled: channel.enabled,
                            onClick: () => removeChannel(channel),
                        },
                    ];
                    return (
                        <AdminRowActions
                            primary={{
                                label: "编辑",
                                icon: <Pencil className="size-3.5" />,
                                onClick: () => {
                                    setEditing(channel);
                                    setDrawerOpen(true);
                                },
                            }}
                            actions={actions}
                        />
                    );
                },
            },
        ],
        [channels],
    );

    const recordColumns = useMemo(
        () => [
            { title: "时间", dataIndex: "createdAt", width: 176, render: (value: string) => formatTime(value) },
            { title: "手机号", dataIndex: "maskedPhone", width: 140 },
            {
                title: "场景",
                dataIndex: "purpose",
                width: 120,
                render: (value: string) => {
                    const isTest = value.startsWith("test:");
                    const purpose = (isTest ? value.slice(5) : value) as SmsPurpose;
                    return `${isTest ? "试发 · " : ""}${smsPurposeLabels[purpose] ?? value}`;
                },
            },
            { title: "渠道", dataIndex: "channelName", width: 160 },
            {
                title: "受理状态",
                dataIndex: "state",
                width: 120,
                render: (value: SmsRecordState) => <AdminStatusBadge label={smsRecordStateLabels[value] ?? value} tone={value === "accepted" ? "success" : value === "rejected" ? "error" : "warning"} />,
            },
            { title: "错误码", dataIndex: "errorCode", width: 168, render: (value: string) => value || "—" },
            { title: "耗时", dataIndex: "durationMs", width: 100, render: (value: number) => formatSmsDuration(value) },
            { title: "供应商流水号", dataIndex: "messageId", render: (value: string) => value || "—" },
        ],
        [],
    );

    return (
        <AdminPageFrame
            title="短信服务"
            description="配置短信渠道与场景模板，试发验证后即可在「登录与注册」中开启手机验证码登录与手机号注册。"
            actions={
                <div className="flex items-center gap-2">
                    <Button icon={<RefreshCw className="size-4" />} loading={refreshing} disabled={saving} onClick={() => void load(false, true)}>
                        刷新状态
                    </Button>
                    <Button
                        type="primary"
                        icon={<Plus className="size-4" />}
                        onClick={() => {
                            setEditing(null);
                            setDrawerOpen(true);
                        }}
                    >
                        新建渠道
                    </Button>
                </div>
            }
            scroll
        >
            <div className="sms-settings-page">
                {loadError ? (
                    <div className="admin-access-inline-alert" role="alert">
                        <AlertCircle className="size-4 shrink-0" aria-hidden="true" />
                        <span>{loadError}</span>
                    </div>
                ) : null}

                {!loading && !anyPluginEnabled ? (
                    <div className="admin-access-inline-alert" role="alert">
                        <AlertCircle className="size-4 shrink-0" aria-hidden="true" />
                        <span>
                            两个短信插件都未启用。请先到「插件中心」启用「阿里云短信」或「腾讯云短信」（分类显示为“系统协议”），再回来创建渠道。
                        </span>
                    </div>
                ) : null}

                <SettingsSectionCard
                    icon={<Smartphone className="size-4" aria-hidden="true" />}
                    title="1. 发送能力就绪状态"
                    description="三个场景分别对应验证码登录、手机号注册、账号绑定手机号。只有“启用渠道 + 插件启用 + 含该场景模板”同时满足才算就绪。"
                    layout="stacked"
                >
                    <div className="sms-scene-grid">
                        {smsPurposes.map((purpose) => (
                            <div key={purpose} className="sms-scene-card">
                                <div className="sms-scene-card-head">
                                    <strong>{smsPurposeLabels[purpose]}</strong>
                                    <AdminStatusBadge label={sceneReady[purpose] ? "已就绪" : "未就绪"} tone={sceneReady[purpose] ? "success" : "warning"} />
                                </div>
                                <small>{sceneReady[purpose] ? "可在「登录与注册」开启对应开关" : `需至少一个启用渠道配置 ${purpose} 场景模板`}</small>
                            </div>
                        ))}
                    </div>
                </SettingsSectionCard>

                <SettingsSectionCard
                    icon={<Send className="size-4" aria-hidden="true" />}
                    title="2. 短信渠道"
                    description="同一供应商可建多个渠道（多账号/多签名）。优先级数字小的先用；日限额按渠道独立计数。"
                    status={<AdminStatusBadge label={`${channels.filter((channel) => channel.enabled).length} / ${channels.length} 启用`} tone={channels.some((channel) => channel.enabled) ? "success" : "neutral"} />}
                    layout="stacked"
                >
                    <AdminDataTable
                        table={{ columns, dataSource: channels, rowKey: "id", loading: loading || refreshing, pagination: false, size: "middle", scroll: { x: 1020 } }}
                        skeletonColumns={6}
                        skeletonRows={3}
                        empty={
                            <AdminTableEmpty
                                title="还没有短信渠道"
                                description="新建渠道需要供应商已审核的签名、模板 ID 与 AccessKey。"
                                action={
                                    <Button
                                        type="primary"
                                        icon={<Plus className="size-4" />}
                                        onClick={() => {
                                            setEditing(null);
                                            setDrawerOpen(true);
                                        }}
                                    >
                                        新建渠道
                                    </Button>
                                }
                            />
                        }
                    />
                </SettingsSectionCard>

                <SettingsSectionCard
                    icon={<ShieldAlert className="size-4" aria-hidden="true" />}
                    title="3. 发送记录"
                    description="记录不存储验证码与短信正文，手机号仅显示掩码。“结果未知”表示供应商未返回明确受理结果，系统不会自动重发。"
                    status={<AdminStatusBadge label={`${recordTotal} 条`} tone="neutral" />}
                    layout="stacked"
                >
                    {channelError ? (
                        <div className="admin-access-inline-alert" role="alert">
                            <AlertCircle className="size-4 shrink-0" aria-hidden="true" />
                            <span>{channelError}</span>
                        </div>
                    ) : null}
                    <AdminDataTable
                        toolbar={
                            <>
                                <Select className="w-44" value={recordChannel} options={channelOptions} onChange={(value) => { setRecordChannel(value); setPage(1); }} />
                                <Select className="w-36" value={recordState} options={recordStateOptions} onChange={(value) => { setRecordState(value); setPage(1); }} />
                            </>
                        }
                        toolbarFiltersAlwaysVisible
                        table={{ columns: recordColumns, dataSource: records, rowKey: "id", loading: recordsLoading, pagination: false, size: "middle", scroll: { x: 1080 } }}
                        skeletonColumns={8}
                        skeletonRows={5}
                        footer={
                            <PaginationBar
                                current={page}
                                pageSize={pageSize}
                                total={recordTotal}
                                onChange={(nextPage, nextSize) => {
                                    setPage(nextSize !== pageSize ? 1 : nextPage);
                                    setPageSize(nextSize);
                                }}
                                itemLabel="条记录"
                            />
                        }
                        empty={<AdminTableEmpty filtered={Boolean(recordChannel || recordState)} title="暂无发送记录" description="渠道试发或用户触发验证码后会在此出现记录（不含验证码本身）。" />}
                    />
                </SettingsSectionCard>
            </div>

            <SmsChannelDrawer open={drawerOpen} channel={editing} pluginEnabled={pluginEnabled} saving={saving} onClose={() => { setDrawerOpen(false); setEditing(null); }} onSubmit={submitChannel} />

            {testTarget ? (
                <div className="sms-test-modal-backdrop" role="dialog" aria-modal="true" aria-label="试发短信">
                    <div className="sms-test-modal">
                        <h3>试发短信 · {testTarget.name}</h3>
                        <p>试发会产生真实短信费用，且失败不会自动重发。验证码由服务端随机生成，不会写入可用于登录的挑战。</p>
                        <label className="sms-field">
                            <span>接收手机号</span>
                            <Input value={testPhone} placeholder="13800138000" onChange={(event) => setTestPhone(event.target.value)} />
                        </label>
                        <label className="sms-field">
                            <span>使用场景模板</span>
                            <Select
                                value={testPurpose}
                                options={testTarget.templates.map((template) => ({ value: template.purpose, label: smsPurposeLabels[template.purpose] ?? template.purpose }))}
                                onChange={(value) => setTestPurpose(value as SmsPurpose)}
                            />
                        </label>
                        <div className="sms-test-modal-actions">
                            <Button onClick={() => setTestTarget(null)}>取消</Button>
                            <Button type="primary" loading={testing} onClick={() => void runTest()}>
                                确认发送（计费）
                            </Button>
                        </div>
                    </div>
                </div>
            ) : null}
        </AdminPageFrame>
    );
}