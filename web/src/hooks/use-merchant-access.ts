import { useEffect, useState } from "react";

// M5：探测当前域名是否属于某个商户（决定「商户后台」入口是否显示）。
//
// 判定依据是 GET /api/merchant/self 是否成功：
//   - 200 → 当前域名解析到某商户，且调用者是该商户 owner/manager → 显示入口
//   - 403/其他 → 不是商户后台（普通用户、或平台自营域名下无成员身份）
//
// 结果按会话缓存一次，避免每个页面重复请求；登出后由页面刷新自然失效。

let cached: boolean | null = null;
let inflight: Promise<boolean> | null = null;

async function probe(): Promise<boolean> {
    try {
        const res = await fetch("/api/merchant/self", { credentials: "include" });
        return res.ok;
    } catch {
        return false;
    }
}

export function useMerchantAccess(): boolean {
    const [allowed, setAllowed] = useState<boolean>(cached === true);

    useEffect(() => {
        if (cached !== null) {
            setAllowed(cached);
            return;
        }
        let alive = true;
        if (!inflight) {
            inflight = probe().then((value) => {
                cached = value;
                inflight = null;
                return value;
            });
        }
        void inflight.then((value) => {
            if (alive) setAllowed(value);
        });
        return () => {
            alive = false;
        };
    }, []);

    return allowed;
}
