/**
 * 清理构建产物。只删本工程生成目录，不触碰 web/ 与仓库其它位置。
 */

import { rm } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");

const targets = [
	join(root, "dist"),
	join(root, "web-dist"),
	join(root, "release"),
];

for (const target of targets) {
	await rm(target, { recursive: true, force: true });
	console.info(`[clean] 已删除 ${target}`);
}