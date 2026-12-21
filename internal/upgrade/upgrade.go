package upgrade

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
)

//go:embed web/index.html web/bom.html web/trace.html web/mold.html
var webFiles embed.FS

var activeOrderStatuses = map[string]bool{"CF": true, "AP": true, "RL": true, "IP": true}
var releasedOrderStatuses = map[string]bool{"RL": true, "IP": true}

type connectionConfig = smomauth.Config

type requestConfig struct {
	connectionConfig
	Barcodes            []string         `json:"barcodes"`
	ParentBOMSelections map[string]int64 `json:"parentBomSelections,omitempty"`
	BuildTarget         string           `json:"buildTarget,omitempty"` // upper=上阶料号(默认)，current=当前料号
	ProductionLineID    int64            `json:"productionLineId"`
	ProductionLineName  string           `json:"productionLineName"`
	PlanStartDate       string           `json:"planStartDate"`
	PlanFinishDate      string           `json:"planFinishDate"`
	ContinueOnShortage  bool             `json:"continueOnShortage"`
}

// buildUpper 判断是否给上阶料号建单；空值/未知值一律按上阶处理，保持向后兼容。
func (c requestConfig) buildUpper() bool { return c.BuildTarget != "current" }

type productionLine struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

type barcodeRow struct {
	Barcode       string         `json:"barcode"`
	InputType     string         `json:"inputType,omitempty"`
	MaterialID    int64          `json:"materialId,omitempty"`
	MaterialCode  string         `json:"materialCode,omitempty"`
	MaterialName  string         `json:"materialName,omitempty"`
	ParentBOMID   int64          `json:"parentBomId,omitempty"`
	ParentBOMCode string         `json:"parentBomCode,omitempty"`
	ParentCode    string         `json:"parentCode,omitempty"`
	ParentName    string         `json:"parentName,omitempty"`
	ParentOptions []parentOption `json:"parentOptions,omitempty"`
	Eligible      bool           `json:"eligible"`
	Reason        string         `json:"reason,omitempty"`
}

type parentOption struct {
	BOMID        int64  `json:"bomId"`
	BOMCode      string `json:"bomCode"`
	MaterialCode string `json:"materialCode"`
	MaterialName string `json:"materialName"`
	RouteName    string `json:"routeName"`
}

type orderGroup struct {
	BOMID        int64             `json:"bomId"`
	BOMCode      string            `json:"bomCode"`
	BOMName      string            `json:"bomName"`
	MaterialID   int64             `json:"materialId"`
	MaterialCode string            `json:"materialCode"`
	MaterialName string            `json:"materialName"`
	RouteID      int64             `json:"routeId"`
	RouteName    string            `json:"routeName"`
	UnitID       int64             `json:"unitId"`
	UnitName     string            `json:"unitName"`
	BarcodeCount int               `json:"barcodeCount"`
	PlanQty      int               `json:"planQty"`
	Barcodes     []string          `json:"barcodes"`
	Existing     []existingOrder   `json:"existingOrders"`
	Action       string            `json:"action"`
	BOMDetails   []json.RawMessage `json:"-"`
	identity     string
}

type existingOrder struct {
	ID                 int64  `json:"id"`
	WorkOrderNo        string `json:"workOrderNo"`
	Status             string `json:"status"`
	PlanQty            string `json:"planQty"`
	CompletedQty       string `json:"completedQty"`
	RemainingQty       string `json:"remainingQty"`
	ProductionLineName string `json:"productionLineName,omitempty"`
}

type preview struct {
	ID                string        `json:"id"`
	Created           time.Time     `json:"created"`
	Total             int           `json:"total"`
	Eligible          int           `json:"eligible"`
	PendingSelections int           `json:"pendingSelections"`
	Rows              []barcodeRow  `json:"rows"`
	Groups            []*orderGroup `json:"groups"`
	config            requestConfig
}

type applyRequest struct {
	PreviewID string         `json:"previewId"`
	Config    requestConfig  `json:"config"`
	PlanQty   map[string]int `json:"planQty"`
}

type groupResult struct {
	SuccessCodes []string `json:"successCodes,omitempty"`
	BOMID        int64    `json:"bomId"`
	MaterialCode string   `json:"materialCode"`
	BarcodeCount int      `json:"barcodeCount"`
	PlanQty      int      `json:"planQty"`
	Status       string   `json:"status"`
	WorkOrderID  int64    `json:"workOrderId,omitempty"`
	WorkOrderNo  string   `json:"workOrderNo,omitempty"`
	TaskCount    int      `json:"taskCount,omitempty"`
	Reason       string   `json:"reason,omitempty"`
}

type runJob struct {
	mu        sync.RWMutex
	ID        string        `json:"id"`
	Status    string        `json:"status"`
	LogDir    string        `json:"logDir"`
	Total     int           `json:"total"`
	Completed int           `json:"completed"`
	Current   string        `json:"current,omitempty"`
	Error     string        `json:"error,omitempty"`
	Hint      string        `json:"hint,omitempty"`
	Results   []groupResult `json:"results"`
	StartedAt time.Time     `json:"startedAt"`
	EndedAt   *time.Time    `json:"endedAt,omitempty"`
}

type runLogger struct {
	mu     sync.Mutex
	file   *os.File
	runID  string
	appLog *log.Logger
}

type displayEvent struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

type server struct {
	client   *http.Client
	appLog   *log.Logger
	auth     *smomauth.Store
	mu       sync.Mutex
	previews map[string]*preview
	jobs     map[string]*runJob
	runMu    sync.Mutex
	rootCtx  context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// NewServer 创建一个可优雅停止的助手实例。main 在退出托盘时调用 Stop。
func NewServer(auth *smomauth.Store, appLog *log.Logger, client *http.Client) *server {
	ctx, cancel := context.WithCancel(context.Background())
	return &server{
		client: client, appLog: appLog, auth: auth,
		previews: make(map[string]*preview), jobs: make(map[string]*runJob),
		rootCtx: ctx, cancel: cancel,
	}
}

func Handler(auth *smomauth.Store, appLog *log.Logger, client *http.Client) http.Handler {
	return NewServer(auth, appLog, client).Handler()
}

func (s *server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.index)
	mux.HandleFunc("POST /api/lines", s.lines)
	mux.HandleFunc("POST /api/preview", s.preview)
	mux.HandleFunc("POST /api/apply", s.apply)
	mux.HandleFunc("POST /api/resume", s.resume)
	mux.HandleFunc("GET /api/jobs/", s.jobStatus)
	return mux
}

// jobContext 返回任务上下文；测试里直接构造 server 时退回 Background。
func (s *server) jobContext() context.Context {
	if s.rootCtx != nil {
		return s.rootCtx
	}
	return context.Background()
}

// Stop 取消正在执行的任务并等待其收尾，最多等 8 秒。
func (s *server) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		if s.appLog != nil {
			s.appLog.Printf("WARN upgrade_stop_timeout")
		}
	}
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

func (s *server) lines(w http.ResponseWriter, r *http.Request) {
	var config connectionConfig
	if err := decodeJSON(r, &config); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	config, _ = s.auth.Config(r)
	config, err := validateConnection(config)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	lines, err := s.loadLines(r.Context(), config, nil)
	if err != nil {
		s.appLog.Printf("WARN lines_failed tenantId=%s error=%q", config.TenantID, safeError(err, config.Token))
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, lines)
}

