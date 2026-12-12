/**
 * 打包产物自检。
 *
 * 只验四件在开发态无法证明、只有装到用户机器上才会暴露的事：
 *   1. web-dist 是否真的从 asar 内部读出（而不是碰巧落了开发目录）
 *   2. index.html 能否取到
 *   3. assets 下的入口 JS 能否取到且体积与源码一致（证明没被 asar 截断）
 *   4. 图标资源是否存在（打包漏了会导致托盘空白）
 *
 * 不做网络请求：离线也要能跑通，否则「首屏本地化」这个核心卖点就无从证明。
 */

import { app, net } from "electron";
import { statSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { APP_ORIGIN } from "./config";
import { PATHS, registerLocalProtocol } from "./protocol";

const STATIC_ROOT = PATHS.STATIC_ROOT;

type Probe = { status: number; source: string | null; length: number; body: string };

async function probe(path: string): Promise<Probe> {
	const response = await net.fetch(`${APP_ORIGIN}${path}`, {
		headers: { accept: "text/html,application/xhtml+xml" },
	});
	const body = await response.text();
	return {
		status: response.status,
		source: response.headers.get("x-desktop-source"),
		length: body.length,
		body,
	};
}

export async function runSelfTest(): Promise<void> {
	const results: Array<{ name: string; pass: boolean; detail: string }> = [];
	const check = (name: string, pass: boolean, detail: string) => {
		results.push({ name, pass, detail });
	};

	registerLocalProtocol();

	// ① 静态根目录：开发态是 desktop/web-dist，打包后必须在 app.asar 内部。
	//    这里只断言目录存在且能读到 index.html，asar 与否由 ③ 的 source 头证明。
	const indexPath = join(STATIC_ROOT, "index.html");
	let indexExists = false;
	try {
		indexExists = statSync(indexPath).size > 0;
	} catch {
		indexExists = false;
	}
	check("静态根可读", indexExists, `STATIC_ROOT=${STATIC_ROOT}`);

	// ② 入口 HTML 必须由协议处理器返回，且标记为 local*。
	//    注意 / 会走到 local-spa-fallback（因为没有物理 /index），这同样算本地命中。
	const index = await probe("/");
	const localIndex = index.status === 200 && (index.source ?? "").startsWith("local");
	check(
		"index.html 从本地读取",
		localIndex,
		`status=${index.status} source=${index.source} len=${index.length}`,
	);

	// ③ 入口 JS：必须从本地给出，且体积与磁盘一致（证明 asar 内读取没被截断）。
	const scriptMatch = /<script[^>]+src="([^"]+\.js)"/.exec(index.body);
	let entryOk = false;
	let entryDetail = "index.html 中未找到入口脚本标签";
	if (scriptMatch?.[1]) {
		const entryName = scriptMatch[1];
		const js = await probe(entryName);
		let diskSize = -1;
		try {
			diskSize = statSync(join(STATIC_ROOT, entryName.replace(/^\//, ""))).size;
		} catch {
			diskSize = -1;
		}
		const localJs = js.status === 200 && (js.source ?? "").startsWith("local");
		entryOk = localJs && js.length > 1000 && (diskSize < 0 || Math.abs(js.length - diskSize) < 64);
		entryDetail = `path=${entryName} status=${js.status} source=${js.source} served=${js.length} disk=${diskSize}`;
	}
	check("入口 JS 从本地读取且完整", entryOk, entryDetail);

	// ④ 图标资源存在（asar 内 stat 即可，不读内容）。
	let iconOk = true;
	let iconDetail = "";
	for (const name of ["build/icon.ico", "build/tray.png"]) {
		try {
			const size = statSync(join(app.getAppPath(), name)).size;
			iconDetail += `${name}=${size}B `;
		} catch {
			iconDetail += `${name}=MISSING `;
			iconOk = false;
		}
	}
	check("图标资源存在", iconOk, iconDetail.trim());

	const failed = results.filter(r => !r.pass);
	const lines = results.map(r => `${r.pass ? "  OK " : "  !! "}${r.name} | ${r.detail}`);
	lines.push(failed.length === 0 ? "SELF_TEST_OK" : `SELF_TEST_FAILED count=${failed.length}`);
	const report = lines.join("\n");
	console.log(report);

	// 打包后的 Windows exe 属于 GUI 子系统，没有控制台，父进程抓不到 stdout。
	// 因此把结论同时写进日志文件，由 scripts/verify-package.mjs 读取判定。
	const logPath = process.env.YINGCE_SELF_TEST_LOG;
	if (logPath) {
		try {
			writeFileSync(logPath, `${report}\n`, "utf8");
		} catch (error) {
			console.error("[self-test] 写日志失败", error);
		}
	}

	app.exit(failed.length === 0 ? 0 : 1);
}
