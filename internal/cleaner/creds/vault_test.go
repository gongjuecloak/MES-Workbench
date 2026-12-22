package creds

import (
	"bytes"
	"net/http/httptest"
	"os"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/model"
	"strings"
	"testing"
)

// 注意：这些用例只测密钥派生/加解密/凭证填充等纯逻辑，不读写真实的 connection.vault，
// 避免测试污染用户已保存的连接信息。

func TestSealOpenRoundTrip(t *testing.T) {
	key, err := randBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte(`{"host":"127.0.0.1","password":"P@ss-测试"}`)
	ct, err := seal(key, plain)
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	if bytes.Contains(ct, []byte("P@ss")) {
		t.Fatal("密文里出现了明文")
	}
	back, err := open(key, ct)
	if err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	if !bytes.Equal(back, plain) {
		t.Fatalf("往返不一致: %q", back)
	}
}

func TestOpenWithWrongKeyFails(t *testing.T) {
	k1, _ := randBytes(32)
	k2, _ := randBytes(32)
	ct, err := seal(k1, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open(k2, ct); err == nil {
		t.Fatal("用错误密钥竟然解开（GCM 应拒绝）")
	}
	// 篡改密文也必须失败
	ct[len(ct)-1] ^= 0xFF
	if _, err := open(k1, ct); err == nil {
		t.Fatal("密文被篡改后仍然解开")
	}
}

func TestDeriveKEKDeterministic(t *testing.T) {
	salt := []byte("0123456789abcdef")
	a := deriveKEK("MyMaster9", salt, 1000)
	b := deriveKEK("MyMaster9", salt, 1000)
	c := deriveKEK("MyMaster8", salt, 1000)
	if !bytes.Equal(a, b) {
		t.Fatal("同一密码+salt 派生结果不一致")
	}
	if bytes.Equal(a, c) {
		t.Fatal("不同密码派生出相同密钥")
	}
	if len(a) != 32 {
		t.Fatalf("密钥长度 = %d，期望 32", len(a))
	}
}

func TestFillCreds(t *testing.T) {
	credMu.Lock()
	credState = credStore{
		cfg:      connConfig{Password: "db-secret", SSHPassword: "ssh-secret"},
		unlocked: true,
	}
	credMu.Unlock()
	defer func() {
		credMu.Lock()
		credState = credStore{}
		credMu.Unlock()
	}()

	// 浏览器端不给密码时，应该自动补上已保存的
	ap := model.APIParams{}
	FillCreds(&ap)
	if ap.Password != "db-secret" || ap.SSHPassword != "ssh-secret" {
		t.Fatalf("未补上保存的密码: %q / %q", ap.Password, ap.SSHPassword)
	}

	// 用户手动输入时不能被覆盖
	ap2 := model.APIParams{Password: "manual", SSHPassword: "manual2"}
	FillCreds(&ap2)
	if ap2.Password != "manual" || ap2.SSHPassword != "manual2" {
		t.Fatal("手动输入的密码被覆盖了")
	}
}

func TestFillCredsWhenLocked(t *testing.T) {
	credMu.Lock()
	credState = credStore{cfg: connConfig{Password: "db-secret"}, unlocked: false}
	credMu.Unlock()
	defer func() {
		credMu.Lock()
		credState = credStore{}
		credMu.Unlock()
	}()

	ap := model.APIParams{}
	FillCreds(&ap)
	if ap.Password != "" {
		t.Fatal("未解锁时不应该填入密码")
	}
}

func TestMaskSecretNeverLeaks(t *testing.T) {
	if got := maskSecret(""); got != "" {
		t.Errorf("空串应为空，得到 %q", got)
	}
	got := maskSecret("P@ssw0rd")
	if strings.Contains(got, "P@ssw0rd") || !strings.Contains(got, "已隐藏") {
		t.Fatalf("脱敏结果泄漏了明文: %q", got)
	}

	c := connConfig{Host: "127.0.0.1", User: "postgres", Password: "P@ssw0rd", SSHPassword: "SshPw"}
	r := redactConfig(c)
	if strings.Contains(r, "P@ssw0rd") || strings.Contains(r, "SshPw") {
		t.Fatalf("日志脱敏失效: %s", r)
	}
	if strings.Contains(r, "postgres") {
		t.Fatalf("日志不应显示连接账号: %s", r)
	}
}

func TestPublicOfHidesPasswords(t *testing.T) {
	c := connConfig{Host: "h", Password: "p", SSHPassword: "s"}
	p := publicOf(c)
	if !p.HasDbPassword || !p.HasSshPassword {
		t.Fatal("应标明已设置密码")
	}
	// connPublic 结构里根本没有密码字段，这里做一次结构性断言
	if strings.Contains(strings.ToLower(strings.Join([]string{p.Host, p.Database, p.User}, ",")), "password") {
		t.Fatal("可公开字段里混入了密码")
	}
}

// 关键需求：启动后「能连接」，但没有主密码就「不能查看/修改」。
func TestVaultAdminGate(t *testing.T) {
	dir := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(old)
		credMu.Lock()
		credState = credStore{}
		credMu.Unlock()
	})

	cfg := connConfig{Host: "10.0.0.9", Port: "5432", Database: "smom", User: "u", Password: "db-secret"}
	if err := saveVaultWith(cfg, "Master#2026", ""); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	// 落盘不得有明文（含主机和主密码）
	raw, err := os.ReadFile(appdata.VaultFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"10.0.0.9", "db-secret", "Master#2026"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatalf("vault 里出现明文 %q", s)
		}
	}

	// 模拟重启
	credMu.Lock()
	credState = credStore{}
	credMu.Unlock()
	if err := AutoUnlock(); err != nil {
		t.Fatalf("启动加载失败: %v", err)
	}
	st := VaultStatus()
	if st["unlocked"] != true {
		t.Fatal("启动后配置应可用于连接")
	}
	if st["admin"] == true {
		t.Fatal("没输主密码却拿到了管理权限")
	}
	if _, ok := storedCreds(); !ok {
		t.Fatal("连接信息应可用于连接")
	}

	if err := unlockWithPassword("wrong-pass"); err == nil {
		t.Fatal("错误主密码竟然通过")
	}
	if VaultStatus()["admin"] == true {
		t.Fatal("校验失败后仍持有管理权限")
	}
	if err := unlockWithPassword("Master#2026"); err != nil {
		t.Fatalf("正确主密码被拒: %v", err)
	}
	if VaultStatus()["admin"] != true {
		t.Fatal("正确主密码未开放管理权限")
	}
	lockAdmin()
	if VaultStatus()["admin"] == true {
		t.Fatal("lockAdmin 没有收回权限")
	}
}

