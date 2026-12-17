//go:build !windows

package main

import (
	"errors"
	"os/exec"
	"runtime"
)

func openBrowser(pageURL string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", pageURL).Start()
	}
	return exec.Command("xdg-open", pageURL).Start()
}

func closeForUpdate() bool { return false }

func runTray(string) error {
	return errors.New("系统托盘仅支持 Windows")
}
