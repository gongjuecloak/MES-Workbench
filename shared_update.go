package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/buildinfo"
	"sort"
	"strconv"
	"strings"
)

func updateMode() string {
	if sharedInstance != "" {
		return "network"
	}
	return "local"
}
func sharedRoot(dir string) string {
	parent := filepath.Dir(dir)
	if strings.EqualFold(filepath.Base(parent), "更新文件") {
		if _, ok := versionParts(strings.TrimPrefix(filepath.Base(dir), "v")); ok {
			return filepath.Dir(parent)
		}
	}
	return dir
}
func sharedFile(root, v string) string {
	if _, ok := versionParts(v); !ok {
		return ""
	}
	for _, sub := range []string{v, "v" + v} {
		path := filepath.Join(root, sub, "SMOM助手工作台-v"+v+".exe")
		if info, e := os.Lstat(path); e == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}
func sharedUpdate(root, current, key string) (string, string) {
	_, version, state := latestVerified(root, current, func(path, v string) bool {
		_, err := verifyRelease(path, v, key)
		return err == nil
	})
	return version, state
}

func latestVerified(root, current string, verify func(string, string) bool) (string, string, string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", "", "offline"
	}
	base, ok := versionParts(current)
	if !ok {
		return "", "", "idle"
	}
	type candidate struct {
		version, dir string
		parts        [3]uint64
	}
	var versions []candidate
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		v := strings.TrimPrefix(entry.Name(), "v")
		parts, valid := versionParts(v)
		if valid && newerVersion(parts, base) {
			versions = append(versions, candidate{v, entry.Name(), parts})
		}
	}
	sort.SliceStable(versions, func(i, j int) bool { return newerVersion(versions[i].parts, versions[j].parts) })
	for _, c := range versions {
		path := filepath.Join(root, c.dir, "SMOM助手工作台-v"+c.version+".exe")
		if info, e := os.Lstat(path); e == nil && info.Mode().IsRegular() && verify(path, c.version) {
			return path, c.version, "ready"
		}
	}
	if len(versions) > 0 {
		return "", "", "stageFailed"
	}
	return "", "", "idle"
}
func switchShared(v string) error {
	cur, _ := versionParts(buildinfo.Version)
	next, ok := versionParts(v)
	if !ok || !newerVersion(next, cur) {
		return errors.New("invalid version")
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	root := sharedRoot(filepath.Dir(exe))
	source := sharedFile(filepath.Join(root, "更新文件"), v)
	if source == "" {
		return errors.New("missing shared release")
	}
	if _, e = verifyRelease(source, v, updateModulus); e != nil {
		return e
	}
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err = io.Copy(sum, file); err != nil {
		return err
	}
	if _, e = verifyRelease(source, v, updateModulus); e != nil {
		return e
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", sharedRestart)
	cmd.Env = append(os.Environ(), "WB_SWITCH_PID="+strconv.Itoa(os.Getpid()), "WB_SWITCH_FILE="+source, "WB_SWITCH_HASH="+fmt.Sprintf("%X", sum.Sum(nil)))
	return launchUpdateHelper(cmd)
}

const sharedRestart = `
$ErrorActionPreference='Stop'
$file=[IO.File]::Open($env:WB_SWITCH_FILE,[IO.FileMode]::Open,[IO.FileAccess]::Read,[IO.FileShare]::Read)
try {
if((Get-FileHash -InputStream $file -Algorithm SHA256).Hash -ne $env:WB_SWITCH_HASH){exit 2}
$proc=Get-Process -Id ([int]$env:WB_SWITCH_PID) -ErrorAction SilentlyContinue
if(!$proc){exit 1}
[Console]::Write('OK')
[Console]::Out.Flush()
if(!$proc.WaitForExit(60000)){exit 1}
Start-Process -FilePath $env:WB_SWITCH_FILE
} finally { $file.Dispose() }
`
