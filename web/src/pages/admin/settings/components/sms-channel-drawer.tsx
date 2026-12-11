import { App, Button, Input, InputNumber } from "antd";
import { AlertTriangle, Plus, Trash2 } from "lucide-react";
import { useEffect, useMemo, useState } from "react";

import { Select } from "@/components/ui/base/select";
import { AppDrawer } from "@/components/ui/product/app-drawer";
import { Switch } from "@/pages/admin/ui/controls";
import { emptySmsTemplate, smsChannelValidationError, smsProviderLabels, smsProviders, smsPurposeLabels, smsPurposes, type SmsChannel, type SmsChannelInput, type SmsProvider, type SmsPurpose, type SmsTemplate } from "@/services/api/sms";

import { configuredSecretText } from "@/pages/admin/components/admin-ui";

const purposeOptions = smsPurposes.map((purpose) => ({ value: purpose, label: smsPurposeLabels[purpose] }));
const providerOptions = smsProviders.map((provider) => ({ value: provider, label: smsProviderLabels[provider] }));

const emptyChannel = (provider: SmsProvider = "aliyun"): SmsChannelInput => ({
    name: "",
    provider,
    enabled: false,
    priority: 10,
    dailyLimit: 1000,
    signName: "",
    appId: "",
    accessId: "",
    accessKey: "",
    templates: [emptySmsTemplate("register")],
    version: 0,
});

function toInput(channel: SmsChannel): SmsChannelInput {
    return {
        name: channel.name,
        provider: channel.provider,
        enabled: channel.enabled,
        priority: channel.priority,
        dailyLimit: channel.dailyLimit,
        signName: channel.signName,
        appId: channel.appId,
        accessId: "",
        accessKey: "",
        templates: channel.templates.length ? channel.templates : [emptySmsTemplate("register")],
        version: channel.version,
    };
}

/**
 * 渠道新增/编辑抽屉。契约注意点：
 * - 供应商建后不可改（后端 SaveChannel 直接拒绝变更 provider），编辑态禁用该选择。
 * - 密钥永不回显，编辑态留空即保留原密钥；只填一半会被后端拒绝，这里提前拦。
 * - 腾讯云参数名必须为 "0"、"1" 顺序，切换供应商时自动重排已填参数名。
 */
