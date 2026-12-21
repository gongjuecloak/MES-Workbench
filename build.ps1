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
    # Keep the release signing key in the publisher's Windows key container.
    $params = [Security.Cryptography.CspParameters]::new(24)
    $params.KeyContainerName = 'SMOMWorkbenchRelease'
    $params.Flags = [Security.Cryptography.CspProviderFlags]::UseExistingKey
    $signer = [Security.Cryptography.RSACryptoServiceProvider]::new(2048, $params)
    $modulus = [Convert]::ToBase64String($signer.ExportParameters($false).Modulus)
    # The updater in existing installations pins this release public key.
    $keyHash = [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash([Convert]::FromBase64String($modulus))).Replace('-', '')
    if ($keyHash -ne '07DBBE388DE2601C05F265F443AE9FE0E2058BBFF7F0651BA30E1DE7083D17D7') {
        throw 'Release signing key mismatch. Run the build under the original publisher account.'
    }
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
    go build -buildvcs=false -trimpath -ldflags $flags -o $output .
    if ($LASTEXITCODE -ne 0) { throw "构建失败" }
    $binary = [IO.Path]::Combine($project, $output)
    $stream = [IO.File]::Open($binary, 'Open', 'ReadWrite', 'None')
    try {
        $tag = [Text.Encoding]::ASCII.GetBytes("SMOM:$version")
        $stream.Position = $stream.Length
        $stream.Write($tag, 0, $tag.Length)
        $stream.Position = 0
        $signature = $signer.SignData($stream, 'SHA256')
        $stream.Write($signature, 0, $signature.Length)
    } finally {
        $stream.Dispose()
    }
    Get-FileHash -Algorithm SHA256 -LiteralPath $output
} finally {
    if ($signer) { $signer.Dispose() }
    Pop-Location
}
