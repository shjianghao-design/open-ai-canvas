/**
 * 自绘标题栏。
 *
 * 只在桌面端渲染；Web 端由浏览器原生标题栏承担，无需重复。
 *
 * 关键实现约束（Windows 无边框窗口的通病）：
 *   1. 拖拽区必须用 -webkit-app-region: drag，但按钮要用 no-drag 覆盖，
 *      否则按钮点不动（点击被当成拖拽起始）。
 *   2. 双击拖拽区最大化需要自己实现——Electron 的无边框窗口不继承系统行为。
 *   3. 最大化状态下窗口边缘不可拖动改尺寸，这是预期行为，不要试图修复。
 *
 * macOS 预留：后期用 titleBarStyle: "hiddenInset" 时，本组件只需把左侧留出
 * 红灯按钮的空间（见 MAC_TRAFFIC_LIGHT_INSET），控件布局不用改。
 */

import { useEffect, useState } from "react";

import { desktop } from "@/lib/desktop-bridge";

/** macOS 红绿灯按钮占位宽度（后期启用 hiddenInset 时生效）。 */
const MAC_TRAFFIC_LIGHT_INSET = 78;

/** 标题栏高度。与主进程 BrowserWindow 的 frame 配置配合，不要随意改动。 */
const TITLEBAR_HEIGHT = 40;

export function DesktopTitleBar() {
	const api = desktop();
	const [maximized, setMaximized] = useState(false);
	const isMac = api?.platform === "darwin";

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

	// Web 环境不渲染，保持原有布局。
	if (!api) return null;

	const handleDoubleClick = () => {
		void api.window.toggleMaximize();
	};

	return (
		<div
			className="flex shrink-0 items-center justify-between border-b border-white/5 bg-[#0f0f11] select-none"
			style={{
				height: TITLEBAR_HEIGHT,
				// @ts-expect-error CSS 自定义属性不在 React 类型里
				"-webkit-app-region": "drag",
				paddingLeft: isMac ? MAC_TRAFFIC_LIGHT_INSET : 12,
			}}
			onDoubleClick={handleDoubleClick}
		>
			{/* 左侧：应用名。留空可换成项目名（由上层传入会更灵活，M2 再做）。 */}
			<div className="flex items-center gap-2 pl-2 text-xs font-medium text-white/45">
				<span>影策</span>
			</div>

			{/* 右侧：窗口控制。Windows 才有最小化/最大化/关闭，macOS 用系统红绿灯。 */}
			{!isMac && (
				<div className="flex h-full" style={{ WebkitAppRegion: "no-drag" } as React.CSSProperties}>
					<WindowButton label="最小化" onClick={() => void api.window.minimize()}>
						<svg width="10" height="10" viewBox="0 0 10 10" aria-hidden>
							<rect x="0" y="4.5" width="10" height="1" fill="currentColor" />
						</svg>
					</WindowButton>
					<WindowButton
						label={maximized ? "还原" : "最大化"}
						onClick={() => void api.window.toggleMaximize()}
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
					<WindowButton label="关闭" danger onClick={() => void api.window.close()}>
						<svg width="10" height="10" viewBox="0 0 10 10" aria-hidden>
							<path d="M0.5 0.5L9.5 9.5M9.5 0.5L0.5 9.5" stroke="currentColor" />
						</svg>
					</WindowButton>
				</div>
			)}
		</div>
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
			className={`flex h-full w-11 items-center justify-center text-white/55 transition-colors ${
				danger ? "hover:bg-[#e81123] hover:text-white" : "hover:bg-white/8 hover:text-white"
			}`}
		>
			{children}
		</button>
	);
}