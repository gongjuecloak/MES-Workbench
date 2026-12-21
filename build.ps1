$ErrorActionPreference = 'Stop'

$project = Split-Path -Parent $MyInvocation.MyCommand.Path
$version = (Get-Content -LiteralPath (Join-Path $project 'VERSION') -Raw).Trim()
if ($version -notmatch '^\d+\.\d+\.\d+$') { throw "VERSION 格式无效：$version" }

$revision = 'local'
try {
    $gitRevision = git -C $project rev-parse --short HEAD 2>$null
    if ($LASTEXITCODE -eq 0 -and $gitRevision) { $revision = $gitRevision.Trim() }
} catch {}

$buildTime = Get-Date -Format 'yyyy-MM-dd HH:mm:ss'
$cache = Join-Path $project '.gocache'
$releaseDir = Join-Path $project "release\$version"
New-Item -ItemType Directory -Force -Path $releaseDir | Out-Null
$output = Join-Path $releaseDir "SMOM助手工作台-v$version.exe"
New-Item -ItemType Directory -Force -Path $cache | Out-Null
$env:GOCACHE = $cache
$flags = "-s -w -H=windowsgui -X 'smom-helper-workbench/internal/cleaner/buildinfo.Version=$version' -X 'smom-helper-workbench/internal/cleaner/buildinfo.BuildTime=$buildTime' -X 'smom-helper-workbench/internal/cleaner/buildinfo.BuildRev=$revision'"

Push-Location $project
try {
    . "$project\release-tools.ps1"
    $cert=Get-ReleaseCertificate
    $signer=[Security.Cryptography.X509Certificates.RSACertificateExtensions]::GetRSAPrivateKey($cert)
    $modulus=$identity.modulus
    $env:TEMP=$cache
    $env:TMP=$cache
    $localSDK=Join-Path $project '..\.tmp\wb-sdk-flat'
    if (!$env:WEBVIEW2_SDK -and (Test-Path -LiteralPath $localSDK)) { $env:WEBVIEW2_SDK=(Resolve-Path $localSDK).Path }
    $flags += " -X 'main.updateModulus=$modulus'"
    & (Join-Path $project "internal/fast25/build.ps1") -Test
    go test momfaq/...
    if ($LASTEXITCODE -ne 0) { throw "FAQ 测试未通过" }
    go vet momfaq/...
    if ($LASTEXITCODE -ne 0) { throw "FAQ 静态检查未通过" }
    go test ./...
    if ($LASTEXITCODE -ne 0) { throw "测试未通过，已中止构建" }
    go vet ./...
    if ($LASTEXITCODE -ne 0) { throw "静态检查未通过，已中止构建" }
    $binary = Join-Path $releaseDir ('.build-' + [guid]::NewGuid().ToString('N') + '.exe')
    go build -buildvcs=false -trimpath -ldflags $flags -o $binary .
    if ($LASTEXITCODE -ne 0) { throw "构建失败" }
    $stream = [IO.File]::Open($binary, 'Open', 'ReadWrite', 'None')
    try {
        $tag = [Text.Encoding]::ASCII.GetBytes("SMOM:$version")
        $stream.Position = $stream.Length
        $stream.Write($tag, 0, $tag.Length)
        $stream.Position = 0
        $signature = $signer.SignData($stream,[Security.Cryptography.HashAlgorithmName]::SHA256,[Security.Cryptography.RSASignaturePadding]::Pkcs1)
        $stream.Write($signature, 0, $signature.Length)
    } finally { $stream.Dispose() }
    $hash=Confirm-ReleasePackage $binary $version
    $env:SMOM_RELEASE_TEST_FILE=$binary
    $env:SMOM_RELEASE_TEST_VERSION=$version
    try {
        go test -count=1 -run '^TestPublishedBinary$' .
        if ($LASTEXITCODE) {throw '工作台客户端验签失败'}
    } finally {
        $env:SMOM_RELEASE_TEST_FILE=$null
        $env:SMOM_RELEASE_TEST_VERSION=$null
    }
    if (Test-Path -LiteralPath $output) { [IO.File]::Replace($binary,$output,"$output.previous.$([guid]::NewGuid().ToString('N')).bak") }
    else { [IO.File]::Move($binary,$output) }
    $bundle=Join-Path $project "release\发布包-$version"
    $updates=Join-Path $bundle "更新文件\$version"
    New-Item -ItemType Directory -Force $updates | Out-Null
    $launcher=Join-Path $bundle 'MES助手工作台.exe'
    $package=Join-Path $updates ([IO.Path]::GetFileName($output))
    foreach($path in @($package,$launcher)){
        [IO.File]::Copy($output,$path,$true)
        if ((Confirm-ReleasePackage $path $version) -ne $hash){throw '发布副本不一致'}
    }
    Write-Host "构建成功，已通过客户端验签。发布目录 $bundle"
    Write-Host "SHA256 $hash"
} finally {
    if ($signer) { $signer.Dispose() }
    Pop-Location
}
