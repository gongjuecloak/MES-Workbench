package creds

// 连接信息的加密存储。
//
// 按需求定的规则：
//  1. 连接信息固定保存在本机，落盘永远是密文；
//  2. 程序运行时不生成任何本机密钥文件（不用 DPAPI），用的是**编进程序的固定密钥**，
//     所以启动即可解开密文用于「连接数据库」；
//  3. 但「查看 / 修改」连接信息必须有主密码，没有主密码就什么都看不到、也改不了。
//
// 两层密钥：
//   - DEK（数据密钥，随机 32 字节）：直接加密配置；
//   - wrapKey：编译期固定常量派生，用来包裹 DEK —— 让程序随时能拿到 DEK 去连库。
// 主密码不参与解密，而是作为「管理门禁」：vault 里存 PBKDF2(master) 的校验值，
// 校验通过才把 admin 置为 true，前端这才允许拿字段、允许保存。
//
// 安全边界（必须在文档里讲清）：固定密钥在程序里，能防「文件被直接打开看到明文」，
// 防不住「拿到 exe 反编译」。这是「读取使用不需要密钥」这个前提的必然代价。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/pbkdf2"
)

const (
	vaultVersion  = 2
	kdfIterations = 200000
	minMasterLen  = 6
)

// vaultFile 是完整路径（默认相对当前目录，启动时由 initDataDir 指向 exe 旁的 _data），
// 定义见 paths.go。

// builtinSeed 是编进程序的固定密钥种子（不落地、不依赖本机环境）。
// 换成别的字符串会让已有的 connection.vault 解不开，等于强制重新配置。
const builtinSeed = "MBC::vault::fixed::7d41c9a2f8b6e0531c4a9d27be6385f0::mes-barcode-cleaner"

// bundledVault 是「出厂配置」：把加密后的连接信息直接编进 exe。
// 这样把 exe 单独发给别人，对方双击就能连库，不需要填任何东西。
// 内容由 固化到exe.bat 从 发布/_data/connection.vault 复制到 internal/creds/vault/internal.vault。
//
// 为什么不直接 embed 单个文件：那份密文配上源码里的 builtinSeed 就能解出数据库密码，
// 一旦被当成源码提交出去就等于泄密。改成 embed 整个 vault 目录，真实文件由
// .gitignore 挡住，仓库里只有 vault/placeholder.txt，clone 下来照样能编译。
//
//go:embed vault
var bundledFS embed.FS

// bundledVaultPath 是目录内真实配置的位置；不存在时 bundledVault 为 nil，
// vaultBytes 会按「未配置」处理。
const bundledVaultPath = "vault/internal.vault"

var bundledVault = func() []byte {
	b, err := bundledFS.ReadFile(bundledVaultPath)
	if err != nil {
		return nil
	}
	return b
}()

// wrapKey 由固定种子派生，长度 32 字节（AES-256）。
func wrapKey() []byte {
	h := sha256.Sum256([]byte(builtinSeed))
	return h[:]
}

// connConfig 是完整连接信息（含明文密码），只在内存与密文中出现。
type connConfig struct {
	Host        string `json:"host"`
	Port        string `json:"port"`
	Database    string `json:"database"`
	User        string `json:"user"`
	Password    string `json:"password"`
	SSLMode     string `json:"sslmode"`
	SSHHost     string `json:"sshHost"`
	SSHPort     string `json:"sshPort"`
	SSHUser     string `json:"sshUser"`
	SSHPassword string `json:"sshPassword"`
	SSHKeyFile  string `json:"sshKeyFile"`
}

func (c connConfig) empty() bool {
	return strings.TrimSpace(c.Host) == "" && strings.TrimSpace(c.SSHHost) == ""
}

type vaultData struct {
	V          int    `json:"v"`
	Salt       string `json:"salt"`       // 主密码校验值的 salt（base64）
	Iter       int    `json:"iter"`       // PBKDF2 迭代次数
	MasterHash string `json:"masterHash"` // PBKDF2(master, salt)，旧版主密码校验值
	KeyHash    string `json:"keyHash"`    // 密钥文件的校验值（base64），没有表示还没绑定密钥文件
	DEKWrap    string `json:"dekWrap"`    // seal(wrapKey, DEK)
	Cfg        string `json:"cfg"`        // seal(DEK, configJSON)
	UpdatedAt  string `json:"updatedAt"`
}

// ---------- 配置来源 ----------

// vaultSource 说明当前用的配置从哪来，仅用于日志与状态展示。
const (
	sourceLocal   = "local"   // exe 旁边 _data/connection.vault（本机改过的）
	sourceBundled = "bundled" // 编进 exe 的出厂配置
)

