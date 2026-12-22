package creds

// 连接信息的 HTTP 接口。
//
// 规则（按需求）：
//   - 没输主密码 = 没管理权限：连「主机地址」都不下发，只能拿这份配置去连库；
//   - 输对主密码 = 临时开放查看/修改；
//   - 程序重启后管理权限自动收回，必须重新输。

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"strings"
)

// connPublic 是能安全回给浏览器的字段：非密码项照实返回，密码只回「有没有」。
// 只在 admin=true 时才会被下发。
type connPublic struct {
	Host           string `json:"host"`
	Port           string `json:"port"`
	Database       string `json:"database"`
	User           string `json:"user"`
	SSLMode        string `json:"sslmode"`
	SSHHost        string `json:"sshHost"`
	SSHPort        string `json:"sshPort"`
	SSHUser        string `json:"sshUser"`
	SSHKeyFile     string `json:"sshKeyFile"`
	HasDbPassword  bool   `json:"hasDbPassword"`
	HasSshPassword bool   `json:"hasSshPassword"`
}

func publicOf(c connConfig) connPublic {
	return connPublic{
		Host: c.Host, Port: c.Port, Database: c.Database, User: c.User, SSLMode: c.SSLMode,
		SSHHost: c.SSHHost, SSHPort: c.SSHPort, SSHUser: c.SSHUser, SSHKeyFile: c.SSHKeyFile,
		HasDbPassword:  c.Password != "",
		HasSshPassword: c.SSHPassword != "",
	}
}

// HandleConnGet 只回状态。没有管理权限时，一个连接字段都不给。
func HandleConnGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 GET"})
		return
	}
	st := VaultStatus()
	resp := map[string]any{
		"status":   st,
		"unlocked": st["unlocked"],
		"admin":    st["admin"],
	}
	if st["admin"] == true {
		if cfg, ok := storedCreds(); ok {
			resp["config"] = publicOf(cfg)
		}
	}
	util.WriteJSON(w, 200, resp)
}

