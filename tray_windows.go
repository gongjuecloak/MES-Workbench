//go:build windows

package main

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openBrowser(pageURL string) error {
	url, err := windows.UTF16PtrFromString(pageURL)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, url, nil, nil, 1)
}

const (
	trayMessage = 0x0401
	trayUID     = 1

	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmLButtonDblClk  = 0x0203
	wmRButtonUp      = 0x0205
	mfString         = 0x0000
	mfSeparator      = 0x0800
	tpmRightButton   = 0x0002
	tpmReturnCommand = 0x0100
	nimAdd           = 0x0000
	nimModify        = 0x0001
	nimDelete        = 0x0002
	nifMessage       = 0x0001
	nifIcon          = 0x0002
	nifTip           = 0x0004
	idiApplication   = 32512
	idcArrow         = 32512
	wsOverlapped     = 0x00CF0000
	cwUseDefault     = 0x80000000
	menuOpen         = 1001
	menuExit         = 1002
)

type trayPoint struct {
	X int32
	Y int32
}

type trayMessageData struct {
	Window  uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Point   trayPoint
	Private uint32
}

type trayWindowClass struct {
	Size        uint32
	Style       uint32
	WindowProc  uintptr
	ClassExtra  int32
	WindowExtra int32
	Instance    uintptr
	Icon        uintptr
	Cursor      uintptr
	Background  uintptr
	MenuName    *uint16
	ClassName   *uint16
	SmallIcon   uintptr
}

type notifyIconData struct {
	Size        uint32
	Window      uintptr
	UID         uint32
	Flags       uint32
	Callback    uint32
	Icon        uintptr
	Tip         [128]uint16
	State       uint32
	StateMask   uint32
	Info        [256]uint16
	Version     uint32
	InfoTitle   [64]uint16
	InfoFlags   uint32
	GUID        windows.GUID
	BalloonIcon uintptr
}

var (
	trayUser32              = windows.NewLazySystemDLL("user32.dll")
	trayShell32             = windows.NewLazySystemDLL("shell32.dll")
	trayKernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procRegisterClass       = trayUser32.NewProc("RegisterClassExW")
	procCreateWindow        = trayUser32.NewProc("CreateWindowExW")
	procDefWindowProc       = trayUser32.NewProc("DefWindowProcW")
	procDestroyWindow       = trayUser32.NewProc("DestroyWindow")
	procGetMessage          = trayUser32.NewProc("GetMessageW")
	procTranslateMessage    = trayUser32.NewProc("TranslateMessage")
	procDispatchMessage     = trayUser32.NewProc("DispatchMessageW")
	procPostQuitMessage     = trayUser32.NewProc("PostQuitMessage")
	procLoadIcon            = trayUser32.NewProc("LoadIconW")
	procLoadCursor          = trayUser32.NewProc("LoadCursorW")
	procShowWindow          = trayUser32.NewProc("ShowWindow")
	procUpdateWindow        = trayUser32.NewProc("UpdateWindow")
	procCreatePopupMenu     = trayUser32.NewProc("CreatePopupMenu")
	procAppendMenu          = trayUser32.NewProc("AppendMenuW")
	procDestroyMenu         = trayUser32.NewProc("DestroyMenu")
	procGetCursorPos        = trayUser32.NewProc("GetCursorPos")
	procSetForegroundWindow = trayUser32.NewProc("SetForegroundWindow")
	procTrackPopupMenu      = trayUser32.NewProc("TrackPopupMenu")
	procPostMessage         = trayUser32.NewProc("PostMessageW")
	procGetModuleHandle     = trayKernel32.NewProc("GetModuleHandleW")
	procShellNotifyIcon     = trayShell32.NewProc("Shell_NotifyIconW")
	trayURL                 string
)

var trayHandle atomic.Uintptr

func closeForUpdate() bool {
	ok, _, _ := procPostMessage.Call(trayHandle.Load(), wmClose, 0, 0)
	return ok != 0
}

