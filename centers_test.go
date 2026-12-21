package main

import (
	"crypto/rsa"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackageHealth(t *testing.T) {
	root := t.TempDir()
	for _, v := range []string{"1.18.9", "1.18.8", "v1.18.10", "1.17.1", "local-1.18.11"} {
		if e := os.Mkdir(filepath.Join(root, v), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(root, "1.18.9", "SMOM助手工作台-v1.18.9.exe"), []byte("short"), 0600); e != nil {
		t.Fatal(e)
	}
	rows, e := inspectPackages(root, base64.StdEncoding.EncodeToString(make([]byte, 256)))
	if e != nil || len(rows) != 3 || rows[0].Version != "1.18.10" || rows[1].Valid || !strings.Contains(rows[1].Result, "不完整") {
		t.Fatalf("%+v %v", rows, e)
	}
	if updateReason(rsa.ErrVerification) == updateReason(os.ErrPermission) {
		t.Fatal("signature and permission messages must differ")
	}
}