// vaultBytes 返回当前生效的配置内容。
// 优先级：本机 _data 覆盖 > 编进 exe 的出厂配置。都没有才算未配置。
func vaultBytes() ([]byte, string, error) {
	if raw, err := os.ReadFile(appdata.VaultFile); err == nil {
		return raw, sourceLocal, nil
	}
	// 编进程序的出厂配置：必须是真的能解析的 vault，占位空文件视为没有。
	var probe struct {
		V int `json:"v"`
	}
	if len(bundledVault) > 0 && json.Unmarshal(bundledVault, &probe) == nil && probe.V > 0 {
		return bundledVault, sourceBundled, nil
	}
	return nil, "", os.ErrNotExist
}

var credMu sync.RWMutex

type credStore struct {
	cfg        connConfig
	dek        []byte
	configured bool   // 有可用配置（本机或内置）
	unlocked   bool   // 配置已在内存中可用（= 可以连接）
	admin      bool   // 本次进程内已通过密钥文件/主密码校验（= 可以查看/修改）
	hasKey     bool   // 这份配置是否已绑定密钥文件
	source     string // 配置来源：local / bundled
	updatedAt  string
}

var credState credStore

// ---------- 基础密码学 ----------

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func unb64(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) }

// seal 用 AES-256-GCM 加密，返回 nonce||ciphertext。
func seal(key, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

func open(key, blob []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(blob) < gcm.NonceSize() {
		return nil, errors.New("密文长度异常")
	}
	nonce, ct := blob[:gcm.NonceSize()], blob[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, errors.New("解密失败（密钥不匹配或数据被改动）")
	}
	return plain, nil
}

func deriveKEK(master string, salt []byte, iter int) []byte {
	return pbkdf2.Key([]byte(master), salt, iter, 32, sha256.New)
}

func randBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	return b, err
}

// masterHashOf 生成主密码的校验值（只用于比对，不能反推密码）。
func masterHashOf(master string, salt []byte, iter int) []byte {
	return deriveKEK(master, salt, iter)
}

// ---------- 文件读写 ----------

func loadVault() (vaultData, error) {
	var v vaultData
	raw, _, err := vaultBytes()
	if err != nil {
		return v, err
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, fmt.Errorf("配置文件损坏: %w", err)
	}
	if v.V != vaultVersion {
		return v, fmt.Errorf("配置文件版本 %d 不是当前格式（当前 %d），请重新填写并保存连接信息", v.V, vaultVersion)
	}
	return v, nil
}

// saveVaultWith 保存连接信息。masterToSet 为空表示沿用旧主密码（仅修改场景）；
// keyHashToSet 为空表示沿用旧密钥文件校验值（没有就不绑定）。
func saveVaultWith(cfg connConfig, masterToSet, keyHashToSet string) error {
	var (
		dek  []byte
		salt []byte
		hash []byte
		iter = kdfIterations
	)

	old, oldErr := loadVault()
	hasOld := oldErr == nil

	// 能复用就复用 DEK，避免每次保存都换密钥。
	if hasOld {
		if wrap, err := unb64(old.DEKWrap); err == nil {
			if d, err := open(wrapKey(), wrap); err == nil && len(d) == 32 {
				dek = d
			}
		}
	}
	if len(dek) == 0 {
		d, err := randBytes(32)
		if err != nil {
			return err
		}
		dek = d
	}

	if strings.TrimSpace(masterToSet) != "" {
		s, err := randBytes(16)
		if err != nil {
			return err
		}
		salt = s
		hash = masterHashOf(masterToSet, salt, iter)
	} else if hasOld && old.MasterHash != "" && old.Salt != "" {
		// 沿用旧主密码校验值。
		iter = old.Iter
	} else {
		// 没有主密码也可以：密钥文件才是主凭证，主密码只是旧版本的后备入口。
		iter = kdfIterations
	}

	wrap, err := seal(wrapKey(), dek)
	if err != nil {
		return err
	}
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	cfgEnc, err := seal(dek, cfgJSON)
	if err != nil {
		return err
	}

	v := vaultData{
		V:         vaultVersion,
		DEKWrap:   b64(wrap),
		Cfg:       b64(cfgEnc),
		UpdatedAt: time.Now().Format("2006-01-02 15:04:05"),
	}
	if hash != nil {
		v.Salt = b64(salt)
		v.Iter = iter
		v.MasterHash = b64(hash)
	} else {
		// 沿用旧校验值
		v.Salt = old.Salt
		v.Iter = old.Iter
		v.MasterHash = old.MasterHash
	}
	// 密钥文件校验值：显式传了就换新的，否则沿用旧配置里的。
	if keyHashToSet != "" {
		v.KeyHash = keyHashToSet
	} else if hasOld {
		v.KeyHash = old.KeyHash
	}

	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := appdata.WriteConfig(appdata.VaultFile, raw); err != nil {
		return err
	}

	credMu.Lock()
	credState.cfg = cfg
	credState.dek = dek
	credState.configured = true
	credState.unlocked = true
	credState.admin = true // 刚保存的人显然已经有权限
	credState.hasKey = v.KeyHash != ""
	credState.source = sourceLocal
	credState.updatedAt = v.UpdatedAt
	credMu.Unlock()
	return nil
}

