package ipqc

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
	"smom-helper-workbench/internal/transfer"
)

//go:embed web/index.html
var webFiles embed.FS

type configProvider interface {
	Config(*http.Request) (smomauth.Config, bool)
}

type server struct {
	auth   configProvider
	client *http.Client
	log    *log.Logger
	mu     sync.Mutex
	drafts map[string]draft
	grades map[string]string
	resps  map[string]cachedResponsibilities
	// upgrades 记住「同一物料 + 同一条码前缀」这一批条码选过的升阶方向，
	// 同批后续条码再遇到分叉时直接沿用，不再逐条让人选。
	upgrades map[string]upgradeChoice
}

// responsibilityCacheTTL 是检验员列表的复用窗口。批量过站时同一工序下的
// 每个条码都会加载检验项，没必要每条都回 SMOM 拉一遍同样的人员工种。
const responsibilityCacheTTL = 90 * time.Second

// smomLookupTimeout 是单次尝试的上限。SMOM 该接口 p99 会飙到几十秒，
// 不设上限时一条长尾就会把整批加载拖住；但压到 15 秒又会把偶发慢请求
// 直接判死（实测常态 0.2-1.7 秒，卡住多半是服务端瞬时排队）。
const smomLookupTimeout = 20 * time.Second

// smomLookupAttempts 是单条码的总尝试次数。第一次超时后立刻重试一次，
// 服务端排队缓过来通常就能过。
const smomLookupAttempts = 2

// smomLookupBudget 是单条码查询的"总预算"。以前固定 2×20s=40s，一条长尾
// 会把全局串行 pacer 卡住 40 秒；现在所有尝试共享这个预算，重试的超时取
// 剩余预算，耗尽即停——既保留一次重试机会，又把最坏拖尾压到 28 秒。
const smomLookupBudget = 28 * time.Second

// errRateLimited 表示 SMOM 把请求当成「太频繁」挡了回来（429 / 限流文案）。
// 这类失败服务端根本没落库，可以安全重试；其它错误（尤其超时）不重试，
// 避免 create 被重放写出重复检验。
var errRateLimited = errors.New("SMOM 请求过于频繁")

var rateLimitHints = []string{
	"too many requests", "rate limit", "ratelimit",
	"请求过于频繁", "访问过于频繁", "操作过于频繁", "访问频繁", "请求频繁",
	"系统繁忙", "服务繁忙", "请稍后重试", "请稍候重试",
}

