/**
 * 向打包后的 exe 写入图标与版本信息。
 *
 * 为什么需要这一步：electron-builder 的 signAndEditExecutable 会去下载
 * winCodeSign 包，而该包内含 macOS dylib 符号链接，在无管理员权限的 Windows 上
 * 解压必然报 "Cannot create symbolic link"，导致整个打包失败。
 *
 * 因此关闭该开关，用随仓库附带的 rcedit 自行完成等价工作。
 * rcedit 只改 PE 资源的图标与版本块，不触碰代码签名，效果与内置流程一致。
 */

import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");
const RCEDIT = join(root, "vendor", "rcedit-x64.exe");
const PKG = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));

/**
 * 版本四段式。
 *
 * Windows 文件版本必须是 4 段数字；package.json 里写 0.1.0 这样的三段式时
 * 自动补 0，否则 rcedit 会拒绝写入。
 */
function fileVersion(version) {
	const parts = version.split(".").map(n => Number.parseInt(n, 10) || 0);
	while (parts.length < 4) parts.push(0);
	return parts.slice(0, 4).join(".");
}

const target = process.argv[2] ?? join(root, "release", "win-unpacked", `${PKG.productName ?? "影策"}.exe`);

if (!existsSync(RCEDIT)) {
	console.error(
		`[patch-exe] 缺少 rcedit：${RCEDIT}\n` +
			"  该二进制随仓库提交在 desktop/vendor/，若缺失请见 vendor/README.md 的获取方式。",
	);
	process.exit(1);
}
if (!existsSync(target)) {
	console.error(`[patch-exe] 找不到目标 exe：${target}`);
	process.exit(1);
}

const args = [
	target,
	"--set-version-string", "FileDescription", "影策 AI 画布",
	"--set-version-string", "ProductName", "影策",
	"--set-version-string", "CompanyName", "Yingce",
	"--set-version-string", "LegalCopyright", `Copyright © ${new Date().getFullYear()} Yingce`,
	"--set-version-string", "OriginalFilename", `${PKG.productName ?? "影策"}.exe`,
	"--set-file-version", fileVersion(PKG.version),
	"--set-product-version", fileVersion(PKG.version),
	"--set-icon", join(root, "build", "icon.ico"),
];

try {
	execFileSync(RCEDIT, args, { stdio: "pipe" });
	console.log(`[patch-exe] ok ${target} version=${fileVersion(PKG.version)}`);
} catch (error) {
	console.error("[patch-exe] rcedit 执行失败");
	console.error(error.stderr?.toString() ?? error.message);
	process.exit(1);
}
