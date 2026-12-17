package store

import (
	"golang.org/x/sys/windows"
	"path/filepath"
	"strings"
)

// Keep UNC paths native. A file://server URI makes SQLite parse the server as an authority.
// WAL needs shared memory on one host. Use a rollback journal on network drives.
func databaseDSN(path string) string {
	path = filepath.FromSlash(path)
	if strings.HasPrefix(path, "\\\\?\\UNC\\") {
		path = "\\\\" + path[8:]
	} else if strings.HasPrefix(path, "\\\\?\\") {
		path = path[4:]
	}
	vol := filepath.VolumeName(path)
	remote := strings.HasPrefix(path, "\\\\")
	if !remote && vol != "" {
		if root, err := windows.UTF16PtrFromString(vol + "\\"); err == nil {
			remote = windows.GetDriveType(root) == windows.DRIVE_REMOTE
		}
	}
	if remote {
		return path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(DELETE)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)"
	}
	return path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
}
