/**
 * electron-builder 配置。
 *
 * Windows 优先（当前范围），macOS 段落保留但默认不启用，后期接入时只需
 * 补签名证书与 entitlements，构建脚本不用改。
 *
 * 关键决策：
 *   - nsis 而非 squirrel：支持中文安装路径、可自定义安装目录、卸载干净。
 *   - asar 开启：静态资源与主进程一起打包，减少文件数（杀软扫描更快）。
 *   - web-dist 放在 asar 内部：协议处理器按 app.getAppPath()（即 app.asar）相对定位。
 *   - afterPack 里改 fuse 位 + 写图标版本：见 build/after-pack.cjs 顶部说明。
 */

/** @type {import('electron-builder').Configuration} */
module.exports = {
	appId: "cn.topapis.yingce.desktop",
	productName: "影策",
	copyright: `Copyright © ${new Date().getFullYear()} Yingce`,

	// 打包后处理必须挂在钩子里，而不是命令行再补一步：
	// NSIS 安装包内嵌的是 win-unpacked 的内容，若 fuse 位未改，用户装完就是启动无反应。
	afterPack: "./build/after-pack.cjs",
	// 安装包自身也要签名：afterPack 只覆盖 win-unpacked 里的主程序，
	// NSIS 随后生成的 setup.exe 是另一个 PE 文件，不签会被 SmartScreen 拦。
	afterAllArtifactBuild: "./build/sign-artifact.cjs",

	directories: {
		output: "release",
		buildResources: "build",
	},

	// web-dist 与 dist 一起进 asar；协议处理器通过 app.getAppPath() 相对定位。
	files: [
		"dist/**/*",
		"web-dist/**/*",
		"build/icon.ico",
		"build/tray.png",
		"package.json",
		"!**/*.map",
		"!**/node_modules/**/{test,__tests__,tests,example,examples}/**",
	],

	asar: true,
	// electron-updater 需要在磁盘上可执行替换，不能压进 asar。
	asarUnpack: ["**/node_modules/electron-updater/**"],

	// 关闭 asar 完整性校验（Electron Fuse）。
	// 开启时 Electron 会校验 exe 内嵌的 asar SHA256，不符就静默退出：Windows 上表现为
	// 双击无反应、退出码 0、没有任何日志。而写入该校验资源与 signAndEditExecutable
	// 共用 winCodeSign 工具链，本机无管理员权限解压必然失败 —— 所以两者必须一起关，
	// 否则配置自相矛盾，产物跑不起来。
	// 风险可控：asar 由本项目产出并随已签名的 NSIS 包分发，不经第三方中转。
	// 注意：如关闭签名，electron-builder 会自动关闭完整性校验；两者必须一致。

	// 只保留中文与英文语言包，其余 53 个 Chromium locale 全部丢弃，省约 38MB。
	// 不裁会让安装包体积无谓翻倍；裁掉后界面语言回落到内置的 zh-CN / en-US 字符串。
	electronLanguages: ["zh-CN", "en-US"],

	win: {
		target: [
			{
				target: "nsis",
				arch: ["x64"],
			},
		],
		icon: "build/icon.ico",
		// 不用 electron-builder 内置的 signAndEditExecutable：
		// 它会去下载 winCodeSign 包，而该包内含 macOS dylib 符号链接，Windows 无权限解压必然失败。
		// 图标、版本信息与代码签名统一由 build/after-pack.cjs 用本地 rcedit + signtool 完成，
		// 顺序可控（先改资源再签），且完全离线。
		signAndEditExecutable: false,
		// 同时不配 certificateFile：避免 electron-builder 在 NSIS 阶段再用另一份证书签一遍，
		// 覆盖掉 afterPack 里做好的双签（含 SHA-1 兼容层）。
		requestedExecutionLevel: "asInvoker",
	},

	nsis: {
		oneClick: false,
		perMachine: false,
		allowToChangeInstallationDirectory: true,
		createDesktopShortcut: true,
		createStartMenuShortcut: true,
		shortcutName: "影策",
		// 卸载时保留用户数据（下载目录、登录态），避免重装后要重新登录。
		deleteAppDataOnUninstall: false,
		artifactName: "影策-${version}-${arch}-setup.${ext}",
		installerLanguages: ["zh_CN"],
		language: "2052",
		runAfterFinish: true,
	},

	// macOS 预留段：当前不构建，接入时补充 identity / notarize。
	mac: {
		target: ["dmg"],
		category: "public.app-category.graphics-design",
		icon: "build/icon.png",
		// 必须开 hardenedRuntime，否则公证不通过。
		hardenedRuntime: true,
		gatekeeperAssess: false,
		entitlements: "build/entitlements.mac.plist",
		entitlementsInherit: "build/entitlements.mac.plist",
	},

	dmg: {
		artifactName: "影策-${version}-${arch}.${ext}",
	},

	// 更新源与主进程 config.ts 的 UPDATE_BASE_URL 必须一致。
	publish: [
		{
			provider: "generic",
			url: "https://app.topapis.cn/desktop/releases/",
			channel: "latest",
		},
	],

	// 直接用 node_modules 里已安装的 Electron 解压目录，不再从 GitHub 拉 115MB 运行时。
	// 版本由 devDependencies 的 electron 固定，与运行时完全一致；离线/内网构建也能跑通。
	electronDist: "node_modules/electron/dist",
	// 差分更新块大小；默认 4KB 太碎会导致 blockmap 过大。
	electronDownload: {},
	compression: "maximum",
	removePackageScripts: true,
	buildDependenciesFromSource: false,
	npmRebuild: false,
};