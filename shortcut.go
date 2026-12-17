package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"smom-helper-workbench/internal/cleaner/buildinfo"
)

const desktopShortcutScript = `
$ErrorActionPreference = 'Stop'
try {
  $desktop = [Environment]::GetFolderPath([Environment+SpecialFolder]::DesktopDirectory)
  if ([string]::IsNullOrWhiteSpace($desktop)) { throw 'Desktop path unavailable' }
  $path = Join-Path $desktop 'SMOM Workbench.lnk'
  $exists = Test-Path -LiteralPath $path -PathType Leaf
  if (!$exists -and $env:SMOM_SHORTCUT_CREATE -ne '1') { exit 0 }
  $shell = New-Object -ComObject WScript.Shell
  $link = $shell.CreateShortcut($path)
  if ($exists -and $env:SMOM_SHORTCUT_CREATE -ne '1') {
    $previous = $link.TargetPath
    if (!$previous -or [IO.Path]::GetDirectoryName($previous) -ne $env:SMOM_SHORTCUT_DIR) { exit 0 }
    if ([IO.Path]::GetFileName($previous) -notmatch '^SMOM.+-v([0-9]+\.[0-9]+\.[0-9]+)\.exe$') { exit 0 }
    if ([version]$Matches[1] -ge [version]$env:SMOM_SHORTCUT_VERSION) { exit 0 }
  }
  $link.TargetPath = $env:SMOM_SHORTCUT_EXE
  $link.WorkingDirectory = $env:SMOM_SHORTCUT_DIR
  $link.IconLocation = $env:SMOM_SHORTCUT_EXE + ',0'
  $link.Save()
} catch {
  [Console]::Error.WriteLine($_.Exception.Message)
  exit 1
}
`

func syncDesktopShortcut(ctx context.Context, create bool) error {
	if runtime.GOOS != "windows" {
		return errors.New("desktop shortcuts require Windows")
	}
	if _, ok := versionParts(buildinfo.Version); !ok && !create {
		return nil
	}
	executable, err := shortcutTarget(os.Executable())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", desktopShortcutScript)
	createFlag := "0"
	if create {
		createFlag = "1"
	}
	command.Env = append(os.Environ(),
		"SMOM_SHORTCUT_EXE="+executable,
		"SMOM_SHORTCUT_DIR="+filepath.Dir(executable),
		"SMOM_SHORTCUT_VERSION="+buildinfo.Version,
		"SMOM_SHORTCUT_CREATE="+createFlag)
	return command.Run()
}

func createDesktopShortcut(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := syncDesktopShortcut(r.Context(), true); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "无法创建桌面快捷方式，请检查桌面目录是否可写。"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}
