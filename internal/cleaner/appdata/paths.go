// Package appdata 决定运行数据（连接密文 / 日志 / 备份）落在哪里。
//
// 程序本身是单文件 exe，运行后会产生三类东西：连接信息密文、日志、执行前备份。
// 为了让「分享」这件事不出错，这些数据统一放在 exe 同级的 _data 目录里：
// 发布文件夹里只有程序和说明，把整个文件夹拷给别人也不会带上自己的连接配置。
//
// 未调用 InitDataDir（例如 go test）时，路径仍按当前目录的相对路径处理。
package appdata

import (
	"os"
	"path/filepath"
)

var (
	// DirData 是运行数据根目录（exe 同级的 _data）。
	DirData = "."
	// VaultFile 是连接信息密文的位置。
	VaultFile = "connection.vault"
	// AuditFile 是执行流水（一行一次操作）。
	AuditFile = "audit.jsonl"
	// SessionFile 是 Windows 当前用户加密后的 SMOM 共享会话。
	SessionFile = "smom-session.dat"
	// DirLogs 是日志目录。
	DirLogs = "logs"
	// DirBackups 是执行前备份的根目录。
	DirBackups = "backups"
)

// InitDataDir 把数据路径钉到「exe 所在目录/_data」。
//
// 放在 exe 同级是为了「整个文件夹拷给别人不会带走上一个人的连接配置」。
// 但 exe 可能被放在 Program Files、U 盘或只读共享里，建目录会失败 ——
// 这时退到 %LOCALAPPDATA%\mes-barcode-cleaner，别让日志和备份散落到当前工作目录。
func InitDataDir() {
	if exe, err := os.Executable(); err == nil && exe != "" {
		d := filepath.Join(filepath.Dir(exe), "_data")
		if err := os.MkdirAll(d, 0o755); err == nil {
			setDataDir(d)
			return
		}
	}
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		d := filepath.Join(base, "mes-barcode-cleaner")
		if err := os.MkdirAll(d, 0o755); err == nil {
			setDataDir(d)
			return
		}
	}
	setDataDir(".")
}

func setDataDir(d string) {
	DirData = d
	for _, name := range []string{"config.json", "molding.json", "legacy-transfer.json"} {
		relocate(filepath.Join(d, name), ConfigPath(name))
	}
	VaultFile = relocate(filepath.Join(d, "connection.vault"), ConfigPath("connection.vault"))
	AuditFile = relocate(filepath.Join(d, "audit.jsonl"), filepath.Join(d, "logs", "audit.jsonl"))
	SessionFile = relocate(filepath.Join(d, "smom-session.dat"), ConfigPath("smom-session.dat"))
	DirLogs = filepath.Join(d, "logs")
	DirBackups = filepath.Join(d, "backups")
	_ = os.MkdirAll(DirLogs, 0o755)
	_ = os.MkdirAll(DirBackups, 0o755)
}

func ConfigPath(name string) string {
	return filepath.Join(DirData, "config", name)
}

func ExistingConfigPath(name string) string {
	return RunFile(DirData, filepath.Join("config", name), name)
}

func relocate(oldPath, newPath string) string {
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		return newPath
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0700); err != nil {
		return oldPath
	}
	if err := os.Rename(oldPath, newPath); err != nil && !os.IsNotExist(err) {
		return oldPath
	}
	return newPath
}
