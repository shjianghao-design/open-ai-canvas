# vendor/

打包后处理依赖的第三方二进制，随仓库提交，避免构建时联网下载。

## rcedit-x64.exe

用于向打包后的 exe 写入图标与版本信息（`scripts/patch-exe.mjs`）。

来源：electron-builder 官方 winCodeSign 包内附带
`https://npmmirror.com/mirrors/electron-builder-binaries/winCodeSign/`
（解压后位于 `rcedit-x64.exe`，版本 1.1.3.0）。

为什么自己带一份：electron-builder 内置的 `signAndEditExecutable` 会下载整个
winCodeSign 包，而该包内含 macOS dylib 符号链接，在无管理员权限的 Windows 上
解压必定报 `Cannot create symbolic link`，导致打包整体失败。
单独取这一个工具，既不联网也不触发该问题。

升级方式：替换本文件即可，脚本按固定相对路径调用，无需改代码。
