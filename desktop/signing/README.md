# 代码签名说明

本目录存放**签名所需的证书配置与工具脚本**。私钥类文件已被 `.gitignore` 排除，不入库。

## 当前证书

| 项 | 值 |
|---|---|
| 主体 | `CN=Yingce Code Signing, OU=Desktop Client, O=Yingce, L=Shanghai, ST=Shanghai, C=CN` |
| 类型 | 自建 CA 签发（两级结构） |
| 有效期 | 2026-12-12 ~ 2029-12-11（约 3 年） |
| 指纹 | `D2C06DEC3FB6484BC9A108705B78610AB363A620` |
| 时间戳 | DigiCert RFC3161（签名长期有效，不受证书到期影响） |

**为什么用自建 CA 而不是直接自签叶证书**：直接自签的证书无法用「安装根证书」的方式批量信任，每台机器都要单独处理。两级结构下，客户端只需导入一次根证书，之后所有由该 CA 签发（含未来续签）的版本自动被信任。

## 文件清单

| 文件 | 用途 | 是否入库 |
|---|---|---|
| `codesign.cnf` | OpenSSL 配置（含 codeSigning EKU 定义） | 是 |
| `yingce-ca.crt` / `.cer` | 根 CA 证书（`.cer` 为 DER，可直接分发安装） | 是 |
| `yingce-codesign.crt` | 叶证书（公开部分） | 是 |
| `yingce-ca.key` | 根 CA 私钥 | **否** |
| `yingce-codesign.key` / `.pfx` | 代码签名私钥 | **否** |
| `install-ca.ps1` | 把根证书装进「受信任的根证书颁发机构」 | 是 |
| `uninstall-ca.ps1` | 卸载根证书 | 是 |

## 生成流程

```bash
npm run cert:make      # 首次生成，已存在则复用
npm run cert:force     # 强制重建（会换指纹，已签的旧包需重签）
```

口令通过环境变量提供，缺省值仅供本地开发：

| 环境变量 | 缺省值 | 含义 |
|---|---|---|
| `YINGCE_CA_KEY_PASSWORD` | `yingce-ca-local` | CA 私钥口令 |
| `YINGCE_PFX_PASSWORD` | `yingce-local-dev` | PFX 口令（signtool 使用） |

**生产环境必须改用强口令并从密钥管理系统注入**，不要依赖缺省值。

## 客户端信任（内测阶段必做）

```powershell
.\signing\install-ca.ps1
```

装到 `CurrentUser\Root`，不需要管理员权限，只影响当前用户。装完后本机签出的包验签即为「有效」，不再提示未知发布者。

卸载：`.\signing\uninstall-ca.ps1`

## 签名在哪一步发生

| 产物 | 钩子 | 脚本 |
|---|---|---|
| `win-unpacked/影策.exe` | `afterPack` | `build/after-pack.cjs` → `scripts/sign.mjs` |
| `影策-x.x.x-x64-setup.exe` | `afterAllArtifactBuild` | `build/sign-artifact.cjs` → `scripts/sign.mjs` |

**顺序不可调换**：`rcedit` 写图标/版本会重写 PE 资源段，而签名是对最终字节的哈希 —— 先签再改会让签名立即失效。所以固定为：改 fuse → 写资源 → 签名。

## ⚠️ 签名后必须修复 latest.yml

`electron-builder` 是在**签名之前**计算安装包的 `sha512` 和 `size`，而 signtool 会往 PE 尾部追加证书与时间戳，文件体积和字节都会变（实测差 8558 字节）。

不回写 `latest.yml` 的后果：客户端能下载完、进度条走满，然后在安装前一刻报
`sha512 checksum mismatch`。这个错误**只在发包之后才暴露**，本地全绿也发现不了。

因此 `npm run dist` 的最后一步固定执行 `npm run fix:yml` 重新计算并回读校验。
手动打包时不要漏掉这一步。

## 切换到商业证书

1. 取得 OV/EV 证书的 PFX（或 Azure Trusted Signing 的配置）。
2. 替换 `signing/yingce-codesign.pfx`，或改 `scripts/sign.mjs` 里的证书来源。
3. 更新 `YINGCE_PFX_PASSWORD`。
4. 无需改代码：签名链路、钩子、yml 修复全部复用。

EV 证书的优势是**立即获得 SmartScreen 信誉**；OV 证书需要累积下载量才能摆脱警告。预算允许时优先 EV。

## 安全须知

- `yingce-ca.key` 泄露等于他人可以伪造我们的更新包。生产环境的 CA 私钥应放在 HSM 或完全离线的机器上，不要留在开发机。
- 自建 CA 只适用于内部测试与内测分发。对外公开发布必须使用商业证书，否则用户安装时仍会遇到安全警告。