// 锁定态下接口一个字段都不能给。
func TestConnGetHidesEverythingWhenLocked(t *testing.T) {
	credMu.Lock()
	credState = credStore{
		cfg:        connConfig{Host: "10.0.0.9", Port: "5432", Database: "smom", User: "postgres", Password: "db-secret"},
		configured: true,
		unlocked:   true,
		admin:      false,
	}
	credMu.Unlock()
	t.Cleanup(func() {
		credMu.Lock()
		credState = credStore{}
		credMu.Unlock()
	})

	rr := httptest.NewRecorder()
	HandleConnGet(rr, httptest.NewRequest("GET", "/api/conn", nil))
	body := rr.Body.String()
	for _, s := range []string{"10.0.0.9", `"database":"smom"`, "db-secret", "postgres"} {
		if strings.Contains(body, s) {
			t.Fatalf("锁定态泄漏了 %q：%s", s, body)
		}
	}
	if strings.Contains(body, `"config"`) {
		t.Fatal("锁定态不应下发 config 字段")
	}

	credMu.Lock()
	credState.admin = true
	credMu.Unlock()
	rr2 := httptest.NewRecorder()
	HandleConnGet(rr2, httptest.NewRequest("GET", "/api/conn", nil))
	if !strings.Contains(rr2.Body.String(), "10.0.0.9") {
		t.Fatalf("解锁后应能看到主机：%s", rr2.Body.String())
	}
}

