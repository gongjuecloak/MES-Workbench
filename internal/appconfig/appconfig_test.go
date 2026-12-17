package appconfig

import (
	"os"
	"path/filepath"
	"testing"

	"smom-helper-workbench/internal/cleaner/appdata"
)

func TestDefaultValuesMatchWhitelist(t *testing.T) {
	if _, ok := Target(DefaultSMOMBaseURL); !ok {
		t.Fatalf("默认地址 %s 不在白名单内", DefaultSMOMBaseURL)
	}
	if target, ok := Target(DefaultSMOMBaseURL); !ok || !target.AllowPasswordAuth {
		t.Fatal("内网正式地址必须允许账号密码登录")
	}
}

func TestTargetRejectsUnknownHost(t *testing.T) {
	if _, ok := Target("http://10.0.0.9:48080/admin-api"); ok {
		t.Fatal("白名单外的地址不应通过")
	}
	if _, ok := Target("http://192.168.30.31:48080/admin-api/"); !ok {
		t.Fatal("尾部斜杠应被归一化后匹配")
	}
}

func TestParseIgnoresUnsafeOverrides(t *testing.T) {
	dir := t.TempDir()
	old := appdata.DirData
	appdata.DirData = dir
	defer func() { appdata.DirData = old; Reload() }()

	write := func(body string) {
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o600); err != nil {
			t.Fatalf("写入配置失败: %v", err)
		}
		Reload()
	}

	// 白名单外的 SMOM 地址、公网旧系统地址都必须被丢弃，且回落默认值。
	write(`{"smomBaseUrl":"http://evil.example.com/admin-api","listenPort":70000,"legacyTransfer":{"baseUrl":"http://8.8.8.8:5100"}}`)
	cfg := Load()
	if cfg.SMOMBaseURL != DefaultSMOMBaseURL {
		t.Fatalf("白名单外地址不应生效，实际 %s", cfg.SMOMBaseURL)
	}
	if cfg.ListenPort != ListenPort {
		t.Fatalf("非法端口不应生效，实际 %d", cfg.ListenPort)
	}
	if cfg.LegacyTransfer.BaseURL != Default().LegacyTransfer.BaseURL {
		t.Fatalf("公网旧系统地址不应生效，实际 %s", cfg.LegacyTransfer.BaseURL)
	}
	if len(Warnings()) != 3 {
		t.Fatalf("应记录 3 条忽略警告，实际 %d：%v", len(Warnings()), Warnings())
	}

	// 合法覆盖应生效。
	write(`{"smomBaseUrl":"http://113.161.167.128:31080/admin-api","listenPort":19999}`)
	cfg = Load()
	if cfg.SMOMBaseURL != "http://113.161.167.128:31080/admin-api" {
		t.Fatalf("白名单内地址应生效，实际 %s", cfg.SMOMBaseURL)
	}
	if cfg.ListenPort != 19999 {
		t.Fatalf("合法端口应生效，实际 %d", cfg.ListenPort)
	}
}

func TestMissingFileUsesDefaults(t *testing.T) {
	dir := t.TempDir()
	old := appdata.DirData
	appdata.DirData = dir
	defer func() { appdata.DirData = old; Reload() }()

	Reload()
	cfg := Load()
	if cfg.LogRetentionDays != 30 || cfg.Molding.EmpID != 876 {
		t.Fatalf("缺省配置应使用内置默认值，实际 %+v", cfg)
	}
	if len(Warnings()) != 0 {
		t.Fatalf("没有配置文件时不应产生警告：%v", Warnings())
	}
}
