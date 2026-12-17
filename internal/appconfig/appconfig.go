// Package appconfig 集中管理那些原先散落在各模块里的常量：
// 监听端口、SMOM 目标地址白名单、旧系统地址、成型默认值、日志保留天数等。
//
// 设计约束：配置文件只能调整「默认值」，不能扩大安全边界。
// SMOM 地址白名单是编译期常量，配置文件填了白名单以外的地址一律被忽略并记录警告，
// 这样即使 _data/config/config.json 被替换，也不会把令牌发到任意地址。
package appconfig

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"smom-helper-workbench/internal/cleaner/appdata"
)

const (
	// AppName 用于单实例探测（/api/health 的 app 字段）与界面标题。
	AppName = "smom-helper-workbench"
	// ListenHost / ListenPort 是本地工作台的监听地址，只绑回环。
	ListenHost = "127.0.0.1"
	ListenPort = 18879
	// FileName 是配置文件在 _data 目录下的名字。
	FileName = "config.json"
)

// SMOMTarget 描述一个允许登录的 SMOM 服务地址。
type SMOMTarget struct {
	BaseURL           string
	AllowPasswordAuth bool // 内网正式环境允许账号密码登录；外网只允许粘贴令牌
}

// smomTargets 是编译期固定的白名单，任何配置都无法扩充。
var smomTargets = []SMOMTarget{
	{BaseURL: "http://192.168.30.31:48080/admin-api", AllowPasswordAuth: true},
	{BaseURL: "http://113.161.167.128:31080/admin-api", AllowPasswordAuth: false},
}

// DefaultSMOMBaseURL 是登录框的默认地址。
const DefaultSMOMBaseURL = "http://192.168.30.31:48080/admin-api"

// MoldingDefaults 对应成型（入模）模块的固定后台参数。
type MoldingDefaults struct {
	TargetProcess  string `json:"targetProcess"`
	EmpID          int64  `json:"empId"`
	WorkstationID  int64  `json:"workstationId"`
	EquipmentCode  string `json:"equipmentCode"`
	GenericMold    string `json:"genericMold"`
	FormingProcess string `json:"formingProcess"`
}

