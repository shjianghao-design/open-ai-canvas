import { http } from "./request";
import { invalidateAuthSessionCache, type LocalUser } from "./auth";
import type { CaptchaProof } from "./captcha";

export type VerificationPolicy = {
    smsLogin: boolean;
    emailLogin: boolean;
    smsRegistration: boolean;
    emailRegistration: boolean;
    smsAndEmailRegistration: boolean;
};
export type VerificationMethod = "sms" | "email" | "sms_email";
export type VerificationPurpose = "login" | "register" | "bind";
export type VerificationDraft = { ticket: string; email: string; phone: string; emailCode: string; smsCode: string };
export const emptyVerification: VerificationDraft = { ticket: "", email: "", phone: "", emailCode: "", smsCode: "" };
export const methodLabels: Record<VerificationMethod, string> = { sms: "短信验证码", email: "邮件验证码", sms_email: "短信 + 邮箱双重验证" };

/** 注册是否需要验证码：首个管理员不需要；旧服务端未返回开关时按需要处理。 */
export function registrationVerificationRequired(settings: { firstUser: boolean; emailVerificationRequired?: boolean }) {
    return !settings.firstUser && settings.emailVerificationRequired !== false;
}

export function verificationMethods(policy: VerificationPolicy, purpose: "login" | "register"): VerificationMethod[] {
    if (purpose === "login") return [...(policy.smsLogin ? ["sms" as const] : []), ...(policy.emailLogin ? ["email" as const] : [])];
    if (policy.smsAndEmailRegistration) return ["sms_email"];
    return [...(policy.smsRegistration ? ["sms" as const] : []), ...(policy.emailRegistration ? ["email" as const] : [])];
}
export const startVerification = (input: { purpose: VerificationPurpose; method: VerificationMethod; email?: string; phone?: string; password?: string } & CaptchaProof) =>
    http.post<{ ticket: string; expiresIn: number; retryAfter: number }>("/auth/verification", input, input.purpose === "bind" ? undefined : { session: "public" });
export async function loginVerification(input: VerificationDraft & CaptchaProof) {
    const result = await http.post<{ user: LocalUser }>("/auth/verification/login", input, { session: "public" });
    invalidateAuthSessionCache();
    return result;
}
export async function bindVerification(input: VerificationDraft) {
    const result = await http.post<{ user: LocalUser }>("/auth/verification/bind", input);
    invalidateAuthSessionCache();
    return result;
}
export const getVerificationPolicy = () => http.get<VerificationPolicy>("/admin/settings/auth-policy");
export const saveVerificationPolicy = (input: VerificationPolicy) => http.put<VerificationPolicy>("/admin/settings/auth-policy", input);

/** 服务端未存过策略时的默认值，与后端 verificationPolicy() 的缺省分支保持一致。 */
export const defaultVerificationPolicy: VerificationPolicy = {
    smsLogin: false,
    emailLogin: false,
    smsRegistration: false,
    emailRegistration: true,
    smsAndEmailRegistration: false,
};

export type PolicyToggleKey = "smsLogin" | "emailLogin" | "smsRegistration" | "emailRegistration" | "smsAndEmailRegistration";

/**
 * 双验证（短信+邮箱）与单一验证注册互斥：后端 UpdateVerificationPolicy 会直接拒绝整组策略。
 * 开启双验证时自动清空两个单一注册方式；关闭双验证后需要至少再选一种，否则注册环节将无验证方式可用。
 */
export function resolvePolicyToggle(policy: VerificationPolicy, key: PolicyToggleKey, value: boolean): VerificationPolicy {
    const next = { ...policy, [key]: value };
    if (key === "smsAndEmailRegistration") {
        if (value) {
            next.smsRegistration = false;
            next.emailRegistration = false;
        } else if (!next.smsRegistration && !next.emailRegistration) {
            // 取消双验证时兜底回到邮箱注册，避免出现“必须验证码但没有任何可选方式”的死状态。
            next.emailRegistration = true;
        }
    } else if (value && (key === "smsRegistration" || key === "emailRegistration")) {
        next.smsAndEmailRegistration = false;
    }
    return next;
}

/**
 * 前端预检，与后端 UpdateVerificationPolicy 的校验顺序一致；返回 null 表示可以提交。
 * 依赖类失败不是前端能绕过的：后端在渠道未就绪时会直接拒绝整组策略，
 * 所以这里必须提前拦下并给出下一步动作，而不是让管理员点了开关再吃 400。
 */
export function policyValidationError(policy: VerificationPolicy): string | null {
    const registerMethodCount = [policy.smsRegistration, policy.emailRegistration].filter(Boolean).length;
    if (policy.smsAndEmailRegistration && registerMethodCount > 0) {
        return "短信+邮箱同时验证不能与单一验证注册同时开启：请先关闭“允许手机号注册”和“允许邮箱注册”";
    }
    if (!policy.smsLogin && !policy.emailLogin && registerMethodCount === 0 && !policy.smsAndEmailRegistration) {
        return "至少需要开启一种登录或注册验证方式，否则登录页与注册页都将没有可用方式";
    }
    if (policy.smsLogin || policy.smsRegistration || policy.smsAndEmailRegistration) {
        return "开启短信验证前，请先在插件管理启用“阿里云短信”或“腾讯云短信”，并配置含对应场景模板的短信渠道";
    }
    if (policy.emailLogin || policy.emailRegistration || policy.smsAndEmailRegistration) {
        return "开启邮箱验证前，请先在邮件设置中配置并开启邮件服务";
    }
    return null;
}

export function policyEquals(a: VerificationPolicy, b: VerificationPolicy) {
    return (Object.keys(defaultVerificationPolicy) as PolicyToggleKey[]).every((key) => a[key] === b[key]);
}
