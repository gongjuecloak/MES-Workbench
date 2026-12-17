package route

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

//go:embed web/index.html web/change.html
var webFiles embed.FS

var allowedStatuses = map[string]bool{"AP": true, "RL": true, "IP": true}

type requestConfig struct {
	smomauth.Config
	RouteID    int64  `json:"routeId"`
	MaterialID *int64 `json:"materialId"`
}

type route struct {
	ID        int64  `json:"id"`
	RouteCode string `json:"routeCode"`
	RouteName string `json:"routeName"`
}

type workOrder struct {
	ID              int64           `json:"id"`
	WorkOrderNo     string          `json:"workOrderNo"`
	RoutingID       int64           `json:"routingId"`
	WorkOrderStatus string          `json:"workOrderStatus"`
	MaterialID      int64           `json:"materialId"`
	MaterialCode    string          `json:"materialCode"`
	MaterialName    string          `json:"materialName"`
	PlanQty         json.Number     `json:"planQty"`
	TenantID        json.RawMessage `json:"tenantId"`
}

type page[T any] struct {
	List  []T `json:"list"`
	Total int `json:"total"`
}

type previewRow struct {
	ID        int64  `json:"id"`
	WorkOrder string `json:"workOrderNo"`
	Material  string `json:"materialCode"`
	Status    string `json:"status"`
	Eligible  bool   `json:"eligible"`
	Reason    string `json:"reason"`
}

type preview struct {
	ID       string       `json:"id"`
	Route    route        `json:"route"`
	Total    int          `json:"total"`
	Eligible int          `json:"eligible"`
	Rows     []previewRow `json:"rows"`
	Created  time.Time    `json:"created"`
	config   requestConfig
	orders   []workOrder
	routeRaw json.RawMessage
}

type applyRequest struct {
	PreviewID string        `json:"previewId"`
	Config    requestConfig `json:"config"`
	Confirm   string        `json:"confirm"`
}

