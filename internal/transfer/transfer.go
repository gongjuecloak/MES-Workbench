package transfer

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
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
	ID              int64  `json:"id"`
	ProcessCode     string `json:"processCode"`
	ProcessName     string `json:"processName"`
	ProcessType     string `json:"processType"`
	TransferMode    string `json:"transferMode"`
	ReceiveMode     string `json:"receiveMode"`
	WorkstationID   *int64 `json:"workstationId"`
	WorkstationName string `json:"workstationName"`
}

type identifyRequest struct {
	ScanCode     string `json:"scanCode"`
	TransferType string `json:"transferType"`
	ProcessID    int64  `json:"processId"`
	ProcessName  string `json:"processName"`
}

type responsibility struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

type executeRequest struct {
	TransferType   string `json:"transferType"`
	ProcessID      int64  `json:"processId"`
	ProcessName    string `json:"processName"`
	ScanCode       string `json:"scanCode"`
	ScanEventID    string `json:"scanEventId"`
	EmpID          *int64 `json:"empId"`
	EmpName        string `json:"empName"`
	TeamID         *int64 `json:"teamId"`
	TeamName       string `json:"teamName"`
	SelectedTaskID *int64 `json:"selectedTaskId"`
}

type taskChoice struct {
	MaterialName string `json:"materialName"`
	ID           int64  `json:"taskId"`
	TaskNo       string `json:"taskNo"`
	WoNo         string `json:"woNo"`
	MaterialCode string `json:"materialCode"`
	ProcessName  string `json:"processName"`
}

type transferLine struct {
	ID              int64   `json:"id"`
	LineID          int64   `json:"lineId,omitempty"`
	SerialNo        string  `json:"serialNo"`
	WoNo            string  `json:"woNo"`
	TaskNo          string  `json:"taskNo"`
	MaterialCode    string  `json:"materialCode"`
	FromProcessName string  `json:"fromProcessName"`
	ToProcessName   string  `json:"toProcessName"`
	TransferStatus  string  `json:"transferStatus"`
	TransferQty     float64 `json:"transferQty"`
}

type scanResponse struct {
	Doc *struct {
		ID    int64  `json:"id"`
		DocNo string `json:"docNo"`
	} `json:"doc"`
	Emp *struct {
		ID      int64  `json:"id"`
		EmpCode string `json:"empCode"`
		EmpName string `json:"empName"`
	} `json:"emp"`
	Team *struct {
		ID       int64  `json:"id"`
		TeamCode string `json:"teamCode"`
		TeamName string `json:"teamName"`
	} `json:"team"`
	SN                    *transferLine `json:"sn"`
	ReceiveTaskCandidates []taskChoice  `json:"receiveTaskCandidates"`
}

type selectionOption struct {
	MaterialName string `json:"materialName"`
	TaskID       int64  `json:"taskId"`
	TaskNo       string `json:"taskNo"`
	WoNo         string `json:"woNo"`
	MaterialCode string `json:"materialCode"`
	ProcessName  string `json:"processName"`
}

type executeResponse struct {
	SourceMaterialCode string            `json:"sourceMaterialCode,omitempty"`
	Status             string            `json:"status"`
	Message            string            `json:"message"`
	Barcode            string            `json:"barcode"`
	DocID              int64             `json:"docId,omitempty"`
	DocNo              string            `json:"docNo,omitempty"`
	ScanEventID        string            `json:"scanEventId"`
	ResultType         string            `json:"resultType,omitempty"`
	Lines              []transferLine    `json:"lines,omitempty"`
	Options            []selectionOption `json:"options,omitempty"`
	DurationMS         int64             `json:"durationMs"`
}

var scanEventPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func Handler(auth *smomauth.Store, appLog *log.Logger, client *http.Client) http.Handler {
	s := &server{auth: auth, client: client, log: appLog}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.index)
	mux.HandleFunc("GET /api/processes", s.processes)
	mux.HandleFunc("POST /api/identify", s.identify)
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
	kind := strings.TrimSpace(r.URL.Query().Get("type"))
	if !validTransferType(kind) {
		writeError(w, http.StatusBadRequest, errors.New("作业类型只能是移转或接收"))
		return
	}
	config, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	raw, err := s.mes(r.Context(), config, http.MethodGet, "/mes/process-task/getReportableProcessList?"+url.Values{"transferType": {kind}}.Encode(), nil)
	if err != nil {
		s.log.Printf("WARN transfer_processes_failed type=%s error=%q", kind, err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	var items []process
	if err := json.Unmarshal(raw, &items); err != nil {
		writeError(w, http.StatusBadGateway, errors.New("SMOM 工序响应无法解析"))
		return
	}
	s.log.Printf("INFO transfer_processes_loaded type=%s count=%d", kind, len(items))
	writeJSON(w, http.StatusOK, items)
}

func (s *server) identify(w http.ResponseWriter, r *http.Request) {
	var input identifyRequest
	if err := decode(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	input.ScanCode, input.TransferType, input.ProcessName = strings.TrimSpace(input.ScanCode), strings.TrimSpace(input.TransferType), strings.TrimSpace(input.ProcessName)
	if err := validateScanCode(input.ScanCode); err != nil || !validTransferType(input.TransferType) || input.ProcessID <= 0 {
		if err == nil {
			err = errors.New("请先选择有效工序")
		}
		writeError(w, http.StatusBadRequest, err)
		return
	}
	config, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	raw, err := s.mes(r.Context(), config, http.MethodPost, "/mes/process-transfer-order/scan", map[string]any{
		"serialNo": input.ScanCode, "allowTaskSelection": false, "transferType": input.TransferType,
		"processId": input.ProcessID, "processName": input.ProcessName, "parentTransferId": 0,
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	var result scanResponse
	if json.Unmarshal(raw, &result) != nil {
		writeError(w, http.StatusBadGateway, errors.New("SMOM 责任人响应无法解析"))
		return
	}
	item := responsibility{}
	if result.Emp != nil {
		item = responsibility{Kind: "EMPLOYEE", ID: result.Emp.ID, Code: result.Emp.EmpCode, Name: result.Emp.EmpName}
	} else if result.Team != nil {
		item = responsibility{Kind: "TEAM", ID: result.Team.ID, Code: result.Team.TeamCode, Name: result.Team.TeamName}
	} else {
		if result.SN != nil {
			lineID := result.SN.ID
			if result.SN.LineID > 0 {
				lineID = result.SN.LineID
			}
			if lineID <= 0 {
				_, rows, detailErr := s.details(r.Context(), config, executeRequest{TransferType: input.TransferType, ProcessID: input.ProcessID})
				if detailErr != nil {
					writeError(w, http.StatusConflict, errors.New("该编码不是责任人，且无法核对误扫明细："+detailErr.Error()))
					return
				}
				for _, row := range rows {
					if strings.TrimSpace(row.SerialNo) == input.ScanCode {
						lineID = row.ID
						break
					}
				}
			}
			if lineID > 0 {
				_, rollbackErr := s.mes(r.Context(), config, http.MethodDelete, "/mes/process-transfer/delete?id="+fmt.Sprint(lineID), nil)
				if rollbackErr == nil {
					writeError(w, http.StatusBadRequest, errors.New("该编码不是责任人，误扫产品明细已自动撤销"))
					return
				}
				writeError(w, http.StatusConflict, errors.New("该编码不是责任人，撤销误扫明细失败："+rollbackErr.Error()))
				return
			}
		}
		writeError(w, http.StatusBadRequest, errors.New("该编码不是有效责任人员或班组"))
		return
	}
	if item.ID <= 0 || strings.TrimSpace(item.Name) == "" {
		writeError(w, http.StatusBadGateway, errors.New("SMOM 返回的责任人信息不完整"))
		return
	}
	s.log.Printf("INFO transfer_responsibility_loaded kind=%s id=%d name=%q", item.Kind, item.ID, item.Name)
	writeJSON(w, http.StatusOK, item)
}

func (s *server) execute(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input executeRequest
	if err := decode(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validateExecute(&input); err != nil {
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
		s.log.Printf("WARN transfer_scan_failed type=%s processId=%d barcode=%s error=%q", input.TransferType, input.ProcessID, input.ScanCode, err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	docID := int64(0)
	docNo := ""
	if result.Doc != nil {
		docID, docNo = result.Doc.ID, strings.TrimSpace(result.Doc.DocNo)
	}
	response := executeResponse{Barcode: input.ScanCode, DocID: docID, DocNo: docNo, ScanEventID: input.ScanEventID, ResultType: "SCANNED"}
	if len(result.ReceiveTaskCandidates) > 0 {
		response.Options = optionsFor(result)
		if len(response.Options) == 1 && input.SelectedTaskID == nil {
			applyOption(&input, response.Options[0])
			result, err = s.scan(r.Context(), config, input)
			if err != nil {
				response.Status, response.Message = "partial", "条码已进入快速扫码流程，但自动匹配任务失败："+err.Error()
				response.DurationMS = time.Since(started).Milliseconds()
				writeJSON(w, http.StatusOK, response)
				return
			}
			if result.Doc != nil {
				response.DocID, response.DocNo = result.Doc.ID, strings.TrimSpace(result.Doc.DocNo)
			}
			response.Options = optionsFor(result)
		}
	}
	if len(result.ReceiveTaskCandidates) > 0 {
		if len(response.Options) == 0 {
			writeError(w, http.StatusBadGateway, errors.New("SMOM 要求选择任务，但没有返回可选项"))
			return
		}
		s.describeChoices(r.Context(), config, input.ScanCode, result, &response)
		response.Status, response.Message = "needs_selection", "该条码匹配到多个任务，请选择后继续"
		response.DurationMS = time.Since(started).Milliseconds()
		writeJSON(w, http.StatusOK, response)
		return
	}
	if result.SN == nil {
		writeError(w, http.StatusBadGateway, errors.New("SMOM 没有返回产品扫码明细"))
		return
	}
	lines, displayLines, err := s.details(r.Context(), config, input)
	if err != nil {
		response.Status, response.Message = "partial", "产品扫码成功，但读取待提交明细失败："+err.Error()
		response.DurationMS = time.Since(started).Milliseconds()
		writeJSON(w, http.StatusOK, response)
		return
	}
	response.Lines = displayLines
	submit := map[string]any{"transferType": input.TransferType, "processId": input.ProcessID, "processName": input.ProcessName, "lines": lines}
	if input.EmpID != nil {
		submit["empId"], submit["empName"] = *input.EmpID, input.EmpName
	} else {
		submit["teamId"], submit["teamName"] = *input.TeamID, input.TeamName
	}
	_, err = s.mes(r.Context(), config, http.MethodPost, "/mes/process-transfer-order/submit", submit)
	recordReceive(config, input, err)
	response.DurationMS = time.Since(started).Milliseconds()
	if err != nil {
		response.Status = "partial"
		response.Message = "扫码明细已写入，但提交失败：" + err.Error()
		s.log.Printf("WARN transfer_submit_partial type=%s processId=%d barcode=%s docNo=%q docId=%d error=%q", input.TransferType, input.ProcessID, input.ScanCode, response.DocNo, response.DocID, response.Message)
		writeJSON(w, http.StatusOK, response)
		return
	}
	response.Status = "success"
	response.Message = map[string]string{"TRANSFER_OUT": "移转完成", "TRANSFER_IN": "接收完成"}[input.TransferType]
	s.log.Printf("INFO transfer_completed type=%s processId=%d process=%q barcode=%s docNo=%q docId=%d durationMs=%d", input.TransferType, input.ProcessID, input.ProcessName, input.ScanCode, response.DocNo, response.DocID, response.DurationMS)
	writeJSON(w, http.StatusOK, response)
}

func (s *server) scan(ctx context.Context, config smomauth.Config, input executeRequest) (scanResponse, error) {
	// shortcut: the linked legacy quick-scan API has no idempotency key; migrate this flow only when the SMOM page switches to V2.
	body := map[string]any{
		"serialNo": input.ScanCode, "allowTaskSelection": true,
		"transferType": input.TransferType, "processId": input.ProcessID,
		"processName": input.ProcessName, "parentTransferId": 0,
	}
	if input.EmpID != nil {
		body["empId"] = *input.EmpID
	} else {
		body["teamId"] = *input.TeamID
	}
	if input.SelectedTaskID != nil {
		body["targetTaskId"] = *input.SelectedTaskID
	}
	raw, err := s.mes(ctx, config, http.MethodPost, "/mes/process-transfer-order/scan", body)
	recordReceive(config, input, err)
	if err != nil {
		return scanResponse{}, err
	}
	var result scanResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return result, errors.New("SMOM 扫码响应无法解析")
	}
	return result, nil
}

var submitLineFields = map[string]bool{
	"id": true, "taskId": true, "serialNo": true, "materialId": true, "materialCode": true, "materialName": true,
	"scanAmount": true, "processName": true, "productId": true, "productCode": true, "productName": true, "productSpec": true,
	"materialModel": true, "woId": true, "woNo": true, "batchNo": true, "releaseLogId": true, "generationRule": true,
	"generationTime": true, "generationType": true, "currentStatus": true, "currentLocation": true, "currentProcessId": true,
	"currentProcessName": true, "currentWorkshopId": true, "currentWorkshopName": true, "qualityStatus": true, "isLocked": true,
	"lockReason": true, "barcode": true, "qrCode": true, "rfidEpc": true, "rfidTid": true, "labelPrintCount": true,
	"lastPrintTime": true, "remark": true, "customerBarcode": true, "flowType": true, "ipAddress": true, "macAddress": true,
	"nextProcessId": true, "nextProcessName": true, "nextRouteId": true, "nextRouteName": true, "passStatus": true,
	"passUser": true, "passTime": true, "creatorName": true, "updaterName": true, "updateTime": true, "createTime": true,
	"qty": true, "unitId": true, "unitName": true, "supplierId": true, "supplierName": true, "lineId": true, "isFirstScan": true,
}

func (s *server) details(ctx context.Context, config smomauth.Config, input executeRequest) ([]map[string]any, []transferLine, error) {
	values := url.Values{"parentTransferId": {"0"}, "transferType": {input.TransferType}}
	if input.TransferType == "TRANSFER_OUT" {
		values.Set("fromProcessId", fmt.Sprint(input.ProcessID))
	} else {
		values.Set("toProcessId", fmt.Sprint(input.ProcessID))
	}
	raw, err := s.mes(ctx, config, http.MethodGet, "/mes/process-transfer/list?"+values.Encode(), nil)
	if err != nil {
		return nil, nil, err
	}
	var source []map[string]any
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil, nil, errors.New("SMOM 移转明细响应无法解析")
	}
	if len(source) == 0 {
		return nil, nil, errors.New("没有读取到待提交的扫码明细")
	}
	lines := make([]map[string]any, 0, len(source))
	display := make([]transferLine, 0, len(source))
	for _, item := range source {
		filtered := make(map[string]any)
		for key, value := range item {
			if submitLineFields[key] {
				filtered[key] = value
			}
		}
		lines = append(lines, filtered)
		encoded, _ := json.Marshal(item)
		var row transferLine
		_ = json.Unmarshal(encoded, &row)
		if row.ID == 0 {
			row.ID = row.LineID
		}
		display = append(display, row)
	}
	return lines, display, nil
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

func validateExecute(input *executeRequest) error {
	input.TransferType = strings.TrimSpace(input.TransferType)
	input.ProcessName = strings.TrimSpace(input.ProcessName)
	input.EmpName = strings.TrimSpace(input.EmpName)
	input.TeamName = strings.TrimSpace(input.TeamName)
	input.ScanCode = strings.TrimSpace(input.ScanCode)
	input.ScanEventID = strings.ToLower(strings.TrimSpace(input.ScanEventID))
	if !validTransferType(input.TransferType) || input.ProcessID <= 0 {
		return errors.New("请选择有效的移转或接收工序")
	}
	if err := validateScanCode(input.ScanCode); err != nil {
		return err
	}
	if !scanEventPattern.MatchString(input.ScanEventID) {
		return errors.New("扫码事件编号无效")
	}
	if (input.EmpID == nil) == (input.TeamID == nil) || input.EmpID != nil && *input.EmpID <= 0 || input.TeamID != nil && *input.TeamID <= 0 {
		return errors.New("请先扫描有效责任人或班组")
	}
	if input.EmpID != nil && input.EmpName == "" || input.TeamID != nil && input.TeamName == "" {
		return errors.New("责任人名称为空，请重新登记")
	}
	return nil
}

func validateScanCode(value string) error {
	if value == "" || len(value) > 255 || strings.IndexFunc(value, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return errors.New("扫码内容为空、过长或含控制字符")
	}
	return nil
}

func validTransferType(value string) bool {
	return value == "TRANSFER_OUT" || value == "TRANSFER_IN"
}

func optionsFor(result scanResponse) []selectionOption {
	options := make([]selectionOption, 0, len(result.ReceiveTaskCandidates))
	for _, item := range result.ReceiveTaskCandidates {
		options = append(options, selectionOption{TaskID: item.ID, TaskNo: item.TaskNo, WoNo: item.WoNo, MaterialCode: strings.TrimSpace(item.MaterialCode), MaterialName: strings.TrimSpace(item.MaterialName), ProcessName: item.ProcessName})
	}
	return options
}

// Metadata lookups are read-only. Missing data must not prevent manual selection.
func (s *server) describeChoices(ctx context.Context, cfg smomauth.Config, code string, scan scanResponse, out *executeResponse) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	get := func(path string, dst any) bool {
		raw, err := s.mes(ctx, cfg, http.MethodGet, path, nil)
		return err == nil && json.Unmarshal(raw, dst) == nil
	}
	source := func(sn *transferLine) string {
		if sn != nil && strings.EqualFold(strings.TrimSpace(sn.SerialNo), code) {
			return strings.TrimSpace(sn.MaterialCode)
		}
		return ""
	}
	out.SourceMaterialCode = source(scan.SN)
	if out.SourceMaterialCode == "" {
		var snapshot struct {
			transferLine
			Serial *transferLine `json:"mesSerialNoRespVO"`
			SN     *transferLine `json:"sn"`
		}
		if get("/mes/serial-no/getDataByScanCode?scanCode="+url.QueryEscape(code), &snapshot) {
			out.SourceMaterialCode = source(snapshot.Serial)
			if out.SourceMaterialCode == "" {
				out.SourceMaterialCode = source(snapshot.SN)
			}
			if out.SourceMaterialCode == "" {
				out.SourceMaterialCode = source(&snapshot.transferLine)
			}
		}
	}
	names := make(map[string]string)
	for i := range out.Options {
		opt := &out.Options[i]
		if opt.MaterialCode == "" && opt.TaskID > 0 {
			var task taskChoice
			if get(fmt.Sprintf("/mes/process-task/get?id=%d", opt.TaskID), &task) {
				opt.MaterialCode = strings.TrimSpace(task.MaterialCode)
				if opt.MaterialName == "" {
					opt.MaterialName = strings.TrimSpace(task.MaterialName)
				}
			}
		}
		if opt.MaterialCode == "" {
			continue
		}
		if opt.MaterialName != "" {
			names[opt.MaterialCode] = opt.MaterialName
			continue
		}
		if name, ok := names[opt.MaterialCode]; ok {
			opt.MaterialName = name
			continue
		}
		var page struct {
			List []taskChoice `json:"list"`
		}
		if get("/mdm/material/page?pageNo=1&pageSize=50&materialCode="+url.QueryEscape(opt.MaterialCode), &page) {
			for _, item := range page.List {
				if strings.TrimSpace(item.MaterialCode) == opt.MaterialCode && strings.TrimSpace(item.MaterialName) != "" {
					opt.MaterialName = strings.TrimSpace(item.MaterialName)
					break
				}
			}
		}
		names[opt.MaterialCode] = opt.MaterialName
	}
}

func applyOption(input *executeRequest, option selectionOption) {
	input.SelectedTaskID = &option.TaskID
}

func decode(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("请求格式错误")
	}
	return nil
}

func writeError(w http.ResponseWriter, status int, err error) {
	smomclient.WriteError(w, status, err)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	smomclient.WriteJSON(w, status, value)
}
