/**
 * 自绘标题栏。
 *
 * 只在桌面端渲染；Web 端由浏览器原生标题栏承担，无需重复。
 *
 * 为什么必须自绘：主进程在 Windows 上把窗口设为 `frame: false`（无边框），
 * 以便把纵向空间全部让给画布。但无边框窗口**不继承任何系统标题栏**，
 * 最小化 / 最大化 / 关闭三个按钮必须由渲染层自己画，否则用户没有任何
 * 关闭窗口的手段，且无法拖动窗口、无法双击最大化。
 *
 * 历史缺陷（本文件重写的原因）：该组件写好后从未被任何地方挂载，
 * 于是 Windows 客户端表现为「一个没有标题栏的全屏窗口」——按钮全无、
 * 窗口不可拖动。挂载点在 router.tsx 的 RootLayout 外层（见 desktop-shell.tsx）。
 *
 * 关键实现约束（Windows 无边框窗口的通病）：
 *   1. 拖拽区必须用 -webkit-app-region: drag，但按钮要用 no-drag 覆盖，
 *      否则按钮点不动（点击被当成拖拽起始）。
 *   2. 双击拖拽区最大化需要自己实现——Electron 的无边框窗口不继承系统行为。
 *   3. 最大化状态下窗口边缘不可拖动改尺寸，这是预期行为，不要试图修复。
 *
 * 本组件同时承担「前进 / 后退 / 回首页」导航：无边框窗口没有浏览器
 * 自带的工具栏，用户进入画布后无处可退，必须补上这三个按钮。
 * 导航走 react-router 的 history（useNavigate），不触发整页刷新，
 * 画布状态因此不会丢失。
 *
 * macOS 预留：后期用 titleBarStyle: "hiddenInset" 时，本组件只需把左侧留出
 * 红灯按钮的空间（见 MAC_TRAFFIC_LIGHT_INSET），控件布局不用改。
 */

import { ArrowLeft, ArrowRight, Home } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router";

import { desktop } from "@/lib/desktop-bridge";
import { useAppearanceStore } from "@/stores/use-appearance-store";

/** macOS 红绿灯按钮占位宽度（后期启用 hiddenInset 时生效）。 */
const MAC_TRAFFIC_LIGHT_INSET = 78;

/** 标题栏高度。与 CSS 变量 --desktop-titlebar-h 保持一致，不要单边改动。 */
const TITLEBAR_HEIGHT = 40;