// HandleConnUnlock 校验主密码；成功后把可公开字段回给前端解锁表单。
func HandleConnUnlock(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		MasterPassword string `json:"masterPassword"`
		KeyContent     string `json:"keyContent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	// 首选密钥文件；没给才退回旧的主密码校验。
	var unlockErr error
	if strings.TrimSpace(req.KeyContent) != "" {
		unlockErr = unlockWithKey(req.KeyContent)
	} else {
		unlockErr = unlockWithPassword(req.MasterPassword)
	}
	if unlockErr != nil {
		logx.LogWarn("连接信息解锁失败：%v", unlockErr)
		util.WriteJSON(w, 400, map[string]string{"error": unlockErr.Error()})
		return
	}
	cfg, _ := storedCreds()
	logx.LogInfo("连接信息已解锁（主密码校验通过）：%s", redactConfig(cfg))
	util.WriteJSON(w, 200, map[string]any{"ok": true, "config": publicOf(cfg)})
}

// HandleConnLock 主动收回管理权限（前端点「锁定」）。
func HandleConnLock(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	lockAdmin()
	logx.LogInfo("连接信息已重新锁定（管理权限收回）")
	util.WriteJSON(w, 200, map[string]any{"ok": true, "status": VaultStatus()})
}

// HandleConnProbe 用「磁盘上已保存的配置」真去连一次库，验证存进去的东西确实可用。
// 不需要管理权限：它不回任何连接字段，锁定态下也能用来确认「保存的密码对不对」。
func HandleConnProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	cfg, ok := storedCreds()
	if !ok {
		util.WriteJSON(w, 400, map[string]string{"error": "还没有保存连接信息"})
		return
	}
	ap := model.APIParams{
		Host: cfg.Host, Port: cfg.Port, Database: cfg.Database, User: cfg.User,
		Password: cfg.Password, SSLMode: cfg.SSLMode,
		SSHHost: cfg.SSHHost, SSHPort: cfg.SSHPort, SSHUser: cfg.SSHUser,
		SSHPassword: cfg.SSHPassword, SSHKeyFile: cfg.SSHKeyFile,
	}
	logx.LogInfo("用已保存的配置做连接自检: %s", logx.ConnSummary(ap))
	conn, _, _, cleanup, err := dbx.DialAndConnect(ap)
	if err != nil {
		logx.LogWarn("已保存配置的连接自检失败")
		util.WriteJSON(w, 500, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err)})
		return
	}
	defer cleanup()
	var version string
	if err := conn.QueryRow(context.Background(), "SELECT version()").Scan(&version); err != nil {
		logx.LogWarn("已保存配置能连上，但查询版本失败")
		util.WriteJSON(w, 500, map[string]string{"error": "连接已建立但查询版本失败：" + dbx.FriendlyErr(err)})
		return
	}
	logx.LogInfo("已保存配置的连接自检成功: %s", version)
	util.WriteJSON(w, 200, map[string]string{"ok": "连接成功", "version": version})
}

// HandleConnKeyGen 生成一份新的密钥文件。需要先解锁（否则谁都能换钥匙）。
// 密钥明文只在这次响应里出现一次，服务端只保存它的校验值。
func HandleConnKeyGen(w http.ResponseWriter, r *http.Request) {
	if sharedMode() {
		util.WriteJSON(w, 403, map[string]string{"error": "共享模式不支持此操作"})
		return
	}
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	if VaultStatus()["admin"] != true {
		util.WriteJSON(w, 403, map[string]string{"error": "生成密钥文件前需要先解锁"})
		return
	}
	content, err := generateAccessKey()
	if err != nil {
		logx.LogError("生成密钥文件失败：%v", err)
		util.WriteJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	logx.LogInfo("已生成新的密钥文件（明文仅返回给本次请求，服务端不留存）")
	util.WriteJSON(w, 200, map[string]any{
		"ok":       true,
		"fileName": "MES连接密钥.key",
		"content":  content,
	})
}

// HandleConnSave 保存连接信息（加密落盘）。首次要设主密码；之后必须已解锁。
func HandleConnSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		MasterPassword    string     `json:"masterPassword"`
		KeyContent        string     `json:"keyContent"`
		NewMasterPassword string     `json:"newMasterPassword"`
		Config            connConfig `json:"config"`
		KeepDbPassword    bool       `json:"keepDbPassword"`
		KeepSshPassword   bool       `json:"keepSshPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	cfg := req.Config
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.SSHHost = strings.TrimSpace(cfg.SSHHost)
	// 密码也要规范化：测试连接走的是前端 trim 过的值，保存若原样落盘，
	// 一旦输入框里带了粘贴进来的尾部空白/换行，就会出现「测试能连、保存后连不上」。
	cfg.Password = strings.TrimSpace(cfg.Password)
	cfg.SSHPassword = strings.TrimSpace(cfg.SSHPassword)
	if cfg.empty() {
		util.WriteJSON(w, 400, map[string]string{"error": "主机地址不能为空"})
		return
	}
	if cfg.Port == "" {
		cfg.Port = "5432"
	}
	if cfg.SSLMode == "" {
		cfg.SSLMode = "disable"
	}
	if cfg.SSHPort == "" {
		cfg.SSHPort = "22"
	}

	st := VaultStatus()
	configured := st["configured"] == true
	admin := st["admin"] == true
	master := req.MasterPassword

	// 新主密码只允许在「已有管理权限」或「首次设置」时指定。
	setMaster := ""
	if configured {
		if !admin {
			// 没解锁却想改：用密钥文件或主密码就地校验。
			var unlockErr error
			switch {
			case strings.TrimSpace(req.KeyContent) != "":
				unlockErr = unlockWithKey(req.KeyContent)
			case master != "":
				unlockErr = unlockWithPassword(master)
			default:
				util.WriteJSON(w, 400, map[string]string{"error": "修改已保存的连接信息需要密钥文件（或主密码）"})
				return
			}
			if unlockErr != nil {
				logx.LogWarn("保存被拒绝：%v", unlockErr)
				util.WriteJSON(w, 400, map[string]string{"error": unlockErr.Error()})
				return
			}
			admin = true
		}
		// 密码框留空表示「不改」，沿用旧密码（前端从不下发明文，所以只能这样判断）。
		if old, ok := storedCreds(); ok {
			if req.KeepDbPassword || cfg.Password == "" {
				cfg.Password = old.Password
			}
			if req.KeepSshPassword || cfg.SSHPassword == "" {
				cfg.SSHPassword = old.SSHPassword
			}
		}
		if req.NewMasterPassword != "" {
			if len(req.NewMasterPassword) < minMasterLen {
				util.WriteJSON(w, 400, map[string]string{"error": "新主密码至少 6 位"})
				return
			}
			setMaster = req.NewMasterPassword
		}
	} else {
		// 首次保存不再强制设主密码：随保存会生成密钥文件，它才是查看/修改的凭证。
		// 若客户端仍主动传了主密码，就一并记下来当旧版后备。
		if master != "" && len(master) < minMasterLen {
			util.WriteJSON(w, 400, map[string]string{"error": "主密码至少 6 位（也可以不设）"})
			return
		}
		setMaster = master
	}

	// 首次保存时顺手生成一份密钥文件：否则以后连「改配置」的凭证都不存在。
	newKeyContent := ""
	if !configured {
		raw, err := randBytes(32)
		if err != nil {
			util.WriteJSON(w, 500, map[string]string{"error": "生成密钥失败: " + err.Error()})
			return
		}
		newKeyContent = keyFilePrefix + "\n" + b64(raw) + "\n"
	}
	keyHash := ""
	if newKeyContent != "" {
		keyHash = keyGateHash(newKeyContent)
	}

	var err error
	if sharedMode() {
		if setMaster != "" {
			util.WriteJSON(w, 400, map[string]string{"error": "共享模式仅使用管理密钥"})
			return
		}
		err = writeShared(cfg, newKeyContent)
	} else {
		err = saveVaultWith(cfg, setMaster, keyHash)
	}
	if err != nil {
		logx.LogError("保存连接信息失败：%v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "加密保存失败: " + err.Error()})
		return
	}
	logx.LogInfo("连接信息已加密保存：%s", redactConfig(cfg))
	resp := map[string]any{
		"ok":      true,
		"status":  VaultStatus(),
		"changed": setMaster != "",
	}
	if newKeyContent != "" {
		// 明文只在这一刻返回，服务端只留校验值。
		resp["keyContent"] = newKeyContent
		resp["keyFileName"] = "MES连接密钥.key"
		logx.LogInfo("已随首次保存生成密钥文件（明文仅返回给本次请求，服务端不留存）")
	}
	util.WriteJSON(w, 200, resp)
}

// HandleConnReset 清空已保存的连接信息。必须有管理权限，避免随手抹掉配置。
func HandleConnReset(w http.ResponseWriter, r *http.Request) {
	if sharedMode() {
		util.WriteJSON(w, 403, map[string]string{"error": "共享模式不支持此操作"})
		return
	}
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		MasterPassword string `json:"masterPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	if VaultStatus()["admin"] != true {
		if err := unlockWithPassword(req.MasterPassword); err != nil {
			logx.LogWarn("重置被拒绝：%v", err)
			util.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := os.Remove(appdata.VaultFile); err != nil && !os.IsNotExist(err) {
		util.WriteJSON(w, 500, map[string]string{"error": "删除 " + appdata.VaultFile + " 失败: " + err.Error()})
		return
	}
	credMu.Lock()
	credState = credStore{}
	credMu.Unlock()
	logx.LogWarn("连接信息已按用户要求清空（%s 已删除）", appdata.VaultFile)
	util.WriteJSON(w, 200, map[string]any{"ok": true, "status": VaultStatus()})
}
