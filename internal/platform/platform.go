package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/appconfig"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/buildinfo"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"strings"
	"time"
)

const HTTPTimeout = 30 * time.Second

// NewHTTPClient 返回全工作台共用的 SMOM 客户端。
// 默认 Transport 的 MaxIdleConnsPerHost 只有 2，IPQC 批量加载/提交并发时
// 会反复建连并排队；这里放宽空闲连接数，让并发请求直接复用连接。
func NewHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 64
	transport.MaxIdleConnsPerHost = 32
	transport.MaxConnsPerHost = 64
	transport.IdleConnTimeout = 90 * time.Second
	transport.ExpectContinueTimeout = time.Second
	return &http.Client{Timeout: HTTPTimeout, Transport: transport}
}

// moldingDefaults 从 appconfig 的内置默认值取，允许 _data/config/config.json 覆盖，
// 但不读取用户保存的 molding.json（那份由 normalizeMoldingConfig 逐字段兜底）。
func moldingDefaults() appconfig.MoldingDefaults { return appconfig.Default().Molding }

// MoldingConfig 的 Mode 决定资源解析的真相源：
//   - mes-first（默认）：对齐 OneClickMolding.cs，以 MES 官方 scan-code 为唯一判定，
//     本地库只用于条码展示与审计，不拦截；员工、工位、设备使用后台固定值。
//   - local-first：保留旧行为，本地库先判任务/模具/设备/员工，再问 MES。
type MoldingConfig struct {
	TargetProcess  string `json:"targetProcess"`
	Mode           string `json:"mode"`
	EmpID          int64  `json:"empId"`
	WorkstationID  int64  `json:"workstationId"`
	EquipmentCode  string `json:"equipmentCode"`
	GenericMold    string `json:"genericMold"`
	FormingProcess string `json:"formingProcess"`
}

func Register(mux *http.ServeMux) {
	mux.HandleFunc("/api/platform/version", handleVersion)
	mux.HandleFunc("/api/platform/config", handleConfig)
	mux.HandleFunc("/api/platform/molding", handleMoldingConfig)
	mux.HandleFunc("/api/platform/log", logx.HandleLog)
	mux.HandleFunc("/api/platform/connection", creds.HandleConnGet)
	mux.HandleFunc("/api/platform/connection/save", creds.HandleConnSave)
	mux.HandleFunc("/api/platform/connection/unlock", creds.HandleConnUnlock)
	mux.HandleFunc("/api/platform/connection/reset", creds.HandleConnReset)
	mux.HandleFunc("/api/platform/connection/lock", creds.HandleConnLock)
	mux.HandleFunc("/api/platform/connection/test", handleTest)
	mux.HandleFunc("/api/platform/connection/probe", creds.HandleConnProbe)
	mux.HandleFunc("/api/platform/connection/keygen", creds.HandleConnKeyGen)
}

func moldingConfigPath() string { return appdata.ConfigPath("molding.json") }

func normalizeMoldingConfig(config MoldingConfig) MoldingConfig {
	defaults := moldingDefaults()
	config.TargetProcess = strings.TrimSpace(config.TargetProcess)
	if config.TargetProcess == "" {
		config.TargetProcess = defaults.TargetProcess
	}
	config.Mode = strings.TrimSpace(config.Mode)
	if config.Mode != "local-first" {
		config.Mode = "mes-first"
	}
	if config.EmpID <= 0 {
		config.EmpID = defaults.EmpID
	}
	if config.WorkstationID <= 0 {
		config.WorkstationID = defaults.WorkstationID
	}
	config.EquipmentCode = strings.TrimSpace(config.EquipmentCode)
	if config.EquipmentCode == "" {
		config.EquipmentCode = defaults.EquipmentCode
	}
	config.GenericMold = strings.TrimSpace(config.GenericMold)
	if config.GenericMold == "" {
		config.GenericMold = defaults.GenericMold
	}
	config.FormingProcess = strings.TrimSpace(config.FormingProcess)
	if config.FormingProcess == "" {
		config.FormingProcess = defaults.FormingProcess
	}
	return config
}

func validateMoldingConfig(config MoldingConfig) error {
	config = normalizeMoldingConfig(config)
	if len([]rune(config.TargetProcess)) > 100 || strings.IndexFunc(config.TargetProcess, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return errors.New("目标工序名称必须为 1 至 100 个有效字符")
	}
	if config.Mode != "mes-first" && config.Mode != "local-first" {
		return errors.New("成型模式只能是 mes-first 或 local-first")
	}
	if config.EmpID <= 0 || config.WorkstationID <= 0 {
		return errors.New("员工编号和工作站编号必须为正整数")
	}
	for name, value := range map[string]string{"设备编码": config.EquipmentCode, "通用模具编码": config.GenericMold, "成型工序编号": config.FormingProcess} {
		if value == "" || len(value) > 64 || strings.IndexFunc(value, func(r rune) bool { return r < 33 || r == 127 }) >= 0 {
			return errors.New(name + "必须为 1 至 64 个有效字符")
		}
	}
	return nil
}

