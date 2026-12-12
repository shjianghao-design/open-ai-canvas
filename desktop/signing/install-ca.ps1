# 安装自建根 CA 到「受信任的根证书颁发机构」
#
# 作用：让 Windows 信任由 signing/yingce-ca.cer 签发的所有代码签名证书。
# 装完之后，本机签出的 exe 验签即为「有效」，SmartScreen / UAC 不再提示未知发布者。
#
# 注意：
#   - 装到 CurrentUser 存储，不需要管理员权限，只影响当前登录用户。
#   - 这只是本地开发与内测用；对外分发仍须商业证书（OV/EV）或 Azure Trusted Signing。
#   - 卸载用 uninstall-ca.ps1。

param(
    [string]$CertPath = (Join-Path $PSScriptRoot 'yingce-ca.cer')
)

$ErrorActionPreference = 'Stop'

if (-not (Test-Path $CertPath)) {
    Write-Error "找不到根证书：$CertPath`n请先运行 npm run cert:make"
}

Write-Output "导入根证书：$CertPath"

$cert = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2 $CertPath
Write-Output ("  主体   : " + $cert.Subject)
Write-Output ("  指纹   : " + $cert.Thumbprint)
Write-Output ("  有效期 : " + $cert.NotBefore + " ~ " + $cert.NotAfter)

$store = New-Object System.Security.Cryptography.X509Certificates.X509Store 'Root', 'CurrentUser'
$store.Open('ReadWrite')
try {
    # 幂等：同指纹已在存储里就跳过，避免反复导入堆出重复项
    $existing = $store.Certificates | Where-Object { $_.Thumbprint -eq $cert.Thumbprint }
    if ($existing) {
        Write-Output "  已存在，跳过导入"
    } else {
        $store.Add($cert)
        Write-Output "  已导入 CurrentUser\Root"
    }
} finally {
    $store.Close()
}

Write-Output ""
Write-Output "验证存储状态："
$check = Get-ChildItem Cert:\CurrentUser\Root | Where-Object { $_.Thumbprint -eq $cert.Thumbprint }
if ($check) {
    Write-Output ("  OK  证书在受信任根存储中：" + $check.Thumbprint)
} else {
    Write-Error "  导入后仍未找到证书，请检查权限"
}
