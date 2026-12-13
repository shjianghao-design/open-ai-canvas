/**
 * preload 注入测试启动器。
 *
 * 与 smoke-run.mjs 同一套理由：本机父进程注入了 ELECTRON_RUN_AS_NODE=1，
 * 会让 electron.exe 以纯 Node 模式跑，require("electron") 拿不到 app，
 * 且该变量在父进程环境块里，shell 的 KEY= 前缀覆盖不掉。
 * 必须在 spawn 的 env 里 delete 掉。
 */

import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");

const local = join(root, "node_modules", "electron", "dist", "electron.exe");
const cli = join(root, "node_modules", "electron", "cli.js");
const command = existsSync(local) ? local : process.execPath;
const args = existsSync(local) ? [] : [cli];

if (!existsSync(local) && !existsSync(cli)) {
	console.error("未找到 Electron，请先执行 npm install");
	process.exit(1);
}

const env = { ...process.env };
delete env.ELECTRON_RUN_AS_NODE;

console.info(`[preload-test] 启动 ${command}`);

const child = spawn(command, [...args, join(root, "scripts", "preload-inject-test.cjs")], {
	env,
	stdio: "inherit",
	cwd: root,
});

child.on("exit", code => process.exit(code ?? 1));
child.on("error", error => {
	console.error("[preload-test] 启动失败", error);
	process.exit(1);
});
