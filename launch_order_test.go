package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLaunchReadsOnlyNecessaryVersions(t *testing.T) {
	root := t.TempDir()
	for _, v := range []string{"1.0.1", "1.0.9", "1.0.10", "1.0.100"} {
		dir := filepath.Join(root, v)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SMOM助手工作台-v"+v+".exe"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, valid := range []string{"1.0.100", "1.0.10"} {
		n := 0
		_, got, state := latestVerified(root, "0.0.0", func(path, v string) bool { n++; return v == valid })
		expected := 1
		if valid == "1.0.10" {
			expected = 2
		}
		if state != "ready" || got != valid || n != expected {
			t.Fatal(state, got, n)
		}
	}
}
