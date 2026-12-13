/**
 * 把 web/dist 的关键子集复制到 desktop/web-dist，供打包进 asar。
 *
 * 双轨策略（重要）：
 *
 *   【轨道一｜锁版本】JS / CSS / 字体 / wasm / index.html
 *     必须全量打进安装包。原因：这些文件带内容哈希（index-B9MGcUOa.js），
 *     index.html 引用的是构建时的那一批。若走"部分本地 + 部分 CDN"，一旦远端
 *     发版删除了旧 chunk，本地入口能打开但后续按需加载的 chunk 会 404 —— 表现
 *     为"点进某个功能页白屏"，且极难排查。版本随 App 走，永不出现这种错配。
 *
 *   【轨道二｜回源】大体积纯数据资源（3D 模型 / 灯光预设 / 主题 / 示例工程 / 缩略图）
 *     不进安装包，由协议处理器回源 CDN，首次使用后由 Chromium HTTP 缓存持有。
 *     这类资源体积大（合计约 130MB）、与代码版本无耦合、缺失时只影响单个功能。
 *
 * 体积门禁：轨道一超过 BUDGET_MB 直接构建失败，防止后续加资源悄悄把安装包撑爆。
 */

import { cp, mkdir, readdir, rm, stat, writeFile } from "node:fs/promises";
import { existsSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const desktopRoot = resolve(here, "..");
const webDist = resolve(desktopRoot, "..", "web", "dist");
const outDir = join(desktopRoot, "web-dist");

/** 轨道一下的硬上限（MB）。当前实测约 86MB，留 15MB 余量。 */
const BUDGET_MB = 100;

/**
 * 回源目录：不进安装包。
 * 每一项都标注体积与影响面，新增排除项请一并补注释。
 */
const CDN_ONLY = new Map([
	["ecommerce-models", 29], // 电商 3D 商品模型，仅电商工作台使用
	["lighting-presets", 18], // 预演灯光预设，仅 previs 使用
	["workflow-samples-reference", 17], // 示例工程（含 -211476 变体），仅示例入口
	["workflow-samples-reference-211476", 5],
	["workflow-samples-v2", 3],
	["workflow-samples", 1],
	["inspiration-thumbs", 12], // 灵感广场缩略图，纯列表展示
	["inspirations", 3.3], // 灵感广场正文
	["themes", 8.3], // 画布主题包
	["images", 7], // 静态配图
	["doll", 6.1], // 玩偶模块资源
	["short-drama-styles", 4.6], // 短剧风格预设
	["commerce", 1.5], // 电商模块静态资源
	["mediapipe", 11], // 人脸/手势模型，仅 previs 动作捕捉使用
]);

/** 轨道一始终纳入的顶层文件（非目录）。 */
const ALWAYS_FILES = new Set([
	"index.html",
	"logo.svg",
	"favicon.ico",
	"favicon-16x16.png",
	"favicon-32x32.png",
	"apple-touch-icon.png",
	"manifest.webmanifest",
	"robots.txt",
]);

function formatMB(bytes) {
	return `${(bytes / 1048576).toFixed(1)}MB`;
}

async function dirSize(dir) {
	let total = 0;
	const entries = await readdir(dir, { withFileTypes: true });
	for (const entry of entries) {
		const full = join(dir, entry.name);
		if (entry.isDirectory()) total += await dirSize(full);
		else total += (await stat(full)).size;
	}
	return total;
}

async function main() {
	if (!existsSync(webDist)) {
		throw new Error(`web/dist 不存在，请先在 web 目录执行 npm run build\n路径：${webDist}`);
	}

	// 某些受管环境（如 IDE 沙箱）会把 node 的 rm 劫持成调用外部回收站程序，
	// 该程序在无桌面会话时超时，导致暂存永远失败。此时允许调用方预先清空
	// 目标目录并置 YINGCE_SKIP_STAGE_CLEAN=1 跳过这里的删除动作。
	// 仅为构建脚本的兼容开关，不影响运行时行为。
	if (process.env.YINGCE_SKIP_STAGE_CLEAN === "1") {
		console.info("[stage-web] 跳过清空 web-dist（YINGCE_SKIP_STAGE_CLEAN=1）");
	} else {
		await rm(outDir, { recursive: true, force: true });
	}
	await mkdir(outDir, { recursive: true });

	const entries = await readdir(webDist, { withFileTypes: true });
	const copied = [];
	const skipped = [];

	for (const entry of entries) {
		const source = join(webDist, entry.name);

		if (entry.isDirectory()) {
			if (CDN_ONLY.has(entry.name)) {
				skipped.push({ name: entry.name, size: await dirSize(source) });
				continue;
			}
			const target = join(outDir, entry.name);
			await cp(source, target, { recursive: true });
			copied.push({ name: `${entry.name}/`, size: await dirSize(target) });
			continue;
		}

		// 顶层散文件：白名单纳入，其余（如 sitemap.xml、验证文件）不随客户端分发。
		if (!ALWAYS_FILES.has(entry.name)) {
			const info = await stat(source);
			skipped.push({ name: entry.name, size: info.size });
			continue;
		}
		await cp(source, join(outDir, entry.name));
		copied.push({ name: entry.name, size: (await stat(source)).size });
	}

	const total = await dirSize(outDir);

	console.info("\n[stage-web] 打进安装包：");
	for (const item of copied.sort((a, b) => b.size - a.size)) {
		console.info(`  ✓ ${item.name.padEnd(28)} ${formatMB(item.size)}`);
	}
	console.info("\n[stage-web] 回源 CDN（不打包）：");
	let skippedTotal = 0;
	for (const item of skipped.sort((a, b) => b.size - a.size)) {
		console.info(`  → ${item.name.padEnd(28)} ${formatMB(item.size)}`);
		skippedTotal += item.size;
	}
	console.info(
		`\n[stage-web] 本地合计 ${formatMB(total)} ｜ 回源合计 ${formatMB(skippedTotal)} ｜ 原始 ${formatMB(total + skippedTotal)}`,
	);

	if (total > BUDGET_MB * 1048576) {
		throw new Error(
			`[stage-web] 体积超限：${formatMB(total)} > 预算 ${BUDGET_MB}MB。` +
				`\n请检查是否新增了未列入 CDN_ONLY 的大目录，或调整 BUDGET_MB。`,
		);
	}

	await writeFile(
		join(outDir, ".stage-manifest.json"),
		JSON.stringify(
			{
				stagedAt: new Date().toISOString(),
				total,
				budgetMB: BUDGET_MB,
				copied: copied.map(item => ({ name: item.name, size: item.size })),
				cdnOnly: skipped.map(item => ({ name: item.name, size: item.size })),
			},
			null,
			2,
		),
	);

	console.info(`[stage-web] 完成，输出 ${relative(desktopRoot, outDir)}`);
}

main().catch(error => {
	console.error("[stage-web] 失败：", error.message ?? error);
	process.exit(1);
});