package molding

// 成型过站的模型与计划：参数解析、指纹、计划存储、错误码与顺序归一。

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const moldingMaxSerials = 5000

// 条码里确实会带点号、斜杠、括号之类的特殊字符（例：8818D2UD385.5P2601793），
// 所以不再限制成「字母数字_-」。只挡掉会破坏分隔/SQL 的字符：空白、引号、分号、
// 反斜杠、尖括号和 SQL 注释符号；其余原样透传给 MES。
func validMoldingSerial(s string) bool {
	n := utf8.RuneCountInString(s)
	if n < 4 || n > 128 {
		return false
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
		switch r {
		case '\'', '"', ';', '\\', '<', '>':
			return false
		}
	}
	if strings.Contains(s, "--") || strings.Contains(s, "/*") || strings.Contains(s, "*/") {
		return false
	}
	return true
}

type moldingRequest struct {
	Params        model.APIParams `json:"params"`
	Serials       string          `json:"serials"`
	MoldCode      string          `json:"moldCode"`
	CavityNo      int             `json:"cavityNo"`
	EquipmentCode string          `json:"equipmentCode"`
	EmpCode       string          `json:"empCode"`
	PlanID        string          `json:"planId"`
}

type moldingResources struct {
	MaterialID   int64  `json:"materialId"`
	MaterialCode string `json:"materialCode"`
	ProductCode  string `json:"productCode"`
	TaskID       int64  `json:"taskId"`
	TaskNo       string `json:"taskNo"`
	MoldID       int64  `json:"moldId"`
	MoldCode     string `json:"moldCode"`
	MoldName     string `json:"moldName"`
	MoldCavities int    `json:"moldCavities"`
	// MoldStatus 回传台账原始 status，便于核对现场字典/导入批次差异，不参与 UI 展示。
	MoldStatus    int    `json:"moldStatus"`
	EquipmentID   int64  `json:"equipmentId"`
	EquipmentCode string `json:"equipmentCode"`
	EquipmentName string `json:"equipmentName"`
	WorkstationID int64  `json:"workstationId"`
	EmpID         int64  `json:"empId"`
	EmpUserID     *int64 `json:"empUserId"`
	EmpCode       string `json:"empCode"`
	EmpName       string `json:"empName"`
	PieceID       *int64 `json:"pieceId"`
	PieceName     string `json:"pieceName"`
}

type moldingMoldCandidate struct {
	ID         int64  `json:"id"`
	Code       string `json:"code"`
	Name       string `json:"name"`
	Cavities   int    `json:"cavities"`
	CavityNo   int    `json:"cavityNo"`
	Free       bool   `json:"free"`
	OccupiedBy string `json:"occupiedBy"`
	Fallback   bool   `json:"fallback"`
}

type moldingEquipmentCandidate struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	RunStatus   string `json:"runStatus"`
	Free        bool   `json:"free"`
	OccupiedBy  string `json:"occupiedBy"`
	HistoryUses int    `json:"historyUses"`
	Fallback    bool   `json:"fallback"`
}

type moldingCheck struct {
	InputOrder       int    `json:"inputOrder"`
	SerialNo         string `json:"serialNo"`
	SerialNoID       int64  `json:"serialNoId"`
	WoID             int64  `json:"woId"`
	TaskID           int64  `json:"taskId"`
	TaskNo           string `json:"taskNo"`
	WoNo             string `json:"woNo"`
	ProcessName      string `json:"processName"`
	CurrentStatus    string `json:"currentStatus"`
	QualityStatus    string `json:"qualityStatus"`
	PassStatus       string `json:"passStatus"`
	Locked           bool   `json:"locked"`
	LockReason       string `json:"lockReason"`
	CurrentProcess   string `json:"currentProcess"`
	NextProcess      string `json:"nextProcess"`
	ExpectedProcess  string `json:"expectedProcess"`
	MaterialID       int64  `json:"materialId"`
	MaterialCode     string `json:"materialCode"`
	ProductCode      string `json:"productCode"`
	WorkstationID    int64  `json:"workstationId"`
	RequiredMoldID   int64  `json:"requiredMoldId"`
	ErrorCode        string `json:"errorCode"`
	ErrorMessage     string `json:"errorMessage"`
	ExistingBind     bool   `json:"existingBind"`
	ExistingReport   bool   `json:"existingReport"`
	SerialMatchCount int    `json:"serialMatchCount"`
}

type moldingPlan struct {
	ID           string
	Fingerprint  string
	Items        []moldingPlanItem
	ExpiresAt    time.Time
	Used         bool
	Config       platform.MoldingConfig
	BaseURL      string
	TenantID     string
	LedgerTarget string
}

type moldingPlanItem struct {
	Check     moldingCheck     `json:"check"`
	Resources moldingResources `json:"resources"`
	CavityNo  int              `json:"cavityNo"`
	Error     string           `json:"error,omitempty"`
	Source    string           `json:"errorSource,omitempty"`
}

type moldingResult struct {
	SerialNo      string `json:"serialNo"`
	WoNo          string `json:"woNo,omitempty"`
	MaterialCode  string `json:"materialCode,omitempty"`
	TaskNo        string `json:"taskNo,omitempty"`
	MoldCode      string `json:"moldCode,omitempty"`
	EquipmentCode string `json:"equipmentCode,omitempty"`
	BindID        string `json:"bindId,omitempty"`
	RequestID     string `json:"requestId,omitempty"`
	TaskID        int64  `json:"taskId,omitempty"`
	RequestedAt   string `json:"requestedAt,omitempty"`
	Status        string `json:"status"`
	Source        string `json:"errorSource,omitempty"`
	Reported      bool   `json:"reported"`
	Unbound       bool   `json:"unbound"`
	Error         string `json:"error,omitempty"`
	DurationMs    int64  `json:"durationMs"`
	FinishedAt    string `json:"finishedAt"`
}