func (s *server) preview(w http.ResponseWriter, r *http.Request) {
	var config requestConfig
	if err := decodeJSON(r, &config); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	config.connectionConfig, _ = s.auth.Config(r)
	config, err := validateConfig(config)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	p, err := s.buildPreview(r.Context(), config)
	if err != nil {
		s.appLog.Printf("WARN preview_failed tenantId=%s error=%q", config.TenantID, safeError(err, config.Token))
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.mu.Lock()
	for id, old := range s.previews {
		if time.Since(old.Created) > 30*time.Minute {
			delete(s.previews, id)
		}
	}
	s.previews[p.ID] = p
	s.mu.Unlock()
	s.appLog.Printf("INFO preview_created previewId=%s inputs=%d eligible=%d groups=%d", p.ID, p.Total, p.Eligible, len(p.Groups))
	for _, row := range p.Rows {
		if !row.Eligible {
			s.appLog.Printf("WARN preview_input_skipped previewId=%s input=%s inputType=%s materialId=%d materialCode=%s reason=%q", p.ID, row.Barcode, row.InputType, row.MaterialID, row.MaterialCode, safeError(errors.New(row.Reason), config.Token))
		}
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *server) apply(w http.ResponseWriter, r *http.Request) {
	var input applyRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	input.Config.connectionConfig, _ = s.auth.Config(r)
	config, err := validateConfig(input.Config)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	p := s.previews[input.PreviewID]
	s.mu.Unlock()
	if p == nil || time.Since(p.Created) > 30*time.Minute {
		writeError(w, http.StatusConflict, errors.New("预览已失效，请重新预览"))
		return
	}
	if !sameSelection(p.config, config) {
		writeError(w, http.StatusConflict, errors.New("执行配置与预览不一致，请重新预览"))
		return
	}
	if p.PendingSelections > 0 {
		writeError(w, http.StatusConflict, errors.New("仍有上阶分支未选择，请先更新预览"))
		return
	}
	if len(p.Groups) == 0 {
		writeError(w, http.StatusConflict, errors.New("没有可创建的上阶工单"))
		return
	}
	p, err = withPlanQty(p, input.PlanQty)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	job, err := s.startJob(p, config)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	s.mu.Lock()
	delete(s.previews, input.PreviewID)
	s.mu.Unlock()
	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func (s *server) jobStatus(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/jobs/")
	s.mu.Lock()
	job := s.jobs[id]
	s.mu.Unlock()
	if job == nil {
		writeError(w, http.StatusNotFound, errors.New("任务不存在或已失效"))
		return
	}
	writeJSON(w, http.StatusOK, job.snapshot())
}

type resumeRequest struct {
	LogDir  string `json:"logDir"`
	Confirm string `json:"confirm"`
}

// resume 从运行记录续跑上阶工单。已经创建或下达过、但结果未确认的分组一律不再重试，
// 避免重复建单；只有明确失败的分组可以由人工核对后另行处理。
func (s *server) resume(w http.ResponseWriter, r *http.Request) {
	var input resumeRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if input.Confirm != "确认继续" {
		writeError(w, http.StatusBadRequest, errors.New("请输入“确认继续”后才能续跑"))
		return
	}
	dir, err := validRunDir(input.LogDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var saved requestConfig
	if b, err := os.ReadFile(appdata.RunFile(dir, "config.json", "执行配置.json")); err != nil || json.Unmarshal(b, &saved) != nil {
		writeError(w, http.StatusBadRequest, errors.New("原任务配置读取失败或格式异常"))
		return
	}
	saved.connectionConfig, _ = s.auth.Config(r)
	saved, err = validateConfig(saved)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var p preview
	if b, err := os.ReadFile(appdata.RunFile(dir, "preview.json", "预览快照.json")); err != nil || json.Unmarshal(b, &p) != nil || len(p.Groups) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("预览快照读取失败或为空"))
		return
	}
	var state struct {
		Results []groupResult `json:"results"`
	}
	if b, err := os.ReadFile(appdata.RunFile(dir, "state.json", "运行状态.json")); err != nil || json.Unmarshal(b, &state) != nil || len(state.Results) != len(p.Groups) {
		writeError(w, http.StatusBadRequest, errors.New("运行状态读取失败或与预览不一致"))
		return
	}
	results := state.Results
	for i := range results {
		if results[i].Status == "排队" {
			continue
		}
		if strings.Contains(results[i].Status, "待确认") || strings.Contains(results[i].Status, "已创建") || strings.Contains(results[i].Status, "正在创建") || strings.Contains(results[i].Status, "正在下达") {
			results[i].Status = "结果未知，需人工核实（不自动重试）"
			results[i].Reason = "续跑不重试创建或下达，请到 MES 人工核对"
		}
	}
	job, err := s.startJobWithState(&p, saved, dir, results)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func validateConnection(config connectionConfig) (connectionConfig, error) {
	return smomauth.Validate(config)
}

func validateConfig(config requestConfig) (requestConfig, error) {
	connection, err := validateConnection(config.connectionConfig)
	if err != nil {
		return config, err
	}
	config.connectionConfig = connection
	config.Barcodes, err = normalizeBarcodes(config.Barcodes)
	if err != nil {
		return config, err
	}
	barcodes := make(map[string]bool, len(config.Barcodes))
	for _, barcode := range config.Barcodes {
		barcodes[barcode] = true
	}
	for barcode, bomID := range config.ParentBOMSelections {
		if !barcodes[barcode] || bomID <= 0 {
			return config, errors.New("上阶分支选择无效，请重新预览")
		}
	}
	if config.ProductionLineID <= 0 || strings.TrimSpace(config.ProductionLineName) == "" {
		return config, errors.New("请先获取并选择生产线")
	}
	config.ProductionLineName = strings.TrimSpace(config.ProductionLineName)
	start, err := time.Parse("2006-01-02", config.PlanStartDate)
	if err != nil {
		return config, errors.New("计划开始日期格式错误")
	}
	finish, err := time.Parse("2006-01-02", config.PlanFinishDate)
	if err != nil || finish.Before(start) || finish.After(start.AddDate(1, 0, 0)) {
		return config, errors.New("计划完成日期必须不早于开始日期，且跨度不超过一年")
	}
	return config, nil
}

func normalizeBarcodes(values []string) ([]string, error) {
	seen := make(map[string]bool)
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		if len(value) > 128 || strings.IndexFunc(value, func(r rune) bool { return r <= 32 || r == 127 }) >= 0 {
			return nil, fmt.Errorf("输入内容 %q 含空白字符或长度超过 128", value)
		}
		seen[value] = true
		result = append(result, value)
	}
	if len(result) == 0 {
		return nil, errors.New("请至少输入一个条码或料号")
	}
	if len(result) > 200 {
		return nil, errors.New("单次最多处理 200 个条码或料号")
	}
	return result, nil
}

func sameSelection(a, b requestConfig) bool {
	return a.BaseURL == b.BaseURL && a.TenantID == b.TenantID &&
		a.ProductionLineID == b.ProductionLineID && a.ProductionLineName == b.ProductionLineName &&
		a.PlanStartDate == b.PlanStartDate && a.PlanFinishDate == b.PlanFinishDate &&
		a.ContinueOnShortage == b.ContinueOnShortage && strings.Join(a.Barcodes, "\n") == strings.Join(b.Barcodes, "\n") &&
		sameBOMSelections(a.ParentBOMSelections, b.ParentBOMSelections)
}

func sameBOMSelections(a, b map[string]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for barcode, bomID := range a {
		if b[barcode] != bomID {
			return false
		}
	}
	return true
}

func withPlanQty(source *preview, values map[string]int) (*preview, error) {
	if len(values) != len(source.Groups) {
		return nil, errors.New("计划数量不完整，请重新预览")
	}
	copyPreview := *source
	copyPreview.Groups = make([]*orderGroup, 0, len(source.Groups))
	for _, group := range source.Groups {
		key := strconv.FormatInt(group.BOMID, 10)
		qty, ok := values[key]
		if !ok || qty <= 0 || qty > 1000000 {
			return nil, fmt.Errorf("上阶料号 %s 的计划数量必须是 1 到 1000000 的整数", group.MaterialCode)
		}
		copyGroup := *group
		copyGroup.PlanQty = qty
		copyPreview.Groups = append(copyPreview.Groups, &copyGroup)
	}
	return &copyPreview, nil
}

func (s *server) buildPreview(ctx context.Context, config requestConfig) (*preview, error) {
	lines, err := s.loadLines(ctx, config.connectionConfig, nil)
	if err != nil {
		return nil, fmt.Errorf("生产线核验失败：%w", err)
	}
	foundLine := false
	for _, line := range lines {
		if line.ID == config.ProductionLineID && line.Name == config.ProductionLineName {
			foundLine = true
			break
		}
	}
	if !foundLine {
		return nil, errors.New("所选生产线已失效，请重新获取")
	}

	p := &preview{
		ID: randomID(), Created: time.Now(), Total: len(config.Barcodes), config: config,
		Rows: make([]barcodeRow, 0, len(config.Barcodes)), Groups: make([]*orderGroup, 0),
	}
	groups := make(map[int64]*orderGroup)
	parents := make(map[int64]*orderGroup)
	parentErrors := make(map[int64]error)
	existing := make(map[string][]existingOrder)
	for _, input := range config.Barcodes {
		row := barcodeRow{Barcode: input}
		row.MaterialID, row.MaterialCode, row.MaterialName, row.InputType, err = s.resolveInputMaterial(ctx, config.connectionConfig, input)
		if err != nil {
			row.Reason = "输入识别失败：" + safeError(err, config.Token)
			p.Rows = append(p.Rows, row)
			continue
		}

		if !config.buildUpper() {
			// 当前料号模式：不查上阶 BOM，直接用该料号自己的成品 BOM 建单。
			parent, perr := s.loadCurrent(ctx, config.connectionConfig, row.MaterialID)
			if perr != nil {
				row.Reason = "当前料号建单准备失败：" + safeError(perr, config.Token)
				p.Rows = append(p.Rows, row)
				continue
			}
			orders, checked := existing[parent.MaterialCode]
			if !checked {
				orders, err = s.existingOrders(ctx, config.connectionConfig, parent.MaterialCode, nil)
				if err != nil {
					row.Reason = "现有工单核验失败：" + safeError(err, config.Token)
					p.Rows = append(p.Rows, row)
					continue
				}
				existing[parent.MaterialCode] = orders
			}
			group := groups[parent.BOMID]
			if group == nil {
				copy := *parent
				copy.Existing = append(make([]existingOrder, 0, len(orders)), orders...)
				copy.Action = "创建并下达"
				group = &copy
				groups[parent.BOMID] = group
			}
			group.Barcodes = append(group.Barcodes, input)
			group.BarcodeCount = len(group.Barcodes)
			group.PlanQty = group.BarcodeCount
			row.ParentBOMID, row.ParentBOMCode = parent.BOMID, parent.BOMCode
			row.ParentCode, row.ParentName = parent.MaterialCode, parent.MaterialName
			if len(orders) > 0 {
				row.Reason = fmt.Sprintf("已找到 %d 张活动工单，仍可创建新工单", len(orders))
			}
			row.Eligible = true
			p.Eligible++
			p.Rows = append(p.Rows, row)
			continue
		}

		items, err := s.parentBOMs(ctx, config.connectionConfig, row.MaterialID)
		if err != nil {
			row.Reason = "上阶 BOM 查询失败：" + safeError(err, config.Token)
			p.Rows = append(p.Rows, row)
			continue
		}
		if len(items) == 0 {
			row.Reason = "找不到最新上阶 BOM"
			p.Rows = append(p.Rows, row)
			continue
		}
		selectedBOMID := config.ParentBOMSelections[input]
		selectedItem := items[0]
		if len(items) == 1 && selectedBOMID > 0 && intValue(selectedItem, "id", "bomId") != selectedBOMID {
			row.Reason = "所选上阶分支已失效，请重新预览"
			p.PendingSelections++
			p.Rows = append(p.Rows, row)
			continue
		}
		if len(items) > 1 {
			row.ParentOptions = make([]parentOption, 0, len(items))
			for _, item := range items {
				candidateID := intValue(item, "id", "bomId")
				if candidateID <= 0 {
					row.Reason = "候选上阶 BOM 缺少有效 ID"
					break
				}
				candidate, loaded := parents[candidateID]
				if !loaded {
					candidate, parentErrors[candidateID] = s.loadParent(ctx, config.connectionConfig, item)
					parents[candidateID] = candidate
				}
				if parentErrors[candidateID] != nil {
					row.Reason = parentErrors[candidateID].Error()
					break
				}
				row.ParentOptions = append(row.ParentOptions, parentOption{
					BOMID: candidate.BOMID, BOMCode: candidate.BOMCode, MaterialCode: candidate.MaterialCode,
					MaterialName: candidate.MaterialName, RouteName: candidate.RouteName,
				})
				if candidateID == selectedBOMID {
					selectedItem = item
				}
			}
			sort.Slice(row.ParentOptions, func(i, j int) bool {
				return row.ParentOptions[i].MaterialCode < row.ParentOptions[j].MaterialCode
			})
			if row.Reason != "" {
				p.Rows = append(p.Rows, row)
				continue
			}
			if selectedBOMID == 0 {
				row.Reason = fmt.Sprintf("查到 %d 个上阶 BOM，请选择上阶分支", len(items))
				p.PendingSelections++
				p.Rows = append(p.Rows, row)
				continue
			}
			if intValue(selectedItem, "id", "bomId") != selectedBOMID {
				row.Reason = "所选上阶分支已失效，请重新选择"
				p.PendingSelections++
				p.Rows = append(p.Rows, row)
				continue
			}
		}
		bomID := intValue(selectedItem, "id", "bomId")
		if bomID <= 0 {
			row.Reason = "上阶 BOM 缺少有效 ID"
			p.Rows = append(p.Rows, row)
			continue
		}
		parent, loaded := parents[bomID]
		if !loaded {
			parent, parentErrors[bomID] = s.loadParent(ctx, config.connectionConfig, selectedItem)
			parents[bomID] = parent
		}
		if parentErrors[bomID] != nil {
			row.Reason = parentErrors[bomID].Error()
			p.Rows = append(p.Rows, row)
			continue
		}
		row.ParentBOMID, row.ParentBOMCode = parent.BOMID, parent.BOMCode
		row.ParentCode, row.ParentName = parent.MaterialCode, parent.MaterialName
		orders, checked := existing[parent.MaterialCode]
		if !checked {
			orders, err = s.existingOrders(ctx, config.connectionConfig, parent.MaterialCode, nil)
			if err != nil {
				row.Reason = "现有工单核验失败：" + safeError(err, config.Token)
				p.Rows = append(p.Rows, row)
				continue
			}
			existing[parent.MaterialCode] = orders
		}
		group := groups[bomID]
		if group == nil {
			copy := *parent
			copy.Existing = append(make([]existingOrder, 0, len(orders)), orders...)
			copy.Action = "创建并下达"
			group = &copy
			groups[bomID] = group
		}
		group.Barcodes = append(group.Barcodes, input)
		group.BarcodeCount = len(group.Barcodes)
		group.PlanQty = group.BarcodeCount
		if len(orders) > 0 {
			row.Reason = fmt.Sprintf("已找到 %d 张活动上阶工单，仍可创建新工单", len(orders))
		}
		row.Eligible = true
		p.Eligible++
		p.Rows = append(p.Rows, row)
	}
	for _, group := range groups {
		p.Groups = append(p.Groups, group)
	}
	sort.Slice(p.Groups, func(i, j int) bool { return p.Groups[i].MaterialCode < p.Groups[j].MaterialCode })
	return p, nil
}

func (s *server) resolveInputMaterial(ctx context.Context, config connectionConfig, input string) (int64, string, string, string, error) {
	scanRaw, scanErr := s.get(ctx, config, "/mes/serial-no/getDataByScanCode?"+url.Values{"scanCode": {input}}.Encode(), nil)
	if scanErr == nil {
		id, code, name, err := s.resolveScanMaterial(ctx, config, scanRaw)
		if err == nil {
			return id, code, name, "条码", nil
		}
		scanErr = err
	}
	id, code, name, materialErr := s.resolveMaterialCode(ctx, config, input, "")
	if materialErr == nil {
		return id, code, name, "料号", nil
	}
	return 0, "", "", "", fmt.Errorf("既不是可识别条码，也不是唯一有效料号（条码识别：%v；料号识别：%v）", scanErr, materialErr)
}

func (s *server) parentBOMs(ctx context.Context, config connectionConfig, materialID int64) ([]map[string]any, error) {
	result := make([]map[string]any, 0)
	for pageNo := 1; pageNo <= 100; pageNo++ {
		raw, err := s.get(ctx, config, "/project/bom/parent-list?"+url.Values{
			"pageNo": {strconv.Itoa(pageNo)}, "pageSize": {"50"}, "materialId": {strconv.FormatInt(materialID, 10)}, "latestOnly": {"true"},
		}.Encode(), nil)
		if err != nil {
			return nil, err
		}
		items, err := objectList(raw)
		if err != nil {
			return nil, errors.New("上阶 BOM 响应格式异常")
		}
		result = append(result, items...)
		page, _ := asObject(raw)
		total := int(intValue(page, "total"))
		if len(items) == 0 || len(items) < 50 || (total > 0 && len(result) >= total) {
			return result, nil
		}
	}
	return nil, errors.New("上阶 BOM 超过 5000 条，无法完成预检")
}

func (s *server) resolveScanMaterial(ctx context.Context, config connectionConfig, raw json.RawMessage) (int64, string, string, error) {
	var scan any
	if err := decodeRaw(raw, &scan); err != nil {
		return 0, "", "", errors.New("条码接口返回不是有效 JSON")
	}
	materialID := anyInt(findValue(scan, []string{"materialId", "productMaterialId"}, 0))
	materialCode := anyString(findValue(scan, []string{"materialCode", "productMaterialCode", "productCode"}, 0))
	materialName := anyString(findValue(scan, []string{"materialName", "productMaterialName", "productName"}, 0))
	if materialID > 0 {
		return materialID, materialCode, materialName, nil
	}
	if materialCode == "" {
		return 0, "", "", errors.New("条码接口未返回 materialId 或 materialCode")
	}
	return s.resolveMaterialCode(ctx, config, materialCode, materialName)
}

func (s *server) resolveMaterialCode(ctx context.Context, config connectionConfig, materialCode, materialName string) (int64, string, string, error) {
	materialCode = strings.TrimSpace(materialCode)
	if materialCode == "" {
		return 0, "", "", errors.New("料号为空")
	}
	rawMaterials, err := s.get(ctx, config, "/mdm/material/page?"+url.Values{"pageNo": {"1"}, "pageSize": {"50"}, "materialCode": {materialCode}}.Encode(), nil)
	if err != nil {
		return 0, materialCode, materialName, fmt.Errorf("按料号反查物料 ID 失败：%w", err)
	}
	items, err := objectList(rawMaterials)
	if err != nil {
		return 0, materialCode, materialName, errors.New("物料反查响应格式异常")
	}
	exact := make([]map[string]any, 0, len(items))
	latest := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if stringValue(item, "materialCode", "code") != materialCode || intValue(item, "id") <= 0 {
			continue
		}
		exact = append(exact, item)
		if intValue(item, "isLatest") == 1 {
			latest = append(latest, item)
		}
	}
	if len(latest) == 1 {
		exact = latest
	}
	if len(exact) != 1 {
		return 0, materialCode, materialName, fmt.Errorf("料号 %s 匹配到 %d 个物料版本，无法唯一确定", materialCode, len(exact))
	}
	if materialName == "" {
		materialName = stringValue(exact[0], "materialName", "name")
	}
	return intValue(exact[0], "id"), materialCode, materialName, nil
}

func (s *server) loadParent(ctx context.Context, config connectionConfig, item map[string]any) (*orderGroup, error) {
	bomID := intValue(item, "id", "bomId")
	bomRaw, err := s.get(ctx, config, "/project/bom/get?id="+strconv.FormatInt(bomID, 10), nil)
	if err != nil {
		return nil, fmt.Errorf("BOM %d 详情查询失败：%w", bomID, err)
	}
	bom, err := asObject(bomRaw)
	if err != nil {
		return nil, fmt.Errorf("BOM %d 详情格式异常", bomID)
	}
	materialID := intValue(bom, "materialId", "parentMaterialId")
	if materialID <= 0 {
		materialID = intValue(item, "materialId", "parentMaterialId")
	}
	if materialID <= 0 {
		return nil, fmt.Errorf("BOM %d 缺少上阶物料 ID", bomID)
	}
	materialRaw, err := s.get(ctx, config, "/mdm/material/get?id="+strconv.FormatInt(materialID, 10), nil)
	if err != nil {
		return nil, fmt.Errorf("上阶物料 %d 查询失败：%w", materialID, err)
	}
	material, err := asObject(materialRaw)
	if err != nil {
		return nil, fmt.Errorf("上阶物料 %d 响应格式异常", materialID)
	}
	details, err := rawArrayField(bom, "bomDetails", "details", "detailList")
	if err != nil || len(details) == 0 {
		return nil, fmt.Errorf("BOM %d 没有可用于建单的明细", bomID)
	}
	group := &orderGroup{
		BOMID: bomID, BOMCode: stringValue(bom, "bomCode", "code"), BOMName: stringValue(bom, "bomName", "name"),
		MaterialID: materialID, MaterialCode: stringValue(material, "materialCode", "code"), MaterialName: stringValue(material, "materialName", "name"),
		RouteID: intValue(material, "routeId", "routingId"), RouteName: stringValue(material, "routeName", "routingName"),
		UnitID: intValue(material, "baseUnitId", "baseUnitid", "unitId"), UnitName: stringValue(material, "baseUnitName", "unitName"),
		BOMDetails: details,
	}
	if group.BOMCode == "" {
		group.BOMCode = stringValue(item, "bomCode", "code")
	}
	if group.BOMName == "" {
		group.BOMName = stringValue(item, "bomName", "name")
	}
	if group.MaterialCode == "" || group.MaterialName == "" || group.RouteID <= 0 || group.UnitID <= 0 {
		return nil, fmt.Errorf("上阶物料 %d 缺少料号、名称、路线或单位，禁止自动建单", materialID)
	}
	group.identity = fmt.Sprintf("%d|%d|%d|%d|%s", group.BOMID, group.MaterialID, group.RouteID, group.UnitID, group.MaterialCode)
	return group, nil
}

// loadCurrent 给"当前料号"建单：查该料号自己作为成品的最新 BOM，复用 loadParent 的物料/明细装配逻辑。
// 当前料号成品 BOM 的 materialId 就是它自己，loadParent 会取到同一物料，identity 口径一致。
func (s *server) loadCurrent(ctx context.Context, config connectionConfig, materialID int64) (*orderGroup, error) {
	raw, err := s.get(ctx, config, "/project/bom/page?"+url.Values{
		"pageNo": {"1"}, "pageSize": {"50"}, "materialId": {strconv.FormatInt(materialID, 10)},
	}.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("当前料号 %d 的成品 BOM 查询失败：%w", materialID, err)
	}
	items, err := objectList(raw)
	if err != nil {
		return nil, fmt.Errorf("当前料号 %d 的成品 BOM 响应格式异常", materialID)
	}
	var selected map[string]any
	for _, item := range items {
		if intValue(item, "isLatest") == 1 {
			selected = item
			break
		}
	}
	if selected == nil && len(items) > 0 {
		selected = items[0]
	}
	if selected == nil {
		return nil, fmt.Errorf("当前料号 %d 没有可用的成品 BOM", materialID)
	}
	bomID := intValue(selected, "id", "bomId")
	if bomID <= 0 {
		return nil, fmt.Errorf("当前料号 %d 的成品 BOM 缺少有效 ID", materialID)
	}
	return s.loadParent(ctx, config, map[string]any{"id": json.Number(strconv.FormatInt(bomID, 10))})
}

func (s *server) existingOrders(ctx context.Context, config connectionConfig, materialCode string, logger *runLogger) ([]existingOrder, error) {
	return s.ordersForMaterial(ctx, config, materialCode, logger, true)
}

func (s *server) ordersForMaterial(ctx context.Context, config connectionConfig, materialCode string, logger *runLogger, activeOnly bool) ([]existingOrder, error) {
	result := make([]existingOrder, 0)
	for pageNo := 1; pageNo <= 100; pageNo++ {
		raw, err := s.get(ctx, config, "/pmc/work-order/page?"+url.Values{"pageNo": {strconv.Itoa(pageNo)}, "pageSize": {"50"}, "materialCode": {materialCode}}.Encode(), logger)
		if err != nil {
			return nil, err
		}
		items, err := objectList(raw)
		if err != nil {
			return nil, errors.New("现有工单响应格式异常")
		}
		for _, item := range items {
			if stringValue(item, "materialCode") != materialCode {
				continue
			}
			status := stringValue(item, "workOrderStatus", "status")
			if !activeOnly || activeOrderStatuses[status] {
				plan := numberString(item, "planQty")
				completed := numberString(item, "completedQty")
				result = append(result, existingOrder{
					ID: intValue(item, "id"), WorkOrderNo: stringValue(item, "workOrderNo", "woNo"), Status: status,
					PlanQty: plan, CompletedQty: completed, RemainingQty: remainingQty(plan, completed),
					ProductionLineName: stringValue(item, "productionLineName", "lineName"),
				})
			}
		}
		page, err := asObject(raw)
		if err != nil {
			return nil, errors.New("现有工单分页响应格式异常")
		}
		total := int(intValue(page, "total"))
		if len(items) == 0 || len(items) < 50 || (total > 0 && pageNo*50 >= total) {
			return result, nil
		}
	}
	return nil, errors.New("现有工单超过 5000 条，无法完成预核")
}

func (s *server) loadLines(ctx context.Context, config connectionConfig, logger *runLogger) ([]productionLine, error) {
	raw, err := s.get(ctx, config, "/system/line/page?pageNo=1&pageSize=100&status=1", logger)
	if err != nil {
		return nil, err
	}
	items, err := objectList(raw)
	if err != nil {
		return nil, errors.New("生产线响应格式异常")
	}
	result := make([]productionLine, 0, len(items))
	for _, item := range items {
		line := productionLine{ID: intValue(item, "id", "lineId"), Code: stringValue(item, "lineCode", "code"), Name: stringValue(item, "lineName", "name")}
		if line.ID > 0 && line.Name != "" {
			result = append(result, line)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Code < result[j].Code })
	return result, nil
}

func (s *server) startJob(p *preview, config requestConfig) (*runJob, error) {
	results := make([]groupResult, len(p.Groups))
	for i, group := range p.Groups {
		results[i] = groupResult{BOMID: group.BOMID, MaterialCode: group.MaterialCode, BarcodeCount: group.BarcodeCount, PlanQty: group.PlanQty, Status: "排队"}
	}
	return s.startJobWithState(p, config, "", results)
}

func runRoot() (string, error) {
	root := filepath.Join(appdata.DirLogs, "upgrade")
	return root, os.MkdirAll(root, 0700)
}

// validRunDir 只允许续跑本工具运行记录目录里的任务，避免任意路径读取。
func validRunDir(dir string) (string, error) {
	dirAbs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	exe, _ := os.Executable()
	if !appdata.IsRunDir(dirAbs, filepath.Join(appdata.DirLogs, "upgrade")) &&
		!appdata.IsRunDir(dirAbs, filepath.Join(appdata.DirLogs, "upgrade-runs")) &&
		(exe == "" || !appdata.IsRunDir(dirAbs, filepath.Join(filepath.Dir(exe), "运行记录"))) {
		return "", errors.New("运行记录目录必须位于本工具的运行记录目录内")
	}
	return dirAbs, nil
}

func (s *server) startJobWithState(p *preview, config requestConfig, output string, results []groupResult) (*runJob, error) {
	if !s.runMu.TryLock() {
		return nil, errors.New("已有创建任务正在执行，请等待完成")
	}
	root, err := runRoot()
	if err != nil {
		s.runMu.Unlock()
		return nil, err
	}
	dir := output
	if dir == "" {
		dir, err = os.MkdirTemp(root, "upgrade-"+time.Now().Format("20060102_150405")+"_")
		if err != nil {
			s.runMu.Unlock()
			return nil, err
		}
	}
	completed := 0
	for _, row := range results {
		if row.Status != "排队" {
			completed++
		}
	}
	job := &runJob{ID: randomID(), Status: "运行中", LogDir: dir, Total: len(results), Completed: completed, Results: results, StartedAt: time.Now()}
	s.mu.Lock()
	s.jobs[job.ID] = job
	s.mu.Unlock()
	writeRunFile(dir, "preview.json", p)
	writeRunFile(dir, "config.json", map[string]any{
		"baseUrl": config.BaseURL, "tenantId": config.TenantID, "barcodes": config.Barcodes,
		"parentBomSelections": config.ParentBOMSelections,
		"productionLineId":    config.ProductionLineID, "productionLineName": config.ProductionLineName,
		"planStartDate": config.PlanStartDate, "planFinishDate": config.PlanFinishDate,
		"continueOnShortage": config.ContinueOnShortage,
	})
	job.persist()
	s.wg.Add(1)
	platform.ActiveJobs.Add(1)
	go func() {
		defer s.wg.Done()
		defer platform.ActiveJobs.Add(-1)
		defer s.runMu.Unlock()
		err := s.execute(s.jobContext(), p, config, job)
		job.finish(err, config.Token)
		if err != nil {
			s.appLog.Printf("ERROR job_stopped jobId=%s logDir=%q error=%q", job.ID, job.LogDir, safeError(err, config.Token))
		} else {
			s.appLog.Printf("INFO job_completed jobId=%s logDir=%q", job.ID, job.LogDir)
		}
	}()
	return job, nil
}

func (s *server) execute(ctx context.Context, p *preview, config requestConfig, job *runJob) error {
	logger, err := newRunLogger(job.LogDir, config, s.appLog)
	if err != nil {
		return err
	}
	defer logger.close()
	logger.event("INFO", "queue_started", map[string]any{"groups": len(p.Groups), "barcodes": p.Eligible})

	lines, err := s.loadLines(ctx, config.connectionConfig, logger)
	if err != nil || !linePresent(lines, config.ProductionLineID, config.ProductionLineName) {
		if err == nil {
			err = errors.New("生产线在执行前已失效")
		}
		return err
	}
	barcodeInputs := make(map[string]bool)
	for _, row := range p.Rows {
		if row.InputType == "条码" && row.Eligible {
			barcodeInputs[row.Barcode] = true
		}
	}
	for i, group := range p.Groups {
		job.update(i, group.MaterialCode, groupResult{BOMID: group.BOMID, MaterialCode: group.MaterialCode, BarcodeCount: group.BarcodeCount, PlanQty: group.PlanQty, Status: "执行前核验"})
		logger.event("INFO", "group_started", map[string]any{"bomId": group.BOMID, "materialCode": group.MaterialCode, "barcodeCount": group.BarcodeCount, "planQty": group.PlanQty})

		existing, err := s.existingOrders(ctx, config.connectionConfig, group.MaterialCode, logger)
		if err != nil {
			return job.stop(i, "现有工单复核失败，队列停止", err)
		}
		logger.event("INFO", "existing_orders_checked", map[string]any{"materialCode": group.MaterialCode, "activeOrders": len(existing), "newOrderAllowed": true})
		parent, err := s.loadParent(ctx, config.connectionConfig, map[string]any{"id": json.Number(strconv.FormatInt(group.BOMID, 10))})
		if err != nil || parent.identity != group.identity {
			if err == nil {
				err = errors.New("BOM、上阶物料、路线或单位在预览后发生变化")
			}
			return job.stop(i, "核验失败，队列停止", err)
		}
		parent.BarcodeCount, parent.PlanQty, parent.Barcodes = group.BarcodeCount, group.PlanQty, group.Barcodes
		body := makeCreatePayload(parent, config)
		writeRunFile(job.LogDir, fmt.Sprintf("%02d-create-request.json", i+1), body)
		job.update(i, group.MaterialCode, groupResult{BOMID: group.BOMID, MaterialCode: group.MaterialCode, BarcodeCount: group.BarcodeCount, PlanQty: group.PlanQty, Status: "正在创建，结果待确认"})
		createdRaw, err := s.post(ctx, config.connectionConfig, "/pmc/work-order/create", body, logger)
		if err != nil {
			return job.stop(i, "创建结果未知，禁止自动重试", err)
		}
		workOrderID, err := parseCreatedID(createdRaw)
		if err != nil {
			return job.stop(i, "创建响应不明确，禁止自动重试", err)
		}
		result := groupResult{BOMID: group.BOMID, MaterialCode: group.MaterialCode, BarcodeCount: group.BarcodeCount, PlanQty: group.PlanQty, Status: "已创建，准备下达", WorkOrderID: workOrderID}
		job.update(i, group.MaterialCode, result)
		writeRunFile(job.LogDir, fmt.Sprintf("%02d-create-result.json", i+1), map[string]any{"workOrderId": workOrderID, "response": createdRaw})
		logger.event("INFO", "work_order_created", map[string]any{"workOrderId": workOrderID, "materialCode": group.MaterialCode})

		orderRaw, err := s.get(ctx, config.connectionConfig, "/pmc/work-order/get?id="+strconv.FormatInt(workOrderID, 10), logger)
		if err != nil {
			return job.stopWith(i, result, "工单已创建，详情核验失败", err)
		}
		order, err := asObject(orderRaw)
		if err != nil || intValue(order, "id") != workOrderID || stringValue(order, "materialCode") != group.MaterialCode {
			return job.stopWith(i, result, "工单已创建，身份核验失败", errors.New("创建后的工单身份与预期不一致"))
		}
		result.WorkOrderNo = stringValue(order, "workOrderNo", "woNo")
		job.update(i, group.MaterialCode, result)
		releaseDetailsRaw, err := s.get(ctx, config.connectionConfig, "/pmc/work-order/getWorkReleaseList?ids="+strconv.FormatInt(workOrderID, 10), logger)
		if err != nil {
			return job.stopWith(i, result, "工单已创建，获取下达明细失败", err)
		}
		releaseDetails, err := rawArray(releaseDetailsRaw)
		if err != nil || len(releaseDetails) == 0 {
			return job.stopWith(i, result, "工单已创建，但没有可下达明细", errors.New("下达明细为空，可能仍待审批"))
		}
		releaseBody := map[string]any{
			"ids": []int64{workOrderID}, "releaseType": "FULL", "releaseQty": nil,
			"isContinue": map[bool]string{true: "Y", false: "N"}[config.ContinueOnShortage], "details": releaseDetails,
		}
		writeRunFile(job.LogDir, fmt.Sprintf("%02d-release-request.json", i+1), releaseBody)
		result.Status = "正在下达，结果待确认"
		job.update(i, group.MaterialCode, result)
		releaseRaw, err := s.post(ctx, config.connectionConfig, "/pmc/work-order/release", releaseBody, logger)
		if err != nil {
			return job.stopWith(i, result, "工单已创建，下达结果未知", err)
		}
		writeRunFile(job.LogDir, fmt.Sprintf("%02d-release-result.json", i+1), map[string]any{"response": releaseRaw})
		logger.event("INFO", "work_order_released", map[string]any{"workOrderId": workOrderID, "workOrderNo": result.WorkOrderNo})

		verifiedRaw, err := s.get(ctx, config.connectionConfig, "/pmc/work-order/get?id="+strconv.FormatInt(workOrderID, 10), logger)
		if err != nil {
			return job.stopWith(i, result, "下达已返回成功，工单状态核验失败", err)
		}
		verified, _ := asObject(verifiedRaw)
		status := stringValue(verified, "workOrderStatus", "status")
		if !releasedOrderStatuses[status] {
			return job.stopWith(i, result, "下达已返回成功，状态待人工核实", fmt.Errorf("当前工单状态为 %s", status))
		}
		taskCount, err := s.waitForTasks(ctx, config.connectionConfig, result.WorkOrderNo, logger)
		if err != nil || taskCount == 0 {
			if err == nil {
				err = errors.New("未查到自动生成的工序任务")
			}
			return job.stopWith(i, result, "工单已下达，任务待人工核实", err)
		}
		result.Status, result.TaskCount = "完成", taskCount
		for _, code := range group.Barcodes {
			if barcodeInputs[code] {
				result.SuccessCodes = append(result.SuccessCodes, code)
			}
		}
		job.update(i, "", result)
		logger.event("INFO", "group_completed", map[string]any{"workOrderId": workOrderID, "workOrderNo": result.WorkOrderNo, "taskCount": taskCount})
		time.Sleep(500 * time.Millisecond)
	}
	logger.event("INFO", "queue_completed", map[string]any{"groups": len(p.Groups)})
	return nil
}

func makeCreatePayload(group *orderGroup, config requestConfig) map[string]any {
	return map[string]any{
		"workOrderType": "MANUAL", "sourceType": "MANUAL",
		"materialId": group.MaterialID, "materialCode": group.MaterialCode, "materialName": group.MaterialName,
		"bomId": group.BOMID, "bomName": group.BOMName,
		"routingId": group.RouteID, "routingName": group.RouteName,
		"unitId": group.UnitID, "unitName": group.UnitName,
		"planQty":          group.PlanQty,
		"planStartDate":    config.PlanStartDate + "T00:00:00+07:00",
		"planFinishDate":   config.PlanFinishDate + "T23:59:59+07:00",
		"productionLineId": config.ProductionLineID, "productionLineName": config.ProductionLineName,
		"priority": 3, "isUrgent": "0", "needSerialLabel": "0", "workOrderStatus": "CF",
		"bomDetails": group.BOMDetails,
	}
}

func (s *server) taskCount(ctx context.Context, config connectionConfig, woNo string, logger *runLogger) (int, error) {
	if woNo == "" {
		return 0, errors.New("工单号为空，无法核验任务")
	}
	raw, err := s.get(ctx, config, "/mes/process-task/page?"+url.Values{"pageNo": {"1"}, "pageSize": {"50"}, "woNo": {woNo}}.Encode(), logger)
	if err != nil {
		return 0, err
	}
	object, err := asObject(raw)
	if err != nil {
		return 0, errors.New("任务分页响应格式异常")
	}
	total := int(intValue(object, "total"))
	if total == 0 {
		items, _ := objectList(raw)
		total = len(items)
	}
	return total, nil
}

func (s *server) waitForTasks(ctx context.Context, config connectionConfig, woNo string, logger *runLogger) (int, error) {
	for attempt := 0; attempt < 5; attempt++ {
		count, err := s.taskCount(ctx, config, woNo, logger)
		if err != nil || count > 0 {
			return count, err
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return 0, nil
}

func linePresent(lines []productionLine, id int64, name string) bool {
	for _, line := range lines {
		if line.ID == id && line.Name == name {
			return true
		}
	}
	return false
}

func parseCreatedID(raw json.RawMessage) (int64, error) {
	var number json.Number
	if err := decodeRaw(raw, &number); err == nil {
		if id, err := strconv.ParseInt(number.String(), 10, 64); err == nil && id > 0 {
			return id, nil
		}
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if id, err := strconv.ParseInt(text, 10, 64); err == nil && id > 0 {
			return id, nil
		}
	}
	object, err := asObject(raw)
	if err == nil {
		if id := intValue(object, "id", "workOrderId"); id > 0 {
			return id, nil
		}
	}
	return 0, errors.New("创建接口未返回有效工单 ID")
}

// logSMOMCall 保留逐条请求的运行日志；真正的 HTTP 细节已交给 smomclient。
func logSMOMCall(logger *runLogger, method, path string, err error, started time.Time) {
	if logger == nil {
		return
	}
	fields := map[string]any{"method": method, "path": path, "durationMs": time.Since(started).Milliseconds()}
	if err != nil {
		fields["error"] = err.Error()
		logger.event("ERROR", "api_request", fields)
		return
	}
	logger.event("INFO", "api_request", fields)
}

func (s *server) get(ctx context.Context, config connectionConfig, path string, logger *runLogger) (json.RawMessage, error) {
	started := time.Now()
	data, err := smomclient.Get(ctx, s.client, config, path)
	if err != nil {
		err = fmt.Errorf("GET %s 请求失败：%w", path, err)
	}
	logSMOMCall(logger, http.MethodGet, path, err, started)
	return data, err
}

func (s *server) post(ctx context.Context, config connectionConfig, path string, body any, logger *runLogger) (json.RawMessage, error) {
	started := time.Now()
	data, err := smomclient.Post(ctx, s.client, config, path, body)
	if err != nil {
		err = fmt.Errorf("POST %s 请求失败：%w", path, err)
	}
	logSMOMCall(logger, http.MethodPost, path, err, started)
	return data, err
}

func asObject(raw json.RawMessage) (map[string]any, error) {
	var value any
	if err := decodeRaw(raw, &value); err != nil {
		return nil, err
	}
	if object, ok := value.(map[string]any); ok {
		return object, nil
	}
	if items, ok := value.([]any); ok && len(items) == 1 {
		if object, ok := items[0].(map[string]any); ok {
			return object, nil
		}
	}
	return nil, errors.New("响应不是对象")
}

func objectList(raw json.RawMessage) ([]map[string]any, error) {
	var value any
	if err := decodeRaw(raw, &value); err != nil {
		return nil, err
	}
	if object, ok := value.(map[string]any); ok {
		for _, key := range []string{"list", "records", "rows"} {
			if list, exists := object[key]; exists {
				value = list
				break
			}
		}
	}
	items, ok := value.([]any)
	if !ok {
		return nil, errors.New("响应不是列表")
	}
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("列表含非对象项")
		}
		result = append(result, object)
	}
	return result, nil
}

func rawArray(raw json.RawMessage) ([]json.RawMessage, error) {
	var result []json.RawMessage
	if err := json.Unmarshal(raw, &result); err == nil {
		return result, nil
	}
	object, err := asObject(raw)
	if err != nil {
		return nil, errors.New("响应不是数组")
	}
	return rawArrayField(object, "list", "details", "records")
}

func rawArrayField(object map[string]any, keys ...string) ([]json.RawMessage, error) {
	for _, key := range keys {
		value, exists := object[key]
		if !exists {
			continue
		}
		items, ok := value.([]any)
		if !ok {
			return nil, fmt.Errorf("字段 %s 不是数组", key)
		}
		result := make([]json.RawMessage, 0, len(items))
		for _, item := range items {
			b, err := json.Marshal(item)
			if err != nil {
				return nil, err
			}
			result = append(result, b)
		}
		return result, nil
	}
	return nil, errors.New("找不到数组字段")
}

func nestedValue(object map[string]any, keys ...string) any {
	return findValue(object, keys, 0)
}

func findValue(value any, keys []string, depth int) any {
	if value == nil || depth > 6 {
		return nil
	}
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range keys {
			if found, ok := typed[key]; ok && found != nil {
				return found
			}
		}
		preferred := []string{"material", "materialInfo", "serial", "serialInfo", "serialNo", "product", "data"}
		visited := make(map[string]bool, len(preferred))
		for _, key := range preferred {
			visited[key] = true
			if found := findValue(typed[key], keys, depth+1); found != nil {
				return found
			}
		}
		remaining := make([]string, 0, len(typed))
		for key := range typed {
			if !visited[key] {
				remaining = append(remaining, key)
			}
		}
		sort.Strings(remaining)
		for _, key := range remaining {
			if found := findValue(typed[key], keys, depth+1); found != nil {
				return found
			}
		}
	case []any:
		for _, item := range typed {
			if found := findValue(item, keys, depth+1); found != nil {
				return found
			}
		}
	}
	return nil
}

