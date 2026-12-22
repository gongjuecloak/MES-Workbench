//go:build !windows

package creds

import "errors"

func cryptVaultKey([]byte, bool) ([]byte, error) { return nil, errors.New("Windows DPAPI required") }
