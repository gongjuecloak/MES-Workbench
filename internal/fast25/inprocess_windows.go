//go:build windows && amd64

package fast25

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

//go:embed bin/Workbench.Status.dll
var component []byte
var hostOnce sync.Once

type runtimeHost struct{ table *[12]uintptr }

var clr *runtimeHost
var module string
var runtimeErr error

// ICLRRuntimeHost, .NET Framework 4. The runtime remains loaded for the
// lifetime of the workbench. All WebView controls share a dedicated STA.
func method(index int, args ...uintptr) error {
	entry := clr.table[index]
	result, _, _ := syscall.SyscallN(entry, append([]uintptr{uintptr(unsafe.Pointer(clr))}, args...)...)
	if int32(result) < 0 {
		return fmt.Errorf("内置查询模块初始化失败 0x%08x", uint32(result))
	}
	return nil
}
func loadRuntime() error {
	if len(component) == 0 {
		return fmt.Errorf("缺少内置查询模块")
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	digest := sha256.Sum256(component)
	folder := filepath.Join(base, "SMOMWorkbench", "Modules", fmt.Sprintf("%x", digest[:16]))
	if err = os.MkdirAll(folder, 0700); err != nil {
		return err
	}
	module = filepath.Join(folder, "Workbench.Status.dll")
	if _, err = os.Stat(module); os.IsNotExist(err) {
		file, e := os.CreateTemp(folder, "status-*.tmp")
		if e != nil {
			return e
		}
		defer os.Remove(file.Name())
		_, e = file.Write(component)
		closeErr := file.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
		if e = os.Rename(file.Name(), module); e != nil && !os.IsExist(e) {
			return e
		}
	}
	data, err := os.ReadFile(module)
	if err != nil || !bytes.Equal(data, component) {
		return fmt.Errorf("内置查询模块校验失败")
	}
	bind := windows.NewLazySystemDLL("mscoree.dll").NewProc("CorBindToRuntimeEx")
	if err = bind.Find(); err != nil {
		return err
	}
	cls := windows.GUID{Data1: 0x90f1a06e, Data2: 0x7712, Data3: 0x4762, Data4: [8]byte{0x86, 0xb5, 0x7a, 0x5e, 0xba, 0x6b, 0xdb, 0x02}}
	iid := cls
	iid.Data1 = 0x90f1a06c
	version, _ := windows.UTF16PtrFromString("v4.0.30319")
	hr, _, _ := bind.Call(uintptr(unsafe.Pointer(version)), 0, 0, uintptr(unsafe.Pointer(&cls)), uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&clr)))
	if int32(hr) < 0 || clr == nil {
		return fmt.Errorf("无法载入 .NET Framework 4 · 0x%08x", uint32(hr))
	}
	return method(3)
}

const LANPage = "http://192.168.30.31"

type PageLogin struct{}

func (PageLogin) Start(ctx context.Context, profile, account, password string) error {
	return openPage(ctx, LANPage, profile, account, password)
}
func openPage(ctx context.Context, origin, profile, account, password string) error {
	ready := false
	req := Input{Origin: origin, Profile: profile, Action: "login", Account: account, Password: password}
	err := Run(ctx, req, func(line []byte) error {
		var reply struct{ Ready bool }
		if json.Unmarshal(line, &reply) == nil && reply.Ready {
			ready = true
		}
		return nil
	})
	if err != nil || !ready {
		return fmt.Errorf("内网条码页面登录未完成")
	}
	return nil
}
func (PageLogin) End(profile string) {
	go func() {
		_ = Run(context.Background(), Input{Profile: profile, Action: "close"}, func([]byte) error { return nil })
	}()
}

type Input struct {
	OperatorID   string         `json:"operatorId,omitempty"`
	OperatorName string         `json:"operatorName,omitempty"`
	Action       string         `json:"action,omitempty"`
	Account      string         `json:"account,omitempty"`
	Password     string         `json:"password,omitempty"`
	Barcodes     string         `json:"barcodes"`
	Probe        bool           `json:"probe"`
	Batch        string         `json:"batch"`
	Parallelism  int            `json:"parallelism"`
	Origin       string         `json:"origin"`
	Profile      string         `json:"profile"`
	Output       windows.Handle `json:"output"`
	Cancel       windows.Handle `json:"cancel"`
}

func invoke(req Input) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hostOnce.Do(func() { runtimeErr = loadRuntime() })
	if runtimeErr != nil {
		return runtimeErr
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	var params [4]*uint16
	for i, str := range []string{module, "Entry", "Execute", string(payload)} {
		params[i], err = windows.UTF16PtrFromString(str)
		if err != nil {
			return err
		}
	}
	var ret uint32
	err = method(11, uintptr(unsafe.Pointer(params[0])), uintptr(unsafe.Pointer(params[1])), uintptr(unsafe.Pointer(params[2])), uintptr(unsafe.Pointer(params[3])), uintptr(unsafe.Pointer(&ret)))
	runtime.KeepAlive(params)
	return err
}

// Anonymous handles carry progress within this process. Never accept handles
// or a site address from the HTTP request.
func Run(ctx context.Context, req Input, send func([]byte) error) error {
	var read windows.Handle
	if err := windows.CreatePipe(&read, &req.Output, nil, 0); err != nil {
		return err
	}
	reader := os.NewFile(uintptr(read), "status")
	defer reader.Close()
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(req.Output)
		return err
	}
	req.Cancel = event
	defer windows.CloseHandle(event)
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { windows.SetEvent(event); close(stopped) })
	defer func() {
		if !stop() {
			<-stopped
		}
	}()
	completed := make(chan error, 1)
	go func() {
		defer windows.CloseHandle(req.Output)
		completed <- invoke(req)
	}()
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 65536), 8<<20)
	var failed error
	for scanner.Scan() {
		if failed == nil {
			failed = send(scanner.Bytes())
			if failed != nil {
				windows.SetEvent(event)
			}
		}
	}
	if scanner.Err() != nil {
		windows.SetEvent(event)
		reader.Close()
	}
	if err = <-completed; err != nil {
		return err
	}
	if failed != nil {
		return failed
	}
	return scanner.Err()
}
