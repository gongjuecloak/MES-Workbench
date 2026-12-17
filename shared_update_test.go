package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSharedReleaseIsolation(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "更新文件")
	sub := filepath.Join(root, "v9.0.0")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if sharedRoot(sub) != dir {
		t.Fatal("profile moved")
	}
	f := filepath.Join(sub, "SMOM助手工作台-v9.0.0.exe")
	if err := os.WriteFile(f, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if sharedFile(root, "9.0.0") != f {
		t.Fatal("missing release")
	}
	if _, state := sharedUpdate(root, "1.0.0", ""); state != "stageFailed" {
		t.Fatal(state)
	}
	if _, state := sharedUpdate(root, "10.0.0", ""); state != "idle" {
		t.Fatal(state)
	}
}