// ---------- 启动加载 ----------

// AutoUnlock 启动时用固定密钥解开 DEK，让「连接可用」。
// 注意：这一步只让程序能连库，不会把配置暴露给前端（admin 仍为 false）。
func AutoUnlock() error {
	if _, _, err := vaultBytes(); err != nil {
		credMu.Lock()
		credState = credStore{}
		credMu.Unlock()
		return nil
	}
	_, src, _ := vaultBytes()
	v, err := loadVault()
	if err != nil {
		credMu.Lock()
		credState = credStore{}
		credMu.Unlock()
		return err
	}
	wrap, err := unb64(v.DEKWrap)
	if err != nil {
		return errors.New("配置文件的密钥段损坏")
	}
	dek, err := open(wrapKey(), wrap)
	if err != nil {
		return errors.New("配置文件与程序的固定密钥不匹配（可能是别的程序或旧格式生成的）")
	}
	cfgEnc, err := unb64(v.Cfg)
	if err != nil {
		return errors.New("配置文件的密文段损坏")
	}
	plain, err := open(dek, cfgEnc)
	if err != nil {
		return errors.New("连接信息解密失败，密文可能已损坏")
	}
	var cfg connConfig
	if err := json.Unmarshal(plain, &cfg); err != nil {
		return err
	}
	credMu.Lock()
	credState.cfg = cfg
	credState.dek = dek
	credState.configured = true
	credState.unlocked = true
	credState.admin = false // 关键：启动后默认没有「查看/修改」权限
	credState.hasKey = v.KeyHash != ""
	credState.source = src
	credState.updatedAt = v.UpdatedAt
	credMu.Unlock()

	// 兼容历史数据：早期保存路径没有对密码做规范化，可能把粘贴进来的尾随空白
	// 一起加密存下，表现为「测试连接能过、保存之后却连不上」。启动时自动修一次。
	if normalizeConfig(&cfg) {
		if err := saveVaultWith(cfg, "", ""); err != nil {
			logx.LogWarn("自动清理连接信息首尾空白后重新保存失败：%v", err)
		} else {
			lockAdmin() // saveVaultWith 会临时放开管理权限，这里立刻收回，保持启动即锁定
			logx.LogInfo("已自动清理连接信息里的首尾空白并重新加密保存")
		}
	}
	return nil
}

// normalizeConfig 去掉各字段首尾空白（密码尤其重要），返回是否发生了改动。
func normalizeConfig(c *connConfig) bool {
	changed := false
	fix := func(p *string) {
		if v := strings.TrimSpace(*p); v != *p {
			*p = v
			changed = true
		}
	}
	fix(&c.Host)
	fix(&c.Port)
	fix(&c.Database)
	fix(&c.User)
	fix(&c.SSLMode)
	fix(&c.SSHHost)
	fix(&c.SSHPort)
	fix(&c.SSHUser)
	fix(&c.SSHKeyFile)
	fix(&c.Password)
	fix(&c.SSHPassword)
	return changed
}

// unlockWithPassword 校验主密码，通过后开放「查看/修改」权限。
// 它不解密任何东西 —— 配置本来就能用固定密钥解开，主密码只是门禁。
func unlockWithPassword(master string) error {
	v, err := loadVault()
	if err != nil {
		return err
	}
	if v.MasterHash == "" || v.Salt == "" {
		return errors.New("配置缺少主密码校验信息，请重新保存连接信息")
	}
	salt, err := unb64(v.Salt)
	if err != nil {
		return errors.New("配置文件的 salt 损坏")
	}
	want, err := unb64(v.MasterHash)
	if err != nil {
		return errors.New("配置文件的校验段损坏")
	}
	got := masterHashOf(master, salt, v.Iter)
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return errors.New("主密码不正确")
	}
	credMu.Lock()
	credState.admin = true
	credMu.Unlock()
	return nil
}

// ---------- 密钥文件（查看/修改的唯一凭证） ----------

// keyFilePrefix 是密钥文件的固定首行，方便用户一眼看出这是什么文件。
const keyFilePrefix = "MES-BARCODE-CLEANER-KEY-1"

