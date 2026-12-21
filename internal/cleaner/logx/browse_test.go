package logx

import (
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"strings"
	"testing"
	"time"
)

func TestBrowseLogDrainsOnExit(t *testing.T) {
	dir := t.TempDir()
	old := appdata.DirData
	appdata.DirData = dir
	defer func() { appdata.DirData = old }()
	stop := StartBrowseLog()
	now := time.Now()
	for i := 0; i < 12; i++ {
		if !enqueueBrowse(now, "page\n") {
			t.Error("buffer unexpectedly full")
		}
	}
	stop()
	files, err := filepath.Glob(filepath.Join(opDir(), "*", "*.log"))
	if err != nil || len(files) != 1 {
		t.Fatalf("files %v %v", files, err)
	}
	b, err := os.ReadFile(files[0])
	if err != nil || strings.Count(string(b), "page\n") != 12 {
		t.Fatal("incomplete log", err)
	}
	if enqueueBrowse(now, "late") {
		t.Error("closed writer accepted a line")
	}
}
