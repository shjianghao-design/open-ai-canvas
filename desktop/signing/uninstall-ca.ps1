# 从「受信任的根证书颁发机构」移除自建根 CA
#
# 用于撤销信任（更换 CA、结束内测、或在共享机器上清理）。
# 只移除指纹匹配的那一张，不会碰系统自带的根证书。

param(
    [string]$CertPath = (Join-Path $PSScriptRoot 'yingce-ca.cer')
)

$ErrorActionPreference = 'Stop'

if (-not (Test-Path $CertPath)) {
    Write-Error "找不到根证书：$CertPath"
}

$cert = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2 $CertPath
Write-Output ("目标证书：" + $cert.Subject + "  " + $cert.Thumbprint)

$store = New-Object System.Security.Cryptography.X509Certificates.X509Store 'Root', 'CurrentUser'
$store.Open('ReadWrite')
try {
    $targets = @($store.Certificates | Where-Object { $_.Thumbprint -eq $cert.Thumbprint })
    if ($targets.Count -eq 0) {
        Write-Output "未安装，无需移除"
    } else {
        foreach ($target in $targets) { $store.Remove($target) }
        Write-Output ("已移除 " + $targets.Count + " 项")
    }
} finally {
    $store.Close()
}

$check = Get-ChildItem Cert:\CurrentUser\Root | Where-Object { $_.Thumbprint -eq $cert.Thumbprint }
if ($check) {
    Write-Error "仍存在，移除失败"
} else {
    Write-Output "确认：证书已不在受信任根存储中"
}
