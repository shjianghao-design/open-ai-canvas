# 影策桌面客户端

Windows 桌面版，Electron 同源本地包方案。**只做 Windows，macOS 预留抽象层。**

## 关键设计（改代码前必读）

### origin 恒为 `https://app.topapis.cn`

后端会话是 HttpOnly Cookie（`open_ai_canvas_session`，`SameSite=Lax`，Domain 放宽到
`topapis.cn`）。一旦把页面 origin 换成 `file://` 或自定义 `app://`，
所有 `credentials:"include"` 请求会直接 401，登录态全废。

因此 `src/main/protocol.ts` 劫持整个 `https` scheme：
同源请求从 asar 内的 `web-dist` 读文件，异源请求用
`net.fetch({ bypassCustomProtocolHandlers: true })` 透传。
**少了 `bypassCustomProtocolHandlers` 会无限递归，直接栈溢出。**

### 实时通道是 SSE

`agent.ts`、`task-center.ts` 用 `Accept: text/event-stream`。
协议处理器用 `streamFile` 返回体，不能先 `arrayBuffer()` 再构造 — 那样会缓冲整个流。

### 静态资源双轨

- `web-dist` 里 JS / CSS / 字体 / wasm 全量进 asar：版本随 App 走，杜绝「本地入口加载了、
  后续 chunk 404」的版本错配。
- 大体积数据资源（ecommerce-models、lighting-presets 等）不进 asar，走 CDN。

## 命令

```bash
npm install          # 依赖（Electron 已固定 33.x）
npm run build        # 前端产物分包 + 主进程 esbuild
npm run package      # 出可运行目录 release/win-unpacked
npm run dist         # 出 NSIS 安装包 release/影策-x.x.x-x64-setup.exe
npm run verify       # 用打包产物跑自检（asar 路径 / 本地读取 / 资源完整）
npm run test:smoke   # 协议处理器隔离测试（离线环境验证）
npm run typecheck
```

`build` 前需要有 `web/dist`，否则 `stage-web.mjs` 会报错退出。
生成方式见仓库根目录的 Web 构建说明。

## 打包后处理（不要绕过）

`electron-builder.config.cjs` 里挂了两个钩子，做四件事，**都必须做，否则产物不可用或更新失效**：

`afterPack` —— exe 落盘后：

1. **关 asar 完整性校验**（`@electron/fuses`）
   开启时 Electron 启动会校验 exe 内嵌的 asar SHA256。而写入该哈希与
   `signAndEditExecutable` 共用 winCodeSign 工具链，本机无管理员权限解压该包必然失败。
   两者不一致的症状极隐蔽：**双击无反应、退出码 0、零日志**。

2. **写图标与版本信息**（`vendor/rcedit-x64.exe`）
   关掉 `signAndEditExecutable` 后内置流程不再写这些 PE 资源，由 `patch-exe.mjs` 补齐。

3. **签名主程序**（`scripts/sign.mjs` + `signing/yingce-codesign.pfx`）
   必须在写资源之后：rcedit 重写 PE 资源段会让之前的签名失效。

`afterAllArtifactBuild` —— 安装包生成后：

4. **签名安装包**（`build/sign-artifact.cjs`）
   `afterPack` 只覆盖 win-unpacked 里的主程序，NSIS 生成的 setup.exe 是另一个 PE 文件。
   用户最先接触的恰恰是它，不签会被 SmartScreen 直接拦。

**⚠️ 签名后必须修 latest.yml**：electron-builder 在签名**之前**算 sha512/size，
签名字节追加会让它们全部失效（实测差 8558 字节）。`npm run dist` 最后一步固定执行
`npm run fix:yml` 重新计算并回读校验；漏掉会导致客户端下载完、进度条走满后报
`sha512 checksum mismatch`，且只在发包后暴露。

签名细节见 `signing/README.md`。

排查提示：若怀疑 asar 本身有问题，用
`node_modules/electron/dist/electron.exe release/win-unpacked/resources/app.asar`
直接加载。能跑通就说明 asar 内容没问题，故障在 exe 层（即上面第 1 条）。

## 代码签名

```bash
npm run cert:make    # 生成证书（已存在则复用）
npm run cert:force   # 强制重建，会换指纹
npm run sign -- "路径/xxx.exe" --single
```

客户端信任（内测阶段）：PowerShell 执行 `.\signing\install-ca.ps1`。

## 自检

`YINGCE_SELF_TEST=1` 环境变量触发（**不能用命令行 --flag**，Electron 会把它当
Chromium 非法选项直接 code=9 退出）。结论同时写 `YINGCE_SELF_TEST_LOG` 指定文件 —
打包后的 exe 属 GUI 子系统，父进程抓不到 stdout。

## 目录

```
src/main/       主进程：protocol / auth / guard / downloads / updater / window-state
src/preload/    IPC 白名单（sandbox + contextIsolation）
scripts/        构建与验证脚本
build/          electron-builder 资源与 afterPack 钩子
vendor/         打包后处理用的第三方二进制（见 vendor/README.md）
```
