package flowcompare

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"smom-helper-workbench/internal/appconfig"
	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
)

// shortcut: 单个条码最多读取 50 页追溯记录；现场出现超过一万笔时改为前端按页加载。
const maxTracePages = 50

//go:embed web/index.html
var webFiles embed.FS

type configProvider interface {
	Config(*http.Request) (smomauth.Config, bool)
}

type server struct {
	auth      configProvider
	client    *http.Client
	log       *log.Logger
	legacyURL string
}

type sourceState struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type smomResult struct {
	sourceState
	SerialNo           string             `json:"serialNo,omitempty"`
	ProductCode        string             `json:"productCode,omitempty"`
	ProductName        string             `json:"productName,omitempty"`
	MaterialCode       string             `json:"materialCode,omitempty"`
	WorkOrder          string             `json:"workOrder,omitempty"`
	CurrentProcess     string             `json:"currentProcess,omitempty"`
	CurrentWorkstation string             `json:"currentWorkstation,omitempty"`
	NextProcess        string             `json:"nextProcess,omitempty"`
	NextProcessSource  string             `json:"nextProcessSource,omitempty"`
	CurrentReported    bool               `json:"currentReported,omitempty"`
	NextReported       bool               `json:"nextReported,omitempty"`
	MoldingTransferred bool               `json:"moldingTransferred,omitempty"`
	ProductStatus      string             `json:"productStatus,omitempty"`
	QualityStatus      string             `json:"qualityStatus,omitempty"`
	Equipment          string             `json:"equipment,omitempty"`
	Mold               string             `json:"mold,omitempty"`
	RouteName          string             `json:"routeName,omitempty"`
	ProductionHistory  []productionRow    `json:"productionHistory,omitempty"`
	FlowRecords        []flowRecord       `json:"flowRecords,omitempty"`
	FlowTotal          int                `json:"flowTotal"`
	FlowError          string             `json:"flowError,omitempty"`
	Inspections        []inspectionRecord `json:"inspections,omitempty"`
	InspectionTotal    int                `json:"inspectionTotal"`
	InspectionError    string             `json:"inspectionError,omitempty"`
	QualityNodeCount   int                `json:"qualityNodeCount"`
	ReworkCount        int                `json:"reworkCount"`
	LastChangeTime     int64              `json:"lastChangeTime,omitempty"`
}

type productionRow struct {
	Seq         int     `json:"seq"`
	WorkOrder   string  `json:"workOrder"`
	Process     string  `json:"process"`
	ReportTime  int64   `json:"reportTime"`
	Operator    string  `json:"operator"`
	Workstation string  `json:"workstation"`
	Equipment   string  `json:"equipment"`
	Status      string  `json:"status"`
	Quality     string  `json:"quality"`
	ReportNo    string  `json:"reportNo"`
	ReportQty   float64 `json:"reportQty"`
}

type flowRecord struct {
	OperationTime   int64  `json:"operationTime"`
	FlowType        string `json:"flowType"`
	FlowTypeName    string `json:"flowTypeName"`
	WorkOrder       string `json:"workOrder"`
	MaterialCode    string `json:"materialCode"`
	MaterialName    string `json:"materialName"`
	Process         string `json:"process"`
	Operator        string `json:"operator"`
	Workshop        string `json:"workshop"`
	QualityStatus   string `json:"qualityStatus"`
	TransferInTime  int64  `json:"transferInTime,omitempty"`
	TransferOutTime int64  `json:"transferOutTime,omitempty"`
}