// isRateLimited 判断错误是否属于「请求太密集，稍后再来」。
func isRateLimited(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errRateLimited) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, hint := range rateLimitHints {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

type cachedResponsibilities struct {
	items     []responsibility
	fetchedAt time.Time
}

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

type process struct {
	ID                 int64  `json:"id"`
	ProcessCode        string `json:"processCode"`
	ProcessName        string `json:"processName"`
	WorkstationID      int64  `json:"workstationId"`
	WorkstationCode    string `json:"workstationCode"`
	WorkstationName    string `json:"workstationName"`
	UsedDefaultStation bool   `json:"usedDefaultStation,omitempty"`
}

type workstation struct {
	WorkstationID   int64  `json:"workstationId"`
	StationCode     string `json:"stationCode"`
	WorkstationName string `json:"workstationName"`
	StationName     string `json:"stationName"`
	IsDefault       int    `json:"isDefault"`
	Status          int    `json:"status"`
}

type permissionInfo struct {
	User struct {
		ID int64 `json:"id"`
	} `json:"user"`
}

type responsibility struct {
	EmpID     *int64 `json:"empId"`
	EmpCode   string `json:"empCode"`
	EmpName   string `json:"empName"`
	TeamID    *int64 `json:"teamId"`
	TeamCode  string `json:"teamCode"`
	TeamName  string `json:"teamName"`
	PieceID   *int64 `json:"pieceId"`
	PieceCode string `json:"pieceCode"`
	PieceName string `json:"pieceName"`
}

type candidate struct {
	TaskID       int64  `json:"taskId"`
	TaskNo       string `json:"taskNo"`
	WoNo         string `json:"woNo"`
	MaterialCode string `json:"materialCode"`
	MaterialName string `json:"materialName"`
	// 同一料号可能有多条路线（如 19 预型、5 车架预型），仅靠料号无法区分，
	// 所以把路线与工序一并带出，页面才能让现场按路线手工选。
	RouteID      int64   `json:"routeId,omitempty"`
	RouteName    string  `json:"routeName,omitempty"`
	ProcessID    int64   `json:"processId,omitempty"`
	ProcessName  string  `json:"processName,omitempty"`
	ProcessSeq   int     `json:"processSeq,omitempty"`
	RemainingQty float64 `json:"remainingQty,omitempty"`
	// Source 说明这一项是从哪里来的：MES 候选，或从报错里解析后回查任务补齐。
	Source string `json:"source,omitempty"`
}

type serial struct {
	SerialNo        string `json:"serialNo"`
	CustomerBarcode string `json:"customerBarcode"`
	MaterialCode    string `json:"materialCode"`
	GenerationRule  string `json:"generationRule"`
	// 条码自身归属与当前位置：用来在预检阶段判断它该不该在这个工序过站。
	WoID               int64  `json:"woId"`
	WoNo               string `json:"woNo"`
	RouteID            int64  `json:"routeId"`
	CurrentProcessID   int64  `json:"currentProcessId"`
	CurrentProcessName string `json:"currentProcessName"`
	CurrentStatus      string `json:"currentStatus"`
}

type formula struct {
	ID          int64  `json:"id"`
	FormulaExpe string `json:"formulaExpe"`
}

type standard struct {
	ItemID                     int64    `json:"itemId"`
	ItemCode                   string   `json:"itemCode"`
	ItemName                   string   `json:"itemName"`
	DataType                   string   `json:"dataType"`
	Unit                       string   `json:"unit"`
	StdValue                   any      `json:"stdValue"`
	MinVal                     any      `json:"minVal"`
	MaxVal                     any      `json:"maxVal"`
	LevelCode                  string   `json:"levelCode"`
	LevelName                  string   `json:"levelName"`
	DefectID                   int64    `json:"defectId"`
	DefectName                 string   `json:"defectName"`
	DefectType                 string   `json:"defectType"`
	MinDefectID                int64    `json:"minDefectId"`
	MaxDefectID                int64    `json:"maxDefectId"`
	MinDefectIDName            string   `json:"minDefectIdName"`
	MaxDefectIDName            string   `json:"maxDefectIdName"`
	MinDefectSeverityScore     *float64 `json:"minDefectSeverityScore"`
	MaxDefectSeverityScore     *float64 `json:"maxDefectSeverityScore"`
	IsKeyItem                  int      `json:"isKeyItem"`
	IsRequired                 int      `json:"isRequired"`
	JudgmentMode               string   `json:"judgmentMode"`
	OptionSource               string   `json:"optionSource"`
	FormulaID                  int64    `json:"formulaId"`
	InspectionStdFormulaRespVO *formula `json:"inspectionStdFormulaRespVO"`
	WorkOrderOutputs           []struct {
		MaterialCode string `json:"materialCode"`
		MaterialName string `json:"materialName"`
	} `json:"workOrderOutputs"`
}

type inspectionPlan struct {
	ID               int64        `json:"id"`
	PlanCode         string       `json:"planCode"`
	PlanName         string       `json:"planName"`
	PlanVer          string       `json:"planVer"`
	ItemListByItemID [][]standard `json:"itemListByItemId"`
}

type task struct {
	ID                 int64          `json:"id"`
	TaskNo             string         `json:"taskNo"`
	WoID               int64          `json:"woId"`
	WoNo               string         `json:"woNo"`
	OrderNo            string         `json:"orderNo"`
	ProductID          int64          `json:"productId"`
	ProductCode        string         `json:"productCode"`
	ProductName        string         `json:"productName"`
	ProductModel       string         `json:"productModel"`
	ProductSpec        string         `json:"productSpec"`
	MaterialID         int64          `json:"materialId"`
	MaterialCode       string         `json:"materialCode"`
	MaterialName       string         `json:"materialName"`
	MaterialSpec       string         `json:"materialSpec"`
	RouteID            int64          `json:"routeId"`
	RouteName          string         `json:"routeName"`
	RouteProcessID     int64          `json:"routeProcessId"`
	ProcessID          int64          `json:"processId"`
	ProcessName        string         `json:"processName"`
	BatchNo            string         `json:"batchNo"`
	SerialNo           string         `json:"serialNo"`
	UnitID             int64          `json:"unitId"`
	UnitName           string         `json:"unitName"`
	InspectionPlanResp inspectionPlan `json:"inspectionPlanRespVO"`
}

type lookupResult struct {
	Serial                serial      `json:"mesSerialNoRespVO"`
	Task                  task        `json:"processTaskRespVO"`
	Candidates            []candidate `json:"inspectionTaskCandidates"`
	SelectedProcessTaskID int64       `json:"selectedProcessTaskId"`
}

type preflightInput struct {
	Barcode        string `json:"barcode"`
	ProcessID      int64  `json:"processId"`
	ProcessName    string `json:"processName"`
	WorkstationID  int64  `json:"workstationId"`
	SelectedTaskID int64  `json:"selectedTaskId"`
	EmpID          int64  `json:"empId"`
	TeamID         int64  `json:"teamId"`
	PieceID        int64  `json:"pieceId"`
}

type publicItem struct {
	ItemID        int64    `json:"itemId"`
	ItemCode      string   `json:"itemCode"`
	ItemName      string   `json:"itemName"`
	DataType      string   `json:"dataType"`
	Unit          string   `json:"unit,omitempty"`
	Standard      string   `json:"standard,omitempty"`
	Formula       bool     `json:"formula,omitempty"`
	Optional      bool     `json:"optional,omitempty"`
	Options       []string `json:"options,omitempty"`
	Suggested     string   `json:"suggested,omitempty"`
	SuggestedNote string   `json:"suggestedNote,omitempty"`
	// Auto 表示这一项不需要人工填：布尔项默认 OK、公式项提交时自动算、
	// 重量项已有历史均值。页面默认只展示 Auto=false 的项目。
	Auto     bool   `json:"auto,omitempty"`
	AutoNote string `json:"autoNote,omitempty"`
}

type preflightResponse struct {
	Status   string       `json:"status"`
	Message  string       `json:"message"`
	Barcode  string       `json:"barcode"`
	SerialNo string       `json:"serialNo,omitempty"`
	TaskNo   string       `json:"taskNo,omitempty"`
	WoNo     string       `json:"woNo,omitempty"`
	PlanName string       `json:"planName,omitempty"`
	DraftID  string       `json:"draftId,omitempty"`
	Items    []publicItem `json:"items,omitempty"`
	Options  []candidate  `json:"options,omitempty"`
	// GroupKey 标识「同物料 + 同条码前缀」这一批，页面据此把一次选择套用到同批条码。
	GroupKey string `json:"groupKey,omitempty"`
}

type valueInput struct {
	ItemID      int64  `json:"itemId"`
	ActualValue string `json:"actualValue"`
	Remark      string `json:"remark"`
}

type submitInput struct {
	DraftID     string       `json:"draftId"`
	Values      []valueInput `json:"values"`
	SubmitGapMS *int         `json:"submitGapMs"`
	// NextTaskID 是现场手工指定的目标任务；0 表示先自动匹配，匹配唯一时直接提交。
	NextTaskID int64 `json:"nextTaskId"`
	// NextRouteID/NextProcessID 与 NextTaskID 同来，便于 MES 直接按路线+工序定位下一阶。
	NextRouteID   int64 `json:"nextRouteId"`
	NextProcessID int64 `json:"nextProcessId"`
	// NextMaterialCode 是所选目标方向的料号：同批条码靠它匹配同一个方向。
	NextMaterialCode string `json:"nextMaterialCode"`
}

type draft struct {
	Created  time.Time
	Config   smomauth.Config
	Barcode  string
	SerialNo string
	// SerialWoNo 是条码自身所属工单，用来在升阶分叉里优先选「自己工单」的目标。
	SerialWoNo     string
	SelectedTaskID int64
	ProcessName    string
	WorkstationID  int64
	Task           task
	Items          [][]standard
	// Suggestions 保存 preflight 阶段算出的自动值（重量历史均值等）。
	// 页面不再展示这些项，提交时若前端没传值就用它补，避免自动项丢数据。
	Suggestions    map[int64]string
	Responsibility responsibility
}

type judgedItem struct {
	ActualValue any
	IsQualified any
	DefectID    any
	DefectType  any
	DefectName  any
	LevelName   string
	Severity    float64
}

var localFormulaPattern = regexp.MustCompile(`\[\$T(\d+)\]`)
var referenceFormulaPattern = regexp.MustCompile(`\[\$S(\d+),(\d+)\]`)

func Handler(auth *smomauth.Store, appLog *log.Logger, client *http.Client) http.Handler {
	s := &server{auth: auth, client: client, log: appLog, drafts: make(map[string]draft), grades: make(map[string]string), resps: make(map[string]cachedResponsibilities)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.index)
	mux.HandleFunc("GET /api/processes", s.processes)
	mux.HandleFunc("GET /api/responsibilities", s.responsibilities)
mux.HandleFunc("GET /api/person-options", s.personOptions)
	mux.HandleFunc("POST /api/set-person", s.setPerson)
	mux.HandleFunc("POST /api/preflight", s.preflight)
	mux.HandleFunc("POST /api/submit", s.submit)
	return mux
}

func (s *server) index(w http.ResponseWriter, _ *http.Request) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "页面加载失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

func (s *server) processes(w http.ResponseWriter, r *http.Request) {
	config, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	raw, err := s.mes(r.Context(), config, http.MethodGet, "/mes/process-task/getReportableProcessList?processType=INSPECTION", nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	var items []process
	if json.Unmarshal(raw, &items) != nil {
		writeError(w, http.StatusBadGateway, errors.New("SMOM IPQC 工序响应无法解析"))
		return
	}
	stations, err := s.userWorkstations(r.Context(), config)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	byID := make(map[int64]workstation, len(stations))
	var fallback workstation
	for _, item := range stations {
		if item.Status == 0 {
			continue
		}
		byID[item.WorkstationID] = item
		if fallback.WorkstationID == 0 || item.IsDefault == 1 {
			fallback = item
		}
	}
	for i := range items {
		station, found := byID[items[i].WorkstationID]
		if !found {
			station, items[i].UsedDefaultStation = fallback, true
		}
		items[i].WorkstationID = station.WorkstationID
		items[i].WorkstationCode = station.StationCode
		items[i].WorkstationName = firstNonEmpty(station.WorkstationName, station.StationName)
	}
	s.log.Printf("INFO ipqc_processes_loaded count=%d", len(items))
	writeJSON(w, http.StatusOK, items)
}

func (s *server) userWorkstations(ctx context.Context, config smomauth.Config) ([]workstation, error) {
	raw, err := s.mes(ctx, config, http.MethodGet, "/system/auth/get-permission-info", nil)
	if err != nil {
		return nil, err
	}
	var info permissionInfo
	if json.Unmarshal(raw, &info) != nil || info.User.ID <= 0 {
		return nil, errors.New("无法读取当前 SMOM 用户信息")
	}
	raw, err = s.mes(ctx, config, http.MethodGet, "/system/user-workstation/list?"+url.Values{"userId": {strconv.FormatInt(info.User.ID, 10)}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var items []workstation
	if json.Unmarshal(raw, &items) != nil {
		return nil, errors.New("SMOM 工位响应无法解析")
	}
	return items, nil
}

func (s *server) setPerson(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProcessID   int64
		Code, Piece string
	}
	c, ok := s.auth.Config(r)
	if !ok {
		writeError(w, 401, errors.New("请先登录 SMOM"))
		return
	}
	if decode(r, &in) != nil || in.ProcessID <= 0 || strings.TrimSpace(in.Code) == "" || len(in.Code) > 100 || len(in.Piece) > 100 {
		writeError(w, 400, errors.New("请输入员工或班组编码"))
		return
	}
	ctx := r.Context()
	for _, code := range []string{in.Code, in.Piece} {
		if strings.TrimSpace(code) == "" {
			continue
		}
		if err := s.ensureResponsibility(ctx, c, in.ProcessID, 0, responsibility{EmpCode: strings.TrimSpace(code)}); err != nil {
			writeError(w, 400, err)
			return
		}
	}
	list, err := s.responsibilityList(ctx, c, in.ProcessID, false)
	if err != nil {
		writeError(w, 502, err)
		return
	}
	s.log.Printf("INFO ipqc_person_set account=%q processId=%d code=%q piece=%q", c.Account, in.ProcessID, in.Code, in.Piece)
	writeJSON(w, 200, list)
}

func (s *server) responsibilities(w http.ResponseWriter, r *http.Request) {
	processID, err := strconv.ParseInt(r.URL.Query().Get("processId"), 10, 64)
	if err != nil || processID <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("请选择有效工序"))
		return
	}
	config, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	items, err := s.responsibilityList(r.Context(), config, processID, false)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *server) responsibilityList(ctx context.Context, config smomauth.Config, processID int64, allowCache bool) ([]responsibility, error) {
	key := config.BaseURL + "|" + config.TenantID + "|" + config.Account + "|" + strconv.FormatInt(processID, 10)
	if allowCache {
		s.mu.Lock()
		cached, found := s.resps[key]
		s.mu.Unlock()
		if found && time.Since(cached.fetchedAt) < responsibilityCacheTTL {
			return cached.items, nil
		}
	}
	raw, err := s.mes(ctx, config, http.MethodGet, "/mes/serial-no/emp-piece/list?"+url.Values{"processId": {strconv.FormatInt(processID, 10)}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var items []responsibility
	if json.Unmarshal(raw, &items) != nil {
		return nil, errors.New("SMOM 责任人响应无法解析")
	}
	// SMOM 没给这一工序配「计件工种 → 人员」时接口返回空数组，页面就选不到检验员。
	// 这里退回在册品檢員名单，保证过站能继续；SMOM 有配时仍以它为准。
	if len(items) == 0 {
		if fallback := s.fallbackInspectors(ctx, config); len(fallback) > 0 {
			items = fallback
			s.log.Printf("INFO ipqc_inspector_fallback processId=%d count=%d reason=smom-empty", processID, len(fallback))
		}
	}
	s.mu.Lock()
	if s.resps == nil {
		s.resps = make(map[string]cachedResponsibilities)
	}
	for cachedKey, cached := range s.resps {
		if time.Since(cached.fetchedAt) > responsibilityCacheTTL {
			delete(s.resps, cachedKey)
		}
	}
	s.resps[key] = cachedResponsibilities{items: items, fetchedAt: time.Now()}
	s.mu.Unlock()
	return items, nil
}

func (s *server) preflight(w http.ResponseWriter, r *http.Request) {
	var input preflightInput
	if err := decode(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	input.Barcode = strings.TrimSpace(input.Barcode)
	if input.Barcode == "" || len(input.Barcode) > 200 || input.ProcessID <= 0 || input.WorkstationID <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("条码、工序或工位无效"))
		return
	}
	config, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	responsibilities, err := s.responsibilityList(r.Context(), config, input.ProcessID, true)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	responsibility, err := chooseResponsibility(responsibilities, input.EmpID, input.TeamID, input.PieceID)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	result, err := s.lookup(r.Context(), config, input)
	if err != nil {
		err = s.explainPreflight(r.Context(), config, input, err)
		s.log.Printf("WARN ipqc_preflight_failed processId=%d barcode=%s error=%q", input.ProcessID, input.Barcode, err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if len(result.Candidates) > 0 && input.SelectedTaskID == 0 {
		if err := validateCandidates(result.Candidates); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		// 先认「条码自己工单」的目标；认不出来再按同料号自动挑，只有料号不同才需要人判断。
		pick, ok := preferSameWorkOrder(result.Candidates, result.Serial.WoNo)
		if !ok {
			pick, ok = autoPickUpgrade(result.Candidates)
		}
		if !ok {
			groupKey := upgradeGroupKey(firstNonEmpty(result.Serial.MaterialCode, result.Task.MaterialCode), input.Barcode)
			writeJSON(w, http.StatusOK, preflightResponse{Status: "needs_selection", Message: "该条码有多个不同料号的升阶方向，请选择目标料号后加载（同物料、同条码前缀的条码会沿用这一次选择）", Barcode: input.Barcode, Options: result.Candidates, GroupKey: groupKey})
			return
		}
		s.log.Printf("INFO ipqc_upgrade_auto_pick barcode=%s taskId=%d material=%q routeName=%q woNo=%q candidates=%d",
			input.Barcode, pick.TaskID, pick.MaterialCode, pick.RouteName, pick.WoNo, len(result.Candidates))
		input.SelectedTaskID = pick.TaskID
		result, err = s.lookup(r.Context(), config, input)
		if err != nil {
			writeError(w, http.StatusBadGateway, s.explainPreflight(r.Context(), config, input, err))
			return
		}
	}
	if input.SelectedTaskID > 0 && (result.Task.ID != input.SelectedTaskID || result.SelectedProcessTaskID != input.SelectedTaskID || len(result.Candidates) > 0) {
		writeError(w, http.StatusConflict, errors.New("所选升阶方向已变化，请重新加载条码"))
		return
	}
	if result.Task.ID <= 0 || result.Task.InspectionPlanResp.ID <= 0 || len(result.Task.InspectionPlanResp.ItemListByItemID) == 0 {
		writeError(w, http.StatusConflict, errors.New("条码没有可用的 IPQC 检验任务或检验项目"))
		return
	}
	transfer.ClearReceiveFailure(config, input.Barcode)
	if err := s.fillTaskProduct(r.Context(), config, &result.Task, result.Serial.MaterialCode); err != nil {
		s.log.Printf("WARN ipqc_product_missing barcode=%s materialCode=%q error=%q", input.Barcode, result.Task.MaterialCode, err)
		writeError(w, http.StatusConflict, err)
		return
	}
	for i, group := range result.Task.InspectionPlanResp.ItemListByItemID {
		if len(group) == 0 || group[0].DataType != "enums" || group[0].OptionSource != "WORK_ORDER_OUTPUT_MATERIALS" || len(group[0].WorkOrderOutputs) > 0 {
			continue
		}
		materialCode := firstNonEmpty(result.Serial.MaterialCode, result.Task.MaterialCode)
		if materialCode != "" {
			result.Task.InspectionPlanResp.ItemListByItemID[i][0].WorkOrderOutputs = append(result.Task.InspectionPlanResp.ItemListByItemID[i][0].WorkOrderOutputs, struct {
				MaterialCode string `json:"materialCode"`
				MaterialName string `json:"materialName"`
			}{MaterialCode: materialCode})
		}
	}
	serialNo := firstNonEmpty(result.Task.SerialNo, result.Serial.SerialNo, input.Barcode)
	draftID, err := randomID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, errors.New("无法创建检验草稿"))
		return
	}
	// 官方 IPQC 原样回传 MES 选中的任务；普通复检只用 id 标识生产任务。
	selectedTaskID := input.SelectedTaskID
	if selectedTaskID == 0 {
		selectedTaskID = result.SelectedProcessTaskID
	}
	d := draft{Created: time.Now(), Config: config, Barcode: input.Barcode, SerialNo: serialNo, SerialWoNo: result.Serial.WoNo, SelectedTaskID: selectedTaskID, ProcessName: input.ProcessName, WorkstationID: input.WorkstationID, Task: result.Task, Items: result.Task.InspectionPlanResp.ItemListByItemID, Responsibility: responsibility}
	s.mu.Lock()
	// shortcut: drafts are cleaned when new work is loaded; add a janitor only if abandoned drafts become numerous.
	for id, item := range s.drafts {
		if time.Since(item.Created) > 30*time.Minute {
			delete(s.drafts, id)
		}
	}
	s.drafts[draftID] = d
	s.mu.Unlock()
	items := publicItems(d.Items)
	s.fillWeightSuggestions(r.Context(), serialNo, input.ProcessID, firstNonEmpty(result.Serial.MaterialCode, result.Task.MaterialCode), items, d.Items)
	markAutoItems(items)
	// 自动项（布尔/公式/历史均值）不再展示，但提交时仍要带值，所以存进草稿。
	d.Suggestions = suggestionsOf(items)
	s.mu.Lock()
	s.drafts[draftID] = d
	s.mu.Unlock()
	manual := countManual(items)
	s.log.Printf("INFO ipqc_preflight_ready processId=%d barcode=%s taskNo=%q manualItems=%d autoItems=%d", input.ProcessID, input.Barcode, result.Task.TaskNo, manual, len(items)-manual)
	writeJSON(w, http.StatusOK, preflightResponse{Status: "ready", Message: fmt.Sprintf("已加载 %d 项需要人工填写的检验项目", manual), Barcode: input.Barcode, SerialNo: serialNo, TaskNo: result.Task.TaskNo, WoNo: result.Task.WoNo, PlanName: result.Task.InspectionPlanResp.PlanName, DraftID: draftID, Items: items, GroupKey: upgradeGroupKey(firstNonEmpty(result.Serial.MaterialCode, result.Task.MaterialCode), input.Barcode)})
}

func validateCandidates(items []candidate) error {
	seen := make(map[int64]bool, len(items))
	for _, item := range items {
		if item.TaskID <= 0 || strings.TrimSpace(item.TaskNo) == "" || strings.TrimSpace(item.WoNo) == "" || strings.TrimSpace(item.MaterialCode) == "" || seen[item.TaskID] {
			return errors.New("MES 返回的升阶方向不完整或重复，请在原页面核对")
		}
		seen[item.TaskID] = true
	}
	return nil
}

// 升阶方向：同一料号可能挂在多条路线上（例如 62FK2491ABB47A 同时有路线 19 预型和
// 路线 5 车架预型），MES 在报工时会要求二选一。这里的策略是先用现有任务查询接口
// 自动匹配，只有当可执行任务不唯一时才把选择权交给现场。
var upgradeAmbiguityPattern = regexp.MustCompile(`多个升阶方向|手动选择下一阶任务|请手动选择`)

// mesKind 是 MES 失败的语义分类。以前同一句「不能在当前工序操作」在 8 处被
// 按文案猜成不同原因（升阶歧义/工位不对/缺扫码），反复误判。现在统一先读
// 结构化 code/trans_key，读不到才回退到文案——文案兜底集中在下面这一个函数里，
// 以后 MES 换了说法只改这里。
type mesKind int

const (
	mesKindOther            mesKind = iota
	mesKindProcessMoved             // 条码不在所选工序（含缺扫码定位、已流转到下一站）
	mesKindUpgrade                  // 多个升阶方向待选
	mesKindNoPlan                   // 检验方案不存在/未审批
	mesKindNoResponsibility         // 未找到责任记录
	mesKindNoProduct                // 产品不存在
)

// classifyMES 按结构化错误优先、文案兜底的顺序给 MES 失败分类。
func classifyMES(err error) mesKind {
	if err == nil {
		return mesKindOther
	}
	if be := smomclient.AsBusinessError(err); be != nil {
		switch {
		case be.TransKey != "":
			switch strings.ToUpper(be.TransKey) {
			case "PRODUCT_NOT_EXISTS":
				return mesKindNoProduct
			case "NO_RESPONSIBILITY", "RESPONSIBILITY_NOT_FOUND":
				return mesKindNoResponsibility
			}
		}
	}
	msg := err.Error()
	switch {
	case upgradeAmbiguityPattern.MatchString(msg):
		return mesKindUpgrade
	case strings.Contains(msg, "不能在当前工序操作"), strings.Contains(msg, "当前工序与所选"):
		return mesKindProcessMoved
	case strings.Contains(msg, "检验方案不存在"), strings.Contains(msg, "未审批"):
		return mesKindNoPlan
	case strings.Contains(msg, "未找到责任记录"):
		return mesKindNoResponsibility
	case strings.Contains(msg, "产品不存在"):
		return mesKindNoProduct
	}
	return mesKindOther
}

// IsProcessMoved 供 engine.go 等外部包调用：判断是不是「条码不在所选工序」。
func IsProcessMoved(err error) bool { return classifyMES(err) == mesKindProcessMoved }

// IsNoPlan 判断是否检验方案不存在或未审批。
func IsNoPlan(err error) bool { return classifyMES(err) == mesKindNoPlan }

// IsNoResponsibility 判断是否缺责任记录。
func IsNoResponsibility(err error) bool { return classifyMES(err) == mesKindNoResponsibility }

type upgradeRef struct {
	MaterialCode string
	RouteID      int64
	Seq          int
}

// upgradeChoice 是一条「方向」记录：往哪个料号、哪条路线、哪道工序走。
// 同一批条码的选择就靠它复用，任务号本身因条码而异，不能跨条码共用。
type upgradeChoice struct {
	MaterialCode string
	RouteID      int64
	ProcessID    int64
}

// upgradeGroupKey 是「同一批」的判定键：相同物料 + 相同条码前缀。
// 前缀沿用 weight.go 的 barcodePrefix（去掉「2 位年份 + 5 位流水」）；
// 结构不规整取不到前缀时退回整条条码，避免把不相关的条码并成一批。
func upgradeGroupKey(material, barcode string) string {
	prefix := strings.ToUpper(barcodePrefix(barcode))
	if prefix == "" {
		prefix = strings.ToUpper(strings.TrimSpace(barcode))
	}
	return strings.ToUpper(strings.TrimSpace(material)) + "|" + prefix
}

func matchUpgradeChoice(options []candidate, choice upgradeChoice) (candidate, bool) {
	for _, option := range options {
		if choice.MaterialCode != "" && !strings.EqualFold(option.MaterialCode, choice.MaterialCode) {
			continue
		}
		if choice.RouteID > 0 && option.RouteID != choice.RouteID {
			continue
		}
		if choice.ProcessID > 0 && option.ProcessID != choice.ProcessID {
			continue
		}
		return option, true
	}
	return candidate{}, false
}

func (s *server) rememberUpgrade(key string, pick candidate) {
	if key == "" || pick.TaskID == 0 {
		return
	}
	choice := upgradeChoice{MaterialCode: pick.MaterialCode, RouteID: pick.RouteID, ProcessID: pick.ProcessID}
	s.mu.Lock()
	if s.upgrades == nil {
		s.upgrades = make(map[string]upgradeChoice)
	}
	s.upgrades[key] = choice
	s.mu.Unlock()
}

func (s *server) rememberedUpgrade(key string) (upgradeChoice, bool) {
	if key == "" {
		return upgradeChoice{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	choice, ok := s.upgrades[key]
	return choice, ok
}

func isUpgradeAmbiguity(message string) bool {
	return upgradeAmbiguityPattern.MatchString(message)
}

// parseUpgradeRefs 从「[62FK2491ABB47A/19/1, 62FK2491ABB47A/5/1]」中取出料号、路线与工序序。
func parseUpgradeRefs(message string) []upgradeRef {
	start, end := strings.Index(message, "["), strings.LastIndex(message, "]")
	if start < 0 || end <= start {
		return nil
	}
	refs := make([]upgradeRef, 0, 2)
	for _, part := range strings.Split(message[start+1:end], ",") {
		fields := strings.Split(strings.TrimSpace(part), "/")
		if len(fields) < 2 {
			continue
		}
		routeID, err := strconv.ParseInt(strings.TrimSpace(fields[1]), 10, 64)
		if err != nil || routeID <= 0 {
			continue
		}
		ref := upgradeRef{MaterialCode: strings.TrimSpace(fields[0]), RouteID: routeID}
		if len(fields) > 2 {
			ref.Seq, _ = strconv.Atoi(strings.TrimSpace(fields[2]))
		}
		refs = append(refs, ref)
	}
	return refs
}

// resolveUpgradeOptions 用任务查询接口把「料号/路线/工序序」落成具体任务。
// 同一路线下可能有多张在制任务，全部列出，交给下面的挑选规则判断。
// 待生产(1) 和 进行中(3) 都要查：只查待生产会把正在做的任务漏掉，
// 剩下的全是没开工的，选哪个都会被 MES 判「条码不能在当前工序操作」。
func (s *server) resolveUpgradeOptions(ctx context.Context, config smomauth.Config, refs []upgradeRef) []candidate {
	options := make([]candidate, 0, len(refs))
	seen := make(map[int64]bool)
	for _, ref := range refs {
		for _, status := range []string{"1", "3"} {
			values := url.Values{
				"pageNo": {"1"}, "pageSize": {"20"}, "taskStatus": {status},
				"materialCode": {ref.MaterialCode}, "routeId": {strconv.FormatInt(ref.RouteID, 10)},
			}
			raw, err := s.mes(ctx, config, http.MethodGet, "/mes/process-task/page?"+values.Encode(), nil)
			if err != nil {
				s.log.Printf("WARN ipqc_upgrade_query_failed material=%s routeId=%d status=%s error=%q", ref.MaterialCode, ref.RouteID, status, err)
				continue
			}
			for _, item := range parseUpgradeTasks(raw, ref) {
				if seen[item.TaskID] {
					continue
				}
				seen[item.TaskID] = true
				options = append(options, item)
			}
		}
	}
	return options
}

// parseUpgradeTasks 把任务列表接口的返回解析成候选，remainingQty 为空时用
// 计划 - 已完成 - 报废 兜底（未派工的任务 MES 不回填余量）。
func parseUpgradeTasks(raw json.RawMessage, ref upgradeRef) []candidate {
	var page struct {
		List []struct {
			ID           int64    `json:"id"`
			TaskNo       string   `json:"taskNo"`
			WoNo         string   `json:"woNo"`
			MaterialCode string   `json:"materialCode"`
			MaterialName string   `json:"materialName"`
			RouteID      int64    `json:"routeId"`
			RouteName    string   `json:"routeName"`
			ProcessID    int64    `json:"processId"`
			ProcessName  string   `json:"processName"`
			ProcessSeq   int      `json:"processSeq"`
			RemainingQty *float64 `json:"remainingQty"`
			PlanQty      float64  `json:"planQty"`
			CompletedQty float64  `json:"completedQty"`
			ScrapQty     float64  `json:"scrapQty"`
		} `json:"list"`
	}
	if json.Unmarshal(raw, &page) != nil {
		return nil
	}
	items := make([]candidate, 0, len(page.List))
	for _, item := range page.List {
		if item.ID <= 0 || (ref.Seq > 0 && item.ProcessSeq > 0 && item.ProcessSeq != ref.Seq) {
			continue
		}
		remaining := 0.0
		if item.RemainingQty != nil {
			remaining = *item.RemainingQty
		} else {
			remaining = item.PlanQty - item.CompletedQty - item.ScrapQty
		}
		items = append(items, candidate{
			TaskID: item.ID, TaskNo: item.TaskNo, WoNo: item.WoNo,
			MaterialCode: firstNonEmpty(item.MaterialCode, ref.MaterialCode), MaterialName: item.MaterialName,
			RouteID: item.RouteID, RouteName: item.RouteName,
			ProcessID: item.ProcessID, ProcessName: item.ProcessName, ProcessSeq: item.ProcessSeq,
			RemainingQty: remaining, Source: "upgrade",
		})
	}
	return items
}

// preferSameWorkOrder 优先选条码自己工单下的升阶任务。
// 同一张工单里的升阶目标不需要猜；只有跨工单时才是真正的业务分支。
func preferSameWorkOrder(options []candidate, woNo string) (candidate, bool) {
	woNo = strings.TrimSpace(woNo)
	if woNo == "" {
		return candidate{}, false
	}
	for _, item := range options {
		if item.TaskID > 0 && strings.EqualFold(strings.TrimSpace(item.WoNo), woNo) {
			return item, true
		}
	}
	return candidate{}, false
}

// autoPickUpgrade 决定能否替现场自动选升阶目标。
// 口径：升阶以 BOM 为准，同一个料号就是同一个业务目标——即使有多条路线
// （19 预型 / 5 车架预型）或挂在不同工单上，也不必打扰现场，直接挑一个可用任务。
// 只有候选里出现「两个及以上不同料号」时才是真分支，交给现场选。
func autoPickUpgrade(options []candidate) (candidate, bool) {
	usable := make([]candidate, 0, len(options))
	materials := make(map[string]bool, len(options))
	for _, item := range options {
		if item.TaskID <= 0 || item.RemainingQty < 0 {
			continue
		}
		usable = append(usable, item)
		if code := strings.TrimSpace(item.MaterialCode); code != "" {
			materials[code] = true
		}
	}
	if len(usable) == 0 {
		return candidate{}, false
	}
	if len(materials) > 1 {
		return candidate{}, false
	}
	// 同一料号：优先余量最大的，避免把某张工单做超；余量相同或缺失时取第一条。
	best := usable[0]
	for _, item := range usable[1:] {
		if item.RemainingQty > best.RemainingQty {
			best = item
		}
	}
	return best, true
}

func chooseResponsibility(items []responsibility, empID, teamID, pieceID int64) (responsibility, error) {
	valid := make([]responsibility, 0, len(items))
	for _, item := range items {
		if (item.EmpID != nil || item.TeamID != nil) && item.PieceID != nil {
			valid = append(valid, item)
			if responsibilityMatches(item, empID, teamID, pieceID) {
				return item, nil
			}
		}
	}
	if empID > 0 || teamID > 0 || pieceID > 0 {
		return responsibility{}, errors.New("所选检验员/班组和工种已不可用，请重新选择")
	}
	if len(valid) == 1 {
		return valid[0], nil
	}
	if len(valid) > 1 {
		return responsibility{}, errors.New("请选择本次作业的检验员和工种")
	}
	return responsibility{}, errors.New("该工序尚未同时登记检验员/班组和工种，请先在 SMOM IPQC 页面登记")
}

func responsibilityMatches(item responsibility, empID, teamID, pieceID int64) bool {
	return pointerID(item.EmpID) == empID && pointerID(item.TeamID) == teamID && pointerID(item.PieceID) == pieceID
}

func pointerID(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func (s *server) lookup(ctx context.Context, config smomauth.Config, input preflightInput) (lookupResult, error) {
	values := url.Values{
		"code":               {input.Barcode},
		"processId":          {strconv.FormatInt(input.ProcessID, 10)},
		"inspectionStage":    {"IPQC"},
		"allowTaskSelection": {"true"},
	}
	if input.SelectedTaskID > 0 {
		values.Set("selectedProcessTaskId", strconv.FormatInt(input.SelectedTaskID, 10))
	}
	path := "/mes/serial-no/getMesSerialNoByCode?" + values.Encode()
	budgetCtx, budgetCancel := context.WithTimeout(ctx, smomLookupBudget)
	defer budgetCancel()
	var lastErr error
	lastTimedOut := false
	for attempt := 1; attempt <= smomLookupAttempts; attempt++ {
		// 本次尝试的超时 = min(单次上限, 剩余总预算)，预算耗尽就不再重试。
		attemptTimeout := smomLookupTimeout
		if deadline, ok := budgetCtx.Deadline(); ok {
			if left := time.Until(deadline); left < attemptTimeout {
				attemptTimeout = left
			}
		}
		if attemptTimeout <= 0 {
			break
		}
		attemptCtx, cancel := context.WithTimeout(budgetCtx, attemptTimeout)
		raw, err := s.mes(attemptCtx, config, http.MethodGet, path, nil)
		timedOut := attemptCtx.Err() != nil
		cancel()
		if err == nil {
			if attempt > 1 {
				s.log.Printf("INFO ipqc_lookup_retry_ok barcode=%s attempt=%d", input.Barcode, attempt)
			}
			var result lookupResult
			if json.Unmarshal(raw, &result) != nil {
				return result, errors.New("SMOM IPQC 条码响应无法解析")
			}
			return result, nil
		}
		lastErr = err
		lastTimedOut = timedOut
		// 只对超时重试：业务报错（条码不在工序等）重试没有意义。
		if !timedOut || attempt == smomLookupAttempts || budgetCtx.Err() != nil || ctx.Err() != nil {
			break
		}
		s.log.Printf("WARN ipqc_lookup_slow barcode=%s attempt=%d timeout=%s", input.Barcode, attempt, attemptTimeout)
	}
	if lastErr == nil {
		lastErr = errors.New("SMOM 条码查询失败")
	}
	if lastTimedOut && ctx.Err() == nil {
		return lookupResult{}, fmt.Errorf("SMOM 条码查询 %d 次累计超过 %d 秒未返回，请稍后重试",
			smomLookupAttempts, int(smomLookupBudget.Seconds()))
	}
	return lookupResult{}, lastErr
}

// publicItems 把接口返回的项目分组转成页面控件。
// 方案里的必填标记在 SMOM 后台无法勾选（现场大量方案 is_required=0），
// 因此不再按必填过滤：非必填项同样展示，只标注「选填」，留空提交时自动跳过。
func publicItems(groups [][]standard) []publicItem {
	items := make([]publicItem, 0, len(groups))
	for _, group := range groups {
		if len(group) == 0 {
			continue
		}
		items = append(items, toPublicItem(group))
	}
	return items
}

// markAutoItems 标出可以完全自动完成的项目：公式自动算、布尔项默认 OK、
// 重量项有历史均值。页面默认只留 Auto=false 的项目给现场填。
func markAutoItems(items []publicItem) {
	for i := range items {
		item := &items[i]
		switch {
		case item.Formula:
			item.Auto, item.AutoNote = true, "提交时由系统自动计算"
		case item.DataType == "boolean":
			item.Auto, item.AutoNote = true, "默认 OK"
		case item.Suggested != "":
			note := "按历史均值自动填 " + item.Suggested
			if item.SuggestedNote != "" {
				note += " · " + item.SuggestedNote
			}
			item.Auto, item.AutoNote = true, note
		}
	}
}

// suggestionsOf 收集自动项的取值，留给提交阶段兜底，页面不再回传这些项目。
func suggestionsOf(items []publicItem) map[int64]string {
	result := make(map[int64]string, len(items))
	for _, item := range items {
		if item.Auto && item.Suggested != "" {
			result[item.ItemID] = item.Suggested
		}
	}
	return result
}

func countManual(items []publicItem) int {
	n := 0
	for _, item := range items {
		if !item.Auto {
			n++
		}
	}
	return n
}

func toPublicItem(group []standard) publicItem {
	item := group[0]
	public := publicItem{ItemID: item.ItemID, ItemCode: item.ItemCode, ItemName: item.ItemName, DataType: item.DataType, Unit: item.Unit, Standard: standardText(group), Formula: item.FormulaID > 0, Optional: item.IsRequired != 1}
	for _, option := range item.WorkOrderOutputs {
		if strings.TrimSpace(option.MaterialCode) != "" {
			public.Options = append(public.Options, option.MaterialCode)
		}
	}
	return public
}

func standardText(group []standard) string {
	if len(group) == 0 {
		return ""
	}
	item := group[0]
	if item.DataType == "boolean" {
		return "OK / NG"
	}
	if item.FormulaID > 0 {
		return "提交时自动计算"
	}
	parts := make([]string, 0, len(group))
	for _, value := range group {
		min, minOK := number(value.MinVal)
		max, maxOK := number(value.MaxVal)
		if minOK && maxOK {
			label := strings.TrimSpace(value.LevelCode)
			if label != "" {
				label += " "
			}
			parts = append(parts, fmt.Sprintf("%s%g–%g", label, min, max))
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "；")
	}
	if item.StdValue != nil {
		return fmt.Sprint(item.StdValue)
	}
	return ""
}

func (s *server) submit(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input submitInput
	if err := decode(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if input.SubmitGapMS != nil {
		if *input.SubmitGapMS < 0 || *input.SubmitGapMS > 10000 {
			writeError(w, http.StatusBadRequest, errors.New("提交间隔须为 0 至 10000 毫秒"))
			return
		}
		gap := time.Duration(*input.SubmitGapMS) * time.Millisecond
		r = r.WithContext(context.WithValue(r.Context(), submitGapKey{}, gap))
	}
	config, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	input.DraftID = strings.TrimSpace(input.DraftID)
	s.mu.Lock()
	d, found := s.drafts[input.DraftID]
	s.mu.Unlock()
	if !found || time.Since(d.Created) > 30*time.Minute || d.Config.BaseURL != config.BaseURL || d.Config.TenantID != config.TenantID || d.Config.Token != config.Token {
		writeError(w, http.StatusConflict, errors.New("检验草稿已失效，请重新加载条码"))
		return
	}
	values := make(map[int64]valueInput, len(input.Values))
	for _, value := range input.Values {
		value.ActualValue = strings.TrimSpace(value.ActualValue)
		value.Remark = strings.TrimSpace(value.Remark)
		if value.ItemID <= 0 {
			writeError(w, http.StatusBadRequest, errors.New("检验项目编号无效"))
			return
		}
		values[value.ItemID] = value
	}
	actuals, err := s.resolveActuals(r.Context(), config, d, values)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	list := make([]map[string]any, 0, len(d.Items))
	failed := false
	grade, maxSeverity := "", -1.0
	for index, group := range d.Items {
		if len(group) == 0 {
			continue
		}
		item := group[0]
		actual, exists := actuals[item.ItemID]
		judged := judgedItem{}
		if exists {
			judged, err = s.judge(r.Context(), config, group, actual)
			if err != nil {
				writeError(w, http.StatusBadRequest, fmt.Errorf("%s：%w", firstNonEmpty(item.ItemName, item.ItemCode), err))
				return
			}
			if qualified, ok := judged.IsQualified.(int); ok && qualified == 0 {
				failed = true
				if judged.Severity > maxSeverity {
					grade, maxSeverity = judged.LevelName, judged.Severity
				}
			}
		}
		value := values[item.ItemID]
		list = append(list, map[string]any{
			"id": nil, "taskId": nil, "lineNo": index, "inspectionItemId": item.ItemID,
			"itemCode": item.ItemCode, "itemName": item.ItemName, "stdValue": item.StdValue,
			"upperLimit": item.MaxVal, "lowerLimit": item.MinVal, "actualValue": judged.ActualValue,
			"unit": item.Unit, "isQualified": judged.IsQualified, "defectId": judged.DefectID,
			"defectType": judged.DefectType, "defectName": judged.DefectName, "levelName": judged.LevelName,
			"defectQty": nil, "isKeyItem": item.IsKeyItem, "isRequired": item.IsRequired,
			"formulaId": nilIfZero(item.FormulaID), "remark": value.Remark,
		})
	}
	if grade == "" {
		grade, err = s.passGrade(r.Context(), config)
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
	}
	// 草稿可能是产品档案补录之前加载的，提交前再兜一次，避免 PRODUCT_NOT_EXISTS。
	if err := s.fillTaskProduct(r.Context(), config, &d.Task, d.Task.MaterialCode); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	payload := taskPayload(d)
	payload["inspectionGrade"] = grade
	payload["inspectionResult"] = map[bool]string{true: "NG", false: "OK"}[failed]
	payload["isPassed"] = map[bool]int{true: 0, false: 1}[failed]
	payload["inspectionQty"] = 1
	payload["qualedQty"] = map[bool]int{true: 0, false: 1}[failed]
	payload["unqualedQty"] = map[bool]int{true: 1, false: 0}[failed]
	payload["workstationId"] = d.WorkstationID
	payload["list"] = list
	// 现场手工指定了升阶方向就以它为准；否则先让 MES 自己选，失败再走自动匹配。
	if input.NextTaskID > 0 {
		payload["selectedProcessTaskId"] = input.NextTaskID
		if input.NextRouteID > 0 {
			payload["nextRouteId"] = input.NextRouteID
		}
		if input.NextProcessID > 0 {
			payload["nextProcessId"] = input.NextProcessID
		}
	}
	// create 之前先把责任记录"扫"进 MES，否则会报「未找到责任记录」。
	// 失败不阻断：没有这条记录时 MES 会在 create 里给出更准确的拒绝原因。
	if err := s.ensureResponsibility(r.Context(), config, d.Task.ProcessID, d.Task.ID, d.Responsibility); err != nil {
		s.log.Printf("WARN ipqc_responsibility_scan_failed barcode=%s processId=%d emp=%q error=%q", d.Barcode, d.Task.ProcessID, d.Responsibility.EmpCode, err)
	}
	// 复刻界面扫码：用条码+taskId+processId 调 lookup-by-code 把条码定位到检验工序。
	// 缺这一步 MES 会判「条码不能在当前工序操作」，即便条码本来就在该工序。
	if err := s.scanBarcodeIntoTask(r.Context(), config, d.Barcode, d.Task.ProcessID, d.Task.ID); err != nil {
		s.log.Printf("WARN ipqc_barcode_scan_failed barcode=%s processId=%d taskId=%d error=%q", d.Barcode, d.Task.ProcessID, d.Task.ID, err)
		status := http.StatusBadGateway
		if IsProcessMoved(err) {
			status = http.StatusConflict
		}
		writeError(w, status, err)
		return
	}
	// 同物料 + 同条码前缀视为同一批：这批的升阶分叉只需要选一次。
	groupKey := upgradeGroupKey(d.Task.MaterialCode, d.Barcode)
	raw, err := s.mesRetry(r.Context(), config, http.MethodPost, "/qms/process-inspection-task/create", payload)
	if err != nil && input.NextTaskID == 0 && isUpgradeAmbiguity(err.Error()) {
		options := s.resolveUpgradeOptions(r.Context(), config, parseUpgradeRefs(err.Error()))
		pick, picked := preferSameWorkOrder(options, d.SerialWoNo)
		if !picked {
			pick, picked = autoPickUpgrade(options)
		}
		if picked {
			// 同料号（可能多路线/多工单）：按 BOM 就是同一个目标，直接替现场选掉。
			s.log.Printf("INFO ipqc_upgrade_auto_pick barcode=%s taskId=%d material=%q routeName=%q woNo=%q candidates=%d",
				d.Barcode, pick.TaskID, pick.MaterialCode, pick.RouteName, pick.WoNo, len(options))
		} else if choice, remembered := s.rememberedUpgrade(groupKey); remembered {
			// 同批前面某个条码已经选过方向了，这里直接沿用，不再问第二遍。
			if matched, ok := matchUpgradeChoice(options, choice); ok {
				pick, picked = matched, true
				s.log.Printf("INFO ipqc_upgrade_reuse barcode=%s group=%s taskId=%d material=%q routeName=%q candidates=%d",
					d.Barcode, groupKey, pick.TaskID, pick.MaterialCode, pick.RouteName, len(options))
			}
		}
		if picked {
			payload["selectedProcessTaskId"] = pick.TaskID
			if pick.RouteID > 0 {
				payload["nextRouteId"] = pick.RouteID
			}
			if pick.ProcessID > 0 {
				payload["nextProcessId"] = pick.ProcessID
			}
			raw, err = s.mesRetry(r.Context(), config, http.MethodPost, "/qms/process-inspection-task/create", payload)
			if err == nil {
				s.rememberUpgrade(groupKey, pick)
			}
		}
		if err != nil && (!picked || isUpgradeAmbiguity(err.Error())) {
			// 候选全同料号（或压根没查到任务）时，自动选过还失败就不是「选哪个料号」
			// 的问题了。这时再抛一个料号全相同的选择框，现场只会看到一堆一样的选项
			// 却怎么选都失败（实测 62FK2466SBB55A-3 就是这种），所以直接把 MES
			// 的真实原因透出去。
			if code := distinctMaterialCount(options); code <= 1 {
				message := "按同料号自动升阶后 MES 仍拒绝：" + err.Error()
				if len(options) == 0 {
					message = "该条码无法自动升阶，MES 未返回可执行任务：" + err.Error()
				}
				// 自动选完方向后被判工序不匹配，八成是这批条码根本不在
				// 所选检验工序上（扫错工序 / 已被上一站流转走），把这句话说清楚，
				// 免得现场以为是程序坏了或者频率问题。
				if classifyMES(err) == mesKindProcessMoved {
					message = s.rejectedPosition(r.Context(), config, d, err)
				}
				s.log.Printf("WARN ipqc_upgrade_auto_failed barcode=%s options=%d materials=%d error=%q", d.Barcode, len(options), code, err)
				writeError(w, http.StatusConflict, errors.New(message))
				return
			}
			message := "该条码有多个不同料号的升阶方向，请选择目标料号后重试（同物料、同条码前缀的条码会沿用这一次选择）"
			s.log.Printf("WARN ipqc_upgrade_needs_selection barcode=%s options=%d error=%q", d.Barcode, len(options), err)
			writeJSON(w, http.StatusOK, map[string]any{
				"status": "needs_selection", "barcode": d.Barcode, "serialNo": d.SerialNo,
				"taskNo": d.Task.TaskNo, "woNo": d.Task.WoNo, "message": message, "options": options,
				"groupKey": groupKey,
			})
			return
		}
	}
	// 现场手工选了方向并且提交成功：记下来，同批后续条码不再重复问。
	if err == nil && input.NextTaskID > 0 {
		s.rememberUpgrade(groupKey, candidate{MaterialCode: input.NextMaterialCode, RouteID: input.NextRouteID, ProcessID: input.NextProcessID})
	}
	if err != nil {
		s.log.Printf("WARN ipqc_submit_failed barcode=%s taskNo=%q kind=%d error=%q", d.Barcode, d.Task.TaskNo, classifyMES(err), err)
		// 这句 MES 原话单独翻译一下：现场只看到它，容易以为是程序或频率问题。
		if classifyMES(err) == mesKindProcessMoved {
			writeError(w, http.StatusConflict, errors.New(s.rejectedPosition(r.Context(), config, d, err)))
			return
		}
		writeError(w, http.StatusBadGateway, err)
		return
	}
	var inspectionID any
	_ = json.Unmarshal(raw, &inspectionID)
	s.mu.Lock()
	delete(s.drafts, input.DraftID)
	s.mu.Unlock()
	s.log.Printf("INFO ipqc_completed processId=%d process=%q barcode=%s taskNo=%q inspectionId=%v result=%s durationMs=%d", d.Task.ProcessID, d.ProcessName, d.Barcode, d.Task.TaskNo, inspectionID, payload["inspectionResult"], time.Since(started).Milliseconds())
	writeJSON(w, http.StatusOK, map[string]any{"status": "success", "message": "IPQC 过站完成", "barcode": d.Barcode, "serialNo": d.SerialNo, "taskNo": d.Task.TaskNo, "woNo": d.Task.WoNo, "inspectionId": inspectionID, "inspectionResult": payload["inspectionResult"], "durationMs": time.Since(started).Milliseconds()})
}

func (s *server) explainPreflight(ctx context.Context, config smomauth.Config, input preflightInput, cause error) error {
	if strings.Contains(cause.Error(), "】进行【接收】") {
		return transfer.ExplainReceive(config, input.Barcode, cause)
	}
	if classifyMES(cause) != mesKindProcessMoved {
		return cause
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	raw, err := s.mes(ctx, config, http.MethodGet, "/mes/serial-no/getDataByScanCode?"+url.Values{"scanCode": {input.Barcode}}.Encode(), nil)
	var snapshot struct {
		Serial serial `json:"mesSerialNoRespVO"`
		Scan   serial `json:"sn"`
	}
	if err != nil || json.Unmarshal(raw, &snapshot) != nil {
		return cause
	}
	for _, current := range []serial{snapshot.Serial, snapshot.Scan} {
		if !strings.EqualFold(current.SerialNo, input.Barcode) || current.CurrentProcessID <= 0 {
			continue
		}
		return fmt.Errorf("所选工序 ID %d，MES 当前工序 %s（ID %d），状态 %s，工单 %s。%w",
			input.ProcessID, firstNonEmpty(current.CurrentProcessName, "—"), current.CurrentProcessID,
			firstNonEmpty(current.CurrentStatus, "—"), firstNonEmpty(current.WoNo, "—"), cause)
	}
	return cause
}

func (s *server) rejectedPosition(ctx context.Context, config smomauth.Config, d draft, cause error) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	raw, err := s.mes(ctx, config, http.MethodGet, "/mes/serial-no/getDataByScanCode?"+url.Values{"scanCode": {d.SerialNo}}.Encode(), nil)
	selected := firstNonEmpty(d.Task.ProcessName, d.ProcessName, strconv.FormatInt(d.Task.ProcessID, 10))
	message := fmt.Sprintf("MES 拒绝在 %s 提交检验（任务 %s）：%s", selected, d.Task.TaskNo, cause)
	var snapshot struct {
		Serial serial `json:"mesSerialNoRespVO"`
		Scan   serial `json:"sn"`
	}
	if err != nil || json.Unmarshal(raw, &snapshot) != nil {
		return message + "。暂未查到条码的实时工序。"
	}
	for _, current := range []serial{snapshot.Serial, snapshot.Scan} {
		if !strings.EqualFold(current.SerialNo, d.SerialNo) || current.CurrentProcessID <= 0 {
			continue
		}
		name := firstNonEmpty(current.CurrentProcessName, strconv.FormatInt(current.CurrentProcessID, 10))
		s.log.Printf("INFO ipqc_rejected_position barcode=%s currentProcessId=%d selectedProcessId=%d taskId=%d currentWo=%q taskWo=%q state=%q",
			d.Barcode, current.CurrentProcessID, d.Task.ProcessID, d.Task.ID, current.WoNo, d.Task.WoNo, current.CurrentStatus)
		message += fmt.Sprintf("。MES 实时位置：%s（工序 ID %d）", name, current.CurrentProcessID)
		if current.CurrentStatus != "" {
			message += "，状态 " + current.CurrentStatus
		}
		if current.CurrentProcessID == d.Task.ProcessID {
			message += "。实时工序与所选工序相同，请核对复检任务归属和返修回流状态。"
		}
		return message
	}
	return message + "。暂未查到条码的实时工序。"
}

func (s *server) resolveActuals(ctx context.Context, config smomauth.Config, d draft, values map[int64]valueInput) (map[int64]any, error) {
	actuals := make(map[int64]any, len(d.Items))
	formulas := make([]standard, 0)
	for _, group := range d.Items {
		if len(group) == 0 {
			continue
		}
		item := group[0]
		if item.FormulaID > 0 {
			formulas = append(formulas, item)
			continue
		}
		value := values[item.ItemID].ActualValue
		if value == "" && item.DataType == "boolean" {
			// ON/NG 项目默认合格：页面上不再展示这一类，漏传时一律按 OK 处理。
			value = "1"
		}
		if value == "" {
			if suggested, ok := d.Suggestions[item.ItemID]; ok && suggested != "" {
				// 重量等自动项不展示给现场，提交时用加载阶段算好的历史均值兜底。
				value = suggested
			}
		}
		if value == "" {
			if item.IsRequired == 1 {
				return nil, fmt.Errorf("%s 为必填项", firstNonEmpty(item.ItemName, item.ItemCode))
			}
			continue
		}
		switch item.DataType {
		case "number":
			n, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
				return nil, fmt.Errorf("%s 需要填写有效数字", firstNonEmpty(item.ItemName, item.ItemCode))
			}
			actuals[item.ItemID] = math.Round(n*10000) / 10000
		case "boolean":
			if value != "0" && value != "1" {
				return nil, fmt.Errorf("%s 请选择 OK 或 NG", firstNonEmpty(item.ItemName, item.ItemCode))
			}
			actuals[item.ItemID], _ = strconv.Atoi(value)
		default:
			actuals[item.ItemID] = value
		}
	}
	for len(formulas) > 0 {
		remaining := formulas[:0]
		progress := false
		for _, item := range formulas {
			value, ready, err := s.calculateFormula(ctx, config, d, item, actuals)
			if err != nil {
				return nil, fmt.Errorf("%s 自动计算失败：%w", firstNonEmpty(item.ItemName, item.ItemCode), err)
			}
			if !ready {
				remaining = append(remaining, item)
				continue
			}
			actuals[item.ItemID], progress = value, true
		}
		if !progress && len(remaining) > 0 {
			return nil, errors.New("公式项目缺少依赖值，请检查必填检验项目")
		}
		formulas = remaining
	}
	// 方案全是选填项时，页面允许留空；但一条结果都没有就提交，会生成只带结论、不带数据的过站记录，
	// 后面无法追溯，所以这里直接拦住。
	if len(actuals) == 0 {
		return nil, errors.New("请至少填写一项检验结果")
	}
	return actuals, nil
}

func (s *server) calculateFormula(ctx context.Context, config smomauth.Config, d draft, item standard, actuals map[int64]any) (float64, bool, error) {
	formulaID := item.FormulaID
	expression := ""
	if item.InspectionStdFormulaRespVO != nil {
		if item.InspectionStdFormulaRespVO.ID > 0 {
			formulaID = item.InspectionStdFormulaRespVO.ID
		}
		expression = item.InspectionStdFormulaRespVO.FormulaExpe
	}
	if formulaID <= 0 {
		return 0, false, errors.New("公式编号为空")
	}
	parameters := map[string]any{}
	for _, match := range localFormulaPattern.FindAllStringSubmatch(expression, -1) {
		itemID, _ := strconv.ParseInt(match[1], 10, 64)
		value, ok := actuals[itemID]
		if !ok {
			return 0, false, nil
		}
		parameters[match[0]] = value
	}
	references := make([]map[string]any, 0)
	seen := map[string]bool{}
	for _, match := range referenceFormulaPattern.FindAllStringSubmatch(expression, -1) {
		if seen[match[0]] {
			continue
		}
		seen[match[0]] = true
		processID, _ := strconv.ParseInt(match[1], 10, 64)
		itemID, _ := strconv.ParseInt(match[2], 10, 64)
		references = append(references, map[string]any{"variable": match[0], "processId": processID, "inspectionItemId": itemID})
	}
	body := map[string]any{"inspectionPlanId": d.Task.InspectionPlanResp.ID, "formulaId": formulaID, "serialNo": d.SerialNo, "woId": d.Task.WoID, "processId": d.Task.ProcessID, "parameters": parameters, "references": references}
	raw, err := s.mes(ctx, config, http.MethodPost, "/qms/process-inspection-task/calculate-formula", body)
	if err != nil {
		return 0, false, err
	}
	var result struct {
		Result any `json:"result"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return 0, false, errors.New("公式响应无法解析")
	}
	n, ok := number(result.Result)
	if !ok {
		return 0, false, errors.New("公式没有返回有效数字")
	}
	return math.Round(n*10000) / 10000, true, nil
}

func (s *server) judge(ctx context.Context, config smomauth.Config, group []standard, actual any) (judgedItem, error) {
	item := group[0]
	result := judgedItem{ActualValue: actual}
	switch item.DataType {
	case "boolean":
		value, ok := actual.(int)
		if !ok || (value != 0 && value != 1) {
			return result, errors.New("请选择 OK 或 NG")
		}
		result.IsQualified = value
		if value == 0 {
			result.DefectID, result.DefectType, result.DefectName, result.LevelName = nilIfZero(item.DefectID), item.DefectType, item.DefectName, item.LevelName
			result.Severity = pointerNumber(item.MinDefectSeverityScore)
		}
	case "number":
		value, ok := number(actual)
		if !ok {
			return result, errors.New("测量值不是有效数字")
		}
		result.ActualValue = value
		if strings.EqualFold(item.JudgmentMode, "RECORD_ONLY") {
			return result, nil
		}
		min, max, haveRange := rangeBounds(group)
		if haveRange && (value < min || value > max) {
			return result, fmt.Errorf("测量值 %g 超出允许范围 %g–%g", value, min, max)
		}
		std, stdOK := number(item.StdValue)
		if stdOK && value == std {
			result.IsQualified = 1
			return result, nil
		}
		matched, ok := matchingStandard(group, value)
		if !ok {
			return result, errors.New("测量值没有匹配到检验等级范围")
		}
		below := stdOK && value <= std
		defectID, defectName, severity := matched.MaxDefectID, matched.MaxDefectIDName, pointerNumber(matched.MaxDefectSeverityScore)
		if below {
			defectID, defectName, severity = matched.MinDefectID, matched.MinDefectIDName, pointerNumber(matched.MinDefectSeverityScore)
		}
		qualified := 1
		if defectID > 0 {
			valueRaw, err := s.mes(ctx, config, http.MethodGet, "/qms/process-inspection-task/getResultByDefectName?"+url.Values{"defectId": {strconv.FormatInt(defectID, 10)}}.Encode(), nil)
			if err != nil {
				return result, err
			}
			if json.Unmarshal(valueRaw, &qualified) != nil || (qualified != 0 && qualified != 1) {
				return result, errors.New("缺陷判定响应无效")
			}
		}
		result.IsQualified, result.LevelName, result.Severity = qualified, matched.LevelName, severity
		if qualified == 0 {
			result.DefectID, result.DefectType, result.DefectName = defectID, matched.DefectType, defectName
		}
	case "enums":
		value := strings.TrimSpace(fmt.Sprint(actual))
		if item.OptionSource == "WORK_ORDER_OUTPUT_MATERIALS" {
			valid := false
			for _, option := range item.WorkOrderOutputs {
				if option.MaterialCode == value {
					valid = true
					break
				}
			}
			if !valid {
				return result, errors.New("请选择有效的最终物料")
			}
		}
		result.ActualValue, result.IsQualified = value, 1
	default:
		result.IsQualified = 1
	}
	return result, nil
}

// fillTaskProduct 补上检验任务缺失的产品档案。
// 阶段接收后生成的新工单，其 process_task.product_id 是空的（实测
// GD20261233700012/14 全为 NULL），直接提交 MES 会返回
// trans_key=PRODUCT_NOT_EXISTS（页面提示「产品不存在」）。
// 这里按工单料号回查 edm_product，把产品 ID/名称补进草稿。
func (s *server) fillTaskProduct(ctx context.Context, config smomauth.Config, t *task, fallbackMaterialCode string) error {
	if t.ProductID > 0 {
		return nil
	}
	materialCode := firstNonEmpty(t.MaterialCode, fallbackMaterialCode)
	if materialCode == "" {
		return errors.New("工单没有料号，无法确定产品档案")
	}
	raw, err := s.mes(ctx, config, http.MethodGet, "/edm/product/list?"+url.Values{"productCode": {materialCode}}.Encode(), nil)
	if err != nil {
		return err
	}
	var items []struct {
		ID          int64  `json:"id"`
		ProductCode string `json:"productCode"`
		ProductName string `json:"productName"`
		ProductSpec string `json:"productSpec"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return errors.New("SMOM 产品档案响应无法解析")
	}
	if len(items) == 0 {
		return fmt.Errorf("料号 %s 未维护产品档案，MES 会以「产品不存在」拒绝提交", materialCode)
	}
	t.ProductID = items[0].ID
	t.ProductCode = items[0].ProductCode
	t.ProductName = items[0].ProductName
	t.ProductSpec = items[0].ProductSpec
	return nil
}

func distinctMaterialCount(options []candidate) int {
	materials := make(map[string]bool, len(options))
	for _, item := range options {
		if code := strings.TrimSpace(item.MaterialCode); code != "" {
			materials[code] = true
		}
	}
	return len(materials)
}

// responsibilityWithCode 补上员工/班组编码：扫码登记责任记录要用编码，
// 而自动过站只拿到 empId。这里用兜底名单（读库）把编码找回来。
func (s *server) responsibilityWithCode(ctx context.Context, config smomauth.Config, item responsibility) responsibility {
	if strings.TrimSpace(item.EmpCode) != "" || strings.TrimSpace(item.TeamCode) != "" {
		return item
	}
	if item.EmpID == nil && item.TeamID == nil {
		return item
	}
	for _, known := range s.fallbackInspectors(ctx, config) {
		if item.EmpID != nil && known.EmpID != nil && *known.EmpID == *item.EmpID {
			item.EmpCode = known.EmpCode
			if item.PieceCode == "" {
				item.PieceCode = known.PieceCode
			}
			return item
		}
	}
	return item
}

// ensureResponsibility 让 MES 认这份责任记录。
// SMOM 的责任记录不是配置出来的，而是「扫员工码 / 扫工种码」时登记的：
// 不扫，/mes/serial-no/emp-piece/list 对这个工序就是空数组，create 会报
// 「未找到责任记录，请先扫描员工或团队，以及工种」。
// 这里的扫码与现场手动扫一次等价，顺带让列表里出现这名检验员。
func (s *server) ensureResponsibility(ctx context.Context, config smomauth.Config, processID, taskID int64, item responsibility) error {
	code := strings.TrimSpace(item.EmpCode)
	if code == "" {
		code = strings.TrimSpace(item.TeamCode)
	}
	if code == "" || processID <= 0 {
		return nil
	}
	values := url.Values{"inputCode": {code}, "processId": {strconv.FormatInt(processID, 10)}}
	if taskID > 0 {
		values.Set("taskId", strconv.FormatInt(taskID, 10))
	}
	_, err := s.mes(ctx, config, http.MethodGet, "/mes/serial-no/lookup-by-code?"+values.Encode(), nil)
	if err != nil && strings.Contains(err.Error(), "已经加入当前工序的责任记录，请勿重复扫描") {
		return nil
	}
	return err
}

// scanBarcodeIntoTask 复刻 SMOM IPQC 页面扫码的前端动作。
// 界面在 create 之前会先用「条码 + taskId + processId」调一次 lookup-by-code，
// 把条码定位到当前检验工序/检验任务；工作台此前只扫了员工码登记责任记录，
// 没扫条码本身，MES 就认为条码不在当前检验工序，create 被拒「不能在当前工序操作」。
func (s *server) scanBarcodeIntoTask(ctx context.Context, config smomauth.Config, barcode string, processID, taskID int64) error {
	barcode = strings.TrimSpace(barcode)
	if barcode == "" || processID <= 0 || taskID <= 0 {
		return errors.New("扫码所需的条码、工序或任务无效")
	}
	values := url.Values{
		"inputCode": {barcode},
		"taskId":    {strconv.FormatInt(taskID, 10)},
		"processId": {strconv.FormatInt(processID, 10)},
	}
	_, err := s.mes(ctx, config, http.MethodGet, "/mes/serial-no/lookup-by-code?"+values.Encode(), nil)
	return err
}

// firstNonZero 取第一个非零值，用于「现场指定 > MES 指定 > 任务本身」的兜底。
func firstNonZero(values ...int64) int64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func taskPayload(d draft) map[string]any {
	t := d.Task
	result := map[string]any{
		"id": t.ID, "taskNo": t.TaskNo, "woId": t.WoID, "woNo": t.WoNo, "orderNo": emptyNil(t.OrderNo),
		"productId": t.ProductID, "productCode": emptyNil(t.ProductCode), "productName": emptyNil(t.ProductName),
		"productModel": emptyNil(t.ProductModel), "productSpec": emptyNil(t.ProductSpec), "materialId": t.MaterialID,
		"materialCode": emptyNil(t.MaterialCode), "materialName": emptyNil(t.MaterialName), "materialSpec": emptyNil(t.MaterialSpec),
		"routeId": t.RouteID, "routeName": emptyNil(t.RouteName), "routeProcessId": t.RouteProcessID,
		"processId": t.ProcessID, "processName": t.ProcessName, "batchNo": emptyNil(t.BatchNo), "serialNo": d.SerialNo,
		"unitId": t.UnitID, "unitName": emptyNil(t.UnitName), "inspectionPlanId": t.InspectionPlanResp.ID,
		"planName": t.InspectionPlanResp.PlanName, "planCode": t.InspectionPlanResp.PlanCode, "planVer": t.InspectionPlanResp.PlanVer,
		"inspectorId": pointerValue(d.Responsibility.EmpID), "inspectorName": emptyNil(d.Responsibility.EmpName),
		"teamId": pointerValue(d.Responsibility.TeamID), "workTypeId": pointerValue(d.Responsibility.PieceID), "workTypeName": emptyNil(d.Responsibility.PieceName),
	}
	if d.SelectedTaskID > 0 {
		result["selectedProcessTaskId"] = d.SelectedTaskID
	}
	return result
}

func (s *server) passGrade(ctx context.Context, config smomauth.Config) (string, error) {
	key := config.BaseURL + "|" + config.TenantID
	s.mu.Lock()
	grade := s.grades[key]
	s.mu.Unlock()
	if grade != "" {
		return grade, nil
	}
	raw, err := s.mes(ctx, config, http.MethodGet, "/edm/defect-level/list?status=1", nil)
	if err != nil {
		return "", err
	}
	var items []struct {
		LevelCode string `json:"levelCode"`
		LevelName string `json:"levelName"`
		SortOrder int    `json:"sortOrder"`
	}
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return "", errors.New("无法读取 IPQC 合格等级")
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].SortOrder < items[j].SortOrder })
	grade = items[0].LevelName
	for _, item := range items {
		if strings.EqualFold(item.LevelCode, "A") {
			grade = item.LevelName
			break
		}
	}
	s.mu.Lock()
	s.grades[key] = grade
	s.mu.Unlock()
	return grade, nil
}

func rangeBounds(group []standard) (float64, float64, bool) {
	min, max, ok := math.Inf(1), math.Inf(-1), false
	for _, item := range group {
		low, lowOK := number(item.MinVal)
		high, highOK := number(item.MaxVal)
		if !lowOK || !highOK {
			continue
		}
		ok = true
		if low < min {
			min = low
		}
		if high > max {
			max = high
		}
	}
	return min, max, ok
}

func matchingStandard(group []standard, value float64) (standard, bool) {
	ordered := append([]standard(nil), group...)
	sort.SliceStable(ordered, func(i, j int) bool {
		iMin, iMinOK := number(ordered[i].MinVal)
		iMax, iMaxOK := number(ordered[i].MaxVal)
		jMin, jMinOK := number(ordered[j].MinVal)
		jMax, jMaxOK := number(ordered[j].MaxVal)
		if !iMinOK || !iMaxOK {
			return false
		}
		if !jMinOK || !jMaxOK {
			return true
		}
		return iMax-iMin < jMax-jMin
	})
	for _, item := range ordered {
		min, minOK := number(item.MinVal)
		max, maxOK := number(item.MaxVal)
		if minOK && maxOK && value >= min && value <= max {
			return item, true
		}
	}
	return standard{}, false
}

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	default:
		return 0, false
	}
}

