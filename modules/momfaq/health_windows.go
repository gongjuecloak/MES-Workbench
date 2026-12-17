//go:build windows

package momfaq

// 磁盘剩余空间（Windows）：数据目录所在卷的可用字节数。

import "golang.org/x/sys/windows"

func freeDiskBytes(path string) (uint64, bool) {
	var free, total, avail uint64
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &avail); err != nil {
		return 0, false
	}
	return free, true
}