type inspectionRecord struct {
	InspectionTime int64            `json:"inspectionTime"`
	InspectionType string           `json:"inspectionType"`
	Process        string           `json:"process"`
	TaskNo         string           `json:"taskNo"`
	PlanName       string           `json:"planName"`
	Result         string           `json:"result"`
	Inspector      string           `json:"inspector"`
	SourceType     string           `json:"sourceType"`
	InspectionQty  float64          `json:"inspectionQty"`
	QualifiedQty   float64          `json:"qualifiedQty"`
	UnqualifiedQty float64          `json:"unqualifiedQty"`
	ItemDone       int              `json:"itemDone"`
	ItemTotal      int              `json:"itemTotal"`
	TaskStatus     string           `json:"taskStatus,omitempty"`
	Workstation    string           `json:"workstation,omitempty"`
	DetailError    string           `json:"detailError,omitempty"`
	Items          []inspectionItem `json:"items,omitempty"`
}

type inspectionItem struct {
	Code          string `json:"code"`
	Name          string `json:"name"`
	Method        string `json:"method"`
	Tool          string `json:"tool"`
	StandardValue string `json:"standardValue"`
	UpperLimit    string `json:"upperLimit"`
	LowerLimit    string `json:"lowerLimit"`
	ActualValue   string `json:"actualValue"`
	Unit          string `json:"unit"`
	Qualified     int    `json:"qualified"`
	KeyItem       int    `json:"keyItem"`
	DefectType    string `json:"defectType"`
	DefectQty     int    `json:"defectQty"`
	Remark        string `json:"remark"`
}

type legacyResult struct {
	sourceState
	CurrentProcess string           `json:"currentProcess,omitempty"`
	Status         string           `json:"status,omitempty"`
	StartProcess   string           `json:"startProcess,omitempty"`
	Transfers      []legacyTransfer `json:"transfers,omitempty"`
	Inspections    []legacyInspect  `json:"inspections,omitempty"`
	Messages       []string         `json:"messages,omitempty"`
}

type legacyTransfer struct {
	From        string `json:"from"`
	To          string `json:"to"`
	Received    string `json:"received"`
	OutTime     string `json:"outTime"`
	ReceiveTime string `json:"receiveTime"`
}

type legacyInspect struct {
	Process string `json:"process"`
	Result  string `json:"result"`
	Reason  string `json:"reason"`
	Time    string `json:"time"`
}

type comparison struct {
	Field string `json:"field"`
	State string `json:"state"`
	SMOM  string `json:"smom"`
	Old   string `json:"old"`
	Hint  string `json:"hint"`
}

type searchResponse struct {
	Code        string       `json:"code"`
	QueriedAt   time.Time    `json:"queriedAt"`
	SMOM        smomResult   `json:"smom"`
	Legacy      legacyResult `json:"legacy"`
	Comparisons []comparison `json:"comparisons"`
}

func Handler(auth *smomauth.Store, appLog *log.Logger, client *http.Client) http.Handler {
	s := &server{auth: auth, log: appLog, client: client, legacyURL: appconfig.Load().LegacyFlow.URL}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.index)
	mux.HandleFunc("POST /api/search", s.search)
	return mux
}

func (s *server) index(w http.ResponseWriter, _ *http.Request) {
	body, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "页面加载失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body)
}