export function SmsChannelDrawer({ open, channel, pluginEnabled, saving, onClose, onSubmit }: { open: boolean; channel: SmsChannel | null; pluginEnabled: Record<SmsProvider, boolean>; saving: boolean; onClose: () => void; onSubmit: (input: SmsChannelInput) => Promise<void> }) {
    const { message } = App.useApp();
    const [draft, setDraft] = useState<SmsChannelInput>(() => emptyChannel());
    const [submitted, setSubmitted] = useState(false);

    useEffect(() => {
        if (!open) return;
        setSubmitted(false);
        setDraft(channel ? toInput(channel) : emptyChannel());
    }, [open, channel]);

    const editing = Boolean(channel);
    const error = useMemo(() => smsChannelValidationError(draft), [draft]);
    const credentialError = useMemo(() => {
        if (editing && !draft.accessId && !draft.accessKey) return null;
        if (!draft.accessId && !draft.accessKey) return "请填写 AccessKey ID 与 AccessKey Secret";
        if (!draft.accessId || !draft.accessKey) return "填写凭据时需同时提供 ID 和密钥";
        if (draft.accessId.length > 512 || draft.accessKey.length > 512) return "凭据长度无效";
        return null;
    }, [draft.accessId, draft.accessKey, editing]);
    const providerReady = pluginEnabled[draft.provider];
    const showError = submitted && (error || credentialError);

    const patch = (values: Partial<SmsChannelInput>) => setDraft((current) => ({ ...current, ...values }));

    const changeProvider = (provider: SmsProvider) => {
        setDraft((current) => ({
            ...current,
            provider,
            /**
             * 腾讯云参数名必须为 "0"、"1" 顺序且不可自定义；阿里云用命名参数。
             * 切到阿里云时数字名没有意义，按顺序改成 code / minutes，避免留下两个同名参数被后端判重。
             */
            templates: current.templates.map((template) => ({
                ...template,
                parameters: template.parameters.map((parameter, index) => ({ ...parameter, name: provider === "tencent" ? String(index) : /^\d+$/.test(parameter.name) || !parameter.name ? (index === 0 ? "code" : "minutes") : parameter.name })),
            })),
        }));
    };

    const patchTemplate = (index: number, values: Partial<SmsTemplate>) => {
        setDraft((current) => ({ ...current, templates: current.templates.map((template, position) => (position === index ? { ...template, ...values } : template)) }));
    };

    const submit = async () => {
        setSubmitted(true);
        if (error || credentialError) return;
        if (draft.enabled && !providerReady) {
            message.warning(`请先在插件管理启用「${smsProviderLabels[draft.provider]}」，否则渠道无法启用`);
            return;
        }
        await onSubmit({ ...draft, name: draft.name.trim(), signName: draft.signName.trim(), appId: draft.appId.trim() });
    };

    return (
        <AppDrawer
            open={open}
            onClose={onClose}
            title={editing ? `编辑渠道 · ${channel?.name ?? ""}` : "新建短信渠道"}
            width={620}
            footer={
                <div className="flex items-center justify-between gap-3">
                    <span className="text-xs text-muted-foreground">密钥仅回传“是否已配置”，不会回显明文</span>
                    <div className="flex gap-2">
                        <Button onClick={onClose}>取消</Button>
                        <Button type="primary" loading={saving} onClick={() => void submit()}>
                            {editing ? "保存渠道" : "创建渠道"}
                        </Button>
                    </div>
                </div>
            }
        >
            <div className="sms-channel-form">
                {!providerReady ? (
                    <div className="admin-access-inline-alert" role="alert">
                        <AlertTriangle className="size-4 shrink-0" aria-hidden="true" />
                        <span>「{smsProviderLabels[draft.provider]}」插件尚未启用，渠道可以保存但无法启用，也不会参与发送选路。</span>
                    </div>
                ) : null}
                {showError ? (
                    <div className="admin-access-inline-alert" role="alert">
                        <AlertTriangle className="size-4 shrink-0" aria-hidden="true" />
                        <span>{error ?? credentialError}</span>
                    </div>
                ) : null}

                <label className="sms-field">
                    <span>渠道名称</span>
                    <Input value={draft.name} maxLength={240} placeholder="例如：阿里云主渠道" onChange={(event) => patch({ name: event.target.value })} />
                </label>

                <label className="sms-field">
                    <span>供应商</span>
                    <Select value={draft.provider} options={providerOptions} disabled={editing} onChange={(value) => changeProvider(value as SmsProvider)} />
                    {editing ? <small>供应商建后不可修改，需要更换请新建渠道</small> : null}
                </label>

                <label className="sms-field">
                    <span>短信签名</span>
                    <Input value={draft.signName} maxLength={240} placeholder="需与供应商已审核签名完全一致" onChange={(event) => patch({ signName: event.target.value })} />
                </label>

                {draft.provider === "tencent" ? (
                    <label className="sms-field">
                        <span>短信 SDK AppID</span>
                        <Input value={draft.appId} maxLength={80} placeholder="腾讯云短信控制台的应用 AppID" onChange={(event) => patch({ appId: event.target.value })} />
                    </label>
                ) : null}

                <div className="sms-field-grid">
                    <label className="sms-field">
                        <span>优先级</span>
                        <InputNumber className="w-full" min={0} max={1000} step={1} precision={0} value={draft.priority} onChange={(value) => patch({ priority: Number(value ?? 0) })} />
                        <small>0–1000，数字小的渠道优先使用</small>
                    </label>
                    <label className="sms-field">
                        <span>日限额</span>
                        <InputNumber className="w-full" min={1} max={100000} step={1} precision={0} value={draft.dailyLimit} onChange={(value) => patch({ dailyLimit: Number(value ?? 1) })} />
                        <small>单渠道每日发送上限</small>
                    </label>
                </div>

                <div className="sms-field-grid">
                    <label className="sms-field">
                        <span>AccessKey ID</span>
                        <Input value={draft.accessId} maxLength={512} autoComplete="off" placeholder={editing ? configuredSecretText : "供应商控制台的 AccessKey ID"} onChange={(event) => patch({ accessId: event.target.value })} />
                    </label>
                    <label className="sms-field">
                        <span>AccessKey Secret</span>
                        <Input.Password value={draft.accessKey} maxLength={512} autoComplete="new-password" placeholder={editing ? configuredSecretText : "供应商控制台的 AccessKey Secret"} onChange={(event) => patch({ accessKey: event.target.value })} />
                    </label>
                </div>
                {editing ? <small className="sms-field-hint">留空表示保留现有密钥；填写则整组替换，需同时填 ID 与 Secret。</small> : null}

                <div className="sms-template-block">
                    <div className="sms-template-head">
                        <div>
                            <strong>场景模板</strong>
                            <small>1–3 个。参数取值只能是 code（验证码）或 minutes（有效期），且必须含 code。</small>
                        </div>
                        {draft.templates.length < 3 ? (
                            <Button
                                size="small"
                                icon={<Plus className="size-3.5" />}
                                onClick={() =>
                                    setDraft((current) => {
                                        const nextPurpose = smsPurposes.find((purpose) => !current.templates.some((template) => template.purpose === purpose));
                                        return nextPurpose ? { ...current, templates: [...current.templates, emptySmsTemplate(nextPurpose)] } : current;
                                    })
                                }
                            >
                                添加模板
                            </Button>
                        ) : null}
                    </div>
                    {draft.templates.map((template, index) => (
                        <div key={`${template.purpose}-${index}`} className="sms-template-row">
                            <div className="sms-template-row-head">
                                <Select
                                    size="sm"
                                    value={template.purpose}
                                    options={purposeOptions.map((option) => ({ ...option, disabled: draft.templates.some((other, position) => position !== index && other.purpose === option.value) }))}
                                    onChange={(value) => patchTemplate(index, { purpose: value as SmsPurpose })}
                                />
                                <Input value={template.templateId} maxLength={100} placeholder={draft.provider === "tencent" ? "模板 ID（数字）" : "模板 CODE，如 SMS_123456"} onChange={(event) => patchTemplate(index, { templateId: event.target.value })} />
                                {draft.templates.length > 1 ? (
                                    <Button size="small" type="text" danger icon={<Trash2 className="size-3.5" />} aria-label="删除模板" onClick={() => setDraft((current) => ({ ...current, templates: current.templates.filter((_, position) => position !== index) }))} />
                                ) : null}
                            </div>
                            <div className="sms-param-list">
                                {template.parameters.map((parameter, parameterIndex) => (
                                    <div key={parameterIndex} className="sms-param-row">
                                        <Input
                                            size="small"
                                            value={parameter.name}
                                            maxLength={40}
                                            disabled={draft.provider === "tencent"}
                                            placeholder={draft.provider === "tencent" ? String(parameterIndex) : "参数名，如 code"}
                                            onChange={(event) =>
                                                patchTemplate(index, {
                                                    parameters: template.parameters.map((item, position) => (position === parameterIndex ? { ...item, name: event.target.value } : item)),
                                                })
                                            }
                                        />
                                        <Select
                                            size="sm"
                                            value={parameter.value}
                                            options={[
                                                { value: "code", label: "验证码" },
                                                { value: "minutes", label: "有效期分钟" },
                                            ]}
                                            onChange={(value) => patchTemplate(index, { parameters: template.parameters.map((item, position) => (position === parameterIndex ? { ...item, value: value as "code" | "minutes" } : item)) })}
                                        />
                                        {template.parameters.length > 1 ? (
                                            <Button size="small" type="text" icon={<Trash2 className="size-3.5" />} aria-label="删除参数" onClick={() => patchTemplate(index, { parameters: template.parameters.filter((_, position) => position !== parameterIndex) })} />
                                        ) : null}
                                    </div>
                                ))}
                                {template.parameters.length < 8 ? (
                                    <Button
                                        size="small"
                                        type="text"
                                        icon={<Plus className="size-3.5" />}
                                        onClick={() => patchTemplate(index, { parameters: [...template.parameters, { name: draft.provider === "tencent" ? String(template.parameters.length) : "", value: "minutes" }] })}
                                    >
                                        添加参数
                                    </Button>
                                ) : null}
                            </div>
                        </div>
                    ))}
                </div>

                <div className="sms-field">
                    <span>启用渠道</span>
                    <Switch checked={draft.enabled} disabled={!providerReady && !draft.enabled} onChange={(checked) => patch({ enabled: checked })} aria-label="启用渠道" />
                    <small>{providerReady ? "启用后立即参与发送选路，按优先级从小到大选择。" : "需先启用对应短信插件才能启用渠道。"}</small>
                </div>
            </div>
        </AppDrawer>
    );
}