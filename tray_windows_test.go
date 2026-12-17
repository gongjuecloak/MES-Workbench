//go:build windows

package main

import (
	"testing"
	"unsafe"
)

func TestTrayWin32StructuresMatch64BitABI(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("正式 Windows 程序仅构建为 64 位")
	}
	if got := unsafe.Sizeof(trayWindowClass{}); got != 80 {
		t.Fatalf("WNDCLASSEXW size = %d, want 80", got)
	}
	if got := unsafe.Sizeof(trayMessageData{}); got != 48 {
		t.Fatalf("MSG size = %d, want 48", got)
	}
	if got := unsafe.Sizeof(notifyIconData{}); got != 976 {
		t.Fatalf("NOTIFYICONDATAW size = %d, want 976", got)
	}
}
