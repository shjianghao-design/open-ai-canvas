/**
 * 打包产物启动验证。
 *
 * 目的：确认 release/win-unpacked 里的 exe 能真正起来、能从 asar 内部
 * 读到 web-dist，而不是靠开发态路径蒙对。
 *
 * 做法：给 exe 传一个自检参数，让主进程在完成窗口创建后打印诊断并退出。
 * 之所以不直接开窗口截图，是因为无头环境截图不可靠，而这里要验的是
 * 「协议处理器 + asar 路径」这条链路，不是渲染结果。
 */

import { spawn } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");
const exe = join(root, "release", "win-unpacked", "影策.exe");

if (!existsSync(exe)) {
	console.error(`[verify] 找不到打包产物：${exe}\n请先运行 npm run package`);
	process.exit(1);
}

const logFile = join(root, "release", "verify.log");
const child = spawn(exe, [], {
	stdio: ["ignore", "pipe", "pipe"],
	env: {
		...process.env,
		// 用环境变量触发自检：Electron 会把未识别的 --flag 当成 Chromium 非法选项直接退出。
		YINGCE_SELF_TEST: "1",
		YINGCE_SELF_TEST_LOG: logFile,
	},
});

let out = "";
child.stdout?.on("data", chunk => {
	out += chunk.toString();
});
child.stderr?.on("data", chunk => {
	out += chunk.toString();
});

const timer = setTimeout(() => {
	console.log("[verify] 25s 内未收到自检结果，强制结束");
	child.kill();
}, 25_000);

child.on("exit", code => {
	clearTimeout(timer);
	console.log(`[verify] 进程退出 code=${code}`);

	// 打包后的 exe 是 GUI 子系统，没有控制台，stdout 抓不到。
	// 结论以日志文件为准，stdout 仅作补充。
	const log = existsSync(logFile) ? readFileSync(logFile, "utf8").trim() : "";
	if (log) {
		console.log("[verify] ---- 自检报告 ----");
		console.log(log);
	}
	if (out.trim()) {
		console.log("[verify] ---- stdout/stderr ----");
		console.log(out.trim());
	}

	const passed = /SELF_TEST_OK/.test(log) || /SELF_TEST_OK/.test(out);
	console.log(passed ? "[verify] 结果：PASS" : "[verify] 结果：FAIL");
	process.exit(passed ? 0 : 1);
});
