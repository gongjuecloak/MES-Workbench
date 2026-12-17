package routeflow

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/ipqc"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
)

//go:embed web/index.html
var webFiles embed.FS

type configProvider interface {
	Config(*http.Request) (smomauth.Config, bool)
}

// taskGap 是相邻两个条码开始处理的默认间隔。现场要求「慢而稳，1 秒一个」。
// 现在可通过页面 taskGapMs 覆盖，并由 pacer 根据 MES 限流信号自适应升降。
var taskGap = 1000 * time.Millisecond

const (
	pacerMinGap = 200 * time.Millisecond // 再快也不低于此，护住 MES 网关
	pacerMaxGap = 10 * time.Second       // 被打限流时最多退到 10 秒
	pacerOKStep = 50 * time.Millisecond  // 连续成功后每次回落一点
	pacerOKNeed = 5                      // 连续成功多少次回落一档
)

// pacer 是跨 worker 的全局节流器，保证任意两次 wait() 返回至少间隔当前 gap。
// gap 会随 MES 反馈变化：被限流/502 就翻倍退避，连续成功则缓慢回落到基准。
type pacer struct {
	base    time.Duration // 页面设定的基准间隔
	mu      sync.Mutex
	last    time.Time
	gap     time.Duration // 当前实际间隔（自适应结果）
	okRun   int           // 连续成功次数
	limited int           // 累计退避次数，仅用于日志
	log     *log.Logger
}

func newPacer(base time.Duration, logf *log.Logger) *pacer {
	if base <= 0 {
		base = taskGap
	}
	if base < pacerMinGap {
		base = pacerMinGap
	}
	if base > pacerMaxGap {
		base = pacerMaxGap
	}
	return &pacer{base: base, gap: base, log: logf}
}

func (p *pacer) wait() {
	p.mu.Lock()
	defer p.mu.Unlock()
	gap := p.gap
	if gap <= 0 {
		return
	}
	if !p.last.IsZero() {
		if d := gap - time.Since(p.last); d > 0 {
			time.Sleep(d)
		}
	}
	p.last = time.Now()
}

// feedback 在每条结果出来后调用：limited=true 表示被限流/网关 502，立刻加大间隔；
// false 表示成功，累积到 pacerOKNeed 次后把间隔往基准回落一档。
func (p *pacer) feedback(limited bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if limited {
		p.okRun = 0
		p.limited++
		old := p.gap
		p.gap *= 2
		if p.gap > pacerMaxGap {
			p.gap = pacerMaxGap
		}
		if p.log != nil && p.gap != old {
			p.log.Printf("WARN routeflow_pace_backoff old=%s new=%s limited=%d", old, p.gap, p.limited)
		}
		return
	}
	p.okRun++
	if p.okRun >= pacerOKNeed && p.gap > p.base {
		p.gap -= pacerOKStep
		if p.gap < p.base {
			p.gap = p.base
		}
		p.okRun = 0
		if p.log != nil {
			p.log.Printf("INFO routeflow_pace_recover gap=%s base=%s", p.gap, p.base)
		}
	}
}

// currentGap 供状态接口展示当前间隔。
func (p *pacer) currentGap() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gap
}

type server struct {
	auth   configProvider
	client *http.Client
	log    *log.Logger

	mu   sync.Mutex
	jobs map[string]*job
}

