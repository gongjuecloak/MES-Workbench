package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"strings"
)

var sharedInstance string

func profileKey(host, userID string) string {
	h := sha256.Sum256([]byte(strings.ToLower(host) + "\x00" + userID))
	return fmt.Sprintf("%x", h[:16])
}

func initWorkbenchData() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := sharedRoot(filepath.Dir(exe))
	if !networkPath(dir) {
		appdata.InitDataDir()
		return nil
	}
	machine, err := os.Hostname()
	if err != nil {
		return err
	}
	current, err := user.Current()
	if err != nil {
		return err
	}
	if current.Uid == "" || machine == "" {
		return fmt.Errorf("无法识别共享工作台用户")
	}
	key := profileKey(machine, current.Uid)
	if err := appdata.InitShared(filepath.Join(dir, "_data"), key); err != nil {
		return err
	}
	sharedInstance = profileKey(dir, key)
	return nil
}
