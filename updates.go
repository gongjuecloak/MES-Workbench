package main

import (
	"fmt"

	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const updateDirectory = `\\192.168.30.13\共用區\9-資訊相關\NewMES索聯2026\MES助手工作台\更新文件`

var updateFilename = regexp.MustCompile(`^SMOM助手工作台-v([0-9]+\.[0-9]+\.[0-9]+)\.exe$`)
var releaseVersion = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)$`)

func versionParts(version string) ([3]uint64, bool) {
	var result [3]uint64
	match := releaseVersion.FindStringSubmatch(version)
	if match == nil {
		return result, false
	}
	for i := range result {
		n, err := strconv.ParseUint(match[i+1], 10, 64)
		if err != nil {
			return result, false
		}
		result[i] = n
	}
	return result, true
}

func newerVersion(a, b [3]uint64) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func findUpdate(dir, current string) (name, version string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", ""
	}
	return selectUpdate(dir, current, entries)
}

func selectUpdate(dir, current string, entries []os.DirEntry) (name, version string) {
	best, ok := versionParts(current)
	if !ok {
		return "", ""
	}
	for _, entry := range entries {
		var versionName string
		switch {
		case entry.IsDir():
			versionName = strings.TrimPrefix(entry.Name(), "v")
		case entry.Type().IsRegular():
			match := updateFilename.FindStringSubmatch(entry.Name())
			if match != nil {
				versionName = match[1]
			}
		}
		candidate, ok := versionParts(versionName)
		if !ok || !newerVersion(candidate, best) {
			continue
		}
		path, _ := updateFile(dir, versionName)
		if path != "" {
			best, name, version = candidate, filepath.Base(path), versionName
		}
	}
	return name, version
}

// updateFile resolves the same release for discovery and download.
func updateFile(root, version string) (string, os.FileInfo) {
	name := fmt.Sprintf("SMOM助手工作台-v%s.exe", version)
	for _, folder := range []string{version, "v" + version, ""} {
		dir := filepath.Join(root, folder)
		if folder != "" {
			info, err := os.Lstat(dir)
			if err != nil || !info.IsDir() {
				continue
			}
		}
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return path, info
		}
	}
	return "", nil
}
