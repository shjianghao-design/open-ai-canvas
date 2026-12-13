/**
 * 桌面端外壳：自绘标题栏 + 内容区。
 *
 * 只在桌面端生效。Web 端直接透传 children，DOM 结构与样式完全不变 —— 这一点
 * 是硬约束：线上 Web 版不允许因为客户端改动而出现任何布局差异。
 *
 * 高度处理（容易踩坑）：
 *   页面大量使用 `h-dvh`（1 个视口高度）。若标题栏作为 flex 兄弟出现，
 *   内容区仍是 100dvh，会整体溢出 40px，底部被裁掉。
 *   因此这里给外壳加 `.desktop-shell` 作用域，并用 CSS 把该作用域内的
 *   `h-dvh` 折算为「父容器剩余高度」。见 desktop-shell.css。
 *
 * 为什么不改主进程加回系统标题栏：无边框是为了把纵向空间让给画布，
 * 且客户端加载的是远程站点，改前端即可全量生效，用户不必重装。
 */

import type { ReactNode } from "react";

import { isDesktop } from "@/lib/desktop-bridge";
import { DesktopTitleBar } from "./desktop-title-bar";
import "./desktop-shell.css";

export function DesktopShell({ children }: { children: ReactNode }) {
	if (!isDesktop()) return <>{children}</>;

	return (
		<div className="desktop-shell flex h-full min-h-0 w-full flex-col overflow-hidden">
			<DesktopTitleBar />
			{/* flex-1 + min-h-0：让内部滚动容器正确收缩，避免内容把外壳撑破。 */}
			<div className="desktop-shell-content relative flex min-h-0 w-full flex-1 flex-col overflow-hidden">{children}</div>
		</div>
	);
}