export function DesktopTitleBar() {
	const api = desktop();
	const navigate = useNavigate();
	const { pathname } = useLocation();
	// 品牌名必须读后台配置，不能写死：线上运营配置的是「Create」，
	// 硬编码「影策」会让标题栏与页面主体品牌不一致。
	const brandName = useAppearanceStore((state) => state.appearance.brandName);
	const [maximized, setMaximized] = useState(false);
	const isMac = api?.platform === "darwin";

	// Web 环境不渲染，保持原有布局。放在所有 Hook 之后，避免条件调用。
	const isDesktopShell = Boolean(api);

	useEffect(() => {
		if (!api) return;
		let alive = true;
		void api.window.isMaximized().then(value => {
			if (alive) setMaximized(value);
		});
		// 最大化可能由系统快捷键、双击、Aero Snap 触发，必须订阅而不是只靠点击推断。
		const off = api.window.onMaximizeChange(setMaximized);
		return () => {
			alive = false;
			off();
		};
	}, [api]);

	const goBack = useCallback(() => {
		// history.state.idx 是 react-router 的栈深标记：为 0 说明没有上一条可退，
		// 此时退到首页，避免点了没反应。
		const idx = (window.history.state as { idx?: number } | null)?.idx ?? 0;
		if (idx > 0) navigate(-1);
		else navigate("/");
	}, [navigate]);

	const goForward = useCallback(() => {
		navigate(1);
	}, [navigate]);

	const goHome = useCallback(() => {
		navigate("/");
	}, [navigate]);

	if (!isDesktopShell) return null;

	const handleDoubleClick = () => {
		void api?.window.toggleMaximize();
	};

	const atRoot = pathname === "/";

	return (
		<div
			className="desktop-titlebar flex shrink-0 items-center justify-between border-b border-white/5 bg-[#0f0f11] select-none"
			style={{
				height: TITLEBAR_HEIGHT,
				// @ts-expect-error CSS 自定义属性不在 React 类型里
				"-webkit-app-region": "drag",
				paddingLeft: isMac ? MAC_TRAFFIC_LIGHT_INSET : 8,
			}}
			onDoubleClick={handleDoubleClick}
		>
			{/* 左侧：导航 + 应用名。画布类应用需要频繁在「首页 / 画布」之间来回，
			    这三个按钮是用户在无边框窗口里唯一的退路。 */}
			<div className="flex min-w-0 items-center gap-1" style={{ WebkitAppRegion: "no-drag" } as React.CSSProperties}>
				<NavButton label="后退" disabled={atRoot} onClick={goBack}>
					<ArrowLeft />
				</NavButton>
				<NavButton label="前进" onClick={goForward}>
					<ArrowRight />
				</NavButton>
				<NavButton label="回到首页" disabled={atRoot} onClick={goHome}>
					<Home />
				</NavButton>
				{brandName ? (
					<span className="ml-1.5 truncate text-xs font-medium text-white/50">{brandName}</span>
				) : null}
			</div>

			{/* 右侧：窗口控制。Windows 才有最小化/最大化/关闭，macOS 用系统红绿灯。 */}
			{!isMac && (
				<div className="flex h-full" style={{ WebkitAppRegion: "no-drag" } as React.CSSProperties}>
					<WindowButton label="最小化" onClick={() => void api?.window.minimize()}>
						<svg width="10" height="10" viewBox="0 0 10 10" aria-hidden>
							<rect x="0" y="4.5" width="10" height="1" fill="currentColor" />
						</svg>
					</WindowButton>
					<WindowButton
						label={maximized ? "还原" : "最大化"}
						onClick={() => void api?.window.toggleMaximize()}
					>
						{maximized ? (
							<svg width="10" height="10" viewBox="0 0 10 10" aria-hidden>
								<rect x="0.5" y="2.5" width="7" height="7" fill="none" stroke="currentColor" />
								<path d="M2.5 2.5V0.5H9.5V7.5H7.5" fill="none" stroke="currentColor" />
							</svg>
						) : (
							<svg width="10" height="10" viewBox="0 0 10 10" aria-hidden>
								<rect x="0.5" y="0.5" width="9" height="9" fill="none" stroke="currentColor" />
							</svg>
						)}
					</WindowButton>
					<WindowButton label="关闭" danger onClick={() => void api?.window.close()}>
						<svg width="10" height="10" viewBox="0 0 10 10" aria-hidden>
							<path d="M0.5 0.5L9.5 9.5M9.5 0.5L0.5 9.5" stroke="currentColor" />
						</svg>
					</WindowButton>
				</div>
			)}
		</div>
	);
}

function NavButton({
	label,
	onClick,
	disabled,
	children,
}: {
	label: string;
	onClick: () => void;
	disabled?: boolean;
	children: React.ReactNode;
}) {
	return (
		<button
			type="button"
			aria-label={label}
			title={label}
			onClick={onClick}
			disabled={disabled}
			className="desktop-titlebar-nav grid size-7 place-items-center rounded-md text-white/70 transition-colors hover:bg-white/10 hover:text-white disabled:pointer-events-none disabled:text-white/25 [&_svg]:size-3.5"
		>
			{children}
		</button>
	);
}

function WindowButton({
	label,
	onClick,
	danger,
	children,
}: {
	label: string;
	onClick: () => void;
	danger?: boolean;
	children: React.ReactNode;
}) {
	return (
		<button
			type="button"
			aria-label={label}
			title={label}
			onClick={onClick}
			className={`flex h-full w-11 items-center justify-center text-white/70 transition-colors ${
				danger ? "hover:bg-[#e81123] hover:text-white" : "hover:bg-white/10 hover:text-white"
			}`}
		>
			{children}
		</button>
	);
}