// normalizeKeyContent 统一密钥文件内容：去掉 BOM、把 CRLF 折成 LF、去掉首尾空白。
// 这样用户用记事本另存、或复制粘贴过，都不会影响校验。
func normalizeKeyContent(s string) string {
	s = strings.TrimPrefix(s, "\ufeff")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

// keyGateHash 计算密钥文件的校验值（base64）。加固定前缀做域分离。
func keyGateHash(content string) string {
	h := sha256.Sum256([]byte("MBC::admin-gate::" + normalizeKeyContent(content)))
	return b64(h[:])
}

// unlockWithKey 用密钥文件内容换取「查看/修改」权限。
func unlockWithKey(content string) error {
	v, err := loadVault()
	if err != nil {
		return err
	}
	if v.KeyHash == "" {
		return errors.New("这份配置还没绑定密钥文件：请先用主密码解锁，然后生成一个密钥文件")
	}
	want, err := unb64(v.KeyHash)
	if err != nil {
		return errors.New("配置里的密钥校验段损坏")
	}
	got, err := unb64(keyGateHash(content))
	if err != nil {
		return errors.New("密钥校验计算失败")
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return errors.New("密钥文件不正确")
	}
	credMu.Lock()
	credState.admin = true
	credMu.Unlock()
	return nil
}

// generateAccessKey 生成一个新的密钥文件（内容直接返回给用户保存），
// 并把它的校验值写进配置。密钥原文不落盘、不存库，丢了只能重新生成。
func generateAccessKey() (string, error) {
	cfg, ok := storedCreds()
	if !ok {
		return "", errors.New("还没有可用的连接信息")
	}
	raw, err := randBytes(32)
	if err != nil {
		return "", err
	}
	content := keyFilePrefix + "\n" + b64(raw) + "\n"
	if err := saveVaultWith(cfg, "", keyGateHash(content)); err != nil {
		return "", err
	}
	logx.LogInfo("已生成新的密钥文件校验值并写回配置（密钥原文不保存）")
	return content, nil
}

// lockAdmin 收回「查看/修改」权限（进程内有效）。
func lockAdmin() {
	credMu.Lock()
	credState.admin = false
	credMu.Unlock()
}

// ---------- 对外读取 ----------

// storedCreds 返回当前可用的连接信息（含明文密码）。第二返回值为 false 表示还没加载。
func storedCreds() (connConfig, bool) {
	credMu.RLock()
	defer credMu.RUnlock()
	if !credState.unlocked {
		return connConfig{}, false
	}
	return credState.cfg, true
}

// FillCreds 在请求未带连接细节时补上已保存的内容，使浏览器端完全不需要持有明文。
//   - useSaved=true（前端锁定态）：整份连接信息以保存值为准，只保留业务参数；
//   - 否则只补密码，不覆盖用户手填的地址。
func FillCreds(ap *model.APIParams) {
	cfg, ok := storedCreds()
	if !ok {
		return
	}
	if ap.UseSaved || (strings.TrimSpace(ap.Host) == "" && strings.TrimSpace(ap.SSHHost) == "") {
		ap.DSN = ""
		ap.Host, ap.Port, ap.Database, ap.User, ap.SSLMode = cfg.Host, cfg.Port, cfg.Database, cfg.User, cfg.SSLMode
		ap.SSHHost, ap.SSHPort, ap.SSHUser, ap.SSHKeyFile = cfg.SSHHost, cfg.SSHPort, cfg.SSHUser, cfg.SSHKeyFile
	}
	if ap.Password == "" {
		ap.Password = cfg.Password
	}
	if ap.SSHPassword == "" {
		ap.SSHPassword = cfg.SSHPassword
	}
}

// maskSecret 把密钥类内容替换成固定掩码，用于任何日志输出。
func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	return "***(已隐藏 " + fmt.Sprintf("%d", len(s)) + " 位)"
}

// redactConfig 用于日志：密码一律打码。
func redactConfig(c connConfig) string {
	return fmt.Sprintf("host=%s port=%s db=%s user=%s password=%s | ssh=%s:%s user=%s password=%s",
		c.Host, c.Port, c.Database, c.User, maskSecret(c.Password),
		c.SSHHost, c.SSHPort, c.SSHUser, maskSecret(c.SSHPassword))
}

// VaultStatus 供 UI 展示。刻意不含任何连接字段。
func VaultStatus() map[string]any {
	credMu.RLock()
	defer credMu.RUnlock()
	return map[string]any{
		"configured": credState.configured,
		"unlocked":   credState.unlocked,
		"admin":      credState.admin,
		"hasKey":     credState.hasKey,
		"source":     credState.source,
		"updatedAt":  credState.updatedAt,
		"vaultPath":  absPath(appdata.VaultFile),
	}
}

func absPath(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}
