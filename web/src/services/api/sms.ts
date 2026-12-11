import { http } from "./request";

/**
 * 短信渠道与发送记录的管理接口封装。
 * 契约出处：backend/internal/handler/notifications.go（路由）与 internal/sms/service.go（校验）。
 * 设计文档 docs/design/sms-channels-and-auth-policy.md 第 10 节是目标草案，与本模块已实现的接口有差异：
 * 编辑走 PUT 而非 PATCH；场景路由未实现（渠道选择由 priority 决定）；记录路径为 /sms/records。
 */

export const smsProviders = ["aliyun", "tencent"] as const;
export type SmsProvider = (typeof smsProviders)[number];

export const smsPurposes = ["login", "register", "bind"] as const;
export type SmsPurpose = (typeof smsPurposes)[number];

export const smsProviderLabels: Record<SmsProvider, string> = { aliyun: "阿里云短信", tencent: "腾讯云短信" };
export const smsPluginIDs: Record<SmsProvider, string> = { aliyun: "official-sms-aliyun", tencent: "official-sms-tencent" };
export const smsPurposeLabels: Record<SmsPurpose, string> = { login: "验证码登录", register: "验证码注册", bind: "绑定手机号" };

/** 模板参数只能是 code（验证码）或 minutes（有效期分钟）；腾讯云参数名必须为 "0"、"1" 顺序。 */
export type SmsTemplateParameter = { name: string; value: "code" | "minutes" };
export type SmsTemplate = { purpose: SmsPurpose; templateId: string; parameters: SmsTemplateParameter[] };

export type SmsChannel = {
    id: string;
    name: string;
    provider: SmsProvider;
    enabled: boolean;
    priority: number;
    dailyLimit: number;
    signName: string;
    appId: string;
    version: number;
    createdAt: string;
    updatedAt: string;
    templates: SmsTemplate[];
    /** 服务端只回传是否已存密钥，永不回显明文。 */
    hasCredentials: boolean;
    /** 对应短信插件是否已启用；未启用时该渠道不会参与发送选路。 */
    pluginEnabled: boolean;
};

export type SmsChannelInput = {
    name: string;
    provider: SmsProvider;
    enabled: boolean;
    priority: number;
    dailyLimit: number;
    signName: string;
    appId: string;
    accessId: string;
    accessKey: string;
    templates: SmsTemplate[];
    version: number;
};

export type SmsRecordState = "accepted" | "rejected" | "unknown";
export const smsRecordStateLabels: Record<SmsRecordState, string> = { accepted: "已受理", rejected: "已拒绝", unknown: "结果未知" };

export type SmsRecord = {
    id: string;
    channelId: string;
    channelName: string;
    provider: SmsProvider;
    purpose: string;
    maskedPhone: string;
    state: SmsRecordState;
    requestId: string;
    messageId: string;
    errorCode: string;
    durationMs: number;
    createdAt: string;
    updatedAt: string;
};

export type SmsRecordPage = { items: SmsRecord[]; total: number };

/** 试发属于真实计费操作，服务端限流 5 次/小时、单条 10 秒超时，且不会创建可用于登录的验证码。 */
export type SmsTestInput = { phone: string; purpose: SmsPurpose };

export const listSmsChannels = () => http.get<SmsChannel[]>("/admin/sms/channels");

export const createSmsChannel = (input: SmsChannelInput) => http.post<SmsChannel>("/admin/sms/channels", input);

export const updateSmsChannel = (id: string, input: SmsChannelInput) => http.put<SmsChannel>(`/admin/sms/channels/${encodeURIComponent(id)}`, input);

export const deleteSmsChannel = (id: string) => http.delete<{ deleted: boolean }>(`/admin/sms/channels/${encodeURIComponent(id)}`);

export const testSmsChannel = (id: string, input: SmsTestInput) => http.post<SmsRecord>(`/admin/sms/channels/${encodeURIComponent(id)}/test`, input);

export const listSmsRecords = (params: { channelId?: string; state?: string; page?: number; size?: number } = {}) => {
    const query = new URLSearchParams();
    if (params.channelId) query.set("channelId", params.channelId);
    if (params.state) query.set("state", params.state);
    query.set("page", String(params.page ?? 1));
    query.set("size", String(params.size ?? 20));
    return http.get<SmsRecordPage>(`/admin/sms/records?${query.toString()}`);
};

export const emptySmsTemplate = (purpose: SmsPurpose): SmsTemplate => ({ purpose, templateId: "", parameters: [{ name: "code", value: "code" }] });

