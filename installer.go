package main

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/cleaner/buildinfo"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/platform"
)

var updateModulus string
var errTargetConflict = errors.New("release target differs from verified package")

type updateManager struct {
	reason                 string
	mu                     sync.Mutex
	state, version, staged string
	gate                   sync.RWMutex
	restarting             bool
}

func verifyRelease(path, version, modulus string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(modulus)
	if err != nil || len(key) != 256 {
		return "", errors.New("invalid release key")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	tag := "SMOM:" + version
	size := info.Size() - int64(len(key))
	if size <= int64(len(tag)) {
		return "", errors.New("incomplete update")
	}
	suffix := make([]byte, len(tag))
	if _, err = file.ReadAt(suffix, size-int64(len(tag))); err != nil || string(suffix) != tag {
		return "", errors.New("release version mismatch")
	}
	hash := sha256.New()
	if _, err = io.CopyN(hash, file, size); err != nil {
		return "", err
	}
	signature := make([]byte, len(key))
	if _, err = io.ReadFull(file, signature); err != nil {
		return "", err
	}
	public := rsa.PublicKey{N: new(big.Int).SetBytes(key), E: 65537}
	if err = rsa.VerifyPKCS1v15(&public, crypto.SHA256, hash.Sum(nil), signature); err != nil {
		return "", err
	}
	hash.Write(signature)
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func stageRelease(source, dir, version string) (string, error) {
	file, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer file.Close()
	output, err := os.CreateTemp(dir, ".smom-update-*.tmp")
	if err != nil {
		return "", err
	}
	path := output.Name()
	_, err = io.Copy(output, file)
	if closeErr := output.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		_, err = verifyRelease(path, version, updateModulus)
	}
	if err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

func (u *updateManager) check() {
	u.mu.Lock()
	if u.state == "checking" || u.state == "downloading" || u.state == "installing" {
		u.mu.Unlock()
		return
	}
	u.reason = ""
	u.state = "checking"
	u.mu.Unlock()
	if sharedInstance != "" {
		go func() {
			version, state := sharedUpdate(currentUpdateDir(), buildinfo.Version, updateModulus)
			u.mu.Lock()
			defer u.mu.Unlock()
			u.version, u.state = version, state
			if state == "stageFailed" {
				u.reason = "更新包缺失或验签失败，请在服务管理中心运行更新包体检"
				recordIssue(u.reason)
			} else if state == "offline" {
				u.reason = "无法访问共享更新目录，请检查网络和读取权限"
				recordIssue(u.reason)
			}
		}()
		return
	}
	go func() {
		entries, readErr := os.ReadDir(updateDirectory)
		_, version := selectUpdate(updateDirectory, buildinfo.Version, entries)
		u.mu.Lock()
		if readErr != nil {
			u.state = "offline"
			u.reason = updateReason(readErr)
			recordIssue(u.reason)
			u.mu.Unlock()
			return
		}
		if u.staged != "" && version == u.version {
			u.state = "ready"
			u.mu.Unlock()
			return
		}
		if u.staged != "" {
			os.Remove(u.staged)
			u.staged = ""
		}
		u.version = version
		if version == "" {
			u.state = "idle"
			u.mu.Unlock()
			return
		}
		u.state = "downloading"
		u.mu.Unlock()
		path, _ := updateFile(updateDirectory, version)
		exe, err := os.Executable()
		var staged string
		if err == nil {
			staged, err = stageRelease(path, filepath.Dir(exe), version)
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		if err != nil {
			logx.LogWarn("update stage failed: %v", err)
			u.state = "stageFailed"
			u.reason = updateReason(err)
			recordIssue(u.reason)
			return
		}
		u.staged = staged
		u.state = "ready"
	}()
}

func (u *updateManager) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/update", func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		defer u.mu.Unlock()
		writeJSON(w, 200, map[string]string{"current": buildinfo.Version, "mode": updateMode(), "version": u.version, "state": u.state, "reason": u.reason})
	})
	mux.HandleFunc("POST /api/update/check", func(w http.ResponseWriter, r *http.Request) {
		u.check()
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /api/update/install", u.install)
}

func (u *updateManager) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/update/install" || r.URL.Path == "/api/update" || r.URL.Path == "/api/health" {
			next.ServeHTTP(w, r)
			return
		}
		u.gate.RLock()
		defer u.gate.RUnlock()
		if u.restarting {
			http.Error(w, "Restarting", 503)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (u *updateManager) install(w http.ResponseWriter, r *http.Request) {
	if !u.gate.TryLock() {
		w.WriteHeader(http.StatusConflict)
		return
	}
	defer u.gate.Unlock()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state != "ready" || r.URL.Query().Get("version") != u.version || platform.ActiveJobs.Load() != 0 {
		w.WriteHeader(http.StatusConflict)
		return
	}
	err := u.startInstaller()
	if err != nil {
		logx.LogWarn("update install failed: %v", err)
		u.state = "installFailed"
		u.reason = updateReason(err)
		recordIssue(u.reason)
		if errors.Is(err, errTargetConflict) {
			u.state = "conflict"
		}
		os.Remove(u.staged)
		u.staged = ""
		writeJSON(w, 500, map[string]string{"state": u.state})
		return
	}
	u.restarting = true
	u.state = "installing"
	w.WriteHeader(http.StatusAccepted)
}

func existingRelease(target, version, hash, modulus string) (bool, error) {
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errTargetConflict
	}
	existingHash, err := verifyRelease(target, version, modulus)
	if err != nil || existingHash != hash {
		return false, errTargetConflict
	}
	return true, nil
}

func (u *updateManager) startInstaller() error {
	if sharedInstance != "" {
		return switchShared(u.version)
	}

	hash, err := verifyRelease(u.staged, u.version, updateModulus)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	target := filepath.Join(filepath.Dir(exe), "SMOM助手工作台-v"+u.version+".exe")
	reuse := false
	if !strings.EqualFold(exe, target) {
		reuse, err = existingRelease(target, u.version, hash, updateModulus)
		if err != nil {
			return err
		}
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", installScript)
	cmd.Env = append(os.Environ(), "WB_PARENT="+strconv.Itoa(os.Getpid()), "WB_OLD="+exe, "WB_NEW="+target, "WB_STAGE="+u.staged, "WB_HASH="+hash, "SMOM_WORKBENCH_NO_BROWSER=1")
	cmd.Env = append(cmd.Env, "WB_REUSE="+strconv.FormatBool(reuse))
	return launchUpdateHelper(cmd)
}
func launchUpdateHelper(cmd *exec.Cmd) error {
	ready, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	started := make(chan bool, 1)
	go func() {
		var response [2]byte
		_, err := io.ReadFull(ready, response[:])
		started <- err == nil && string(response[:]) == "OK"
	}()
	select {
	case ok := <-started:
		if ok && closeForUpdate() {
			return nil
		}
	case <-time.After(12 * time.Second):
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	return errors.New("restart helper unavailable")
}

const installScript = `
$ErrorActionPreference = 'Stop'
$parent = Get-Process -Id $env:WB_PARENT
$stage = $env:WB_STAGE
$old = $env:WB_OLD
$new = $env:WB_NEW
$backup = $stage + '.previous'
if ((Get-FileHash -LiteralPath $stage -Algorithm SHA256).Hash -ne $env:WB_HASH) { exit 1 }
[Console]::Write('OK')
[Console]::Out.Flush()
if (!$parent.WaitForExit(60000)) { exit 1 }
$installed = $false
try {
  if ((Get-FileHash -LiteralPath $stage -Algorithm SHA256).Hash -ne $env:WB_HASH) { throw 'Changed package' }
  [IO.File]::Move($old, $backup)
  if ($env:WB_REUSE -eq 'true') {
    if ((Get-FileHash -LiteralPath $new -Algorithm SHA256).Hash -ne $env:WB_HASH) { throw 'Existing release changed' }
  } else {
    [IO.File]::Move($stage, $new)
    $installed = $true
  }
  $process = Start-Process -FilePath $new -WorkingDirectory ([IO.Path]::GetDirectoryName($new)) -WindowStyle Hidden -PassThru
  if ($process.WaitForExit(5000)) { throw 'Startup failed' }
} catch {
  if ($installed) { [IO.File]::Move($new, $stage) }
  if ([IO.File]::Exists($backup)) { [IO.File]::Move($backup,$old) }
  Start-Process -FilePath $old -WindowStyle Hidden
  exit 1
}
[IO.File]::Delete($backup)
if (!$installed) { [IO.File]::Delete($stage) }
`

func currentUpdateDir() string {
	if sharedInstance != "" {
		if exe, err := os.Executable(); err == nil {
			return filepath.Join(sharedRoot(filepath.Dir(exe)), "更新文件")
		}
	}
	return updateDirectory
}
