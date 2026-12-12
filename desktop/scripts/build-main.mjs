/**
 * 构建主进程与 preload。
 *
 * 用 esbuild 把 TS 打成两个 CJS 单文件：
 *   dist/main/index.cjs
 *   dist/preload/index.cjs
 *
 * 为什么是 CJS：Electron 的 preload 在 sandbox:true 下不支持 ESM。
 * 主进程用 CJS 可以避免与 .mjs 的模块解析歧义，且 electron-updater 是 CJS 包。
 */

import { build } from "esbuild";
import { mkdirSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");
const outDir = join(root, "dist");

/** 版本号来源：优先环境变量，其次仓库 VERSION 文件（去掉 v 前缀）。 */
function resolveVersion() {
	const fromEnv = process.env.YINGCE_BUILD_VERSION?.trim();
	if (fromEnv) return fromEnv;
	const versionFile = resolve(root, "..", "VERSION");
	if (existsSync(versionFile)) {
		const raw = readFileSync(versionFile, "utf8").trim();
		return raw.replace(/^v/, "");
	}
	return "0.0.0-dev";
}

const version = resolveVersion();
mkdirSync(join(outDir, "main"), { recursive: true });
mkdirSync(join(outDir, "preload"), { recursive: true });

const shared = {
	bundle: true,
	platform: "node",
	target: "node20",
	format: "cjs",
	sourcemap: true,
	minify: false, // 保留可读性，便于线上问题定位；如需减小体积可在发布构建打开
	define: {
		"process.env.YINGCE_BUILD_VERSION": JSON.stringify(version),
	},
	external: [
		// Electron 与 electron-updater 由运行时提供，不能打进 bundle。
		"electron",
		"electron-updater",
	],
	logLevel: "info",
};

await build({
	...shared,
	entryPoints: [join(root, "src/main/index.ts")],
	outfile: join(outDir, "main/index.cjs"),
	banner: {
		js: "/* yingce-desktop main bundle */",
	},
});

/**
 * 额外汇出一个「仅协议处理器」的入口，供 scripts/smoke.cjs 隔离测试。
 *
 * 为什么不复用 index.cjs：主进程入口一旦 require 就会执行单实例锁、创建窗口、
 * 注册 IPC，测试无法只断言协议行为，且会在 CI 里弹出窗口。
 * 单独 bundle 一个纯模块入口，依赖面最小，行为可预测。
 *
 * 该文件不参与打包（electron-builder 的 files 已排除 dist/main/test-*）。
 */
await build({
	...shared,
	entryPoints: [join(root, "src/main/protocol.ts")],
	outfile: join(outDir, "main/protocol.cjs"),
});

await build({
	...shared,
	entryPoints: [join(root, "src/preload/index.ts")],
	outfile: join(outDir, "preload/index.cjs"),
});

// 把版本写进产物旁的元数据，供打包与诊断读取。
writeFileSync(
	join(outDir, "build-meta.json"),
	JSON.stringify({ version, builtAt: new Date().toISOString(), platform: process.platform }, null, 2),
);

console.info(`[build-main] 完成 version=${version}`);