func pointerNumber(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func nilIfZero(value int64) any {
	if value == 0 {
		return nil
	}
	return value
}

func pointerValue(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func emptyNil(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func (s *server) mes(ctx context.Context, config smomauth.Config, method, path string, body any) (json.RawMessage, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, config.BaseURL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+config.Token)
	req.Header.Set("tenant-id", config.TenantID)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s 请求失败：%w", path, err)
	}
	defer response.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	var result envelope
	if readErr != nil {
		return nil, fmt.Errorf("SMOM 响应读取失败（HTTP %d · %s）：%v", response.StatusCode, path, readErr)
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		snippet := strings.TrimSpace(string(raw))
		if snippet == "" {
			snippet = "响应体为空"
		}
		if len(snippet) > 160 {
			snippet = snippet[:160] + "…"
		}
		snippet = strings.Join(strings.Fields(snippet), " ")
		return nil, fmt.Errorf("SMOM 返回无法解析（HTTP %d · %s）：%s", response.StatusCode, path, snippet)
	}
	if response.StatusCode != http.StatusOK || result.Code != 0 {
		// 结构化保留 code/trans_key/HTTP 状态/路径，上层按语义判定而不是按中文文案猜。
		bizErr := smomclient.NewBusinessError(result.Code, result.Msg, response.StatusCode, path)
		if !strings.Contains(bizErr.Msg, "（HTTP") {
			bizErr.Msg += fmt.Sprintf("（HTTP %d · %s）", response.StatusCode, path)
		}
		if response.StatusCode == http.StatusTooManyRequests || isRateLimited(errors.New(bizErr.Msg)) {
			return nil, fmt.Errorf("%w：%s", errRateLimited, bizErr.Msg)
		}
		return nil, bizErr
	}
	return result.Data, nil
}

// submitGap 是未指定页面间隔的调用者（包括自动过站）的默认值。
const submitGap = 400 * time.Millisecond

type submitGapKey struct{}

var submitPace struct {
	mu   sync.Mutex
	last time.Time
	gap  time.Duration
}

func waitSubmitPace(ctx context.Context) error {
	gap, ok := ctx.Value(submitGapKey{}).(time.Duration)
	if !ok {
		gap = submitGap
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		submitPace.mu.Lock()
		now := time.Now()
		delay := submitPace.last.Add(max(gap, submitPace.gap)).Sub(now)
		if delay <= 0 {
			submitPace.last, submitPace.gap = now, gap
			submitPace.mu.Unlock()
			return nil
		}
		submitPace.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// createIdemTTL 是检验提交幂等结果的保留窗口。整批重跑/补跑常发生在几十分钟内，
// 这段时间内同一个「任务+条码」的成功提交只真正写一次 MES。
const createIdemTTL = 30 * time.Minute

type createIdemEntry struct {
	Result json.RawMessage
	At     time.Time
}

var (
	createIdemMu     sync.Mutex
	createIdemCache  = map[string]createIdemEntry{}
	createIdemFlight = map[string]chan struct{}{} // 同一 key 的并发提交，只放一个真正去写
)

// createIdemKey 用「服务地址 + 任务 + 条码」做幂等键。
// 必须包级全局：AutoInspect 每条都会新建一个 server，放字段里跨条码不生效。
func createIdemKey(config smomauth.Config, body any) string {
	payload, ok := body.(map[string]any)
	if !ok {
		return ""
	}
	id, idOK := payload["id"]
	serial, serialOK := payload["serialNo"]
	if !idOK || !serialOK {
		return ""
	}
	return fmt.Sprintf("%q|%q|%v|%v", config.BaseURL, config.TenantID, id, serial)
}

// idemBegin 返回三种结果：
//   - 缓存命中：result!=nil，wait==nil —— 直接用 result
//   - 别人在写：wait!=nil —— 等它结束再重试本流程
//   - 我来写：result==nil，wait==nil —— 占坑后真正 POST
func idemBegin(key string) (result json.RawMessage, wait chan struct{}) {
	if key == "" {
		return nil, nil
	}
	createIdemMu.Lock()
	defer createIdemMu.Unlock()
	if e, ok := createIdemCache[key]; ok {
		if time.Since(e.At) <= createIdemTTL {
			return e.Result, nil
		}
		delete(createIdemCache, key)
	}
	if ch, ok := createIdemFlight[key]; ok {
		return nil, ch
	}
	createIdemFlight[key] = make(chan struct{})
	return nil, nil
}

// idemFinish 写入成功结果并放行所有等待者；失败时只放行，不写缓存。
func idemFinish(key string, result json.RawMessage) {
	if key == "" {
		return
	}
	createIdemMu.Lock()
	defer createIdemMu.Unlock()
	if result != nil {
		if len(createIdemCache) > 512 {
			for k, e := range createIdemCache {
				if time.Since(e.At) > createIdemTTL {
					delete(createIdemCache, k)
				}
			}
		}
		createIdemCache[key] = createIdemEntry{Result: append(json.RawMessage(nil), result...), At: time.Now()}
	}
	if ch, ok := createIdemFlight[key]; ok {
		delete(createIdemFlight, key)
		close(ch)
	}
}

// mesRetry 在「被限流」时按 1.5s / 3s 退避重试，最多 3 次。
// 只重试限流类错误：这类请求 MES 没落库；超时等不确定结果一律不重试，
// 否则 create 被重放会在 MES 里写出重复检验记录。
// create 额外做幂等：窗口内同一「任务+条码」的成功提交直接返回缓存结果。
func (s *server) mesRetry(ctx context.Context, config smomauth.Config, method, path string, body any) (json.RawMessage, error) {
	const attempts = 3
	isCreate := method == http.MethodPost && strings.Contains(path, "process-inspection-task/create")
	idemKey := ""
	var createResult json.RawMessage
	if isCreate {
		idemKey = createIdemKey(config, body)
		// 幂等：缓存命中直接返回；同一 key 的并发提交只放一个真正去写。
		for {
			cached, wait := idemBegin(idemKey)
			if cached != nil {
				s.log.Printf("INFO ipqc_create_idem_hit key=%s", idemKey)
				return cached, nil
			}
			if wait == nil {
				break // 占坑成功，我来写
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-wait: // 等前面的写完，再查一次缓存
			}
		}
		defer func() { idemFinish(idemKey, createResult) }()
	}
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if isCreate {
			if err := waitSubmitPace(ctx); err != nil {
				return nil, err
			}
		}
		raw, err := s.mes(ctx, config, method, path, body)
		if err == nil {
			if isCreate {
				createResult = raw
			}
			return raw, nil
		}
		lastErr = err
		if !isRateLimited(err) || attempt == attempts {
			break
		}
		delay := time.Duration(1500*attempt) * time.Millisecond
		s.log.Printf("WARN smom_rate_limited attempt=%d/%d path=%s error=%q wait=%s", attempt, attempts, path, err, delay)
		select {
		case <-ctx.Done():
			return nil, lastErr
		case <-time.After(delay):
		}
	}
	return nil, lastErr
}

func decode(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("请求格式错误")
	}
	return nil
}

func randomID() (string, error) { return smomclient.RandomIDErr(24) }

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	smomclient.WriteJSON(w, status, value)
}
