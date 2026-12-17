//go:build windows

package smomauth

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func protectSession(plain []byte) ([]byte, error) { return cryptSession(plain, true) }

func unprotectSession(ciphertext []byte) ([]byte, error) { return cryptSession(ciphertext, false) }

func cryptSession(input []byte, protect bool) ([]byte, error) {
	if len(input) == 0 {
		return nil, errors.New("会话数据为空")
	}
	in := windows.DataBlob{Size: uint32(len(input)), Data: &input[0]}
	var out windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	runtime.KeepAlive(input)
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	result := make([]byte, out.Size)
	copy(result, unsafe.Slice(out.Data, out.Size))
	return result, nil
}
