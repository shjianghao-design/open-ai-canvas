import { useId } from "react";
import { MonitorDown } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router";

import { useAuthSettings } from "@/hooks/use-auth-entry";
import type { AuthView } from "@/lib/auth-entry";
import { isDesktop } from "@/lib/desktop-bridge";
import { cn } from "@/lib/utils";
import { useAppearanceStore } from "@/stores/use-appearance-store";
import { useThemePack } from "@/themes/use-theme-pack";
import { AuthLoginForm } from "./auth-login-form";
import { AuthRecoveryForm } from "./auth-recovery-form";
import { WechatRegistrationForm } from "./wechat-registration-form";
import "./auth-panel.css";

export type AuthPanelProps = {
    view: AuthView;
    onViewChange: (view: AuthView) => void;
    next: string;
    onAuthenticated: () => void;
    /** page：独立登录页里的卡片；dialog：登录弹窗右侧，由弹窗提供外壳。 */
    variant: "page" | "dialog";
};

/** 登录注册一体表单与找回密码的共用面板。导航方式由外层决定：独立页面改路由，弹窗只切换视图。 */
export function AuthPanel({ view, onViewChange, next, onAuthenticated, variant }: AuthPanelProps) {
    const { t } = useTranslation();
    const titleId = useId();
    const brand = useAppearanceStore((state) => state.appearance.brandName) || t("auth.register.platform");
    const { settings, failed, reload } = useAuthSettings();
    const [params] = useSearchParams();
    const wechatRegistration = params.get("wechat_register") === "1";
    // 登录与注册是同一个表单；/register 仍保留给推广链接，打开的也是一体表单。
    const themeLoginTitle = useThemePack()?.copy?.loginTitle;
    const title = wechatRegistration ? t("auth.wechat.completeTitle", { defaultValue: "完成微信注册" }) : view === "recovery" ? t("auth.panel.recoveryTitle") : themeLoginTitle || t("auth.panel.loginTitle", { brand });
    const formProps = { settings, next, onAuthenticated, onViewChange };

    return (
        <section className={cn("auth-panel", variant === "page" ? "is-page" : "is-dialog")} aria-labelledby={titleId}>
            <header className="auth-panel-header">
                <h2 id={titleId} className="auth-panel-title">
                    {title}
                </h2>
                {view === "recovery" ? <p className="auth-panel-description">{t("auth.panel.recoveryDescription")}</p> : null}
            </header>
            <div key={view} className="auth-panel-body">
                {wechatRegistration ? (
                    <WechatRegistrationForm settings={settings} settingsFailed={failed} onReloadSettings={() => void reload()} next={next} />
                ) : view !== "recovery" ? (
                    <AuthLoginForm {...formProps} settingsFailed={failed} onReloadSettings={() => void reload()} />
                ) : (
                    <AuthRecoveryForm settings={settings} onViewChange={onViewChange} />
                )}
            </div>
            {/*
              桌面客户端下载入口（游客可见）。
              站内唯一的另一处入口在账号菜单里，必须先登录才能看到，未注册用户根本
              找不到下载页；登录页 / 登录弹窗是访客必经之路，因此在这里补一个。
              刻意用 <a> 而非路由跳转：/download 由 nginx 静态直出，不在 SPA 路由表内，
              走 pushState 会命中 NotFound。桌面端内不显示，用户已经在用客户端。
            */}
            {!isDesktop() ? (
                <div className="auth-panel-download">
                    <a href="/download" target="_blank" rel="noopener">
                        <MonitorDown aria-hidden />
                        {t("auth.panel.downloadDesktop")}
                    </a>
                </div>
            ) : null}
        </section>
    );
}