func anyInt(value any) int64 {
	switch typed := value.(type) {
	case json.Number:
		result, _ := strconv.ParseInt(typed.String(), 10, 64)
		return result
	case float64:
		return int64(typed)
	case string:
		result, _ := strconv.ParseInt(typed, 10, 64)
		return result
	}
	return 0
}

func anyString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	}
	return ""
}

func intValue(object map[string]any, keys ...string) int64 {
	return anyInt(nestedValue(object, keys...))
}

func stringValue(object map[string]any, keys ...string) string {
	return anyString(nestedValue(object, keys...))
}

func numberString(object map[string]any, keys ...string) string {
	value := nestedValue(object, keys...)
	switch typed := value.(type) {
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case string:
		return typed
	}
	return ""
}

// remainingQty 计算工单余量（计划数 - 完工数），结果去掉多余小数；任一数值异常时返回空串。
func remainingQty(plan, completed string) string {
	parse := func(s string) (float64, bool) {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		v, err := strconv.ParseFloat(s, 64)
		return v, err == nil
	}
	p, okP := parse(plan)
	c, okC := parse(completed)
	if !okP || !okC {
		return ""
	}
	remain := p - c
	if remain < 0 {
		remain = 0
	}
	return strconv.FormatFloat(remain, 'f', -1, 64)
}

