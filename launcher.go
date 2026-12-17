package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const fixedName = "MES助手工作台.exe"

func shortcutTarget(exe string, err error) (string, error) {
	if err != nil || sharedInstance == "" {
		return exe, err
	}
	path := filepath.Join(sharedRoot(filepath.Dir(exe)), fixedName)
	if info, e := os.Lstat(path); e == nil && info.Mode().IsRegular() {
		return path, nil
	}
	return exe, nil
}
func fixedStart() (bool, error) {
	exe, e := os.Executable()
	if e != nil || !strings.EqualFold(filepath.Base(exe), fixedName) {
		return false, nil
	}
	root := filepath.Dir(exe)
	dir := filepath.Join(root, "更新文件")
	v, state := sharedUpdate(dir, "0.0.0", updateModulus)
	if state != "ready" {
		return true, errors.New("未找到签名有效的版本，请检查更新文件目录及读取权限")
	}
	target := sharedFile(dir, v)
	if _, e = verifyRelease(target, v, updateModulus); e != nil {
		return true, e
	}
	cmd := exec.Command(target)
	cmd.Dir = root
	if e = cmd.Start(); e != nil {
		return true, e
	}
	return true, cmd.Process.Release()
}