type resultRow struct {
	ID        int64  `json:"id"`
	WorkOrder string `json:"workOrderNo"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
}

type applyResponse struct {
	Results []resultRow `json:"results"`
	LogDir  string      `json:"logDir"`
}

type resumeRequest struct {
	LogDir  string        `json:"logDir"`
	Config  requestConfig `json:"config"`
	Confirm string        `json:"confirm"`
}

type runJob struct {
	mu        sync.RWMutex
	ID        string      `json:"id"`
	Status    string      `json:"status"`
	LogDir    string      `json:"logDir"`
	Total     int         `json:"total"`
	Completed int         `json:"completed"`
	Current   string      `json:"current,omitempty"`
	Error     string      `json:"error,omitempty"`
	Results   []resultRow `json:"results"`
	StartedAt time.Time   `json:"startedAt"`
	EndedAt   *time.Time  `json:"endedAt,omitempty"`
}

// runLogger writes one JSON object per line, so a failed run can be filtered by
// time, work order, event or request path without ever logging the token.
type runLogger struct {
	mu     sync.Mutex
	file   *os.File
	runID  string
	logDir string
}

func newRunLogger(dir string, config requestConfig) (*runLogger, error) {
	file, err := os.OpenFile(filepath.Join(dir, "events.ndjson"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	logger := &runLogger{file: file, runID: randomID(), logDir: dir}
	logger.event("INFO", "run_started", map[string]any{
		"baseUrl": config.BaseURL, "tenantId": config.TenantID,
		"routeId": config.RouteID, "materialId": config.MaterialID,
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
}

func (l *runLogger) close() {
	if l == nil {
		return
	}
	l.event("INFO", "run_finished", nil)
	_ = l.file.Close()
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

// NewServer 创建一个可优雅停止的助手实例。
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
	mux.HandleFunc("GET /change", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, webFiles, "web/change.html")
	})
	mux.HandleFunc("POST /api/change-preview", s.changeRoute)
	mux.HandleFunc("POST /api/change-apply", s.changeRoute)
	mux.HandleFunc("POST /api/routes", s.routes)
	mux.HandleFunc("POST /api/preview", s.preview)
	mux.HandleFunc("POST /api/apply", s.apply)
	mux.HandleFunc("POST /api/resume", s.resume)
	mux.HandleFunc("GET /api/jobs/", s.jobStatus)
	return mux
}

func (s *server) jobContext() context.Context {
	if s.rootCtx != nil {
		return s.rootCtx
	}
	return context.Background()
}

// Stop 取消正在执行的任务并等待收尾，最多等 8 秒。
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
			s.appLog.Printf("WARN route_stop_timeout")
		}
	}
}

func (s *server) routes(w http.ResponseWriter, r *http.Request) {
	var config requestConfig
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&config); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	config.Config, _ = s.auth.Config(r)
	config, err := validateConnection(config)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	routes, err := s.allRoutes(r.Context(), config)
	if err != nil {
		s.appLog.Printf("WARN routes_load_failed tenantId=%s error=%q", config.TenantID, safeError(err, config.Token))
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.appLog.Printf("INFO routes_loaded tenantId=%s count=%d", config.TenantID, len(routes))
	writeJSON(w, http.StatusOK, routes)
}

func (s *server) index(w http.ResponseWriter, r *http.Request) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "页面加载失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

func (s *server) preview(w http.ResponseWriter, r *http.Request) {
	config, err := decodeConfig(r, s.auth)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	p, err := s.buildPreview(r.Context(), config)
	if err != nil {
		s.appLog.Printf("WARN preview_failed routeId=%d tenantId=%s error=%q", config.RouteID, config.TenantID, safeError(err, config.Token))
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
	s.appLog.Printf("INFO preview_created previewId=%s routeId=%d total=%d eligible=%d", p.ID, config.RouteID, p.Total, p.Eligible)
	writeJSON(w, http.StatusOK, p)
}

func (s *server) apply(w http.ResponseWriter, r *http.Request) {
	var input applyRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	if input.Confirm != "确认保存" {
		writeError(w, http.StatusBadRequest, errors.New("请输入“确认保存”后才能执行"))
		return
	}
	input.Config.Config, _ = s.auth.Config(r)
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
		writeError(w, http.StatusConflict, errors.New("保存配置与预览不一致，请重新预览"))
		return
	}
	job, err := s.startJob(p, config, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func (s *server) resume(w http.ResponseWriter, r *http.Request) {
	var input resumeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	if input.Confirm != "确认继续" {
		writeError(w, http.StatusBadRequest, errors.New("请输入“确认继续”后才能续跑"))
		return
	}
	input.Config.Config, _ = s.auth.Config(r)
	config, err := validateConfig(input.Config)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	p, results, output, err := loadRun(input.LogDir, config)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	job, err := s.startJobWithState(p, config, output, results)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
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

func decodeConfig(r *http.Request, auth *smomauth.Store) (requestConfig, error) {
	var config requestConfig
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&config); err != nil {
		return config, errors.New("请求格式错误")
	}
	config.Config, _ = auth.Config(r)
	return validateConfig(config)
}

func validateConfig(config requestConfig) (requestConfig, error) {
	config, err := validateConnection(config)
	if err != nil {
		return config, err
	}
	if config.RouteID <= 0 {
		return config, errors.New("请先获取并选择有效路线")
	}
	if config.MaterialID != nil && *config.MaterialID <= 0 {
		return config, errors.New("物料 ID 必须大于 0")
	}
	return config, nil
}

func validateConnection(config requestConfig) (requestConfig, error) {
	connection, err := smomauth.Validate(config.Config)
	config.Config = connection
	return config, err
}

func sameSelection(a, b requestConfig) bool {
	if a.BaseURL != b.BaseURL || a.TenantID != b.TenantID || a.RouteID != b.RouteID {
		return false
	}
	if a.MaterialID == nil || b.MaterialID == nil {
		return a.MaterialID == nil && b.MaterialID == nil
	}
	return *a.MaterialID == *b.MaterialID
}

func (s *server) buildPreview(ctx context.Context, config requestConfig) (*preview, error) {
	raw, err := s.get(ctx, config, "/edm/route/get?id="+strconv.FormatInt(config.RouteID, 10), nil)
	if err != nil {
		return nil, err
	}
	var selected route
	if err := json.Unmarshal(raw, &selected); err != nil || selected.ID != config.RouteID {
		return nil, errors.New("未取得对应路线")
	}
	orders, err := s.orders(ctx, config)
	if err != nil {
		return nil, err
	}
	if config.MaterialID != nil {
		filtered := orders[:0]
		for _, order := range orders {
			if order.MaterialID == *config.MaterialID {
				filtered = append(filtered, order)
			}
		}
		orders = filtered
	}
	sort.Slice(orders, func(i, j int) bool { return orders[i].ID < orders[j].ID })
	rows, eligible := make([]previewRow, 0, len(orders)), 0
	for _, order := range orders {
		ok := allowedStatuses[order.WorkOrderStatus]
		reason := ""
		if !ok {
			reason = "状态=" + order.WorkOrderStatus + "，仅处理 AP/RL/IP"
		} else {
			eligible++
		}
		rows = append(rows, previewRow{order.ID, order.WorkOrderNo, order.MaterialCode, order.WorkOrderStatus, ok, reason})
	}
	return &preview{ID: randomID(), Route: selected, Total: len(orders), Eligible: eligible, Rows: rows, Created: time.Now(), config: config, orders: orders, routeRaw: raw}, nil
}

func (s *server) orders(ctx context.Context, config requestConfig) ([]workOrder, error) {
	var all []workOrder
	expected := -1
	for pageNo := 1; ; pageNo++ {
		path := "/pmc/work-order/page?" + url.Values{"routingId": {strconv.FormatInt(config.RouteID, 10)}, "pageNo": {strconv.Itoa(pageNo)}, "pageSize": {"50"}}.Encode()
		raw, err := s.get(ctx, config, path, nil)
		if err != nil {
			return nil, err
		}
		var result page[workOrder]
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, errors.New("工单分页响应格式异常")
		}
		if expected < 0 {
			expected = result.Total
		}
		if result.Total != expected || expected < 0 {
			return nil, errors.New("分页期间工单总数发生变化，请重新预览")
		}
		for _, item := range result.List {
			if item.ID <= 0 || item.RoutingID != config.RouteID {
				return nil, errors.New("工单列表含无效或非本路线记录")
			}
		}
		all = append(all, result.List...)
		if len(all) == expected {
			return all, nil
		}
		if len(all) > expected || len(result.List) == 0 {
			return nil, errors.New("工单分页数量不一致")
		}
	}
}

func (s *server) allRoutes(ctx context.Context, config requestConfig) ([]route, error) {
	var all []route
	expected := -1
	for pageNo := 1; ; pageNo++ {
		path := "/edm/route/page?" + url.Values{"pageNo": {strconv.Itoa(pageNo)}, "pageSize": {"100"}}.Encode()
		raw, err := s.get(ctx, config, path, nil)
		if err != nil {
			return nil, err
		}
		var result page[route]
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, errors.New("路线分页响应格式异常")
		}
		if expected < 0 {
			expected = result.Total
		}
		if result.Total != expected || expected < 0 {
			return nil, errors.New("分页期间路线总数变化，请重新获取")
		}
		for _, item := range result.List {
			if item.ID <= 0 {
				return nil, errors.New("路线列表含无效路线 ID")
			}
		}
		all = append(all, result.List...)
		if len(all) == expected {
			sort.Slice(all, func(i, j int) bool {
				return all[i].RouteCode < all[j].RouteCode
			})
			return all, nil
		}
		if len(all) > expected || len(result.List) == 0 {
			return nil, errors.New("路线分页数量不一致")
		}
	}
}

func (s *server) startJob(p *preview, config requestConfig, output string) (*runJob, error) {
	results := make([]resultRow, 0, p.Eligible)
	for _, order := range p.orders {
		if allowedStatuses[order.WorkOrderStatus] && (config.MaterialID == nil || order.MaterialID == *config.MaterialID) {
			results = append(results, resultRow{ID: order.ID, WorkOrder: order.WorkOrderNo, Status: "排队"})
		}
	}
	return s.startJobWithState(p, config, output, results)
}

func (s *server) startJobWithState(p *preview, config requestConfig, output string, results []resultRow) (*runJob, error) {
	if !s.runMu.TryLock() {
		return nil, errors.New("已有保存任务正在执行，请等待完成")
	}
	if output == "" {
		root := filepath.Join(appdata.DirLogs, "route")
		if err := os.MkdirAll(root, 0700); err != nil {
			s.runMu.Unlock()
			return nil, err
		}
		var err error
		output, err = os.MkdirTemp(root, "route-save-")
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
	job := &runJob{ID: randomID(), Status: "运行中", LogDir: output, Total: len(results), Completed: completed, Results: results, StartedAt: time.Now()}
	s.mu.Lock()
	s.jobs[job.ID] = job
	s.mu.Unlock()
	writeRunFile(output, "target.json", map[string]any{"base": config.BaseURL, "tenant": config.TenantID, "routeId": config.RouteID, "materialId": config.MaterialID})
	writeRunFile(output, "route.json", json.RawMessage(p.routeRaw))
	writeRunFile(output, "work-orders.json", p.orders)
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
			s.appLog.Printf("ERROR apply_failed jobId=%s logDir=%q error=%q", job.ID, job.LogDir, safeError(err, config.Token))
		} else {
			s.appLog.Printf("INFO apply_completed jobId=%s logDir=%q", job.ID, job.LogDir)
		}
	}()
	return job, nil
}

func (j *runJob) persist() { writeRunFile(j.LogDir, "state.json", j.snapshot()) }

func (j *runJob) update(current string, index int, row resultRow) {
	j.mu.Lock()
	j.Current = current
	j.Results[index] = row
	j.Completed = 0
	for _, item := range j.Results {
		if item.Status != "排队" {
			j.Completed++
		}
	}
	j.mu.Unlock()
	j.persist()
}

func (j *runJob) finish(err error, token string) {
	j.mu.Lock()
	ended := time.Now()
	j.EndedAt = &ended
	if err != nil {
		j.Status = "已停止"
		j.Error = safeError(err, token)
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
	results := append([]resultRow(nil), j.Results...)
	return map[string]any{"id": j.ID, "status": j.Status, "logDir": j.LogDir, "total": j.Total, "completed": j.Completed, "current": j.Current, "error": j.Error, "results": results, "startedAt": j.StartedAt, "endedAt": j.EndedAt, "events": tailLog(appdata.RunFile(j.LogDir, "events.ndjson", "事件日志.ndjson"), 30)}
}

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

func loadRun(dir string, config requestConfig) (*preview, []resultRow, string, error) {
	output := filepath.Clean(dir)
	exe, _ := os.Executable()
	if !appdata.IsRunDir(output, filepath.Join(appdata.DirLogs, "route")) &&
		!appdata.IsRunDir(output, filepath.Join(appdata.DirLogs, "route-runs")) &&
		(exe == "" || !appdata.IsRunDir(output, filepath.Join(filepath.Dir(exe), "临时文件"))) {
		return nil, nil, "", errors.New("日志目录必须位于本工具的运行记录目录")
	}
	read := func(name, legacy string, target any) error {
		b, e := os.ReadFile(appdata.RunFile(output, name, legacy))
		if e != nil {
			return e
		}
		return json.Unmarshal(b, target)
	}
	var targetInfo struct {
		Base       string `json:"base"`
		Tenant     string `json:"tenant"`
		RouteID    int64  `json:"routeId"`
		MaterialID *int64 `json:"materialId"`
	}
	if err := read("target.json", "运行目标.json", &targetInfo); err != nil {
		return nil, nil, "", err
	}
	if targetInfo.Base != config.BaseURL || targetInfo.Tenant != config.TenantID || targetInfo.RouteID != config.RouteID || !sameMaterial(targetInfo.MaterialID, config.MaterialID) {
		return nil, nil, "", errors.New("续跑配置与原任务不一致")
	}
	var raw json.RawMessage
	var orders []workOrder
	var results []resultRow
	if err := read("route.json", "所选路线.json", &raw); err != nil {
		return nil, nil, "", err
	}
	if err := read("work-orders.json", "关联工单.json", &orders); err != nil {
		return nil, nil, "", err
	}
	if err := read("results.json", "执行结果.json", &results); err != nil {
		return nil, nil, "", err
	}
	var selected route
	if err := json.Unmarshal(raw, &selected); err != nil || selected.ID != config.RouteID {
		return nil, nil, "", errors.New("原路线快照无效")
	}
	for i := range results {
		if strings.HasPrefix(results[i].Status, "请求中") {
			results[i].Status = "结果未知，需人工核实（不自动重试）"
			results[i].Reason = "需人工核实后另行处理"
		}
	}
	return &preview{ID: randomID(), Route: selected, Created: time.Now(), config: config, orders: orders, routeRaw: raw}, results, output, nil
}

func sameMaterial(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func (s *server) execute(ctx context.Context, p *preview, config requestConfig, job *runJob) error {
	output := job.LogDir
	runLog, err := newRunLogger(output, config)
	if err != nil {
		return err
	}
	defer runLog.close()
	runLog.event("INFO", "queue_prepared", map[string]any{"total": p.Total, "eligible": p.Eligible})
	index := map[int64]int{}
	for i, row := range job.Results {
		index[row.ID] = i
	}

	for _, queued := range p.orders {
		if !allowedStatuses[queued.WorkOrderStatus] {
			continue
		}
		if config.MaterialID != nil && queued.MaterialID != *config.MaterialID {
			continue
		}
		i, ok := index[queued.ID]
		if !ok {
			continue
		}
		job.mu.RLock()
		previous := job.Results[i]
		job.mu.RUnlock()
		if previous.Status != "排队" {
			continue
		}
		result := resultRow{ID: queued.ID, WorkOrder: queued.WorkOrderNo, Status: "请求中，结果待确认"}
		job.update(queued.WorkOrderNo, i, result)
		writeRunFile(output, "results.json", job.snapshot()["results"])
		runLog.event("INFO", "order_started", map[string]any{"workOrderId": queued.ID, "workOrderNo": queued.WorkOrderNo})

		currentRoute, err := s.get(ctx, config, "/edm/route/get?id="+strconv.FormatInt(config.RouteID, 10), runLog)
		if err != nil {
			runLog.event("ERROR", "route_check_failed", map[string]any{"workOrderId": queued.ID, "error": safeError(err, config.Token)})
			return stopResult(job, i, err)
		}
		if string(currentRoute) != string(p.routeRaw) {
			runLog.event("ERROR", "route_changed", map[string]any{"workOrderId": queued.ID})
			return stopResult(job, i, errors.New("路线在执行过程中已变化"))
		}
		orderRaw, err := s.get(ctx, config, "/pmc/work-order/get?id="+strconv.FormatInt(queued.ID, 10), runLog)
		if err != nil {
			runLog.event("ERROR", "order_check_failed", map[string]any{"workOrderId": queued.ID, "error": safeError(err, config.Token)})
			return stopResult(job, i, err)
		}
		var order workOrder
		if err := json.Unmarshal(orderRaw, &order); err != nil {
			runLog.event("ERROR", "order_decode_failed", map[string]any{"workOrderId": queued.ID})
			return stopResult(job, i, errors.New("工单详情格式异常"))
		}
		body, err := makePayload(order, config)
		if err != nil {
			job.update("", i, resultRow{queued.ID, queued.WorkOrderNo, "跳过", err.Error()})
			writeRunFile(output, "results.json", job.snapshot()["results"])
			runLog.event("WARN", "order_skipped", map[string]any{"workOrderId": queued.ID, "reason": safeError(err, config.Token)})
			continue
		}
		writeRunFile(output, fmt.Sprintf("%d-request.json", queued.ID), body)
		ok, err = s.postBool(ctx, config, "/pmc/work-order/woChange", body, runLog)
		if err != nil {
			runLog.event("ERROR", "save_request_failed", map[string]any{"workOrderId": queued.ID, "error": safeError(err, config.Token)})
			return stopResult(job, i, err)
		}
		if !ok {
			runLog.event("ERROR", "save_not_confirmed", map[string]any{"workOrderId": queued.ID})
			return stopResult(job, i, errors.New("保存接口未明确返回 true，禁止自动重试"))
		}
		job.update("", i, resultRow{queued.ID, queued.WorkOrderNo, "保存成功", ""})
		writeRunFile(output, "results.json", job.snapshot()["results"])
		runLog.event("INFO", "order_saved", map[string]any{"workOrderId": queued.ID, "workOrderNo": queued.WorkOrderNo})
		time.Sleep(800 * time.Millisecond)
	}
	runLog.event("INFO", "queue_completed", map[string]any{"total": job.Total})
	return nil
}

func stopResult(job *runJob, index int, err error) error {
	job.update("", index, resultRow{ID: job.Results[index].ID, WorkOrder: job.Results[index].WorkOrder, Status: "请求中，结果待确认；队列停止", Reason: err.Error()})
	writeRunFile(job.LogDir, "results.json", job.snapshot()["results"])
	return fmt.Errorf("%w；日志目录：%s", err, job.LogDir)
}

func makePayload(order workOrder, config requestConfig) (map[string]any, error) {
	if order.ID <= 0 || order.WorkOrderNo == "" || order.RoutingID != config.RouteID || !allowedStatuses[order.WorkOrderStatus] {
		return nil, errors.New("工单身份、路线或状态已变化")
	}
	if config.MaterialID != nil && order.MaterialID != *config.MaterialID {
		return nil, errors.New("工单料号已变化")
	}
	qty, err := strconv.ParseFloat(order.PlanQty.String(), 64)
	if err != nil || qty < 0 {
		return nil, errors.New("计划数量无效")
	}
	return map[string]any{"id": order.ID, "workOrderNo": order.WorkOrderNo, "routingId": config.RouteID, "planQty": order.PlanQty.String()}, nil
}

// logSMOMCall 保留逐条请求的运行日志；真正的 HTTP 细节已交给 smomclient。
func logSMOMCall(runLog *runLogger, method, path string, err error, started time.Time) {
	if runLog == nil {
		return
	}
	fields := map[string]any{"method": method, "path": path, "durationMs": time.Since(started).Milliseconds()}
	if err != nil {
		fields["error"] = err.Error()
		runLog.event("ERROR", "api_request", fields)
		return
	}
	runLog.event("INFO", "api_request", fields)
}

func (s *server) get(ctx context.Context, config requestConfig, path string, runLog *runLogger) (json.RawMessage, error) {
	started := time.Now()
	data, err := smomclient.Get(ctx, s.client, config.Config, path)
	logSMOMCall(runLog, http.MethodGet, path, err, started)
	return data, err
}

func (s *server) postBool(ctx context.Context, config requestConfig, path string, body any, runLog *runLogger) (bool, error) {
	started := time.Now()
	data, err := smomclient.Post(ctx, s.client, config.Config, path, body)
	logSMOMCall(runLog, http.MethodPost, path, err, started)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := json.Unmarshal(data, &ok); err != nil {
		return false, errors.New("保存响应不是布尔值")
	}
	return ok, nil
}

func safeError(err error, token string) string { return smomclient.SafeError(err, token) }

func randomID() string { return smomclient.RandomID(16) }

func writeRunFile(dir, name string, value any) {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, name), b, 0600)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	smomclient.WriteJSON(w, status, value)
}
func writeError(w http.ResponseWriter, status int, err error) {
	smomclient.WriteError(w, status, err)
}