/**
 * 前端预检，与后端 sms.SaveChannel 的校验顺序一致：返回 null 表示可以提交。
 * 渠道供应商建后不可改（后端会拒绝），所以编辑态不开放该字段。
 */
export function smsChannelValidationError(input: SmsChannelInput): string | null {
    const name = input.name.trim();
    const signName = input.signName.trim();
    if (!smsProviders.includes(input.provider)) return "请选择短信供应商";
    if (!name) return "请填写渠道名称";
    if (name.length > 240) return "渠道名称不能超过 240 个字符";
    if (!signName) return "请填写短信签名";
    if (signName.length > 240) return "短信签名不能超过 240 个字符";
    if (input.provider === "tencent" && !input.appId.trim()) return "腾讯云需要填写短信 SDK AppID";
    if (input.appId.trim().length > 80) return "AppID 不能超过 80 个字符";
    if (!Number.isInteger(input.priority) || input.priority < 0 || input.priority > 1000) return "优先级需为 0–1000 的整数，数字小的渠道优先使用";
    if (!Number.isInteger(input.dailyLimit) || input.dailyLimit < 1 || input.dailyLimit > 100000) return "日限额需为 1–100000 的整数";
    return smsTemplatesValidationError(input.provider, input.templates) ?? null;
}

export function smsTemplatesValidationError(provider: SmsProvider, templates: SmsTemplate[]): string | null {
    if (templates.length === 0 || templates.length > 3) return "请配置 1–3 个场景模板";
    const seen = new Set<string>();
    for (const template of templates) {
        if (seen.has(template.purpose)) return `「${smsPurposeLabels[template.purpose] ?? template.purpose}」模板重复`;
        seen.add(template.purpose);
        const templateId = template.templateId.trim();
        if (!templateId) return `请填写「${smsPurposeLabels[template.purpose] ?? template.purpose}」的模板 ID`;
        if (templateId.length > 100) return "模板 ID 不能超过 100 个字符";
        if (template.parameters.length === 0 || template.parameters.length > 8) return "每个模板需配置 1–8 个参数";
        const names = new Set<string>();
        let hasCode = false;
        for (const [index, parameter] of template.parameters.entries()) {
            const parameterName = parameter.name.trim();
            if (!/^[a-zA-Z0-9_]{1,40}$/.test(parameterName)) return "参数名仅支持字母、数字和下划线，长度 1–40";
            if (names.has(parameterName)) return "参数名不能重复";
            if (parameter.value !== "code" && parameter.value !== "minutes") return "参数取值仅支持 code 或 minutes";
            if (provider === "tencent" && parameterName !== String(index)) return "腾讯云参数名必须按 0、1、2 顺序填写";
            names.add(parameterName);
            hasCode = hasCode || parameter.value === "code";
        }
        if (!hasCode) return `「${smsPurposeLabels[template.purpose] ?? template.purpose}」模板必须包含 code 参数，否则验证码无法下发`;
    }
    return null;
}

/**
 * 渠道能否真正参与发送：自身启用 + 插件启用 + 含该场景模板。
 * 后端选路还要求 priority 排序，但只要存在任一满足三条的启用渠道，该场景即可用。
 */
export function smsSceneReady(channels: SmsChannel[], purpose: SmsPurpose) {
    return channels.some((channel) => channel.enabled && channel.pluginEnabled && channel.templates.some((template) => template.purpose === purpose && template.templateId.trim() !== ""));
}

/** 渠道签名里缺凭据、缺插件、缺模板的阻塞原因，用于在列表与表单里直接提示下一步。 */
export function smsChannelBlockers(channel: Pick<SmsChannel, "enabled" | "pluginEnabled" | "hasCredentials" | "templates">) {
    const blockers: string[] = [];
    if (!channel.pluginEnabled) blockers.push("短信插件未启用");
    if (!channel.hasCredentials) blockers.push("未配置密钥");
    if (channel.templates.length === 0) blockers.push("未配置场景模板");
    if (!channel.enabled) blockers.push("渠道已停用");
    return blockers;
}

export function maskSmsPhone(value: string) {
    const digits = value.replace(/\s+/g, "").replace(/^\+86/, "");
    if (!/^1[3-9][0-9]{9}$/.test(digits)) return "";
    return `${digits.slice(0, 3)}****${digits.slice(-4)}`;
}

export function formatSmsDuration(milliseconds: number) {
    if (!Number.isFinite(milliseconds) || milliseconds < 0) return "—";
    if (milliseconds < 1000) return `${Math.round(milliseconds)} ms`;
    return `${(milliseconds / 1000).toFixed(2)} s`;
}