// 锁定态请求（useSaved）应当整份用保存值覆盖前端传来的空/默认值。
func TestFillCredsUseSaved(t *testing.T) {
	credMu.Lock()
	credState = credStore{
		cfg: connConfig{
			Host: "10.0.0.9", Port: "5432", Database: "smom", User: "u", SSLMode: "disable",
			Password: "db-secret", SSHHost: "192.168.30.31", SSHPort: "22", SSHUser: "solinkuser", SSHPassword: "ssh-secret",
		},
		unlocked: true,
	}
	credMu.Unlock()
	t.Cleanup(func() {
		credMu.Lock()
		credState = credStore{}
		credMu.Unlock()
	})

	ap := model.APIParams{UseSaved: true, Host: "127.0.0.1", Port: "5432", User: "postgres", Database: "smom"}
	FillCreds(&ap)
	if ap.Host != "10.0.0.9" || ap.SSHHost != "192.168.30.31" {
		t.Fatalf("没整份覆盖: host=%q sshHost=%q", ap.Host, ap.SSHHost)
	}
	if ap.Password != "db-secret" || ap.SSHPassword != "ssh-secret" {
		t.Fatal("密码没补上")
	}
	if ap.BusinessNo != "" {
		t.Fatal("业务参数不应被连接配置影响")
	}
}

// 回归用例：密码带尾随空白时，保存前必须被规范化。
// 曾经前端「测试连接」走 trim、「保存」不走 trim，导致测试能连、保存后连不上。
func TestNormalizeConfigTrimsPasswords(t *testing.T) {
	c := connConfig{
		Host: " 10.0.0.9 ", Port: "5432", Database: " smom ",
		User: "postgres", Password: "DbSecret!42  ",
		SSHHost: "192.168.30.31", SSHPort: "22", SSHUser: " solinkuser ",
		SSHPassword: "\tSshSecret!42\n",
	}
	if !normalizeConfig(&c) {
		t.Fatal("应当检测到需要规范化")
	}
	if c.Password != "DbSecret!42" {
		t.Fatalf("数据库密码未清理: %q", c.Password)
	}
	if c.SSHPassword != "SshSecret!42" {
		t.Fatalf("SSH 密码未清理: %q", c.SSHPassword)
	}
	if c.Host != "10.0.0.9" || c.Database != "smom" || c.SSHUser != "solinkuser" {
		t.Fatal("普通字段未清理")
	}
	// 已经干净的配置不应该被反复改写（否则每次启动都会重新落盘）。
	clean := connConfig{Host: "h", Password: "p", SSHPassword: "s"}
	if normalizeConfig(&clean) {
		t.Fatal("干净的配置不应报告改动")
	}
	// 空密码保持为空，不能变成有值。
	empty := connConfig{Host: "h", Password: "", SSHPassword: "  "}
	normalizeConfig(&empty)
	if empty.Password != "" || empty.SSHPassword != "" {
		t.Fatal("空白密码应清成空串")
	}
}

func TestExplicitTargetDoesNotInheritSecrets(t *testing.T) {
	credMu.Lock()
	saved := credState
	credState = credStore{cfg: connConfig{Host: "original", Password: "test-only", SSHPassword: "test-only"}, unlocked: true}
	credMu.Unlock()
	defer func() { credMu.Lock(); credState = saved; credMu.Unlock() }()
	ap := model.APIParams{Host: "other"}
	FillCreds(&ap)
	if ap.Password != "" || ap.SSHPassword != "" {
		t.Fatal("unexpected credentials")
	}
	w := httptest.NewRecorder()
	ServerCheck(w, httptest.NewRequest("POST", "/api/server-check?host=other", nil))
	if w.Code != 400 || strings.Contains(w.Body.String(), "test-only") {
		t.Fatal("probe should reject parameters")
	}
}
