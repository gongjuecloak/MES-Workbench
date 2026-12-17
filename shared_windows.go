package main

import (
	"golang.org/x/sys/windows"
	"path/filepath"
	"strings"
)

func networkPath(p string) bool {
	p = filepath.FromSlash(p)
	if strings.HasPrefix(strings.ToUpper(p), "\\\\?\\UNC\\") {
		return true
	}
	p = strings.TrimPrefix(p, "\\\\?\\")
	if strings.HasPrefix(p, "\\\\") {
		return true
	}
	vol := filepath.VolumeName(p)
	if vol == "" {
		return false
	}
	root, e := windows.UTF16PtrFromString(vol + "\\")
	return e == nil && windows.GetDriveType(root) == windows.DRIVE_REMOTE
}
func startupError(e error) {
	text, _ := windows.UTF16PtrFromString("启动失败，请检查程序目录和共享盘访问权限。\n" + e.Error())
	title, _ := windows.UTF16PtrFromString("SMOM 助手工作台")
	windows.MessageBox(0, text, title, windows.MB_ICONERROR)
}
