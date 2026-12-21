param(
    [ValidateSet('Menu','Build','Check','Publish','Backup','Rehearse')]
    [string]$Action='Menu'
)
$ErrorActionPreference='Stop'
. "$PSScriptRoot\release-tools.ps1"
$v=(Get-Content "$PSScriptRoot\VERSION" -Raw).Trim()
if ($v -notmatch '^\d+\.\d+\.\d+$'){throw '无效版本号'}
$name="SMOM助手工作台-v$v.exe"
$bundle="$PSScriptRoot\release\发布包-$v"
$package="$bundle\更新文件\$v\$name"
$launcher="$bundle\MES助手工作台.exe"
function Test-Bundle {
    $hash=Confirm-ReleasePackage $package $v
    if ((Confirm-ReleasePackage $launcher $v) -ne $hash){throw '启动器与版本包不一致，请重新构建'}
    Write-Host "本地验签通过 v$v  SHA256 $hash"
    return $hash
}
function Copy-Verified([string]$From,[string]$To,[string]$Hash,[bool]$AllowLauncherChange){
    $backup=$null
    if(Test-Path -LiteralPath $To){
        if ((Get-FileHash -LiteralPath $To).Hash -eq $Hash){Write-Host "文件一致，跳过 $To";return}
        if (!$AllowLauncherChange){throw '该版本已有不同文件，请递增 VERSION 后重新构建，避免覆盖已发布版本。'}
        $backup="$To.$([guid]::NewGuid().ToString('N')).bak"
        $previous=(Get-FileHash -LiteralPath $To).Hash
    }
    $tmp="$To.$([guid]::NewGuid().ToString('N')).tmp"
    [IO.File]::Copy($From,$tmp,$false)
    if ((Confirm-ReleasePackage $tmp $v) -ne $Hash){throw '上传文件未通过校验'}
    if (Test-Path -LiteralPath $To){
        if (!$AllowLauncherChange){throw '版本文件已存在'}
        if(!$backup){throw '启动器在发布期间发生变化，请重试'}
        [IO.File]::Replace($tmp,$To,$backup)
        if ((Get-FileHash -LiteralPath $backup).Hash -ne $previous){throw '请核查原启动器备份'}
        Write-Host "原启动器已备份 $backup"
    }else{[IO.File]::Move($tmp,$To)}
    if ((Confirm-ReleasePackage $To $v) -ne $Hash){throw '目标文件回读校验失败'}
}
function Publish-Bundle([string]$Root,[string]$Hash){
    $updates=Join-Path $Root '更新文件'
    if (!(Test-Path -LiteralPath $updates -PathType Container)){throw "无法访问 $updates"}
    $target=Join-Path $Root 'MES助手工作台.exe'
    $change=$true
    if(Test-Path -LiteralPath $target){
        # Any launcher already signed by this publisher can select future versions.
        $stream=[IO.File]::OpenRead($target)
        try {
            $buf=New-Object byte[] 96
            if($stream.Length -ge 352){
                $stream.Position=$stream.Length-352
                [void]$stream.Read($buf,0,96)
            }
        } finally {$stream.Dispose()}
        if([Text.Encoding]::ASCII.GetString($buf) -match 'SMOM:(\d+\.\d+\.\d+)$'){
            try { $null=Confirm-ReleasePackage $target $Matches[1];$change=$false }catch{$change=$true}
        }
    }
    $folder=Join-Path $updates $v
    New-Item -ItemType Directory -Force -Path $folder | Out-Null
    Copy-Verified $package (Join-Path $folder $name) $Hash $false
    if ($change){Copy-Verified $launcher $target $Hash $true}
    Write-Host "发布校验完成 $folder"
}
if($Action -eq 'Menu'){
    Write-Host "SMOM 工作台  v$v   当前账户 $env:USERNAME"
    Write-Host '1  构建并验签（仅本地）'
    Write-Host '2  检查本地发布包'
    Write-Host '3  发布到共享目录（确认后执行）'
    Write-Host '4  加密备份签名证书'
    $Action=switch(Read-Host '输入序号，回车退出'){
        '1'{'Build'} '2'{'Check'} '3'{'Publish'} '4'{'Backup'} default{return}
    }
}
switch ($Action){
    'Build'{& "$PSScriptRoot\build.ps1";$null=Test-Bundle}
    'Check'{$null=Test-Bundle;Write-Host $bundle}
    'Publish'{
        $hash=Test-Bundle
        $source=Get-Content -LiteralPath "$PSScriptRoot\updates.go" -Encoding UTF8 -Raw
        if ($source -notmatch '(?m)^const updateDirectory = `([^`]+)`'){throw '未找到更新目录'}
        $root=Split-Path -Parent $Matches[1]
        Write-Host "将向所有客户端发布 v$v 到 $root。首次切换会备份并替换共享启动器。"
        if ((Read-Host "确认发布请输入 $v") -cne $v){Write-Host '已取消';return}
        Publish-Bundle $root $hash
    }
    'Rehearse'{
        $hash=Test-Bundle
        $root=Join-Path "$PSScriptRoot\.gocache" ("rehearsal-"+[guid]::NewGuid().ToString('N'))
        New-Item -ItemType Directory -Path "$root\更新文件" -Force | Out-Null
        [IO.File]::WriteAllText("$root\MES助手工作台.exe",'old')
        Publish-Bundle $root $hash
        Publish-Bundle $root $hash
        if(@(Get-ChildItem $root -Filter '*.bak').Count -ne 1){throw '启动器备份数量错误'}
    }
    'Backup'{
        $cert=Get-ReleaseCertificate
        $dir=Read-Host '输入本机离线备份目录（请勿使用仓库或共享目录）'
        if(!$dir){return}
        $dest=(Resolve-Path -LiteralPath $dir).Path
        if($dest.StartsWith($PSScriptRoot,[StringComparison]::OrdinalIgnoreCase) -or $dest.StartsWith('\\') -or ([IO.DriveInfo]::new([IO.Path]::GetPathRoot($dest))).DriveType -eq 'Network'){throw '请使用仓库以外的本机或移动硬盘目录'}
        $file=Join-Path $dest "SMOM-$($cert.Thumbprint).pfx"
        if(Test-Path -LiteralPath $file){throw '备份已存在，未覆盖'}
        $password=Read-Host '设置独立备份密码（至少 16 位，保存在密码管理器中）' -AsSecureString
        if($password.Length -lt 16){throw '密码太短'}
        try {
            Export-PfxCertificate -Cert $cert -FilePath $file -Password $password -CryptoAlgorithmOption AES256_SHA256 -NoClobber | Out-Null
            $check=Get-PfxData -FilePath $file -Password $password
            if($cert.Thumbprint -notin $check.EndEntityCertificates.Thumbprint){throw '备份证书校验失败'}
            Write-Host "已核对备份 $file"
        } finally {$password.Dispose()}
    }
}