// LegacyTransferDefaults 是旧系统自助拨交的默认连接参数。
type LegacyTransferDefaults struct {
	BaseURL        string `json:"baseUrl"`
	APIPath        string `json:"apiPath"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

// LegacyFlow 是旧系统流程卡查询接口（flowcompare 使用）。
type LegacyFlow struct {
	URL string `json:"url"`
}

// Config 是可被 _data/config/config.json 覆盖的运行参数。
// 字段为零值时用 Default() 补齐。
type Config struct {
	ListenPort       int                    `json:"listenPort"`
	SMOMBaseURL      string                 `json:"smomBaseUrl"`
	LegacyFlow       LegacyFlow             `json:"legacyFlow"`
	LegacyTransfer   LegacyTransferDefaults `json:"legacyTransfer"`
	Molding          MoldingDefaults        `json:"molding"`
	LogRetentionDays int                    `json:"logRetentionDays"`
}

// Default 返回内置默认值，与配置无关。
func Default() Config {
	return Config{
		ListenPort:  ListenPort,
		SMOMBaseURL: DefaultSMOMBaseURL,
		LegacyFlow: LegacyFlow{
			URL: "http://192.168.30.18:8081/Home/SearchSncodeDetail",
		},
		LegacyTransfer: LegacyTransferDefaults{
			BaseURL:        "http://192.168.30.25:5100",
			APIPath:        "/api/legacy-process-transfers",
			TimeoutSeconds: 10,
		},
		Molding: MoldingDefaults{
			TargetProcess:  "入模成型",
			EmpID:          876,
			WorkstationID:  102,
			EquipmentCode:  "8CXXXXXXXX-X",
			GenericMold:    "FCM-XXX-XXX-X",
			FormingProcess: "210",
		},
		LogRetentionDays: 30,
	}
}

var (
	mu         sync.Mutex
	cached     Config
	cachedPath string
	loaded     bool
	warnings   []string
)

// Load 读取 _data/config/config.json，缺失或非法字段回落到默认值。
// 缓存按数据目录区分：appdata.InitDataDir 改变目录后会自动重新解析，
// 避免测试或换目录时读到上一个位置的配置。
func Load() Config {
	mu.Lock()
	defer mu.Unlock()
	path := appdata.ExistingConfigPath(FileName)
	if !loaded || cachedPath != path {
		cached, warnings = parse(path)
		cachedPath = path
		loaded = true
	}
	return cached
}

// Reload 供测试与「设置」页保存后重新加载使用。
func Reload() Config {
	mu.Lock()
	loaded = false
	mu.Unlock()
	return Load()
}

// Warnings 返回解析期被忽略的非法配置项，供日志输出。
func Warnings() []string {
	Load()
	return warnings
}

// Target 在编译期白名单里查找地址，返回是否允许以及该地址的登录策略。
func Target(baseURL string) (SMOMTarget, bool) {
	normalized := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	for _, t := range smomTargets {
		if t.BaseURL == normalized {
			return t, true
		}
	}
	return SMOMTarget{}, false
}

// Targets 返回白名单副本，供界面下拉框使用。
func Targets() []SMOMTarget {
	out := make([]SMOMTarget, len(smomTargets))
	copy(out, smomTargets)
	return out
}

// ListenAddr 返回 127.0.0.1:端口。
func ListenAddr() string {
	return net.JoinHostPort(ListenHost, strconv.Itoa(Load().ListenPort))
}

// PageURL 返回浏览器打开工作台用的地址。
func PageURL() string {
	return "http://" + ListenAddr()
}

func parse(path string) (Config, []string) {
	cfg := Default()
	var warn []string
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, nil // 没有配置文件是正常情况，静默用默认值
	}
	var file Config
	if err := json.Unmarshal(data, &file); err != nil {
		return cfg, []string{"配置文件不是有效 JSON，已使用内置默认值：" + err.Error()}
	}

	if file.ListenPort != 0 {
		if file.ListenPort >= 1024 && file.ListenPort <= 65535 {
			cfg.ListenPort = file.ListenPort
		} else {
			warn = append(warn, "listenPort 不在 1024-65535 之间，已忽略")
		}
	}

	if file.SMOMBaseURL != "" {
		if _, ok := Target(file.SMOMBaseURL); ok {
			cfg.SMOMBaseURL = strings.TrimRight(strings.TrimSpace(file.SMOMBaseURL), "/")
		} else {
			warn = append(warn, "smomBaseUrl 不在允许的服务地址白名单内，已忽略")
		}
	}

	if file.LegacyFlow.URL != "" {
		if err := validatePrivateURL(file.LegacyFlow.URL); err != nil {
			warn = append(warn, "legacyFlow.url 无效（"+err.Error()+"），已忽略")
		} else {
			cfg.LegacyFlow.URL = strings.TrimSpace(file.LegacyFlow.URL)
		}
	}

	lt := file.LegacyTransfer
	if lt.BaseURL != "" {
		if err := validatePrivateURL(lt.BaseURL); err != nil {
			warn = append(warn, "legacyTransfer.baseUrl 无效（"+err.Error()+"），已忽略")
		} else {
			cfg.LegacyTransfer.BaseURL = strings.TrimRight(strings.TrimSpace(lt.BaseURL), "/")
		}
	}
	if lt.APIPath != "" {
		if strings.HasPrefix(lt.APIPath, "/") && !strings.ContainsAny(lt.APIPath, "?#") {
			cfg.LegacyTransfer.APIPath = lt.APIPath
		} else {
			warn = append(warn, "legacyTransfer.apiPath 必须以 / 开头且不含 ? #，已忽略")
		}
	}
	if lt.TimeoutSeconds != 0 {
		if lt.TimeoutSeconds >= 1 && lt.TimeoutSeconds <= 30 {
			cfg.LegacyTransfer.TimeoutSeconds = lt.TimeoutSeconds
		} else {
			warn = append(warn, "legacyTransfer.timeoutSeconds 必须在 1-30 之间，已忽略")
		}
	}

	m := file.Molding
	if m.TargetProcess != "" {
		cfg.Molding.TargetProcess = m.TargetProcess
	}
	if m.EmpID > 0 {
		cfg.Molding.EmpID = m.EmpID
	}
	if m.WorkstationID > 0 {
		cfg.Molding.WorkstationID = m.WorkstationID
	}
	if m.EquipmentCode != "" {
		cfg.Molding.EquipmentCode = m.EquipmentCode
	}
	if m.GenericMold != "" {
		cfg.Molding.GenericMold = m.GenericMold
	}
	if m.FormingProcess != "" {
		cfg.Molding.FormingProcess = m.FormingProcess
	}

	if file.LogRetentionDays != 0 {
		if file.LogRetentionDays >= 1 && file.LogRetentionDays <= 365 {
			cfg.LogRetentionDays = file.LogRetentionDays
		} else {
			warn = append(warn, "logRetentionDays 必须在 1-365 之间，已忽略")
		}
	}

	return cfg, warn
}

func validatePrivateURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return errors.New("地址格式无效")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("只支持 http/https")
	}
	if parsed.Host == "" || parsed.User != nil {
		return errors.New("主机为空或包含用户信息")
	}
	ip := net.ParseIP(parsed.Hostname())
	if ip == nil {
		return errors.New("必须使用内网 IP，不能使用域名")
	}
	if !ip.IsPrivate() && !ip.IsLoopback() {
		return errors.New("只能是内网或回环地址")
	}
	return nil
}