func runTray(pageURL string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	trayURL = pageURL

	className, _ := windows.UTF16PtrFromString("SMOMHelperWorkbenchTray")
	instance, _, callErr := procGetModuleHandle.Call(0)
	if instance == 0 {
		return trayCallError("读取程序实例", callErr)
	}
	icon, _, callErr := procLoadIcon.Call(0, idiApplication)
	if icon == 0 {
		return trayCallError("加载托盘图标", callErr)
	}
	cursor, _, callErr := procLoadCursor.Call(0, idcArrow)
	if cursor == 0 {
		return trayCallError("加载鼠标指针", callErr)
	}
	wc := trayWindowClass{
		Size:       uint32(unsafe.Sizeof(trayWindowClass{})),
		Style:      0x0001 | 0x0002,
		WindowProc: windows.NewCallback(trayWindowProc),
		Instance:   instance,
		Icon:       icon,
		Cursor:     cursor,
		Background: 6,
		ClassName:  className,
		SmallIcon:  icon,
	}
	if result, _, err := procRegisterClass.Call(uintptr(unsafe.Pointer(&wc))); result == 0 {
		return trayCallError("注册托盘窗口", err)
	}
	hwnd, _, callErr := procCreateWindow.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(className)), wsOverlapped, cwUseDefault, cwUseDefault, cwUseDefault, cwUseDefault, 0, 0, instance, 0)
	if hwnd == 0 {
		return trayCallError("创建托盘窗口", callErr)
	}
	defer procDestroyWindow.Call(hwnd)
	trayHandle.Store(hwnd)
	defer trayHandle.Store(0)
	procShowWindow.Call(hwnd, 0)
	procUpdateWindow.Call(hwnd)
	data := notifyIconData{
		Size:     uint32(unsafe.Sizeof(notifyIconData{})),
		Window:   hwnd,
		UID:      trayUID,
		Flags:    nifMessage,
		Callback: trayMessage,
	}
	if result, _, err := procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&data))); result == 0 {
		return trayCallError("添加托盘图标", err)
	}
	defer procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&data)))
	tip, _ := windows.UTF16FromString("MES 助手工作台")
	copy(data.Tip[:], tip)
	data.Flags = nifMessage | nifIcon | nifTip
	data.Icon = icon
	if result, _, err := procShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&data))); result == 0 {
		return trayCallError("更新托盘图标", err)
	}

	var message trayMessageData
	for {
		result, _, err := procGetMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if result == 0 {
			return nil
		}
		if result == ^uintptr(0) {
			return trayCallError("读取托盘消息", err)
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
	}
}

func trayWindowProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch uint32(message) {
	case trayMessage:
		switch uint32(lParam) {
		case wmLButtonDblClk:
			_ = openBrowser(trayURL)
		case wmRButtonUp:
			showTrayMenu(hwnd)
		}
		return 0
	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	result, _, _ := procDefWindowProc.Call(hwnd, message, wParam, lParam)
	return result
}

func showTrayMenu(hwnd uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	openText, _ := windows.UTF16PtrFromString("打开工作台")
	exitText, _ := windows.UTF16PtrFromString("退出")
	procAppendMenu.Call(menu, mfString, menuOpen, uintptr(unsafe.Pointer(openText)))
	procAppendMenu.Call(menu, mfSeparator, 0, 0)
	procAppendMenu.Call(menu, mfString, menuExit, uintptr(unsafe.Pointer(exitText)))
	var point trayPoint
	if result, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&point))); result == 0 {
		return
	}
	procSetForegroundWindow.Call(hwnd)
	command, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCommand, uintptr(point.X), uintptr(point.Y), 0, hwnd, 0)
	procPostMessage.Call(hwnd, 0, 0, 0)
	switch command {
	case menuOpen:
		_ = openBrowser(trayURL)
	case menuExit:
		procDestroyWindow.Call(hwnd)
	}
}

func trayCallError(action string, callErr error) error {
	if callErr == nil || callErr == syscall.Errno(0) {
		return fmt.Errorf("%s失败", action)
	}
	return fmt.Errorf("%s失败：%w", action, callErr)
}
