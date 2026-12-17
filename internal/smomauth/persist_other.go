//go:build !windows

package smomauth

import "errors"

func protectSession([]byte) ([]byte, error) {
	return nil, errors.New("当前系统不支持安全保存会话")
}

func unprotectSession([]byte) ([]byte, error) {
	return nil, errors.New("当前系统不支持恢复会话")
}
