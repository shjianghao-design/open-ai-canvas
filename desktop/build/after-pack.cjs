/**
 * electron-builder afterPack 钩子。
 *
 * 在 exe 落盘之后、打安装包之前，按固定顺序做三件事。
 * 顺序不可调换，每一步都依赖上一步的产物：
 *
 *   ① 关 asar 完整性校验（Electron Fuse）
 *      开启时 Electron 启动会比对 exe 内嵌的 asar SHA256，不符就静默退出：
 *      Windows 上表现为双击无反应、退出码 0、没有任何日志，极难定位。
 *      而写入该哈希与 signAndEditExecutable 共用 winCodeSign 工具链，本机无管理员
 *      权限解压该包会失败（含 macOS dylib 符号链接），所以二者只能一起关。
 *
 *   ② 写图标与版本信息（rcedit）
 *      关掉 signAndEditExecutable 后内置流程不再写这些 PE 资源，由 rcedit 补齐。
 *
 *   ③ 代码签名（signtool）
 *      必须放在最后：rcedit 会重写 PE 资源段，而签名是对最终字节的哈希，
 *      先签再改会让签名立即失效。
 *
 * 放在钩子而非 npm script 的原因：NSIS 打包的是 win-unpacked 的快照，
 * 命令行事后补一步只影响目录产物，用户装出来的程序仍是未处理版本。
 */

const { execFileSync } = require("node:child_process");
const { existsSync, readFileSync } = require("node:fs");
const { join, resolve } = require("node:path");

const FUSE_SCRIPT = "scripts/apply-fuses.mjs";
const PATCH_SCRIPT = "scripts/patch-exe.mjs";
const SIGN_SCRIPT = "scripts/sign.mjs";

function fileVersion(version) {
	const parts = String(version)
		.split(".")
		.map(n => Number.parseInt(n, 10) || 0);
	while (parts.length < 4) parts.push(0);
	return parts.slice(0, 4).join(".");
}

exports.default = async function afterPack(context) {
	if (context.electronPlatformName !== "win32") return;

	const root = resolve(__dirname, "..");
	const pkg = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
	const exe = join(context.appOutDir, `${pkg.productName}.exe`);

	if (!existsSync(exe)) {
		throw new Error(`[after-pack] 找不到 ${exe}`);
	}

	// ① fuse 位：关完整性校验，保持其余安全项默认。
	execFileSync(process.execPath, [join(root, FUSE_SCRIPT), exe], { stdio: "inherit" });

	// ② 图标与版本信息。
	execFileSync(process.execPath, [join(root, PATCH_SCRIPT), exe], { stdio: "inherit" });

	// ③ 代码签名。未配置 PFX 时跳过而非失败：
	//    本地快速迭代不应该被证书挡住，但发布构建必须显式带 --sign。
	const pfx = join(root, "signing", "yingce-codesign.pfx");
	const shouldSign = process.env.YINGCE_SKIP_SIGN !== "1" && existsSync(pfx);

	if (shouldSign) {
		const extra = process.env.YINGCE_SIGN_SHA1 === "1" ? [] : ["--single"];
		execFileSync(process.execPath, [join(root, SIGN_SCRIPT), exe, ...extra], {
			stdio: "inherit",
		});
	} else {
		console.log(
			process.env.YINGCE_SKIP_SIGN === "1"
				? "[after-pack] 跳过签名（YINGCE_SKIP_SIGN=1）"
				: "[after-pack] 跳过签名（未找到 signing/yingce-codesign.pfx）",
		);
	}

	console.log(`[after-pack] ok ${exe} v${fileVersion(pkg.version)}`);
};
