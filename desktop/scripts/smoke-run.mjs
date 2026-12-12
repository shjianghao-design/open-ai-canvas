/**
 * 冒烟测试启动器（纯 Node）。
 *
 * 存在的理由：本机环境带 ELECTRON_RUN_AS_NODE=1（由父进程注入），
 * 会让 electron.exe 以纯 Node 模式运行，此时 require("electron") 只有路径字符串，
 * 拿不到 app 等 API，表现为 "Cannot read properties of undefined (reading 'whenReady')"。
 *
 * 这个变量无法用 shell 的 KEY= 前缀覆盖（子进程会继承父进程的环境块），
 * 必须在 spawn 的 env 里显式删除。这里用 Node 的 env 对象操作，跨平台可靠。
 */

import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");

/** Electron 二进制：优先用本地安装的，避免 npx 再次注入环境变量。 */
function resolveElectron() {
	const local = join(root, "node_modules", "electron", "dist", "electron.exe");
	if (existsSync(local)) return { command: local, args: [] };
	// 非 Windows / 未安装时回退到包内的 cli.js（它会在 spawn 时重新注入变量，仅作最后手段）
	const cli = join(root, "node_modules", "electron", "cli.js");
	if (existsSync(cli)) return { command: process.execPath, args: [cli] };
	throw new Error("未找到 Electron，请先执行 npm install");
}

const { command, args } = resolveElectron();

const env = { ...process.env };
// 关键：删除而不是置空。置空在某些 Electron 版本里仍被判为 "已设置"。
delete env.ELECTRON_RUN_AS_NODE;
// 让测试使用独立 userData，避免污染正常安装的登录态与窗口位置。
env.YINGCE_SMOKE = "1";

console.info(`[smoke] 启动 ${command}`);

const child = spawn(command, [...args, join(root, "scripts", "smoke.cjs")], {
	env,
	stdio: "inherit",
	cwd: root,
});

child.on("exit", code => {
	console.info(`[smoke] 退出码 ${code}`);
	process.exit(code ?? 1);
});

child.on("error", error => {
	console.error("[smoke] 启动失败", error);
	process.exit(1);
});