/**
 * 打包后改写 Electron Fuse 位。
 *
 * 只做一件必须做的事：关闭 embedded asar 完整性校验。
 *
 * 为什么必须关：开启时 Electron 启动会校验 exe 内嵌的 asar SHA256，
 * 而写入该哈希的步骤与 signAndEditExecutable 共用 winCodeSign 工具链；
 * 本机无管理员权限解压该包会失败，于是哈希要么没写、要么写了旧的，
 * 结果就是双击无反应、退出码 0、连 console 都没有 —— 极难定位。
 *
 * 其余 Fuse 保持安全向的默认值：禁 runAsNode、禁 NODE_OPTIONS、
 * 禁 --inspect，只允许从 asar 加载应用代码。
 */

import { FuseV1Options, FuseVersion, flipFuses } from "@electron/fuses";
import { existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");
const exe = process.argv[2] ?? join(root, "release", "win-unpacked", "影策.exe");

if (!existsSync(exe)) {
	console.error(`[fuses] 找不到 exe：${exe}`);
	process.exit(1);
}

await flipFuses(exe, {
	version: FuseVersion.V1,
	[FuseV1Options.RunAsNode]: false,
	[FuseV1Options.EnableCookieEncryption]: true,
	[FuseV1Options.EnableNodeOptionsEnvironmentVariable]: false,
	[FuseV1Options.EnableNodeCliInspectArguments]: false,
	// 关键项：关闭后不再校验 asar 哈希。
	[FuseV1Options.EnableEmbeddedAsarIntegrityValidation]: false,
	[FuseV1Options.OnlyLoadAppFromAsar]: true,
});

console.log(`[fuses] ok ${exe}`);
