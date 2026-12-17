package appdata

import (
	"fmt"
	"os"
	"path/filepath"
)

var runtimeRoot string

func RuntimeDir() string {
	if runtimeRoot != "" {
		return runtimeRoot
	}
	return DirData
}

// Shared installations never migrate a previous user's session into a new profile.
func InitShared(root, profile string) error {
	if !filepath.IsLocal(profile) || filepath.Base(profile) != profile || profile == "." {
		return fmt.Errorf("无效用户目录")
	}
	private := filepath.Join(root, "users", profile)
	for _, path := range []string{filepath.Join(private, "logs"), filepath.Join(private, "backups"), filepath.Join(private, "config")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			return fmt.Errorf("共享数据目录不可写 %s: %w", path, err)
		}
	}
	DirData = root
	runtimeRoot = private
	DirLogs = filepath.Join(private, "logs")
	DirBackups = filepath.Join(private, "backups")
	AuditFile = filepath.Join(DirLogs, "audit.jsonl")
	SessionFile = filepath.Join(private, "config", "smom-session.dat")
	VaultFile = ExistingConfigPath("connection.vault")
	if _, err := os.Stat(VaultFile); os.IsNotExist(err) {
		VaultFile = ConfigPath("connection.vault")
	}
	return nil
}

// Publish complete files so other processes never read a truncated configuration.
func WriteConfig(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".wb-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
