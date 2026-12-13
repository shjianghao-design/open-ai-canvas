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

/**
 * 客户端自身的版本号，取自 desktop/package.json 的 version。
 *
 * 必须与 resolveVersion() 严格区分：
 *   - resolveVersion() 取仓库根 VERSION，是**网站**版本（如 1.9.2-mc-r1）；
 *   - 本函数取 package.json，是**客户端**版本（如 0.1.0），也是 electron-builder
 *     写进安装包的版本、更新源 latest.yml 的 version。
 * 客户端向服务端上报、与更新源比对，用的都必须是后者。历史上 preload 误用了前者，
 * 导致 0.1.0 的客户端上报 1.9.2-mc-r1，强制升级链路静默失效。
 */
function resolveDesktopVersion() {
	const pkgFile = join(root, "package.json");
	if (!existsSync(pkgFile)) return "0.0.0";
	const pkg = JSON.parse(readFileSync(pkgFile, "utf8"));
	return String(pkg.version ?? "0.0.0").trim() || "0.0.0";
}

const version = resolveVersion();
const desktopVersion = resolveDesktopVersion();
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
		// preload 在拿不到主进程版本时的兜底值，必须是客户端版本而不是网站版本。
		"process.env.YINGCE_DESKTOP_VERSION": JSON.stringify(desktopVersion),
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