func Handler(auth *smomauth.Store, appLog *log.Logger, client *http.Client) http.Handler {
	s := &server{auth: auth, client: client, log: appLog, jobs: make(map[string]*job)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.index)
	mux.HandleFunc("GET /api/processes", s.processes)
	mux.HandleFunc("GET /api/people", s.people)
	mux.HandleFunc("POST /api/run", s.run)
	mux.HandleFunc("GET /api/jobs", s.jobStatus)
	mux.HandleFunc("POST /api/jobs/stop", s.jobStop)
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

func (s *server) config(r *http.Request) (smomauth.Config, bool) {
	return s.auth.Config(r)
}

func (s *server) processes(w http.ResponseWriter, r *http.Request) {
	config, ok := s.config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	items, err := loadProcesses(ctx, &api{http: s.client, log: s.log}, config)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *server) people(w http.ResponseWriter, r *http.Request) {
	config, ok := s.config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	processID, err := parseInt(r.URL.Query().Get("processId"))
	if err != nil || processID <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("请选择有效工序"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	people, err := ipqc.Inspectors(ctx, s.client, s.log, config, processID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	list := make([]person, 0, len(people))
	for _, item := range people {
		list = append(list, person{
			EmpID: item.EmpID, EmpName: item.EmpName,
			TeamID: item.TeamID, TeamName: item.TeamName,
			PieceID: item.PieceID, PieceName: item.PieceName,
		})
	}
	writeJSON(w, http.StatusOK, list)
}

type runRequest struct {
	Barcodes        []string `json:"barcodes"`
	TargetProcessID int64    `json:"targetProcessId"`
	Person          person   `json:"person"`
	Concurrency     int      `json:"concurrency"`
	TaskGapMs       int      `json:"taskGapMs"` // 相邻条码间隔（毫秒），0 用默认 1000，运行时按限流自适应
	DryRun          bool     `json:"dryRun"`
}

func (s *server) run(w http.ResponseWriter, r *http.Request) {
	config, ok := s.config(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	var input runRequest
	if err := decode(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	barcodes := make([]string, 0, len(input.Barcodes))
	seen := make(map[string]bool)
	for _, raw := range input.Barcodes {
		code := strings.TrimSpace(raw)
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		barcodes = append(barcodes, code)
	}
	if len(barcodes) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("请先粘贴需要推进的条码"))
		return
	}
	if len(barcodes) > 500 {
		writeError(w, http.StatusBadRequest, errors.New("单次最多 500 条，请分批执行"))
		return
	}
	if input.TargetProcessID <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("请选择最终工序"))
		return
	}
	if !input.DryRun && input.Person.EmpID <= 0 && input.Person.TeamID <= 0 {
		writeError(w, http.StatusBadRequest, errors.New("请先选择固定的责任人"))
		return
	}
	if input.Concurrency <= 0 {
		input.Concurrency = 2
	}
	// 上限放宽到 32，实际并发由客户端传入，便于按 MES 压力随时调整而不用重启进程。
	if input.Concurrency > 32 {
		input.Concurrency = 10
	}
	// 间隔 0 用默认 1000ms；给定值夹到 200–10000ms，避免现场误填打爆 MES 或慢到不可用。
	if input.TaskGapMs < 0 {
		input.TaskGapMs = 0
	}
	if input.TaskGapMs > 10000 {
		input.TaskGapMs = 10000
	}
	jobID, err := smomclient.RandomIDErr(16)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &job{ID: jobID, Total: len(barcodes), DryRun: input.DryRun, StartedAt: time.Now(), cancel: cancel}
	s.mu.Lock()
	s.jobs[jobID] = run
	s.pruneLocked()
	s.mu.Unlock()
	platform.ActiveJobs.Add(1)
	go func() {
		defer platform.ActiveJobs.Add(-1)
		s.execute(ctx, config, run, input, barcodes)
	}()
	s.log.Printf("INFO routeflow_started jobId=%s barcodes=%d target=%d concurrency=%d dryRun=%v", jobID, len(barcodes), input.TargetProcessID, input.Concurrency, input.DryRun)
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobID, "total": len(barcodes)})
}

func (s *server) execute(ctx context.Context, config smomauth.Config, run *job, input runRequest, barcodes []string) {
	a := &api{http: s.client, log: s.log}
	stations, fallback, err := loadStations(ctx, a, config)
	if err != nil {
		s.log.Printf("WARN routeflow_stations_failed jobId=%s error=%q", run.ID, err)
		stations, fallback = map[int64]string{}, ""
	}
	eng := &engine{api: a, stations: stations, fallbackStation: fallback}
	eng.ensureIndex(ctx, config)
	queue := make(chan string)
	var wg sync.WaitGroup
	pace := newPacer(time.Duration(input.TaskGapMs)*time.Millisecond, s.log)
	run.setPace(pace)
	for i := 0; i < input.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for barcode := range queue {
				if ctx.Err() != nil {
					run.record(taskResult{Barcode: barcode, Bucket: "failed", Message: "已手动停止"})
					continue
				}
				// 全局限速：任意两个条码的启动间隔至少为当前自适应间隔，避免打爆 MES 网关。
				pace.wait()
				result := eng.runOne(ctx, config, task{barcode: barcode, target: input.TargetProcessID, person: input.Person, dryRun: input.DryRun})
				// 把 MES 的限流/网关信号反馈给节流器：被限流就退避，成功则缓慢回落。
				pace.feedback(isRateLimitedMessage(result.Message))
				run.record(result)
			}
		}()
	}
	for _, barcode := range barcodes {
		queue <- barcode
	}
	close(queue)
	wg.Wait()
	run.finish()
	s.log.Printf("INFO routeflow_finished jobId=%s total=%d ok=%d ng=%d failed=%d", run.ID, run.Total, run.OK, run.NG, run.Failed)
}

