$ErrorActionPreference='Stop'
$identity=Get-Content -LiteralPath "$PSScriptRoot\release-public.json" -Raw | ConvertFrom-Json
function Get-ReleaseCertificate {
    $cert=Get-Item -LiteralPath "Cert:\CurrentUser\My\$($identity.thumbprint)" -ErrorAction SilentlyContinue
    if (!$cert -or !$cert.HasPrivateKey) { throw "当前账户缺少签名证书。请导入原 PFX 备份，指纹 $($identity.thumbprint)。" }
    if ($cert.NotAfter -lt (Get-Date)) { throw '发布证书已过期，请安排换证。' }
    $pub=[Security.Cryptography.X509Certificates.RSACertificateExtensions]::GetRSAPublicKey($cert)
    try {
        $key=$pub.ExportParameters($false)
        if ([Convert]::ToBase64String($key.Modulus) -cne $identity.modulus -or ($key.Exponent -join ',') -ne '1,0,1') {throw '发布公钥不匹配'}
    } finally {$pub.Dispose()}
    return $cert
}
function Confirm-ReleasePackage([string]$File,[string]$Version) {
    $bytes=[IO.File]::ReadAllBytes($File)
    $tag="SMOM:$Version"
    $len=$bytes.Length-256
    if ($len -le $tag.Length -or [Text.Encoding]::ASCII.GetString($bytes,$len-$tag.Length,$tag.Length) -cne $tag) {throw "版本标记不匹配：$File"}
    $key=New-Object Security.Cryptography.RSAParameters
    $key.Modulus=[Convert]::FromBase64String($identity.modulus)
    $key.Exponent=[byte[]](1,0,1)
    $rsa=[Security.Cryptography.RSA]::Create()
    try {
        $rsa.ImportParameters($key)
        if (!$rsa.VerifyData($bytes,0,$len,[byte[]]$bytes[$len..($bytes.Length-1)],[Security.Cryptography.HashAlgorithmName]::SHA256,[Security.Cryptography.RSASignaturePadding]::Pkcs1)) {throw "签名校验失败：$File"}
    } finally {$rsa.Dispose()}
    (Get-FileHash -LiteralPath $File -Algorithm SHA256).Hash
}
