import { http } from "@/services/api/request";

// 代理商体系接口。
//
// 后端路由前缀 /api/agent；审核侧在 /api/admin/merchant-applications。

export type MerchantApplicationStatus = "pending" | "approved" | "rejected" | "withdrawn";

export type MerchantApplication = {
    id: string;
    userId: string;
    status: MerchantApplicationStatus;
    applicantName: string;
    contactPhone: string;
    contactEmail: string;
    company?: string;
    reason: string;
    requestedSubdomain: string;
    reviewNote?: string;
    reviewedBy?: string;
    reviewedAt?: string;
    merchantId?: string;
    grantedSubdomain?: string;
    grantedVipLevel?: number;
    grantedVipBps?: number;
    createdAt: string;
    updatedAt: string;
};

export type AgentSubdomain = {
    subdomain: string;
    domain: string;
    siteId?: string;
    siteStatus?: string;
};

export type AgentMerchant = {
    id: string;
    name: string;
    slug: string;
    isAgent: boolean;
};

export type AgentStatus = {
    application?: MerchantApplication | null;
    canApply: boolean;
    reason?: string;
    agentMerchant?: AgentMerchant;
    subdomain?: AgentSubdomain | null;
    suggestedSubdomain?: string;
};

export type SubmitApplicationInput = {
    applicantName: string;
    contactPhone: string;
    contactEmail: string;
    company?: string;
    reason: string;
    requestedSubdomain: string;
};

export function getAgentStatus() {
    return http.get<AgentStatus>("/agent/status");
}

export function submitAgentApplication(input: SubmitApplicationInput) {
    return http.post<MerchantApplication>("/agent/applications", input);
}

export function withdrawAgentApplication(id: string) {
    return http.delete<{ withdrawn: boolean }>(`/agent/applications/${encodeURIComponent(id)}`);
}

export function checkSubdomain(subdomain: string) {
    return http.get<{ available: boolean; subdomain: string; domain?: string; reason?: string }>("/agent/subdomain/check", {
        params: { subdomain },
    });
}

// —— 平台管理侧 ——

export type ApplicationPage = {
    items: MerchantApplication[];
    total: number;
    page: number;
    limit: number;
};

export function listMerchantApplications(params: { status?: string; page?: number; limit?: number } = {}) {
    return http.get<ApplicationPage>("/admin/merchant-applications", { params });
}

export function approveMerchantApplication(id: string, input: { subdomain?: string; reviewNote?: string } = {}) {
    return http.post<MerchantApplication>(`/admin/merchant-applications/${encodeURIComponent(id)}/approve`, input);
}

export function rejectMerchantApplication(id: string, reviewNote: string) {
    return http.post<{ rejected: boolean }>(`/admin/merchant-applications/${encodeURIComponent(id)}/reject`, { reviewNote });
}

export type ReservedSubdomain = { word: string; note?: string; createdAt: string };

export function listReservedSubdomains() {
    return http.get<{ items: ReservedSubdomain[] }>("/admin/merchant-applications/reserved-subdomains");
}

export function addReservedSubdomain(word: string, note: string) {
    return http.post<{ added: boolean }>("/admin/merchant-applications/reserved-subdomains", { word, note });
}

export function removeReservedSubdomain(word: string) {
    return http.delete<{ removed: boolean }>(`/admin/merchant-applications/reserved-subdomains/${encodeURIComponent(word)}`);
}

// —— 站内信 ——

export type UserNotification = {
    id: string;
    category: string;
    title: string;
    content: string;
    link?: string;
    readAt?: string;
    createdAt: string;
};

export function listNotifications(params: { unread?: boolean; page?: number; limit?: number } = {}) {
    return http.get<{ items: UserNotification[]; total: number; page: number; limit: number }>("/notifications", { params });
}

export function unreadNotificationCount() {
    return http.get<{ count: number }>("/notifications/unread-count");
}

export function markNotificationRead(id: string) {
    return http.post<{ read: boolean }>(`/notifications/${encodeURIComponent(id)}/read`);
}

export function markAllNotificationsRead() {
    return http.post<{ updated: number }>("/notifications/read-all");
}

// —— 当前站点 ——

export type CurrentSite = {
    host: string;
    merchant: { name: string; isAgent: boolean };
    isPlatformSelf: boolean;
    fallbackReason?: string;
    site?: { id: string; domain: string; brand?: string };
};

export function getCurrentSite() {
    return http.get<CurrentSite>("/site/current");
}