func (s *server) jobStatus(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	s.mu.Lock()
	run, ok := s.jobs[id]
	s.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("任务不存在或已过期"))
		return
	}
	writeJSON(w, http.StatusOK, run.snapshot())
}

func (s *server) jobStop(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	s.mu.Lock()
	run, ok := s.jobs[id]
	s.mu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("任务不存在或已过期"))
		return
	}
	run.cancel()
	s.log.Printf("INFO routeflow_stop_requested jobId=%s", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// pruneLocked 只保留最近的 10 个任务，避免长时间运行累积内存。
func (s *server) pruneLocked() {
	if len(s.jobs) <= 10 {
		return
	}
	var oldestID string
	var oldest time.Time
	for id, run := range s.jobs {
		if run.EndedAt == nil {
			continue
		}
		if oldestID == "" || oldest.Before(*run.EndedAt) {
			oldestID, oldest = id, *run.EndedAt
		}
	}
	if oldestID != "" {
		delete(s.jobs, oldestID)
	}
}

type job struct {
	ID        string
	Total     int
	DryRun    bool
	StartedAt time.Time
	EndedAt   *time.Time

	mu      sync.Mutex
	results []taskResult
	OK      int
	NG      int
	Failed  int

	cancel context.CancelFunc
	pace   *pacer // 当前实际间隔，供状态接口展示自适应当中的值
}

func (j *job) setPace(p *pacer) {
	j.mu.Lock()
	j.pace = p
	j.mu.Unlock()
}

func (j *job) record(result taskResult) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.results = append(j.results, result)
	switch result.Bucket {
	case "ok":
		j.OK++
	case "ng":
		j.NG++
	default:
		j.Failed++
	}
}

func (j *job) finish() {
	j.mu.Lock()
	now := time.Now()
	j.EndedAt = &now
	j.mu.Unlock()
}

type jobSnapshot struct {
	ID         string       `json:"id"`
	Total      int          `json:"total"`
	Done       int          `json:"done"`
	OK         int          `json:"ok"`
	NG         int          `json:"ng"`
	Failed     int          `json:"failed"`
	Running    bool         `json:"running"`
	DryRun     bool         `json:"dryRun"`
	StartedAt  time.Time    `json:"startedAt"`
	EndedAt    *time.Time   `json:"endedAt,omitempty"`
	CurrentGap int          `json:"currentGapMs"` // 当前自适应间隔（毫秒）
	Results    []taskResult `json:"results"`
}

func (j *job) snapshot() jobSnapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	results := make([]taskResult, len(j.results))
	copy(results, j.results)
	gapMs := 0
	if j.pace != nil {
		gapMs = int(j.pace.currentGap() / time.Millisecond)
	}
	return jobSnapshot{
		ID: j.ID, Total: j.Total, Done: len(j.results), OK: j.OK, NG: j.NG, Failed: j.Failed,
		Running: j.EndedAt == nil, DryRun: j.DryRun, StartedAt: j.StartedAt, EndedAt: j.EndedAt,
		CurrentGap: gapMs, Results: results,
	}
}

// isRateLimitedMessage 从任务结果文案里识别 MES 限流/网关抖动，用于限速自适应。
// 只在这些明确信号下降档，普通业务失败不触发退避，避免一条坏条码拖慢整批。
func isRateLimitedMessage(message string) bool {
	msg := strings.ToLower(message)
	for _, hint := range []string{
		"请求过于频繁", "访问过于频繁", "操作过于频繁", "too many requests", "rate limit",
		"http 502", "http 503", "http 504", "系统繁忙", "服务繁忙", "请稍后重试",
	} {
		if strings.Contains(msg, strings.ToLower(hint)) {
			return true
		}
	}
	return false
}

func parseInt(value string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(value), 10, 64)
}

func decode(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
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
