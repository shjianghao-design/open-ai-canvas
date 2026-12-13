/**
 * 线路择优端到端验证启动器（纯 Node）。
 *
 * 与 smoke-run.mjs 同样的理由：本机环境带 ELECTRON_RUN_AS_NODE=1，
 * 会让 electron.exe 以纯 Node 模式运行，拿不到 app / net 等 API。
 * 必须显式从 spawn 的 env 中删除（置空不够，某些版本仍判为已设置）。
 */

import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const local = join(root, "node_modules", "electron", "dist", "electron.exe");
if (!existsSync(local)) throw new Error("未找到 Electron，请先执行 npm install");

const env = { ...process.env };
delete env.ELECTRON_RUN_AS_NODE;
// 独立 userData，避免污染正常安装的登录态。
env.YINGCE_ROUTE_VERIFY = "1";

/**
 * 模拟"开梯子"：Chromium 的 net.fetch 只认系统代理设置，不认 HTTP_PROXY 环境变量。
 * 因此用 --proxy-server 让整个 Electron 网络栈走指定代理，这才是与真实客户端一致的路径。
 * 用法：YINGCE_VERIFY_PROXY=http://127.0.0.1:7897 node scripts/verify-route-electron-run.mjs
 */
const proxy = process.env.YINGCE_VERIFY_PROXY?.trim();
const extraArgs = proxy ? [`--proxy-server=${proxy}`] : [];

const child = spawn(local, [...extraArgs, join(root, "scripts", "verify-route-electron.cjs")], {
	env,
	stdio: "inherit",
	cwd: root,
});

child.on("exit", code => process.exit(code ?? 1));
child.on("error", error => {
	console.error("[route-verify] 启动失败", error);
	process.exit(1);
});
