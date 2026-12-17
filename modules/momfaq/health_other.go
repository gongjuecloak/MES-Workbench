//go:build !windows

package momfaq

// 非 Windows 平台暂不支持磁盘检测，返回 false 让体检跳过该项。

func freeDiskBytes(path string) (uint64, bool) { return 0, false }