func decodeRaw(raw []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	return decoder.Decode(target)
}

func decodeJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 256<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("请求格式错误")
	}
	return nil
}

func newRunLogger(dir string, config requestConfig, appLog *log.Logger) (*runLogger, error) {
	file, err := os.OpenFile(filepath.Join(dir, "events.ndjson"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	logger := &runLogger{file: file, runID: randomID(), appLog: appLog}
	logger.event("INFO", "run_started", map[string]any{
		"baseUrl": config.BaseURL, "tenantId": config.TenantID, "barcodes": len(config.Barcodes),
		"productionLineId": config.ProductionLineID, "continueOnShortage": config.ContinueOnShortage,
	})
	return logger, nil
}

func (l *runLogger) event(level, event string, fields map[string]any) {
	if l == nil {
		return
	}
	row := map[string]any{"time": time.Now().Format(time.RFC3339Nano), "level": level, "event": event, "runId": l.runID}
	for key, value := range fields {
		row[key] = value
	}
	b, err := json.Marshal(row)
	if err != nil {
		return
	}
	l.mu.Lock()
	_, _ = l.file.Write(append(b, '\n'))
	l.mu.Unlock()
	if l.appLog != nil {
		l.appLog.Printf("upgrade_event run=%s event=%s detail=%s", l.runID, event, string(b))
	}
}

func (l *runLogger) close() {
	if l == nil {
		return
	}
	l.event("INFO", "run_finished", nil)
	_ = l.file.Close()
}

func (j *runJob) update(index int, current string, row groupResult) {
	j.mu.Lock()
	j.Current = current
	j.Results[index] = row
	j.Completed = 0
	for _, result := range j.Results {
		if result.Status == "完成" || strings.Contains(result.Status, "停止") || strings.Contains(result.Status, "失败") || strings.Contains(result.Status, "未知") || strings.Contains(result.Status, "核实") {
			j.Completed++
		}
	}
	j.mu.Unlock()
	j.persist()
}

func (j *runJob) stop(index int, status string, err error) error {
	row := j.Results[index]
	row.Status, row.Reason = status, err.Error()
	j.update(index, "", row)
	return fmt.Errorf("%w；运行记录：%s", err, j.LogDir)
}

func (j *runJob) stopWith(index int, row groupResult, status string, err error) error {
	row.Status, row.Reason = status, err.Error()
	j.update(index, "", row)
	return fmt.Errorf("%w；运行记录：%s", err, j.LogDir)
}

func (j *runJob) finish(err error, token string) {
	j.mu.Lock()
	ended := time.Now()
	j.EndedAt = &ended
	if err != nil {
		j.Status, j.Error, j.Hint = "已停止", safeError(err, token), errorHint(err)
	} else {
		j.Status = "已完成"
	}
	j.Current = ""
	j.mu.Unlock()
	j.persist()
}

func (j *runJob) snapshot() map[string]any {
	j.mu.RLock()
	defer j.mu.RUnlock()
	results := append([]groupResult(nil), j.Results...)
	return map[string]any{
		"id": j.ID, "status": j.Status, "logDir": j.LogDir, "total": j.Total, "completed": j.Completed,
		"current": j.Current, "error": j.Error, "hint": j.Hint, "results": results, "startedAt": j.StartedAt, "endedAt": j.EndedAt,
		"events": friendlyEvents(tailLog(appdata.RunFile(j.LogDir, "events.ndjson", "事件日志.ndjson"), 80), 20),
	}
}

func friendlyEvents(lines []string, max int) []displayEvent {
	result := make([]displayEvent, 0, len(lines))
	for _, line := range lines {
		var event map[string]any
		if json.Unmarshal([]byte(line), &event) != nil {
			continue
		}
		name, level := anyString(event["event"]), anyString(event["level"])
		message := ""
		switch name {
		case "run_started":
			message = fmt.Sprintf("开始执行上阶工单任务，共收到 %d 个条码或料号", anyInt(event["barcodes"]))
		case "queue_started":
			message = fmt.Sprintf("任务已排队：准备处理 %d 个上阶料号，共 %d 个有效输入", anyInt(event["groups"]), anyInt(event["barcodes"]))
		case "group_started":
			message = fmt.Sprintf("开始处理上阶料号 %s，计划数量 %d", anyString(event["materialCode"]), anyInt(event["planQty"]))
		case "existing_orders_checked":
			message = fmt.Sprintf("已核对上阶料号 %s：现有活动工单 %d 张，本次仍会新建", anyString(event["materialCode"]), anyInt(event["activeOrders"]))
		case "work_order_created":
			message = fmt.Sprintf("上阶料号 %s 已创建工单，工单 ID %d", anyString(event["materialCode"]), anyInt(event["workOrderId"]))
		case "work_order_released":
			message = fmt.Sprintf("工单 %s 已成功下达", anyString(event["workOrderNo"]))
		case "group_completed":
			message = fmt.Sprintf("工单 %s 已完成，已生成 %d 个工序任务", anyString(event["workOrderNo"]), anyInt(event["taskCount"]))
		case "queue_completed":
			message = fmt.Sprintf("全部完成，共处理 %d 张上阶工单", anyInt(event["groups"]))
		case "run_finished":
			message = "执行记录已保存"
		}
		if message == "" {
			continue
		}
		at := anyString(event["time"])
		if parsed, err := time.Parse(time.RFC3339Nano, at); err == nil {
			at = parsed.Format("15:04:05")
		}
		result = append(result, displayEvent{Time: at, Level: level, Message: message})
	}
	if len(result) > max {
		result = result[len(result)-max:]
	}
	return result
}

func (j *runJob) persist() { writeRunFile(j.LogDir, "state.json", j.snapshot()) }

func tailLog(path string, max int) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > max {
		lines = lines[len(lines)-max:]
	}
	return lines
}

func safeError(err error, token string) string { return smomclient.SafeError(err, token) }

func errorHint(err error) string {
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "401") || strings.Contains(message, "令牌"):
		return "重新登录 SMOM 后复制新令牌，确认令牌没有 Bearer 前缀和空格。"
	case strings.Contains(message, "登录失败") || strings.Contains(message, "账号") || strings.Contains(message, "密码"):
		return "核对所选正式/测试环境及账号密码；连续失败可能触发账号锁定，请勿反复尝试。"
	case strings.Contains(message, "403") || strings.Contains(message, "权限"):
		return "确认当前账号拥有条码、BOM、工单创建和工单下达权限。"
	case strings.Contains(message, "bom") || strings.Contains(message, "上阶"):
		return "在 BOM 页面核对上阶关系、最新版本、审核发布状态和 BOM 明细。"
	case strings.Contains(message, "生产线"):
		return "重新获取生产线并选择启用状态的生产线。"
	case strings.Contains(message, "计划数量"):
		return "重新预览，并为每张待建工单填写 1 到 1000000 的整数。"
	case strings.Contains(message, "物料不足"):
		return "核对库存；如现场确认允许欠料下达，重新预览并勾选“物料不足时仍继续下达”。"
	case strings.Contains(message, "timeout") || strings.Contains(message, "超时") || strings.Contains(message, "connection") || strings.Contains(message, "http 5"):
		return "检查 SMOM 服务和网络。若发生在创建或下达阶段，先到 SMOM 核实是否已成功，禁止直接重试。"
	case strings.Contains(message, "预览已失效"):
		return "重新执行只读预检；预览有效期为 30 分钟且执行一次后即失效。"
	default:
		return "查看页面中的失败阶段和运行记录目录，将 events.ndjson中的最后一条 ERROR 提供给维护人员。"
	}
}

func randomID() string { return smomclient.RandomID(16) }

func writeRunFile(dir, name string, value any) {
	b, err := json.MarshalIndent(value, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(dir, name), b, 0600)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	smomclient.WriteJSON(w, status, value)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error(), "hint": errorHint(err)})
}
