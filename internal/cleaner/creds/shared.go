package creds

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/deployment"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/cleaner/appdata"
)

// Shared clients are trusted to use the DB credentials. The separate admin
// signing seed is supplied only during initial setup or explicit unlock.
type sharedPayload struct {
	Version int
	Config  connConfig
	Updated string
}
type sharedFile struct {
	Ciphertext []byte
	Signature  []byte
}

var sharedState struct {
	sync.Mutex
	digest  [32]byte
	admin   ed25519.PrivateKey
	problem string
}

func sharedMode() bool   { return appdata.RuntimeDir() != appdata.DirData }
func sharedPath() string { return appdata.ConfigPath("connection-shared-v1.vault") }
func adminPath() string  { return appdata.ConfigPath("connection-admin.pub") }
func adminSigner(text string) (ed25519.PrivateKey, error) {
	parts := strings.Split(normalizeKeyContent(text), "\n")
	if len(parts) != 2 || parts[0] != keyFilePrefix {
		return nil, errors.New("请选择共享配置对应的管理 .key")
	}
	seed, e := unb64(parts[1])
	if e != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("密钥文件格式错误")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func readShared(path, pubPath string) (sharedPayload, [32]byte, error) {
	var data sharedPayload
	var zero [32]byte
	raw, e := os.ReadFile(path)
	if e != nil {
		return data, zero, e
	}
	pub, e := os.ReadFile(pubPath)
	if e != nil || len(pub) != ed25519.PublicKeySize {
		return data, zero, errors.New("共享管理公钥缺失或损坏")
	}
	var file sharedFile
	if len(raw) > 256<<10 || json.Unmarshal(raw, &file) != nil || !ed25519.Verify(pub, file.Ciphertext, file.Signature) {
		return data, zero, errors.New("共享连接配置签名不通过")
	}
	decoded, e := open(deployment.Material, file.Ciphertext)
	if e != nil || json.Unmarshal(decoded, &data) != nil || data.Version != 1 || data.Config.Host == "" {
		return data, zero, errors.New("共享配置不完整或与当前发布包不匹配")
	}
	return data, sha256.Sum256(raw), nil
}

func installShared(data sharedPayload, sum [32]byte, admin ed25519.PrivateKey) {
	sharedState.digest = sum
	sharedState.admin = admin
	sharedState.problem = ""
	credMu.Lock()
	credState = credStore{configured: true, unlocked: true, admin: len(admin) > 0, source: "shared", hasKey: true, updatedAt: data.Updated, cfg: data.Config}
	credMu.Unlock()
}

func reloadShared() error {
	sharedState.Lock()
	defer sharedState.Unlock()
	return refreshLocked()
}
func refreshLocked() error {
	data, sum, e := readShared(sharedPath(), adminPath())
	if e != nil {
		sharedState.digest = [32]byte{}
		sharedState.admin = nil
		credMu.Lock()
		credState = credStore{}
		credMu.Unlock()
		if os.IsNotExist(e) {
			if _, err := os.Stat(adminPath()); os.IsNotExist(err) {
				sharedState.problem = ""
				return nil
			}
		}
		sharedState.problem = "共享配置读取或签名校验失败，已暂停连接，请管理员检查配置目录和发布版本"
		return errors.New(sharedState.problem)
	}
	if sum != sharedState.digest {
		installShared(data, sum, nil)
	}
	return nil
}

func unlockShared(content string) error {
	signer, e := adminSigner(content)
	if e != nil {
		return e
	}
	sharedState.Lock()
	defer sharedState.Unlock()
	if e = refreshLocked(); e != nil {
		return e
	}
	pub, e := os.ReadFile(adminPath())
	if e != nil || subtle.ConstantTimeCompare(signer.Public().(ed25519.PublicKey), pub) != 1 {
		return errors.New("管理密钥不匹配")
	}
	sharedState.admin = signer
	credMu.Lock()
	credState.admin = true
	credMu.Unlock()
	return nil
}

func writeShared(cfg connConfig, newKey string) error {
	sharedState.Lock()
	defer sharedState.Unlock()
	if cfg.Host == "" || cfg.Password == "" || cfg.User == "" || cfg.Database == "" {
		return errors.New("请填写完整数据库连接参数")
	}
	if cfg.SSHKeyFile != "" {
		return errors.New("共享模式请使用 SSH 密码，不要填写本机私钥路径")
	}
	if cfg.SSHHost != "" && (cfg.SSHUser == "" || cfg.SSHPassword == "") {
		return errors.New("请填写 SSH 用户名和密码")
	}
	if len(deployment.Material) != 32 {
		return errors.New("未配置共享版构建材料，请使用正式发布包")
	}
	signer := sharedState.admin
	initial := newKey != ""
	if initial {
		var e error
		signer, e = adminSigner(newKey)
		if e != nil {
			return e
		}
	} else {
		if e := refreshLocked(); e != nil {
			return e
		}
		signer = sharedState.admin
		if len(signer) == 0 {
			return errors.New("配置已更新或已锁定，请重新解锁")
		}
	}
	data := sharedPayload{1, cfg, time.Now().Format("2006-01-02 15:04:05")}
	raw, e := json.Marshal(data)
	if e != nil {
		return e
	}
	sealed, e := seal(deployment.Material, raw)
	if e != nil {
		return e
	}
	body, e := json.Marshal(sharedFile{sealed, ed25519.Sign(signer, sealed)})
	if e != nil {
		return e
	}
	if initial {
		if _, e := os.Stat(sharedPath()); !os.IsNotExist(e) {
			return errors.New("已存在共享配置或目录不可读，请刷新")
		}
		if e := os.MkdirAll(filepath.Dir(adminPath()), 0700); e != nil {
			return errors.New("无共享配置目录写入权限")
		}
		f, e := os.OpenFile(adminPath(), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if e != nil {
			return errors.New("管理公钥已存在或没有首次配置权限")
		}
		_, e = f.Write(signer.Public().(ed25519.PublicKey))
		closeErr := f.Close()
		if e != nil || closeErr != nil {
			os.Remove(adminPath())
			return errors.New("管理公钥保存失败")
		}
	}
	if e := appdata.WriteConfig(sharedPath(), body); e != nil {
		if initial {
			os.Remove(adminPath())
		}
		return errors.New("无法保存共享连接，请检查目录写入权限")
	}
	installShared(data, sha256.Sum256(body), nil)
	return nil
}

func StartRefresh() {
	if !sharedMode() {
		return
	}
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			_ = reloadShared()
		}
	}()
}
