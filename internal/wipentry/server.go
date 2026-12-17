// Package wipentry 实现「条码补建工单 —— 建单 / 下达 / WIP 导入」一条龙助手。
//
// 现场场景：旧系统或线下已有实物条码，但 MES 里没有对应工单。手工做法是
// 建工单 → 下达 → 去「其他在制入库(WIPEntry)」用 Excel 导入，步骤多且易错。
// 本模块把三步串起来：选料号 + 粘条码，自动建单、自动下达（缺料自动确认继续），
// 再按现场导入模板生成 Excel 调 MES 的导入接口。
package wipentry

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
)

//go:embed web/index.html
var webFiles embed.FS

const (
	maxBarcodes    = 5000
	importTimeout  = 10 * time.Minute
	releaseTimeout = 3 * time.Minute
)

type configProvider interface {
	Config(*http.Request) (smomauth.Config, bool)
}

type server struct {
	auth   configProvider
	client *http.Client
	upload *http.Client
	log    *log.Logger
}

func Handler(auth *smomauth.Store, appLog *log.Logger, client *http.Client) http.Handler {
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	s := &server{
		auth:   auth,
		client: client,
		// 导入接口按行数可能跑很久，这里单独放开超时，用 context 兜住。
		upload: &http.Client{Transport: transport},
		log:    appLog,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.index)
	mux.HandleFunc("GET /api/prepare", s.prepare)
	mux.HandleFunc("POST /api/run", s.run)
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

// ---------- MES 基础查询 ----------

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// mes 保留业务码：下达接口在缺料时返回 code=999 且 data 里带 needConfirm，
// 用统一的 smomclient.Request 会把这个信息丢掉。
func (s *server) mes(ctx context.Context, cfg smomauth.Config, method, path string, body any) (envelope, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return envelope{}, err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, cfg.BaseURL+path, reader)
	if err != nil {
		return envelope{}, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("tenant-id", cfg.TenantID)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := s.client.Do(req)
	if err != nil {
		return envelope{}, errors.New(smomclient.SafeError(err, cfg.Token))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return envelope{}, fmt.Errorf("MES 返回 HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, int64(smomclient.MaxResponseBytes)))
	if err != nil {
		return envelope{}, errors.New("MES 响应读取失败")
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return envelope{}, errors.New("MES 响应不是有效 JSON")
	}
	// 999 是下达接口的「物料不足待确认」，data 里带 needConfirm，不能当普通失败丢掉。
	if env.Code != 0 && env.Code != 999 {
		msg := strings.TrimSpace(env.Msg)
		if msg == "" {
			msg = "MES 拒绝请求"
		}
		return env, errors.New(msg)
	}
	return env, nil
}

func (s *server) getJSON(ctx context.Context, cfg smomauth.Config, path string, target any) error {
	env, err := s.mes(ctx, cfg, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(env.Data, target); err != nil {
		return errors.New("MES 响应结构无法解析")
	}
	return nil
}

type materialInfo struct {
	ID            int64  `json:"id"`
	MaterialCode  string `json:"materialCode"`
	MaterialName  string `json:"materialName"`
	BaseUnitName  string `json:"baseUnitName"`
	MaterialSpec  string `json:"materialSpec"`
	MaterialModel string `json:"materialModel"`
}

type bomHeader struct {
	ID       int64   `json:"id"`
	BomCode  string  `json:"bomCode"`
	BomName  string  `json:"bomName"`
	BomVer   string  `json:"bomVer"`
	IsLatest int     `json:"isLatest"`
	Status   string  `json:"status"`
	BaseQty  float64 `json:"baseQty"`
}

type bomDetail struct {
	ID                int64   `json:"id"`
	MaterialID        int64   `json:"materialId"`
	MaterialCode      string  `json:"materialCode"`
	MaterialName      string  `json:"materialName"`
	UnitID            int64   `json:"unitId"`
	BaseQty           float64 `json:"baseQty"`
	ItemNo            int     `json:"itemNo"`
	IssueMethod       string  `json:"issueMethod"`
	IsKeyMaterial     string  `json:"isKeyMaterial"`
	IsPhantom         string  `json:"isPhantom"`
	IsVirtual         string  `json:"isVirtual"`
	IsSubstituteAllow string  `json:"isSubstituteAllowed"`
	LossRate          float64 `json:"lossRate"`
	IsMain            string  `json:"isMain"`
}

type bomFull struct {
	bomHeader
	Details []bomDetail `json:"details"`
}

type routeInfo struct {
	ID        int64  `json:"id"`
	RouteCode string `json:"routeCode"`
	RouteName string `json:"routeName"`
	RouteVer  string `json:"routeVer"`
	IsLatest  int    `json:"isLatest"`
}

type routeProcess struct {
	ID          int64  `json:"id"`
	ProcessID   int64  `json:"processId"`
	ProcessName string `json:"processName"`
	ProcessSeq  int    `json:"processSeq"`
}

type processInfo struct {
	ID          int64  `json:"id"`
	ProcessCode string `json:"processCode"`
	ProcessName string `json:"processName"`
}

type lineInfo struct {
	ID       int64  `json:"id"`
	LineCode string `json:"lineCode"`
	LineName string `json:"lineName"`
}

type unitInfo struct {
	ID       int64  `json:"id"`
	UnitName string `json:"unitName"`
}

type pageResult[T any] struct {
	List  []T `json:"list"`
	Total int `json:"total"`
}

func (s *server) findMaterial(ctx context.Context, cfg smomauth.Config, code string) (materialInfo, error) {
	var page pageResult[materialInfo]
	query := url.Values{"pageNo": {"1"}, "pageSize": {"20"}, "materialCode": {code}}
	if err := s.getJSON(ctx, cfg, "/mdm/material/page?"+query.Encode(), &page); err != nil {
		return materialInfo{}, err
	}
	for _, item := range page.List {
		if strings.EqualFold(strings.TrimSpace(item.MaterialCode), code) {
			return item, nil
		}
	}
	if len(page.List) == 1 {
		return page.List[0], nil
	}
	return materialInfo{}, fmt.Errorf("物料 %s 不存在，请确认料号", code)
}

func (s *server) findUnitID(ctx context.Context, cfg smomauth.Config, name string) (int64, error) {
	var units []unitInfo
	if err := s.getJSON(ctx, cfg, "/mdm/unit/list", &units); err != nil {
		return 0, err
	}
	for _, unit := range units {
		if strings.TrimSpace(unit.UnitName) == strings.TrimSpace(name) {
			return unit.ID, nil
		}
	}
	return 0, fmt.Errorf("找不到单位「%s」", name)
}

func (s *server) listBOMs(ctx context.Context, cfg smomauth.Config, materialID int64) ([]bomHeader, error) {
	var page pageResult[bomHeader]
	query := url.Values{"pageNo": {"1"}, "pageSize": {"50"}, "materialId": {strconv.FormatInt(materialID, 10)}}
	if err := s.getJSON(ctx, cfg, "/project/bom/page?"+query.Encode(), &page); err != nil {
		return nil, err
	}
	items := make([]bomHeader, 0, len(page.List))
	for _, item := range page.List {
		if item.Status != "" && item.Status != "1" {
			continue
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("物料没有可用 BOM，请先在 EDM 建 BOM")
	}
	return items, nil
}

func (s *server) listRoutes(ctx context.Context, cfg smomauth.Config, materialID int64) ([]routeInfo, error) {
	var items []routeInfo
	query := url.Values{"materialId": {strconv.FormatInt(materialID, 10)}}
	if err := s.getJSON(ctx, cfg, "/edm/route/list?"+query.Encode(), &items); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("物料没有绑定工艺路线，请先在 EDM 维护路线")
	}
	return items, nil
}

func (s *server) listRouteProcesses(ctx context.Context, cfg smomauth.Config, routeID int64) ([]routeProcess, error) {
	var items []routeProcess
	query := url.Values{"routeId": {strconv.FormatInt(routeID, 10)}}
	if err := s.getJSON(ctx, cfg, "/edm/route-process/list?"+query.Encode(), &items); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("路线没有工序明细")
	}
	return items, nil
}

func (s *server) processCode(ctx context.Context, cfg smomauth.Config, processID int64, cache map[int64]processInfo) (processInfo, error) {
	if item, ok := cache[processID]; ok {
		return item, nil
	}
	var item processInfo
	if err := s.getJSON(ctx, cfg, "/edm/process/get?id="+strconv.FormatInt(processID, 10), &item); err != nil {
		return processInfo{}, err
	}
	cache[processID] = item
	return item, nil
}

func (s *server) listLines(ctx context.Context, cfg smomauth.Config) ([]lineInfo, error) {
	var page pageResult[lineInfo]
	if err := s.getJSON(ctx, cfg, "/system/line/page?pageNo=1&pageSize=200", &page); err != nil {
		return nil, err
	}
	return page.List, nil
}

// ---------- 准备信息 ----------

type processOption struct {
	ProcessID   int64  `json:"processId"`
	ProcessCode string `json:"processCode"`
	ProcessName string `json:"processName"`
	Seq         int    `json:"seq"`
}

type prepareResult struct {
	Material          materialInfo    `json:"material"`
	UnitID            int64           `json:"unitId"`
	UnitName          string          `json:"unitName"`
	BOMs              []bomHeader     `json:"boms"`
	DefaultBOMID      int64           `json:"defaultBomId"`
	Routes            []routeInfo     `json:"routes"`
	DefaultRouteID    int64           `json:"defaultRouteId"`
	Processes         []processOption `json:"processes"`
	DefaultProcess    string          `json:"defaultProcessCode"`
	Lines             []lineInfo      `json:"lines"`
	DefaultLineID     int64           `json:"defaultLineId"`
	SubMaterialCount  int             `json:"subMaterialCount"`
	BOMVersionSummary string          `json:"bomVersionSummary"`
}

func (s *server) prepare(w http.ResponseWriter, r *http.Request) {
	code := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("materialCode")))
	if code == "" {
		writeError(w, http.StatusBadRequest, errors.New("请先填写料号"))
		return
	}
	cfg, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	result, err := s.resolve(r.Context(), cfg, code)
	if err != nil {
		s.log.Printf("WARN wipentry_prepare_failed material=%s error=%q", code, err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.log.Printf("INFO wipentry_prepared material=%s routes=%d processes=%d", code, len(result.Routes), len(result.Processes))
	writeJSON(w, http.StatusOK, result)
}

func (s *server) resolve(ctx context.Context, cfg smomauth.Config, materialCode string) (prepareResult, error) {
	material, err := s.findMaterial(ctx, cfg, materialCode)
	if err != nil {
		return prepareResult{}, err
	}
	unitID, err := s.findUnitID(ctx, cfg, material.BaseUnitName)
	if err != nil {
		return prepareResult{}, err
	}
	boms, err := s.listBOMs(ctx, cfg, material.ID)
	if err != nil {
		return prepareResult{}, err
	}
	routes, err := s.listRoutes(ctx, cfg, material.ID)
	if err != nil {
		return prepareResult{}, err
	}
	lines, err := s.listLines(ctx, cfg)
	if err != nil {
		return prepareResult{}, err
	}
	result := prepareResult{
		Material: material, UnitID: unitID, UnitName: material.BaseUnitName,
		BOMs: boms, DefaultBOMID: boms[0].ID,
		Routes: routes, DefaultRouteID: routes[0].ID,
		Lines: lines, DefaultLineID: 0,
	}
	if len(lines) > 0 {
		result.DefaultLineID = lines[0].ID
	}
	options, err := s.processOptions(ctx, cfg, routes[0].ID)
	if err != nil {
		return prepareResult{}, err
	}
	result.Processes = options
	if len(options) > 0 {
		result.DefaultProcess = options[0].ProcessCode
	}
	full, err := s.bomFull(ctx, cfg, boms[0].ID)
	if err == nil {
		result.SubMaterialCount = len(full.Details)
		result.BOMVersionSummary = "BOM " + full.BomVer
	}
	return result, nil
}

func (s *server) processOptions(ctx context.Context, cfg smomauth.Config, routeID int64) ([]processOption, error) {
	items, err := s.listRouteProcesses(ctx, cfg, routeID)
	if err != nil {
		return nil, err
	}
	cache := map[int64]processInfo{}
	options := make([]processOption, 0, len(items))
	for _, item := range items {
		info, err := s.processCode(ctx, cfg, item.ProcessID, cache)
		if err != nil {
			continue
		}
		name := strings.TrimSpace(item.ProcessName)
		if name == "" {
			name = info.ProcessName
		}
		options = append(options, processOption{ProcessID: item.ProcessID, ProcessCode: info.ProcessCode, ProcessName: name, Seq: item.ProcessSeq})
	}
	if len(options) == 0 {
		return nil, errors.New("路线工序读取失败，请稍后重试")
	}
	return options, nil
}

func (s *server) bomFull(ctx context.Context, cfg smomauth.Config, bomID int64) (bomFull, error) {
	var full bomFull
	if err := s.getJSON(ctx, cfg, "/project/bom/get?id="+strconv.FormatInt(bomID, 10), &full); err != nil {
		return bomFull{}, err
	}
	return full, nil
}

// ---------- 执行 ----------

type runRequest struct {
	MaterialCode    string   `json:"materialCode"`
	Barcodes        []string `json:"barcodes"`
	BOMID           int64    `json:"bomId"`
	RouteID         int64    `json:"routeId"`
	ProcessCode     string   `json:"processCode"`
	LineID          int64    `json:"lineId"`
	Remark          string   `json:"remark"`
	PlanStartDate   string   `json:"planStartDate"`
	PlanFinishDate  string   `json:"planFinishDate"`
	ExistingWoNo    string   `json:"existingWoNo"`
	SkipReleaseTest bool     `json:"-"`
}

type failureRow struct {
	Row     int    `json:"row"`
	Barcode string `json:"barcode"`
	Reason  string `json:"reason"`
}

type runResult struct {
	WoID       int64        `json:"woId"`
	WoNo       string       `json:"woNo"`
	PlanQty    int          `json:"planQty"`
	Released   bool         `json:"released"`
	Shortage   string       `json:"shortage"`
	ImportID   string       `json:"importId"`
	BatchNo    string       `json:"batchNo"`
	Total      int          `json:"total"`
	Success    int          `json:"success"`
	Failed     int          `json:"failed"`
	Failures   []failureRow `json:"failures"`
	DurationMS int64        `json:"durationMs"`
	Steps      []string     `json:"steps"`
}

func (s *server) run(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var input runRequest
	if err := decode(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	input.MaterialCode = strings.ToUpper(strings.TrimSpace(input.MaterialCode))
	input.ProcessCode = strings.TrimSpace(input.ProcessCode)
	barcodes := normalizeBarcodes(input.Barcodes)
	if input.MaterialCode == "" || len(barcodes) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("请填写料号并粘贴条码"))
		return
	}
	if len(barcodes) > maxBarcodes {
		writeError(w, http.StatusBadRequest, fmt.Errorf("单次最多 %d 个条码", maxBarcodes))
		return
	}
	cfg, ok := s.auth.Config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	result, err := s.execute(r.Context(), cfg, input, barcodes)
	if err != nil {
		s.log.Printf("WARN wipentry_run_failed material=%s barcodes=%d error=%q", input.MaterialCode, len(barcodes), err)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	result.DurationMS = time.Since(started).Milliseconds()
	s.log.Printf("INFO wipentry_run_done wo=%s qty=%d success=%d failed=%d durationMs=%d",
		result.WoNo, result.PlanQty, result.Success, result.Failed, result.DurationMS)
	writeJSON(w, http.StatusOK, result)
}

func (s *server) execute(ctx context.Context, cfg smomauth.Config, input runRequest, barcodes []string) (runResult, error) {
	result := runResult{PlanQty: len(barcodes), Total: len(barcodes)}
	prepared, err := s.resolve(ctx, cfg, input.MaterialCode)
	if err != nil {
		return result, err
	}
	result.Steps = append(result.Steps, fmt.Sprintf("料号 %s 已确认（%d 个下级物料，%d 条路线）", prepared.Material.MaterialCode, prepared.SubMaterialCount, len(prepared.Routes)))

	routeID := input.RouteID
	if routeID == 0 {
		routeID = prepared.DefaultRouteID
	}
	routeName := ""
	for _, item := range prepared.Routes {
		if item.ID == routeID {
			routeName = item.RouteName
		}
	}
	if routeName == "" {
		return result, errors.New("所选路线不属于该料号")
	}
	bomID := input.BOMID
	if bomID == 0 {
		bomID = prepared.DefaultBOMID
	}
	processCode := input.ProcessCode
	if processCode == "" {
		first := prepared.Processes[0]
		for _, item := range prepared.Processes {
			if item.Seq < first.Seq {
				first = item
			}
		}
		processCode = first.ProcessCode
	}
	if processCode == "" {
		return result, errors.New("请选择工序")
	}
	lineID := input.LineID
	if lineID == 0 {
		lineID = prepared.DefaultLineID
	}
	lineName := ""
	for _, item := range prepared.Lines {
		if item.ID == lineID {
			lineName = item.LineName
		}
	}
	if lineName == "" {
		return result, errors.New("请选择生产线")
	}

	woID := int64(0)
	woNo := strings.TrimSpace(input.ExistingWoNo)
	if woNo == "" {
		full, err := s.bomFull(ctx, cfg, bomID)
		if err != nil {
			return result, err
		}
		details := woBomDetails(full.Details, len(barcodes))
		if len(details) == 0 {
			return result, errors.New("BOM 没有明细，无法建单")
		}
		start, finish := planWindow(input.PlanStartDate, input.PlanFinishDate)
		body := map[string]any{
			"workOrderType": "MANUAL", "sourceType": "MANUAL",
			"materialId": prepared.Material.ID, "materialCode": prepared.Material.MaterialCode, "materialName": prepared.Material.MaterialName,
			"bomId": bomID, "bomName": full.BomName,
			"routingId": routeID, "routingName": routeName,
			"unitId": prepared.UnitID, "planQty": len(barcodes),
			"planStartDate": start, "planFinishDate": finish,
			"productionLineId": lineID, "priority": 3,
			"isUrgent": "0", "needSerialLabel": "0", "trackingMode": "serial",
			"bomDetails": details,
		}
		if strings.TrimSpace(input.Remark) != "" {
			body["remark"] = strings.TrimSpace(input.Remark)
		}
		env, err := s.mes(ctx, cfg, http.MethodPost, "/pmc/work-order/create", body)
		if err != nil {
			return result, fmt.Errorf("创建工单失败：%w", err)
		}
		if err := json.Unmarshal(env.Data, &woID); err != nil || woID <= 0 {
			return result, errors.New("创建工单失败：MES 未返回工单 ID")
		}
		var created struct {
			WoNo string `json:"workOrderNo"`
		}
		if err := s.getJSON(ctx, cfg, "/pmc/work-order/get?id="+strconv.FormatInt(woID, 10), &created); err == nil {
			woNo = created.WoNo
		}
		result.WoID, result.WoNo = woID, woNo
		result.Steps = append(result.Steps, fmt.Sprintf("工单 %s 已创建（数量 %d）", woNo, len(barcodes)))

		if err := s.release(ctx, cfg, woID, woNo, prepared, bomID, routeID, routeName, lineID, lineName, len(barcodes), start, finish, &result); err != nil {
			return result, fmt.Errorf("%v（工单 %s 已创建但未下达，可到 MES 工单页处理）", err, woNo)
		}
	} else {
		existing, err := s.findWorkOrder(ctx, cfg, woNo)
		if err != nil {
			return result, err
		}
		result.WoID, result.WoNo = existing, woNo
		result.Released = true
		result.Steps = append(result.Steps, fmt.Sprintf("沿用已下达工单 %s，跳过建单与下达", woNo))
	}

	payload, err := buildWorkbook("SN_WIP_IMPORT", wipHeaders(), wipRows(woNo, barcodes, processCode, input.Remark))
	if err != nil {
		return result, errors.New("生成导入文件失败")
	}
	importCtx, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()
	importResult, err := s.importExcel(importCtx, cfg, payload, woNo+".xlsx")
	if err != nil {
		return result, fmt.Errorf("工单 %s 已创建并下达，但导入失败：%v（可在「沿用已有工单号」里填该工单只补导入）", woNo, err)
	}
	result.ImportID = importResult.ImportID
	if len(importResult.BatchIDs) > 0 {
		result.BatchNo = importResult.BatchIDs[0]
	}
	result.Success = importResult.Success
	result.Failed = importResult.Failed
	result.Failures = importResult.Failures
	result.Steps = append(result.Steps, fmt.Sprintf("导入完成：成功 %d 行，失败 %d 行", result.Success, result.Failed))
	return result, nil
}

func (s *server) findWorkOrder(ctx context.Context, cfg smomauth.Config, woNo string) (int64, error) {
	var page pageResult[struct {
		ID  int64  `json:"id"`
		WoN string `json:"workOrderNo"`
	}]
	if err := s.getJSON(ctx, cfg, "/pmc/work-order/page?"+url.Values{"pageNo": {"1"}, "pageSize": {"20"}, "workOrderNo": {woNo}}.Encode(), &page); err != nil {
		return 0, err
	}
	for _, item := range page.List {
		if strings.EqualFold(item.WoN, woNo) {
			return item.ID, nil
		}
	}
	return 0, fmt.Errorf("工单 %s 不存在", woNo)
}

func (s *server) release(ctx context.Context, cfg smomauth.Config, woID int64, woNo string, prepared prepareResult, bomID int64, routeID int64, routeName string, lineID int64, lineName string, qty int, start, finish int64, result *runResult) error {
	releaseCtx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	var list struct {
		Details []map[string]any `json:"details"`
	}
	if err := s.getJSON(releaseCtx, cfg, "/pmc/work-order/getWorkReleaseList?ids="+strconv.FormatInt(woID, 10), &list); err != nil {
		return fmt.Errorf("读取下达明细失败：%w", err)
	}
	if len(list.Details) == 0 {
		return errors.New("下达明细为空，无法下达工单")
	}
	details := make([]map[string]any, 0, len(list.Details))
	for _, item := range list.Details {
		// 保留 MES 返回的原始明细字段（工序、任务、工作中心等），只覆盖计划与归属信息。
		merged := make(map[string]any, len(item)+10)
		for key, value := range item {
			merged[key] = value
		}
		merged["woId"] = woID
		merged["woNo"] = woNo
		merged["routeId"] = routeID
		merged["routeName"] = routeName
		merged["planQty"] = qty
		merged["allowQty"] = qty
		merged["planStartTime"] = start
		merged["planEndTime"] = finish
		merged["priority"] = 3
		merged["materialId"] = prepared.Material.ID
		merged["materialCode"] = prepared.Material.MaterialCode
		merged["materialName"] = prepared.Material.MaterialName
		merged["unitId"] = prepared.UnitID
		merged["bomId"] = bomID
		merged["productionLineId"] = lineID
		merged["productionLineName"] = lineName
		details = append(details, merged)
	}
	body := map[string]any{"ids": []int64{woID}, "releaseType": "FULL", "isContinue": "N", "details": details}
	env, err := s.mes(releaseCtx, cfg, http.MethodPost, "/pmc/work-order/release", body)
	if err != nil {
		return fmt.Errorf("下达工单失败：%w", err)
	}
	var releaseResult struct {
		SuccessCount    int  `json:"successCount"`
		NeedConfirm     bool `json:"needConfirm"`
		ShortageWarning []struct {
			Message string `json:"message"`
		} `json:"shortageWarnings"`
	}
	_ = json.Unmarshal(env.Data, &releaseResult)
	if env.Code == 999 || releaseResult.NeedConfirm {
		// 现场实物在手、系统无账，齐套校验必然不足。缺料属于预期内的告知，确认后继续下达。
		if len(releaseResult.ShortageWarning) > 0 {
			result.Shortage = releaseResult.ShortageWarning[0].Message
		}
		body["isContinue"] = "Y"
		env, err = s.mes(releaseCtx, cfg, http.MethodPost, "/pmc/work-order/release", body)
		if err != nil {
			return fmt.Errorf("缺料确认后下达仍失败：%w", err)
		}
		var retry struct {
			SuccessCount int `json:"successCount"`
		}
		_ = json.Unmarshal(env.Data, &retry)
		if retry.SuccessCount == 0 {
			return errors.New("下达未成功，请到 MES 工单页确认")
		}
	}
	result.Released = true
	step := "工单已下达"
	if result.Shortage != "" {
		step += "（库存不足，已确认继续：" + result.Shortage + "）"
	}
	result.Steps = append(result.Steps, step)
	return nil
}

// ---------- 导入 ----------

type importOutcome struct {
	ImportID string
	BatchIDs []string
	Total    int
	Success  int
	Failed   int
	Failures []failureRow
}

type importResponse struct {
	ImportID      string                    `json:"importId"`
	CreateNames   []string                  `json:"createNames"`
	FailureRows   []importFailureRow        `json:"failureRows"`
	FailureList   map[string]json.RawMessage `json:"failureList"`
	SuccessCount  int                       `json:"successCount"`
	FailureCount  int                       `json:"failureCount"`
	TotalCount    int                       `json:"totalCount"`
	DetailSuccess int                       `json:"detailSuccessCount"`
	DetailFailure int                       `json:"detailFailureCount"`
}

type importFailureRow struct {
	RowNumber int    `json:"rowNumber"`
	Reason    string `json:"reason"`
}

func (s *server) importExcel(ctx context.Context, cfg smomauth.Config, data []byte, fileName string) (importOutcome, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, fileName))
	header.Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	part, err := writer.CreatePart(header)
	if err != nil {
		return importOutcome{}, errors.New("组装上传请求失败")
	}
	if _, err := part.Write(data); err != nil {
		return importOutcome{}, errors.New("组装上传请求失败")
	}
	if err := writer.Close(); err != nil {
		return importOutcome{}, errors.New("组装上传请求失败")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/mes/other-wip-entry/import", &body)
	if err != nil {
		return importOutcome{}, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("tenant-id", cfg.TenantID)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	response, err := s.upload.Do(req)
	if err != nil {
		return importOutcome{}, errors.New("导入请求失败：" + smomclient.SafeError(err, cfg.Token))
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, int64(smomclient.MaxResponseBytes)))
	if err != nil {
		return importOutcome{}, errors.New("导入响应读取失败")
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return importOutcome{}, errors.New("导入响应不是有效 JSON")
	}
	if env.Code != 0 {
		msg := strings.TrimSpace(env.Msg)
		if msg == "" {
			msg = "MES 拒绝导入"
		}
		return importOutcome{}, errors.New("导入失败：" + msg)
	}
	var parsed importResponse
	if err := json.Unmarshal(env.Data, &parsed); err != nil {
		return importOutcome{}, errors.New("导入响应结构无法解析")
	}
	outcome := importOutcome{
		ImportID: parsed.ImportID,
		BatchIDs: parsed.CreateNames,
		Total:    parsed.DetailSuccess + parsed.DetailFailure,
		Success:  parsed.DetailSuccess,
		Failed:   parsed.DetailFailure,
	}
	// totalCount / successCount 把表头也算进去，真实行数看 detail* 字段。
	if outcome.Success == 0 && outcome.Failed == 0 && parsed.SuccessCount > 0 {
		outcome.Success = parsed.SuccessCount - 1
	}
	for _, row := range parsed.FailureRows {
		outcome.Failures = append(outcome.Failures, failureRow{Row: row.RowNumber, Reason: row.Reason})
	}
	// failureList 是按行号索引的原始行，用来自动补出条码，方便现场定位。
	for key := range parsed.FailureList {
		var row struct {
			SerialNo string `json:"serialNo"`
		}
		if json.Unmarshal(parsed.FailureList[key], &row) != nil || row.SerialNo == "" {
			continue
		}
		lineNo, _ := strconv.Atoi(key)
		for i := range outcome.Failures {
			if outcome.Failures[i].Row == lineNo {
				outcome.Failures[i].Barcode = row.SerialNo
			}
		}
	}
	if outcome.Success == 0 && outcome.Failed == 0 {
		outcome.Success = parsed.DetailSuccess
		outcome.Failed = parsed.DetailFailure
	}
	return outcome, nil
}

// ---------- 数据组装 ----------

func woBomDetails(details []bomDetail, planQty int) []map[string]any {
	sorted := make([]bomDetail, len(details))
	copy(sorted, details)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j].ItemNo < sorted[j-1].ItemNo; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	rows := make([]map[string]any, 0, len(sorted))
	for index, item := range sorted {
		issue := strings.TrimSpace(item.IssueMethod)
		if issue == "" {
			issue = "FIXED"
		}
		rows = append(rows, map[string]any{
			"lineNo": index + 1,
			"materialId": item.MaterialID, "materialCode": item.MaterialCode, "materialName": item.MaterialName,
			"bomDetailId": item.ID, "unitId": item.UnitID,
			"baseQty": item.BaseQty, "requiredQty": float64(planQty) * item.BaseQty,
			"issueMethod": issue,
			"isKeyMaterial": valueOr(item.IsKeyMaterial, "0"),
			"isPhantom":     valueOr(item.IsPhantom, "0"),
			"isVirtual":     valueOr(item.IsVirtual, "0"),
			"isSubstitute":  valueOr(item.IsSubstituteAllow, "0"),
			"lossRate":      item.LossRate,
			"materialStatus": "1",
			"isMain":         valueOr(item.IsMain, "0"),
		})
	}
	return rows
}

func valueOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// wipHeaders 必须与「下载导入模板」去掉 * 前缀后的列名逐字一致，
// 否则后端按表头匹配不到必填列，会把整行判成「工单号为空」。
func wipHeaders() []string {
	return []string{"工单号", "产品序列号", "当前工序编码", "当前工序名称", "当前现场位置", "WIP状态", "质量状态", "旧系统来源编码", "旧系统记录ID", "备注"}
}

func wipRows(woNo string, barcodes []string, processCode, remark string) [][]string {
	rows := make([][]string, 0, len(barcodes))
	for _, barcode := range barcodes {
		rows = append(rows, []string{woNo, barcode, processCode, "", "", "IN_PROCESS", "PENDING", "", "", remark})
	}
	return rows
}

func normalizeBarcodes(items []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		value := strings.TrimSpace(item)
		if value == "" || len(value) > 255 {
			continue
		}
		key := strings.ToUpper(value)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out
}

func planWindow(startText, finishText string) (int64, int64) {
	now := time.Now()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	finish := start.AddDate(0, 0, 7).Add(24*time.Hour - time.Second)
	if parsed, ok := parseDate(startText); ok {
		start = parsed
	}
	if parsed, ok := parseDate(finishText); ok {
		finish = parsed.Add(24*time.Hour - time.Second)
	}
	if finish.Before(start) {
		finish = start.AddDate(0, 0, 7)
	}
	return start.UnixMilli(), finish.UnixMilli()
}

func parseDate(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02", "2006/01/02"} {
		if parsed, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func decode(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 8<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("请求格式错误")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	smomclient.WriteJSON(w, status, value)
}

func writeError(w http.ResponseWriter, status int, err error) {
	smomclient.WriteError(w, status, err)
}
