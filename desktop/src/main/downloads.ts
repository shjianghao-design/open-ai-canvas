/**
 * 下载管理。
 *
 * 桌面端的核心差异能力之一：接管下载落盘路径，统一到「下载/影策」并按项目分子目录。
 * Web 版受浏览器限制只能落到用户默认下载目录且无法改结构。
 *
 * 安全约束：
 *   - 文件名必须过滤路径分隔符与 Windows 保留字符，否则可造成目录穿越或落盘失败。
 *   - 目标目录不存在时自动创建，但只允许在用户下载根目录内创建。
 */

import { app, shell, type Session } from "electron";
import { existsSync, mkdirSync } from "node:fs";
import { basename, join, resolve, sep } from "node:path";

/** Windows 文件名非法字符 + 保留设备名。 */
const ILLEGAL_NAME = /[<>:"/\\|?*\u0000-\u001f]/g;
const RESERVED_NAMES =
	/^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\..*)?$/i;

export function sanitizeFileName(input: string, fallback = "download"): string {
	const trimmed = (input ?? "").trim();
	// 先取 basename，丢弃任何目录成分（含 ../ 与绝对路径）。
	let name = basename(trimmed.replace(/\\/g, "/")).replace(ILLEGAL_NAME, "_");
	// 去掉结尾的点和空格——Windows 会静默剥掉，导致后续比对不一致。
	name = name.replace(/[. ]+$/, "");
	if (!name || name === "." || name === "..") return fallback;
	if (RESERVED_NAMES.test(name)) return `_${name}`;
	// 超长文件名会让部分杀软拦截，截断保留扩展名。
	if (name.length > 180) {
		const dot = name.lastIndexOf(".");
		const ext = dot > 0 ? name.slice(dot) : "";
		name = name.slice(0, 180 - ext.length) + ext;
	}
	return name;
}

/** 默认下载根目录：<系统下载目录>/影策 */
export function defaultDownloadRoot(): string {
	return join(app.getPath("downloads"), "影策");
}

/** 确保目标目录存在且位于允许的根目录之内。 */
export function ensureDownloadDir(candidate: string, root = defaultDownloadRoot()): string {
	const resolvedRoot = resolve(root);
	const resolved = resolve(candidate);
	// 允许 candidate 等于 root，或在 root 之下；一旦跳出即回落到 root。
	const allowed = resolved === resolvedRoot || resolved.startsWith(resolvedRoot + sep);
	const target = allowed ? resolved : resolvedRoot;
	if (!existsSync(target)) mkdirSync(target, { recursive: true });
	return target;
}

export interface DownloadState {
	id: number;
	fileName: string;
	receivedBytes: number;
	totalBytes: number;
	state: "progressing" | "completed" | "cancelled" | "interrupted";
	savePath: string;
}

type Listener = (state: DownloadState) => void;

/**
 * 安装下载接管。
 *
 * 默认策略：静默下载到「下载/影策」根目录，不做「另存为」弹窗——
 * 画布场景下频繁批量下载，逐次弹窗会打断操作。
 * 需要自定义目录时由渲染层通过 IPC 指定（M3 的「按项目建子目录」）。
 */
export function installDownloadManager(
	target: Session,
	onChange: Listener,
	options: { root?: () => string } = {},
): () => string {
	const rootOf = options.root ?? defaultDownloadRoot;

	target.on("will-download", (_event, item) => {
		const folder = ensureDownloadDir(rootOf());
		const fileName = sanitizeFileName(item.getFilename(), `download-${Date.now()}`);
		const savePath = join(folder, fileName);

		item.setSavePath(savePath);

		const emit = (state: DownloadState["state"]) =>
			onChange({
				id: item.getStartTime(),
				fileName,
				receivedBytes: item.getReceivedBytes(),
				totalBytes: item.getTotalBytes(),
				state,
				savePath,
			});

		item.on("updated", (_e, state) => {
			// 只上报进行中与被打断，完成与取消由 done 统一处理，避免重复事件。
			if (state === "progressing") emit("progressing");
			if (state === "interrupted") emit("interrupted");
		});
		item.once("done", (_e, state) => {
			const normalized: DownloadState["state"] =
				state === "completed" ? "completed" : state === "cancelled" ? "cancelled" : "interrupted";
			emit(normalized);
			// 完成后在系统通知中心提示一次，用户切走窗口也能感知。
			if (normalized === "completed") {
				const { Notification } = require("electron") as typeof import("electron");
				if (Notification.isSupported()) {
					const notice = new Notification({
						title: "下载完成",
						body: fileName,
						silent: true,
					});
					notice.on("click", () => void shell.showItemInFolder(savePath));
					notice.show();
				}
			}
		});
	});

	return rootOf;
}