func loadMoldingConfig() MoldingConfig {
	data, err := os.ReadFile(appdata.ExistingConfigPath("molding.json"))
	if err != nil {
		return normalizeMoldingConfig(MoldingConfig{})
	}
	var config MoldingConfig
	if json.Unmarshal(data, &config) != nil || validateMoldingConfig(config) != nil {
		return normalizeMoldingConfig(MoldingConfig{})
	}
	return normalizeMoldingConfig(config)
}

// MoldingConfigSnapshot 返回补全默认值后的成型配置快照。
func MoldingConfigSnapshot() MoldingConfig { return loadMoldingConfig() }

func MoldingTargetProcess() string { return loadMoldingConfig().TargetProcess }

func handleMoldingConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		util.WriteJSON(w, http.StatusOK, loadMoldingConfig())
		return
	}
	if r.Method != http.MethodPost {
		util.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 GET 或 POST"})
		return
	}
	var config MoldingConfig
	if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
		util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "参数解析失败"})
		return
	}
	config = normalizeMoldingConfig(config)
	if err := validateMoldingConfig(config); err != nil {
		util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	data, _ := json.MarshalIndent(config, "", "  ")
	if err := os.MkdirAll(filepath.Dir(moldingConfigPath()), 0o755); err != nil {
		util.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法创建配置目录"})
		return
	}
	if err := saveMoldingConfig(data); err != nil {
		util.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存成型校验配置失败"})
		return
	}
	logx.LogInfo("成型校验配置已保存：目标工序=%s 模式=%s 员工=%d 工位=%d 设备=%s 通用模具=%s 工序=%s",
		config.TargetProcess, config.Mode, config.EmpID, config.WorkstationID, config.EquipmentCode, config.GenericMold, config.FormingProcess)
	util.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "config": config})
}

func saveMoldingConfig(data []byte) error {
	path := moldingConfigPath()
	f, err := os.CreateTemp(filepath.Dir(path), ".molding-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func handleVersion(w http.ResponseWriter, _ *http.Request) {
	util.WriteJSON(w, http.StatusOK, map[string]string{
		"version": buildinfo.VersionLabel(), "detail": buildinfo.VersionDetail(),
		"buildTime": buildinfo.BuildTime, "rev": buildinfo.BuildRev,
	})
}

func handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		util.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 GET"})
		return
	}
	cfg := appconfig.Load()
	targets := appconfig.Targets()
	targetList := make([]map[string]any, 0, len(targets))
	for _, t := range targets {
		targetList = append(targetList, map[string]any{
			"baseUrl":           t.BaseURL,
			"allowPasswordAuth": t.AllowPasswordAuth,
		})
	}
	util.WriteJSON(w, http.StatusOK, map[string]any{
		"version": buildinfo.VersionLabel(), "versionDetail": buildinfo.VersionDetail(),
		"buildTime": buildinfo.BuildTime, "rev": buildinfo.BuildRev,
		"deleteLimit": barcode.DeleteLimit(), "planTTL": int(barcode.PlanTTL().Seconds()),
		"statementTimeout": dbx.StatementTimeoutMs(), "httpTimeout": int(HTTPTimeout.Seconds()),
		"logRetentionDays": logx.RetentionDays, "backupDir": appdata.DirBackups,
		"logDir": appdata.DirLogs, "logPath": logx.LogPath,
		"operator": util.OperatorName(), "vault": creds.VaultStatus(),
		// 前端不再硬编码地址：登录下拉框、旧系统地址、成型默认值都从这里取。
		"smomTargets":        targetList,
		"defaultSmomBaseUrl": cfg.SMOMBaseURL,
		"legacyFlowUrl":      cfg.LegacyFlow.URL,
		"legacyTransfer":     cfg.LegacyTransfer,
		"moldingDefaults":    cfg.Molding,
		"listenPort":         cfg.ListenPort,
		"configWarnings":     appconfig.Warnings(),
	})
}

func handleTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	var params model.APIParams
	if err := json.NewDecoder(r.Body).Decode(&params); err != nil {
		util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	creds.FillCreds(&params)
	if params.Host == "" && params.SSHHost == "" {
		util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "未提供数据库主机（Host），也没有已保存的连接信息"})
		return
	}
	logx.LogInfo("测试连接请求: %s", logx.ConnSummary(params))
	conn, _, _, cleanup, err := dbx.DialAndConnect(params)
	if err != nil {
		logx.LogError("测试连接失败: %s | 原因: %v", logx.ConnSummary(params), err)
		util.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err)})
		return
	}
	defer cleanup()
	var version string
	if err := conn.QueryRow(context.Background(), "SELECT version()").Scan(&version); err != nil {
		logx.LogError("测试连接已建立但查询版本失败: %v", err)
		util.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "连接已建立但查询版本失败：" + dbx.FriendlyErr(err)})
		return
	}
	logx.LogInfo("测试连接成功: %s | %s", logx.ConnSummary(params), version)
	util.WriteJSON(w, http.StatusOK, map[string]string{"ok": "连接成功", "version": version})
}