var (
	moldingPlanMu sync.Mutex
	moldingPlans  = map[string]*moldingPlan{}
)

func parseMoldingSerials(raw string) ([]string, int, error) {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case ' ', '\t', '\r', '\n', ',', '，', ';', '；':
			return true
		}
		return false
	})
	seen := make(map[string]bool, len(parts))
	serials := make([]string, 0, len(parts))
	duplicates := 0
	for _, part := range parts {
		serial := strings.TrimSpace(part)
		if serial == "" {
			continue
		}
		if !validMoldingSerial(serial) {
			return nil, 0, fmt.Errorf("序列号 %q 格式不正确：不能包含空白、引号、分号、反斜杠、尖括号或 SQL 注释符号（--、/* */），长度须为 4–128", serial)
		}
		if seen[serial] {
			duplicates++
			continue
		}
		seen[serial] = true
		serials = append(serials, serial)
	}
	if len(serials) == 0 {
		return nil, 0, fmt.Errorf("请至少输入一个序列号")
	}
	if len(serials) > moldingMaxSerials {
		return nil, 0, fmt.Errorf("成型过账一次最多处理 %d 个条码", moldingMaxSerials)
	}
	return serials, duplicates, nil
}

func moldingFingerprint(serials []string, req moldingRequest) string {
	parts := append([]string(nil), serials...)
	parts = append(parts, strings.TrimSpace(req.EmpCode))
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:8])
}

func moldingLedgerTarget(params model.APIParams) string {
	return strings.Join([]string{params.Host, params.Port, params.Database, params.User, params.SSHHost, params.SSHPort}, "\n")
}

func putMoldingPlan(plan *moldingPlan) {
	moldingPlanMu.Lock()
	defer moldingPlanMu.Unlock()
	now := time.Now()
	for id, old := range moldingPlans {
		if now.After(old.ExpiresAt.Add(30*time.Minute)) || len(moldingPlans) > 40 {
			delete(moldingPlans, id)
		}
	}
	moldingPlans[plan.ID] = plan
}

func claimMoldingPlan(id string, serials []string, req moldingRequest, config smomauth.Config, settings platform.MoldingConfig) (*moldingPlan, error) {
	moldingPlanMu.Lock()
	defer moldingPlanMu.Unlock()
	plan := moldingPlans[strings.TrimSpace(id)]
	if plan == nil {
		return nil, fmt.Errorf("操作计划不存在，请重新预检")
	}
	if plan.Used {
		return nil, fmt.Errorf("这份操作计划已经执行过，请重新预检")
	}
	if time.Now().After(plan.ExpiresAt) {
		return nil, fmt.Errorf("操作计划已过期，请重新预检")
	}
	if plan.Fingerprint != moldingFingerprint(serials, req) {
		return nil, fmt.Errorf("序列号或资源输入已经变化，请重新预检")
	}
	if plan.BaseURL != config.BaseURL || plan.TenantID != config.TenantID || plan.Config != settings {
		return nil, fmt.Errorf("MES 环境或成型规则已变化，请重新预检")
	}
	if settings.Mode == "local-first" && plan.LedgerTarget != moldingLedgerTarget(req.Params) {
		return nil, fmt.Errorf("本地台账连接目标已变化，请重新预检")
	}
	plan.Used = true
	return plan, nil
}

func releaseMoldingPlan(id string) {
	moldingPlanMu.Lock()
	defer moldingPlanMu.Unlock()
	if plan := moldingPlans[id]; plan != nil {
		plan.Used = false
	}
}

func moldingErrorMessage(code string) string {
	switch code {
	case "SERIAL_NO_NOT_EXISTS":
		return "序列号不存在"
	case "SERIAL_NO_DUPLICATE":
		return "数据库存在多条有效序列号"
	case "MOLDING_BIND_PRODUCT_ALREADY_BOUND":
		return "已经存在有效成型绑定"
	case "PRODUCTION_REPORT_ALREADY_EXISTS":
		return "已经完成入模成型报工"
	case "FORMING_TASK_NOT_FOUND":
		return "找不到同工单对应的入模成型任务"
	case "PROCESS_NOT_FORMING":
		return "没有匹配到入模成型工序"
	case "SERIAL_LOCKED":
		return "条码已锁定"
	case "SERIAL_STATUS_INVALID":
		return "条码当前状态不允许入模成型"
	case "PASS_STATUS_INVALID":
		return "条码过站状态不允许入模成型"
	case "NEXT_PROCESS_NOT_FOUND":
		return "未找到条码的下一道工序"
	case "NEXT_PROCESS_MISMATCH":
		return "下一道工序与成型校验规则不匹配"
	case "TARGET_PROCESS_MISMATCH":
		return "当前待执行工序与成型校验规则不匹配"
	default:
		return ""
	}
}

func validateMoldingState(check *moldingCheck, targetProcess string) {
	check.ExpectedProcess = strings.TrimSpace(targetProcess)
}

func valueOrDash(value string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return "—"
}

func validateMoldingLookupInput(req moldingRequest) error {
	if strings.TrimSpace(req.EmpCode) == "" {
		return fmt.Errorf("请填写员工编码或扫描 RFID")
	}
	return nil
}

// stableMoldingChecks 便于测试与日志比较时得到稳定顺序。
func stableMoldingChecks(rows []moldingCheck) []moldingCheck {
	copyRows := append([]moldingCheck(nil), rows...)
	sort.Slice(copyRows, func(i, j int) bool { return copyRows[i].InputOrder < copyRows[j].InputOrder })
	return copyRows
}
