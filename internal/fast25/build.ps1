param(
    [string]$WebView2Dir = $env:WEBVIEW2_SDK,
    [switch]$SdkOnly,
    [switch]$Test,
    [string]$DesktopDefaults
)
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
    if (!$WebView2Dir) {
        $WebView2Dir = Join-Path $env:ProgramFiles 'Microsoft Office\root\Office16\ADDINS\Microsoft Power Query for Excel Integrated\bin'
    }
    $csc = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
    function Resolve-SdkFile([string]$Name,[string]$Relative) {
        foreach ($candidate in @($Name, "$Relative\$Name")) {
            $file = Join-Path $WebView2Dir $candidate
            if (Test-Path -LiteralPath $file -PathType Leaf) { return (Resolve-Path -LiteralPath $file).Path }
        }
        throw "Missing $Name. Supply -WebView2Dir with the extracted Microsoft.Web.WebView2 1.0.2365.46 package or flat DLL directory."
    }
    function Invoke-Checked([string]$Tool, [string[]]$Arguments) {
        & $Tool @Arguments
        if ($LASTEXITCODE -ne 0) { throw "$Tool exited with $LASTEXITCODE" }
    }
    $core = Resolve-SdkFile 'Microsoft.Web.WebView2.Core.dll' 'lib\net462'
    New-Item -ItemType Directory -Force bin,obj | Out-Null
    Invoke-Checked node @('tools/bundle.cjs')
    $flags = @('/nologo','/optimize+','/codepage:65001','/r:System.Web.Extensions.dll',"/r:$core",'/resource:obj\query.js,query.js')
    Invoke-Checked $csc ($flags + @('/target:library','/out:bin\Mes.Fast19.dll','sdk\*.cs'))
    if (!$SdkOnly) {
        $forms = Resolve-SdkFile 'Microsoft.Web.WebView2.WinForms.dll' 'lib\net462'
        $native = Resolve-SdkFile 'WebView2Loader.dll' 'runtimes\win-x64\native'
        $app = @('/target:library','/platform:x64','/out:bin\Workbench.Status.dll','/r:System.Windows.Forms.dll','/r:System.Drawing.dll',
            "/r:$forms","/resource:$core,Microsoft.Web.WebView2.Core.dll","/resource:$forms,Microsoft.Web.WebView2.WinForms.dll",
            "/resource:$native,WebView2Loader.dll",'sdk\*.cs','desktop\*.cs')
        $app += @('/r:System.IO.Compression.dll','/r:System.Xml.dll')
        $app += @('/resource:desktop\old-report.js,old-report.js')
        if ($DesktopDefaults) {
            $preset = (Resolve-Path -LiteralPath $DesktopDefaults).Path
            $app += "/resource:$preset,desktop-defaults.json"
        }
        Invoke-Checked $csc ($flags + $app)
    }
    if ($Test) {
        Invoke-Checked node @('tests/pages.cjs')
        Invoke-Checked node @('tests/card.cjs')
        Invoke-Checked node @('tests/fast20.cjs')
        Invoke-Checked node @('tests/mold-empty.cjs')
        Invoke-Checked node @('tests/route.cjs')
        Invoke-Checked $csc ($flags + @('/target:exe','/out:obj\ReverseCases.exe','sdk\*.cs','tests\ReverseCases.cs'))
        Invoke-Checked '.\obj\ReverseCases.exe' @()
        Invoke-Checked $csc ($flags + @('/target:exe','/out:obj\Contracts.exe','sdk\*.cs','tests\Contracts.cs'))
        Invoke-Checked '.\obj\Contracts.exe' @()
    }
    Write-Output 'Build OK. See bin.'
} finally { Pop-Location }
