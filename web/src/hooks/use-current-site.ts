import { useEffect, useState } from "react";

import { getCurrentSite, type CurrentSite } from "@/services/api/merchant-agent";

// 当前站点信息（决定品牌展示与「申请代理」入口是否显示）。
//
// 与 useMerchantAccess 的分工：
//   - useMerchantAccess 问「我能不能进商户后台」（看成员身份）
//   - 本 hook 问「我现在在谁的站点上」（看域名）
// 代理商子域名下 isPlatformSelf=false，此时不应再显示「申请代理」入口。
//
// 结果按会话缓存一次；登出/切换域名会整页刷新，缓存自然失效。

let cached: CurrentSite | null = null;
let inflight: Promise<CurrentSite | null> | null = null;

async function probe(): Promise<CurrentSite | null> {
    try {
        return await getCurrentSite();
    } catch {
        return null;
    }
}

export function useCurrentSite(): { site: CurrentSite | null; loading: boolean } {
    const [site, setSite] = useState<CurrentSite | null>(cached);
    const [loading, setLoading] = useState(cached === null);

    useEffect(() => {
        if (cached !== null) {
            setSite(cached);
            setLoading(false);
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
            if (alive) {
                setSite(value);
                setLoading(false);
            }
        });
        return () => {
            alive = false;
        };
    }, []);

    return { site, loading };
}
