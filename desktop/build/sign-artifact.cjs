/**
 * electron-builder afterAllArtifactBuild 钩子。
 *
 * 给最终产物（NSIS 安装包）补签名。
 *
 * 为什么不能只靠 win.signAndEditExecutable：我们已把它关掉（该流程会解压
 * winCodeSign 包，Windows 无管理员权限必然失败），连带 NSIS 阶段的自动签名也失效，
 * 日志里表现为 "no signing info identified, signing is skipped"。
 *
 * 而用户最先接触到的恰恰是安装包：没有签名，SmartScreen 会直接弹
 * 「Windows 已保护你的电脑」，转化率损失远大于主程序未签。
 *
 * 为什么用 afterAllArtifactBuild 而不是 artifactBuildCompleted：
 * 后者在 electron-builder 25 的调用时机不稳定（实测未触发），
 * 而前者在所有产物路径确定后调用，拿到 artifactPaths，行为可预测。
 */

const { execFileSync } = require("node:child_process");
const { existsSync } = require("node:fs");
const { join, resolve } = require("node:path");

exports.default = async function afterAllArtifactBuild(buildResult) {
	const root = resolve(__dirname, "..");
	const pfx = join(root, "signing", "yingce-codesign.pfx");

	if (process.env.YINGCE_SKIP_SIGN === "1" || !existsSync(pfx)) {
		console.log("[sign-artifact] 跳过安装包签名（未配置证书或已禁用）");
		return [];
	}

	const artifacts = (buildResult.artifactPaths ?? []).filter(path => /\.exe$/i.test(path) && existsSync(path));
	if (artifacts.length === 0) {
		console.log("[sign-artifact] 未发现 exe 产物，跳过");
		return [];
	}

	for (const file of artifacts) {
		// 卸载器与主安装包都要签：卸载时同样会弹 UAC，未签会显示未知发布者。
		const extra = process.env.YINGCE_SIGN_SHA1 === "1" ? [] : ["--single"];
		try {
			execFileSync(process.execPath, [join(root, "scripts", "sign.mjs"), file, ...extra], {
				stdio: "inherit",
			});
		} catch (error) {
			// 签名失败不能让整个构建产物作废：安装包本身是可用的，
			// 只是会触发 SmartScreen 提示。明确告警并由调用方决定是否阻断。
			console.error(`[sign-artifact] 签名失败：${file}`);
			console.error(error?.message ?? error);
			if (process.env.YINGCE_REQUIRE_SIGN === "1") {
				throw error;
			}
			console.warn("[sign-artifact] 已继续构建（设置 YINGCE_REQUIRE_SIGN=1 可改为硬失败）");
		}
	}

	// 注意：这里不修 latest.yml。
	// afterAllArtifactBuild 触发时 latest.yml 尚未生成（它由随后的 publish 阶段写出），
	// 在此处改写只会拿到 ENOENT。yml 的校正在 npm run dist 的最后一步单独执行
	// （见 package.json 的 fix:yml），那时文件一定已经存在。

	// 返回空数组表示没有新增需要发布的产物。
	return [];
};
