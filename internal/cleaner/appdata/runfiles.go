package appdata

import (
	"os"
	"path/filepath"
	"strings"
)

func RunFile(dir, name, legacy string) string {
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return filepath.Join(dir, legacy)
	}
	return path
}

func IsRunDir(dir, root string) bool {
	dirPath, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	rootPath, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootPath, dirPath)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