func (s *server) search(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Code string `json:"code"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil {
		writeError(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	input.Code = strings.TrimSpace(input.Code)
	if input.Code == "" || len(input.Code) > 80 || strings.IndexFunc(input.Code, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		writeError(w, http.StatusBadRequest, errors.New("请输入有效的条码或流程卡号"))
		return
	}
	config, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	result := searchResponse{Code: input.Code, QueriedAt: time.Now()}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		result.SMOM = s.querySMOM(ctx, config, input.Code)
	}()
	go func() {
		defer wg.Done()
		result.Legacy = s.queryLegacy(ctx, input.Code)
	}()
	wg.Wait()
	result.Comparisons = compare(result.SMOM, result.Legacy)
	s.log.Printf("INFO flow_card_compared code=%s smom=%t legacy=%t smomSteps=%d legacyTransfers=%d", input.Code, result.SMOM.OK, result.Legacy.OK, len(result.SMOM.ProductionHistory), len(result.Legacy.Transfers))
	writeJSON(w, http.StatusOK, result)
}

func (s *server) querySMOM(ctx context.Context, config smomauth.Config, code string) smomResult {
	var resolved struct {
		TraceType string `json:"traceType"`
		TraceCode string `json:"traceCode"`
	}
	if err := s.mes(ctx, config, "/trc/trace-resolve/resolve?"+url.Values{"queryCode": {code}}.Encode(), &resolved); err != nil {
		return smomResult{sourceState: sourceState{Error: err.Error()}}
	}
	if resolved.TraceType != "SERIAL" || resolved.TraceCode == "" {
		return smomResult{sourceState: sourceState{Error: "SMOM 未识别为产品序列号"}}
	}
	var detail smomDetail
	if err := s.mes(ctx, config, "/trc/serial-trace/detail?"+url.Values{"serialNo": {resolved.TraceCode}}.Encode(), &detail); err != nil {
		return smomResult{sourceState: sourceState{Error: err.Error()}}
	}
	result := smomResult{
		sourceState: sourceState{OK: true}, SerialNo: detail.SerialNo,
		ProductCode: detail.Product.ProductCode, ProductName: detail.Product.ProductName,
		MaterialCode: detail.BusinessPosition.MaterialCode, WorkOrder: detail.BusinessPosition.WorkOrder.WoNo,
		CurrentProcess:     first(detail.BusinessPosition.ProcessName, detail.Product.CurrentProcessName),
		CurrentWorkstation: first(detail.BusinessPosition.WorkstationName, detail.Product.CurrentWorkstationName),
		ProductStatus:      detail.Product.ProductStatusName,
		QualityStatus:      detail.Product.QualityStatusName, Equipment: detail.BusinessPosition.EquipmentName,
		Mold: detail.BusinessPosition.MoldName, RouteName: detail.BusinessPosition.RouteName,
		QualityNodeCount: detail.Summary.QualityNodeCount, ReworkCount: detail.Summary.ReworkCount,
		LastChangeTime: detail.BusinessPosition.LastChangeTime,
	}
	result.ProductionHistory = make([]productionRow, 0, len(detail.ProductionHistory))
	for _, item := range detail.ProductionHistory {
		result.ProductionHistory = append(result.ProductionHistory, productionRow{Seq: item.Seq, WorkOrder: item.WoNo, Process: item.ProcessName, ReportTime: item.ReportTime, Operator: item.OperatorName, Workstation: item.WorkstationName, Equipment: item.EqptName, Status: item.StatusName, Quality: item.QualityName, ReportNo: item.ReportNo, ReportQty: item.ReportQty})
	}
	var wg sync.WaitGroup
	wg.Add(3)
	var liveNext string
	go func() {
		defer wg.Done()
		liveNext = s.queryNextProcess(ctx, config, resolved.TraceCode)
	}()
	go func() {
		defer wg.Done()
		records, total, queryErr := s.queryFlows(ctx, config, resolved.TraceCode)
		result.FlowRecords, result.FlowTotal = records, total
		if queryErr != nil {
			result.FlowError = queryErr.Error()
		}
	}()
	go func() {
		defer wg.Done()
		records, total, queryErr := s.queryInspections(ctx, config, resolved.TraceCode)
		result.Inspections, result.InspectionTotal = records, total
		if queryErr != nil {
			result.InspectionError = queryErr.Error()
		}
	}()
	wg.Wait()
	result.resolveNextProcess(liveNext, detail.Product.NextProcessName)
	return result
}

func (s *server) queryNextProcess(ctx context.Context, config smomauth.Config, serialNo string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var data any
	path := "/mes/serial-no/getDataByScanCode?" + url.Values{"scanCode": {serialNo}}.Encode()
	if err := s.mes(ctx, config, path, &data); err != nil {
		return ""
	}
	var matches []string
	var visit func(any, bool)
	visit = func(value any, exact bool) {
		switch node := value.(type) {
		case map[string]any:
			if serial, _ := node["serialNo"].(string); serial != "" {
				exact = strings.EqualFold(strings.TrimSpace(serial), serialNo)
			}
			if name, _ := node["nextProcessName"].(string); exact && strings.TrimSpace(name) != "" {
				matches = append(matches, strings.TrimSpace(name))
			}
			for _, child := range node {
				visit(child, false)
			}
		case []any:
			for _, child := range node {
				visit(child, false)
			}
		}
	}
	visit(data, true)
	name := ""
	for _, candidate := range matches {
		if name != "" && processNameKey(candidate) != processNameKey(name) {
			return ""
		}
		if name == "" || candidate < name {
			name = candidate
		}
	}
	return name
}

func (s *smomResult) resolveNextProcess(live, trace string) {
	s.NextProcess = first(live, trace)
	s.markPositionHistory()
	if live != "" && !s.NextReported && !(s.MoldingTransferred && processNameKey(live) == "入模成型") {
		s.NextProcessSource = "MES 条码实时查询"
		return
	}
	s.NextProcess = ""
	if next := s.nextPendingHistory(); next != "" && !(s.MoldingTransferred && processNameKey(next) == "入模成型") {
		s.NextProcess, s.NextProcessSource = next, "同工单生产履历"
		return
	}
	s.NextProcessSource = "待确认"
}

func (s smomResult) nextPendingHistory() string {
	workOrder := strings.TrimSpace(s.WorkOrder)
	if workOrder == "" || s.ReworkCount > 0 {
		return ""
	}
	latestCompleted := 0
	for _, row := range s.ProductionHistory {
		if strings.TrimSpace(row.WorkOrder) == workOrder && row.reported() {
			latestCompleted = max(latestCompleted, row.Seq)
		}
	}
	if latestCompleted == 0 {
		return ""
	}
	var candidate *productionRow
	for i := range s.ProductionHistory {
		row := &s.ProductionHistory[i]
		if strings.TrimSpace(row.WorkOrder) == workOrder && row.Seq == latestCompleted+1 {
			if candidate != nil {
				return ""
			}
			candidate = row
		}
	}
	if candidate != nil {
		switch strings.TrimSpace(candidate.Status) {
		case "待开工", "待报工", "待检验", "待接收", "待移转", "待转出":
			return strings.TrimSpace(candidate.Process)
		}
	}
	return ""
}

func (s *smomResult) markPositionHistory() {
	workOrder := strings.TrimSpace(s.WorkOrder)
	// A previous report can still appear in the history after a rework return.
	if workOrder == "" || s.ReworkCount > 0 {
		return
	}
	current, next := processNameKey(s.CurrentProcess), processNameKey(s.NextProcess)
	for _, row := range s.ProductionHistory {
		if strings.TrimSpace(row.WorkOrder) != workOrder || !row.reported() {
			continue
		}
		name := processNameKey(row.Process)
		if name != "" {
			s.CurrentReported = s.CurrentReported || name == current
			s.NextReported = s.NextReported || name == next
		}
	}
	if current != "入模成型" && next != "入模成型" {
		return
	}
	for _, row := range s.FlowRecords {
		if strings.TrimSpace(row.WorkOrder) == workOrder && row.TransferOutTime > 0 && isMoldingTransferOut(row.Process) {
			s.MoldingTransferred = true
			break
		}
	}
}

func isMoldingTransferOut(process string) bool {
	name := processNameKey(process)
	return strings.HasPrefix(name, "成型") && !strings.Contains(name, "接收") &&
		(strings.Contains(name, "移转") || strings.Contains(name, "移轉") || strings.Contains(name, "转出") || strings.Contains(name, "轉出"))
}

func (r productionRow) reported() bool {
	switch strings.TrimSpace(r.Status) {
	case "已完成", "已完工", "已報工", "已报工", "报工完成", "報工完成":
		return true
	case "", "已审核", "已審核":
		return r.ReportTime > 0 && strings.TrimSpace(r.ReportNo) != ""
	default:
		return false
	}
}

func processNameKey(value string) string {
	value = strings.TrimSpace(value)
	if index := strings.IndexAny(value, "(（"); index >= 0 && !strings.ContainsFunc(value[index:], func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		return strings.TrimSpace(value[:index])
	}
	return value
}

func (s *server) queryFlows(ctx context.Context, config smomauth.Config, serialNo string) ([]flowRecord, int, error) {
	type rawFlow struct {
		OperationTime   int64  `json:"operationTime"`
		FlowType        string `json:"flowType"`
		FlowTypeName    string `json:"flowTypeName"`
		WoNo            string `json:"woNo"`
		MaterialCode    string `json:"materialCode"`
		MaterialName    string `json:"materialName"`
		ProcessName     string `json:"processName"`
		OperatorName    string `json:"operatorName"`
		WorkshopName    string `json:"workshopName"`
		QualityName     string `json:"qualityStatusName"`
		TransferInTime  int64  `json:"transferInTime"`
		TransferOutTime int64  `json:"transferOutTime"`
	}
	type page struct {
		Total int       `json:"total"`
		List  []rawFlow `json:"list"`
	}
	var records []flowRecord
	total := 0
	for pageNo := 1; pageNo <= maxTracePages; pageNo++ {
		var current page
		path := "/trc/serial-trace/flows?" + url.Values{"serialNo": {serialNo}, "pageNo": {fmt.Sprint(pageNo)}, "pageSize": {"200"}}.Encode()
		if err := s.mes(ctx, config, path, &current); err != nil {
			return records, total, err
		}
		total = current.Total
		for _, item := range current.List {
			records = append(records, flowRecord{OperationTime: item.OperationTime, FlowType: item.FlowType, FlowTypeName: item.FlowTypeName, WorkOrder: item.WoNo, MaterialCode: item.MaterialCode, MaterialName: item.MaterialName, Process: item.ProcessName, Operator: item.OperatorName, Workshop: item.WorkshopName, QualityStatus: item.QualityName, TransferInTime: item.TransferInTime, TransferOutTime: item.TransferOutTime})
		}
		if len(current.List) == 0 || len(records) >= total {
			break
		}
	}
	if len(records) < total {
		return records, total, fmt.Errorf("过站记录共 %d 笔，本次已加载 %d 笔", total, len(records))
	}
	return records, total, nil
}

func (s *server) queryInspections(ctx context.Context, config smomauth.Config, serialNo string) ([]inspectionRecord, int, error) {
	type page struct {
		Total int `json:"total"`
		List  []struct {
			InspectionTime     int64   `json:"inspectionTime"`
			InspectionTypeName string  `json:"inspectionTypeName"`
			ProcessName        string  `json:"processName"`
			TaskNo             string  `json:"taskNo"`
			PlanName           string  `json:"inspectionPlanName"`
			Result             string  `json:"inspectionResultName"`
			Inspector          string  `json:"inspectorName"`
			SourceType         string  `json:"sourceType"`
			InspectionQty      float64 `json:"inspectionQty"`
			QualifiedQty       float64 `json:"qualedQty"`
			UnqualifiedQty     float64 `json:"unqualedQty"`
			ItemDone           int     `json:"itemDone"`
			ItemTotal          int     `json:"itemTotal"`
		} `json:"list"`
	}
	var records []inspectionRecord
	total := 0
	for pageNo := 1; pageNo <= maxTracePages; pageNo++ {
		var current page
		path := "/trc/serial-trace/inspections?" + url.Values{"serialNo": {serialNo}, "pageNo": {fmt.Sprint(pageNo)}, "pageSize": {"200"}}.Encode()
		if err := s.mes(ctx, config, path, &current); err != nil {
			return records, total, err
		}
		total = current.Total
		for _, item := range current.List {
			records = append(records, inspectionRecord{InspectionTime: item.InspectionTime, InspectionType: item.InspectionTypeName, Process: item.ProcessName, TaskNo: item.TaskNo, PlanName: item.PlanName, Result: item.Result, Inspector: item.Inspector, SourceType: item.SourceType, InspectionQty: item.InspectionQty, QualifiedQty: item.QualifiedQty, UnqualifiedQty: item.UnqualifiedQty, ItemDone: item.ItemDone, ItemTotal: item.ItemTotal})
		}
		if len(current.List) == 0 || len(records) >= total {
			break
		}
	}
	var pageErr error
	if len(records) < total {
		pageErr = fmt.Errorf("检验记录共 %d 笔，本次已加载 %d 笔", total, len(records))
	}

	semaphore := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i := range records {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			var detail inspectionDetail
			path := "/trc/serial-trace/inspection-detail?" + url.Values{"sourceType": {records[index].SourceType}, "taskNo": {records[index].TaskNo}}.Encode()
			if err := s.mes(ctx, config, path, &detail); err != nil {
				records[index].DetailError = err.Error()
				return
			}
			records[index].TaskStatus = detail.TaskStatusName
			records[index].Workstation = detail.WorkstationName
			records[index].Items = make([]inspectionItem, 0, len(detail.Items))
			for _, item := range detail.Items {
				records[index].Items = append(records[index].Items, inspectionItem{Code: item.ItemCode, Name: item.ItemName, Method: item.InspectionMethod, Tool: item.InspectionTool, StandardValue: item.StdValue, UpperLimit: item.UpperLimit, LowerLimit: item.LowerLimit, ActualValue: item.ActualValue, Unit: item.Unit, Qualified: item.IsQualified, KeyItem: item.IsKeyItem, DefectType: item.DefectType, DefectQty: item.DefectQty, Remark: item.Remark})
			}
		}(i)
	}
	wg.Wait()
	return records, total, pageErr
}

type inspectionDetail struct {
	WorkstationName string `json:"workstationName"`
	TaskStatusName  string `json:"taskStatusName"`
	Items           []struct {
		ItemCode         string `json:"itemCode"`
		ItemName         string `json:"itemName"`
		InspectionMethod string `json:"inspectionMethod"`
		InspectionTool   string `json:"inspectionTool"`
		StdValue         string `json:"stdValue"`
		UpperLimit       string `json:"upperLimit"`
		LowerLimit       string `json:"lowerLimit"`
		ActualValue      string `json:"actualValue"`
		Unit             string `json:"unit"`
		IsQualified      int    `json:"isQualified"`
		IsKeyItem        int    `json:"isKeyItem"`
		DefectType       string `json:"defectType"`
		DefectQty        int    `json:"defectQty"`
		Remark           string `json:"remark"`
	} `json:"items"`
}

type smomDetail struct {
	SerialNo string `json:"serialNo"`
	Product  struct {
		ProductCode            string `json:"productCode"`
		ProductName            string `json:"productName"`
		CurrentProcessName     string `json:"currentProcessName"`
		CurrentWorkstationName string `json:"currentWorkstationName"`
		NextProcessName        string `json:"nextProcessName"`
		NextProcessID          int64  `json:"nextProcessId"`
		ProductStatusName      string `json:"productStatusName"`
		QualityStatusName      string `json:"qualityStatusName"`
	} `json:"product"`
	BusinessPosition struct {
		ProcessName     string `json:"processName"`
		WorkstationName string `json:"workstationName"`
		MaterialCode    string `json:"materialCode"`
		EquipmentName   string `json:"equipmentName"`
		MoldName        string `json:"moldName"`
		RouteCode       string `json:"routeCode"`
		RequiredMold    string `json:"requiredMoldName"`
		RouteName       string `json:"routeName"`
		LastChangeTime  int64  `json:"lastChangeTime"`
		WorkOrder       struct {
			WoNo          string `json:"woNo"`
			PlanStartTime any    `json:"planStartTime"`
		} `json:"workOrder"`
	} `json:"businessPosition"`
	ProductionHistory []struct {
		Seq             int     `json:"seq"`
		WoNo            string  `json:"woNo"`
		ProcessName     string  `json:"processName"`
		ReportTime      int64   `json:"reportTime"`
		OperatorName    string  `json:"operatorName"`
		WorkstationName string  `json:"workstationName"`
		EqptName        string  `json:"eqptName"`
		StatusName      string  `json:"statusName"`
		QualityName     string  `json:"qualityName"`
		ReportNo        string  `json:"reportNo"`
		ReportQty       float64 `json:"reportQty"`
	} `json:"productionHistory"`
	Summary struct {
		QualityNodeCount int `json:"qualityNodeCount"`
		ReworkCount      int `json:"reworkCount"`
	} `json:"summary"`
}

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func (s *server) mes(ctx context.Context, config smomauth.Config, path string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, config.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+config.Token)
	req.Header.Set("tenant-id", config.TenantID)
	response, err := s.client.Do(req)
	if err != nil {
		return errors.New("SMOM 查询失败：" + err.Error())
	}
	defer response.Body.Close()
	var value envelope
	if json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&value) != nil {
		return fmt.Errorf("SMOM 响应无法解析（HTTP %d）", response.StatusCode)
	}
	if response.StatusCode != http.StatusOK || value.Code != 0 {
		if strings.TrimSpace(value.Msg) == "" {
			value.Msg = response.Status
		}
		return errors.New(value.Msg)
	}
	if json.Unmarshal(value.Data, target) != nil {
		return errors.New("SMOM 追溯数据格式不完整")
	}
	return nil
}

func (s *server) queryLegacy(ctx context.Context, code string) legacyResult {
	body := url.Values{"sncode": {code}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.legacyURL, bytes.NewBufferString(body))
	if err != nil {
		return legacyResult{sourceState: sourceState{Error: err.Error()}}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	response, err := s.client.Do(req)
	if err != nil {
		return legacyResult{sourceState: sourceState{Error: "旧流程卡查询失败：" + err.Error()}}
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil || response.StatusCode != http.StatusOK {
		return legacyResult{sourceState: sourceState{Error: fmt.Sprintf("旧流程卡返回 HTTP %d", response.StatusCode)}}
	}
	result, err := parseLegacy(string(raw))
	if err != nil {
		return legacyResult{sourceState: sourceState{Error: err.Error()}}
	}
	result.OK = true
	return result
}

var (
	tablePattern = regexp.MustCompile(`(?is)<table[^>]*id=["']Table([123])["'][^>]*>(.*?)</table>`)
	rowPattern   = regexp.MustCompile(`(?is)<tr[^>]*>(.*?)</tr>`)
	cellPattern  = regexp.MustCompile(`(?is)<td[^>]*>(.*?)</td>`)
	tagPattern   = regexp.MustCompile(`(?is)<[^>]+>`)
	labelPattern = regexp.MustCompile(`(?is)<label[^>]*>(.*?)</label>`)
)

func parseLegacy(body string) (legacyResult, error) {
	var result legacyResult
	found := false
	for _, table := range tablePattern.FindAllStringSubmatch(body, -1) {
		rows := parseRows(table[2])
		switch table[1] {
		case "1":
			if len(rows) > 0 && len(rows[0]) >= 3 {
				found = true
				result.CurrentProcess, result.Status, result.StartProcess = rows[0][0], rows[0][1], rows[0][2]
			}
		case "2":
			for _, row := range rows {
				if len(row) >= 5 {
					result.Transfers = append(result.Transfers, legacyTransfer{From: row[0], To: row[1], Received: row[2], OutTime: row[3], ReceiveTime: row[4]})
				}
			}
		case "3":
			for _, row := range rows {
				if len(row) >= 4 {
					result.Inspections = append(result.Inspections, legacyInspect{Process: row[0], Result: row[1], Reason: row[2], Time: row[3]})
				}
			}
		}
	}
	for _, match := range labelPattern.FindAllStringSubmatch(body, -1) {
		message := cleanHTML(match[1])
		if strings.Contains(message, "無") || strings.Contains(message, "无") {
			result.Messages = append(result.Messages, message)
		}
	}
	if !found {
		return result, errors.New("旧流程卡没有找到该条码，或返回格式已变化")
	}
	return result, nil
}

func parseRows(table string) [][]string {
	var rows [][]string
	for _, row := range rowPattern.FindAllStringSubmatch(table, -1) {
		cells := cellPattern.FindAllStringSubmatch(row[1], -1)
		if len(cells) == 0 {
			continue
		}
		values := make([]string, 0, len(cells))
		for _, cell := range cells {
			values = append(values, cleanHTML(cell[1]))
		}
		rows = append(rows, values)
	}
	return rows
}

func cleanHTML(value string) string {
	value = regexp.MustCompile(`(?i)<br\s*/?>`).ReplaceAllString(value, " / ")
	value = tagPattern.ReplaceAllString(value, " ")
	return strings.Join(strings.Fields(html.UnescapeString(value)), " ")
}

func compare(smom smomResult, legacy legacyResult) []comparison {
	if !smom.OK || !legacy.OK {
		return []comparison{{Field: "数据来源", State: "unavailable", SMOM: sourceLabel(smom.OK, smom.Error), Old: sourceLabel(legacy.OK, legacy.Error), Hint: "一边不可用时仍展示另一边已查到的内容。"}}
	}
	smomStage, oldStage := stageKey(smom.CurrentProcess), stageKey(legacy.CurrentProcess)
	state, hint := "different", "两个系统记录的当前工段不同，建议按时间明细确认是否尚未同步。"
	if smomStage != "" && smomStage == oldStage {
		state, hint = "same", "两个系统处于同一主要工段；具体子工序名称可能不同。"
	}
	smomPosition := empty(smom.CurrentProcess)
	if smom.CurrentReported {
		smomPosition += "（已报工）"
	}
	return []comparison{
		{Field: "当前工段", State: state, SMOM: smomPosition, Old: empty(legacy.CurrentProcess), Hint: hint},
		{Field: "当前状态", State: "info", SMOM: empty(smom.ProductStatus + joinStatus(smom.QualityStatus)), Old: empty(legacy.Status), Hint: "两套系统状态口径不同，保留原文并列查看。"},
		{Field: "履历数量", State: "info", SMOM: fmt.Sprintf("%d 笔过站 / %d 笔检验", smom.FlowTotal, smom.InspectionTotal), Old: fmt.Sprintf("%d 笔移转 / %d 笔品检", len(legacy.Transfers), len(legacy.Inspections)), Hint: "数量定义不同，仅用于快速判断哪边有缺漏。"},
	}
}

func stageKey(value string) string {
	for _, item := range []struct {
		key   string
		words []string
	}{{"cut", []string{"裁切"}}, {"preform", []string{"预型", "預型"}}, {"molding", []string{"成型"}}, {"glue", []string{"胶合", "膠合", "Ráp keo"}}, {"pack", []string{"包装", "包裝"}}} {
		for _, word := range item.words {
			if strings.Contains(value, word) {
				return item.key
			}
		}
	}
	return ""
}

func sourceLabel(ok bool, message string) string {
	if ok {
		return "已查到"
	}
	return empty(message)
}

func joinStatus(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	return " / " + value
}

func first(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func empty(value string) string {
	if strings.TrimSpace(value) == "" {
		return "—"
	}
	return value
}

func writeError(w http.ResponseWriter, status int, err error) {
	smomclient.WriteError(w, status, err)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	smomclient.WriteJSON(w, status, value)
}

// LookupLegacy reads only the old system's serial-number page.
func LookupLegacy(ctx context.Context, client *http.Client, code string) legacyResult {
	return (&server{client: client, legacyURL: appconfig.Load().LegacyFlow.URL}).queryLegacy(ctx, code)
}
