package reporting

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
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
	ProcessType        string `json:"processType"`
	WorkstationID      int64  `json:"workstationId"`
	WorkstationCode    string `json:"workstationCode"`
	WorkstationName    string `json:"workstationName"`
	CompletionMode     string `json:"completionMode"`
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

type scanInput struct {
	ProcessCode     string `json:"processCode"`
	RequestID       string `json:"requestId"`
	ScanCode        string `json:"scanCode"`
	ProcessID       int64  `json:"processId"`
	ProcessName     string `json:"processName"`
	WorkstationCode string `json:"workstationCode"`
	SelectedTaskNo  string `json:"selectedTaskNo"`
}

type reportTask struct {
	ID           int64  `json:"id"`
	TaskNo       string `json:"taskNo"`
	WoNo         string `json:"woNo"`
	MaterialCode string `json:"materialCode"`
	MaterialName string `json:"materialName"`
}

type reportMatch struct {
	SerialNo       string       `json:"serialNo"`
	NeedsSelection bool         `json:"needsSelection"`
	Candidates     []reportTask `json:"candidates"`
	SelectedTask   *reportTask  `json:"selectedTask"`
}

type reportSuccess struct {
	SerialNo        string  `json:"serialNo"`
	TaskID          int64   `json:"taskId"`
	TaskNo          string  `json:"taskNo"`
	WoNo            string  `json:"woNo"`
	MaterialCode    string  `json:"materialCode"`
	ReportID        int64   `json:"reportId"`
	ReportDetailIDs []int64 `json:"reportDetailIds"`
}

type reportFailure struct {
	SerialNo     string `json:"serialNo"`
	ErrorCode    string `json:"errorCode"`
	ErrorMessage string `json:"errorMessage"`
}

type scanResult struct {
	RequestID         string          `json:"requestId"`
	Status            string          `json:"status"`
	Message           string          `json:"message"`
	ScanType          string          `json:"scanType"`
	SuccessCount      int             `json:"successCount"`
	FailedCount       int             `json:"failedCount"`
	SuccessfulSerials []reportSuccess `json:"successfulSerials"`
	FailedSerials     []reportFailure `json:"failedSerials"`
	Matches           []reportMatch   `json:"matches"`
	Responsibility    *struct {
		PairingStatus string `json:"pairingStatus"`
	} `json:"responsibility"`
	Serial *struct {
		SerialNo             string `json:"serialNo"`
		TaskID               int64  `json:"taskId"`
		TaskNo               string `json:"taskNo"`
		WoNo                 string `json:"woNo"`
		MaterialCode         string `json:"materialCode"`
		ProcessID            int64  `json:"processId"`
		RouteProcessID       int64  `json:"routeProcessId"`
		ConfigurationVersion string `json:"configurationVersion"`
	} `json:"serial"`
}

type executeResponse struct {
	Status          string       `json:"status"`
	Message         string       `json:"message"`
	Barcode         string       `json:"barcode"`
	TaskID          int64        `json:"taskId,omitempty"`
	TaskNo          string       `json:"taskNo,omitempty"`
	WoNo            string       `json:"woNo,omitempty"`
	MaterialCode    string       `json:"materialCode,omitempty"`
	ReportID        int64        `json:"reportId,omitempty"`
	ReportDetailIDs []int64      `json:"reportDetailIds,omitempty"`
	Options         []reportTask `json:"options,omitempty"`
	DurationMS      int64        `json:"durationMs"`
}

var requestIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func Handler(auth *smomauth.Store, appLog *log.Logger, client *http.Client) http.Handler {
	s := &server{auth: auth, client: client, log: appLog}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.index)
	mux.HandleFunc("GET /api/processes", s.processes)
	mux.HandleFunc("GET /api/responsibilities", s.responsibilities)
	mux.HandleFunc("POST /api/responsibility", s.registerResponsibility)
	mux.HandleFunc("POST /api/remove-person", s.removePerson)
	mux.HandleFunc("POST /api/execute", s.execute)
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
	raw, err := s.mes(r.Context(), config, http.MethodGet, "/mes/process-task/getReportableProcessList?processType=DISPATCH", nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	var items []process
	if json.Unmarshal(raw, &items) != nil {
		writeError(w, http.StatusBadGateway, errors.New("SMOM 工序响应无法解析"))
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
		items[i].WorkstationCode = station.StationCode
		items[i].WorkstationName = firstNonEmpty(station.WorkstationName, station.StationName)
	}
	s.log.Printf("INFO completion_report_processes_loaded count=%d", len(items))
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
	items, err := s.responsibilityList(r.Context(), config, processID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *server) responsibilityList(ctx context.Context, config smomauth.Config, processID int64) ([]responsibility, error) {
	raw, err := s.mes(ctx, config, http.MethodGet, "/mes/serial-no/emp-piece/list?"+url.Values{"processId": {strconv.FormatInt(processID, 10)}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var items []responsibility
	if json.Unmarshal(raw, &items) != nil {
		return nil, errors.New("SMOM 责任人响应无法解析")
	}
	return items, nil
}

func (s *server) removePerson(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProcessID int64
		Index     int
		Expected  responsibility
	}
	c, ok := s.auth.Config(r)
	if !ok {
		writeError(w, 401, errors.New("请先登录 SMOM"))
		return
	}
	if decode(r, &in) != nil || in.ProcessID <= 0 || in.Index < 0 || (in.Expected.EmpID == nil && in.Expected.TeamID == nil) {
		writeError(w, 400, errors.New("请选择责任人"))
		return
	}
	items, err := s.responsibilityList(r.Context(), c, in.ProcessID)
	if err != nil {
		writeError(w, 502, err)
		return
	}
	if in.Index >= len(items) || !reflect.DeepEqual(items[in.Index], in.Expected) {
		writeError(w, 409, errors.New("责任记录已变更，请重新选择工序"))
		return
	}
	_, err = s.mes(r.Context(), c, http.MethodDelete, fmt.Sprintf("/mes/serial-no/emp-piece/delete?processId=%d&indices=%d", in.ProcessID, in.Index), nil)
	if err != nil {
		writeError(w, 502, err)
		return
	}
	s.log.Printf("INFO completion_report_person_removed account=%q processId=%d emp=%q team=%q", c.Account, in.ProcessID, in.Expected.EmpCode, in.Expected.TeamCode)
	items, err = s.responsibilityList(r.Context(), c, in.ProcessID)
	if err != nil {
		writeError(w, 502, err)
		return
	}
	writeJSON(w, 200, items)
}

func (s *server) registerResponsibility(w http.ResponseWriter, r *http.Request) {
	var input scanInput
	if err := decode(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validateInput(&input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	config, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	// 登记使用人员查询接口，避免误输产品条码时触发 V2 完工。
	_, err := s.mes(r.Context(), config, http.MethodGet, "/mes/serial-no/lookup-by-code?"+url.Values{"inputCode": {input.ScanCode}, "processId": {strconv.FormatInt(input.ProcessID, 10)}}.Encode(), nil)
	if err != nil {
		writeError(w, 502, err)
		return
	}
	items, err := s.responsibilityList(r.Context(), config, input.ProcessID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.log.Printf("INFO completion_report_responsibility_updated processId=%d account=%q code=%q", input.ProcessID, config.Account, input.ScanCode)
	writeJSON(w, http.StatusOK, items)
}

func (s *server) execute(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input scanInput
	if err := decode(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validateInput(&input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	config, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	result, err := s.scan(r.Context(), config, input)
	if err != nil {
		s.log.Printf("WARN completion_report_scan_failed processId=%d barcode=%s error=%q", input.ProcessID, input.ScanCode, err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	options := optionsFor(result, input.ScanCode)
	if result.Status == "NEEDS_SELECTION" && len(options) == 1 && input.SelectedTaskNo == "" {
		input.SelectedTaskNo = options[0].TaskNo
		input.RequestID, err = newRequestID()
		if err == nil {
			result, err = s.scan(r.Context(), config, input)
		}
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		options = optionsFor(result, input.ScanCode)
	}
	response := responseFor(result, input.ScanCode)
	response.DurationMS = time.Since(started).Milliseconds()
	if result.Status == "NEEDS_SELECTION" {
		response.Status, response.Options = "needs_selection", options
		response.Message = "该条码匹配到多个可报工任务，请选择后继续"
	} else if result.Status == "INPUT_REQUIRED" {
		response.Status = "needs_input"
		response.Message = "该条码需要补录采集项，批量快速报工未自动填写"
	} else if result.Status == "RESPONSIBILITY_UPDATED" {
		response.Status = "failed"
		response.Message = "该编码被识别为责任人或班组，不是产品条码"
	} else if result.Status != "COMPLETED" || len(result.SuccessfulSerials) == 0 {
		response.Status = "failed"
		response.Message = resultMessage(result, "完工报工未完成")
	}
	if response.Status == "success" {
		s.log.Printf("INFO completion_report_completed processId=%d process=%q barcode=%s taskNo=%q reportId=%d durationMs=%d", input.ProcessID, input.ProcessName, input.ScanCode, response.TaskNo, response.ReportID, response.DurationMS)
	} else {
		s.log.Printf("WARN completion_report_result processId=%d barcode=%s status=%s message=%q", input.ProcessID, input.ScanCode, response.Status, response.Message)
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) scan(ctx context.Context, config smomauth.Config, input scanInput) (scanResult, error) {
	code := strings.TrimSpace(input.ProcessCode)
	if code == "" {
		raw, e := s.mes(ctx, config, http.MethodGet, "/mes/process-task/getReportableProcessList?processType=DISPATCH", nil)
		if e != nil {
			return scanResult{}, e
		}
		var list []struct {
			ID   int64  `json:"id"`
			Code string `json:"processCode"`
		}
		if json.Unmarshal(raw, &list) == nil {
			for _, item := range list {
				if item.ID == input.ProcessID {
					code = strings.TrimSpace(item.Code)
					break
				}
			}
		}
	}
	if code == "" {
		return scanResult{}, errors.New("缺少工序编码，请刷新工序后重选")
	}
	body := map[string]any{"scanCode": input.ScanCode, "operationType": "REPORT", "processCode": code, "workstationCode": input.WorkstationCode}
	raw, err := s.mes(ctx, config, http.MethodPost, "/mes/serial-no/resolve-operation-scan", body)
	if err != nil {
		return scanResult{}, err
	}
	var result scanResult
	if json.Unmarshal(raw, &result) != nil {
		return result, errors.New("SMOM 完工扫码响应无法解析")
	}
	if result.Status != "" && result.Status != "RESOLVED" && result.Status != "SUCCESS" && result.Status != "NEEDS_SELECTION" {
		return result, nil
	}
	if len(result.SuccessfulSerials) > 0 || len(result.FailedSerials) > 0 {
		return result, nil
	}
	return s.commitResolved(ctx, config, input, code, raw, result)
}

func responseFor(result scanResult, barcode string) executeResponse {
	response := executeResponse{Status: "failed", Message: resultMessage(result, "完工报工未完成"), Barcode: barcode}
	if result.Serial != nil {
		response.TaskID, response.TaskNo, response.WoNo, response.MaterialCode = result.Serial.TaskID, result.Serial.TaskNo, result.Serial.WoNo, result.Serial.MaterialCode
	}
	for _, item := range result.SuccessfulSerials {
		if item.SerialNo == barcode && item.ReportID > 0 {
			response.Status, response.Message = "success", resultMessage(result, "完工报工完成")
			response.TaskID, response.TaskNo, response.WoNo, response.MaterialCode = item.TaskID, item.TaskNo, item.WoNo, item.MaterialCode
			response.ReportID, response.ReportDetailIDs = item.ReportID, item.ReportDetailIDs
			if item.SerialNo == barcode {
				break
			}
		}
	}
	return response
}

func optionsFor(result scanResult, barcode string) []reportTask {
	for _, match := range result.Matches {
		if match.SerialNo == barcode {
			return match.Candidates
		}
	}
	return nil
}

func resultMessage(result scanResult, fallback string) string {
	if strings.TrimSpace(result.Message) != "" {
		return result.Message
	}
	for _, item := range result.FailedSerials {
		if strings.TrimSpace(item.ErrorMessage) != "" {
			return item.ErrorMessage
		}
	}
	return fallback
}

func validateInput(input *scanInput) error {
	input.RequestID = strings.ToLower(strings.TrimSpace(input.RequestID))
	input.ScanCode = strings.TrimSpace(input.ScanCode)
	input.ProcessName = strings.TrimSpace(input.ProcessName)
	input.WorkstationCode = strings.TrimSpace(input.WorkstationCode)
	input.SelectedTaskNo = strings.TrimSpace(input.SelectedTaskNo)
	if input.ProcessID <= 0 || input.WorkstationCode == "" {
		return errors.New("请选择已匹配工位的有效工序")
	}
	if input.ScanCode == "" || len(input.ScanCode) > 200 || strings.IndexFunc(input.ScanCode, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return errors.New("扫码内容为空、过长或含控制字符")
	}
	if !requestIDPattern.MatchString(input.RequestID) {
		return errors.New("请求编号无效")
	}
	return nil
}

func newRequestID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	s := hex.EncodeToString(b)
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], nil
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
		return nil, err
	}
	defer response.Body.Close()
	var result envelope
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("SMOM 返回无法解析（HTTP %d）", response.StatusCode)
	}
	if response.StatusCode != http.StatusOK || result.Code != 0 {
		if strings.TrimSpace(result.Msg) == "" {
			result.Msg = response.Status
		}
		return nil, errors.New(result.Msg)
	}
	return result.Data, nil
}

func decode(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("请求格式错误")
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func writeError(w http.ResponseWriter, status int, err error) {
	smomclient.WriteError(w, status, err)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	smomclient.WriteJSON(w, status, value)
}
