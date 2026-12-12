/**
 * 窗口尺寸持久化。
 *
 * 只依赖 Electron API，不区分平台：macOS 后期接入时可直接复用。
 * Windows 与 macOS 的差异集中在「关闭窗口的行为」（见 index.ts 的 hideOnClose）。
 */

import { screen } from "electron";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

export interface WindowState {
	width: number;
	height: number;
	x?: number;
	y?: number;
	maximized: boolean;
}

const DEFAULT_STATE: WindowState = { width: 1440, height: 900, maximized: false };
const MIN_WIDTH = 1100;
const MIN_HEIGHT = 720;

export function windowStatePath(userData: string): string {
	return join(userData, "window-state.json");
}

/** 校验落盘状态：尺寸越界或落在已拔掉的显示器上时回落到默认值。 */
function sanitize(raw: unknown): WindowState {
	if (!raw || typeof raw !== "object") return { ...DEFAULT_STATE };
	const input = raw as Partial<WindowState>;

	const width = Number(input.width);
	const height = Number(input.height);
	const state: WindowState = {
		width: Number.isFinite(width) ? Math.max(MIN_WIDTH, Math.round(width)) : DEFAULT_STATE.width,
		height: Number.isFinite(height) ? Math.max(MIN_HEIGHT, Math.round(height)) : DEFAULT_STATE.height,
		maximized: input.maximized === true,
	};

	const x = Number(input.x);
	const y = Number(input.y);
	if (Number.isFinite(x) && Number.isFinite(y)) {
		// 判断是否仍落在某个可用显示器内，否则窗口会开在屏幕外「消失」。
		const visible = screen.getAllDisplays().some(display => {
			const { x: dx, y: dy, width: dw, height: dh } = display.workArea;
			return x < dx + dw - 80 && x + state.width > dx + 80 && y < dy + dh - 40 && y + 40 > dy;
		});
		if (visible) {
			state.x = Math.round(x);
			state.y = Math.round(y);
		}
	}
	return state;
}

export function loadWindowState(userData: string): WindowState {
	const file = windowStatePath(userData);
	if (!existsSync(file)) return { ...DEFAULT_STATE };
	try {
		return sanitize(JSON.parse(readFileSync(file, "utf8")));
	} catch {
		return { ...DEFAULT_STATE };
	}
}

export function saveWindowState(userData: string, state: WindowState): void {
	const file = windowStatePath(userData);
	try {
		mkdirSync(dirname(file), { recursive: true });
		writeFileSync(file, JSON.stringify(state, null, 2), "utf8");
	} catch (error) {
		console.warn("[window-state] 保存失败", error);
	}
}