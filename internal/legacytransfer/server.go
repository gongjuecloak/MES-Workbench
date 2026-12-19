package legacytransfer

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/flowcompare"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"smom-helper-workbench/internal/appconfig"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/smomclient"
)

const (
	maxBarcodes = 5000
	maxSNLength = 30
	planTTL     = 10 * time.Minute
)

//go:embed web/index.html
var webFiles embed.FS

type Config struct {
	BaseURL        string `json:"baseUrl"`
	APIPath        string `json:"apiPath"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

type planRequest struct {
	Mode       string     `json:"mode"`
	Barcodes   []string   `json:"barcodes"`
	Jobs       []jobInput `json:"jobs"`
	Start      string     `json:"start"`
	End        string     `json:"end"`
	StartDir   string     `json:"startDir"`
	EndDir     string     `json:"endDir"`
	SingleOut  string     `json:"singleOut"`
	SingleIn   string     `json:"singleIn"`
	SingleType string     `json:"singleType"`
}

type jobInput struct {
	Barcode  string `json:"barcode"`
	Start    string `json:"start"`
	End      string `json:"end"`
	StartDir string `json:"startDir"`
	EndDir   string `json:"endDir"`
}

type job struct {
	Barcode   string      `json:"barcode"`
	Display   string      `json:"display"`
	StepCount int         `json:"stepCount"`
	Ops       []operation `json:"-"`
}

type plan struct {
	ID             string    `json:"planId"`
	Mode           string    `json:"mode"`
	CreatedAt      time.Time `json:"createdAt"`
	ExpiresAt      time.Time `json:"expiresAt"`
	Jobs           []job     `json:"jobs"`
	TotalSteps     int       `json:"totalSteps"`
	DuplicateCount int       `json:"duplicateCount"`
}

type activeRun struct {
	id   string
	stop atomic.Bool
}

type Server struct {
	client     *http.Client
	log        *log.Logger
	configPath string
	mu         sync.Mutex
	config     Config
	plans      map[string]plan
	active     *activeRun
}

type transferRequest struct {
	SNCode       string `json:"sncode"`
	OutProcessID string `json:"outprocessid"`
	InProcessID  string `json:"inprocessid"`
	TypeClass    string `json:"typeClass"`
}

type transferResponse struct {
	SNCode            string `json:"sncode"`
	OutProcessID      string `json:"outprocessid"`
	InProcessID       string `json:"inprocessid"`
	TypeClass         string `json:"typeClass"`
	TmpSNAffectedRows int    `json:"tmpSnAffectedRows"`
	TmpPCAffectedRows int    `json:"tmpPcAffectedRows"`
}

func New(appLog *log.Logger, client *http.Client) *Server {
	path := appdata.ConfigPath("legacy-transfer.json")
	s := &Server{client: client, log: appLog, configPath: path, plans: make(map[string]plan)}
	s.config = loadConfig(appdata.ExistingConfigPath("legacy-transfer.json"))
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.index)
	mux.HandleFunc("POST /api/plan", s.handlePlan)
	mux.HandleFunc("POST /api/location", s.location)
	mux.HandleFunc("POST /api/execute", s.handleExecute)
	mux.HandleFunc("POST /api/stop", s.handleStop)
	return mux
}

func (s *Server) RegisterPlatform(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/platform/legacy-transfer", s.handleConfigGet)
	mux.HandleFunc("POST /api/platform/legacy-transfer", s.handleConfigSave)
}

func (s *Server) index(w http.ResponseWriter, _ *http.Request) {
	body, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "页面加载失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body)
}

func defaultConfig() Config {
	preset := appconfig.Load().LegacyTransfer
	return Config{BaseURL: preset.BaseURL, APIPath: preset.APIPath, TimeoutSeconds: preset.TimeoutSeconds}
}

func loadConfig(path string) Config {
	data, err := os.ReadFile(path)
	if err != nil {
		return defaultConfig()
	}
	var config Config
	if json.Unmarshal(data, &config) != nil || validateConfig(config) != nil {
		return defaultConfig()
	}
	return normalizeConfig(config)
}

func normalizeConfig(config Config) Config {
	config.BaseURL = strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	config.APIPath = strings.TrimSpace(config.APIPath)
	return config
}

func validateConfig(config Config) error {
	config = normalizeConfig(config)
	parsed, err := url.Parse(config.BaseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("旧系统服务地址格式无效")
	}
	ip := net.ParseIP(parsed.Hostname())
	if ip == nil || (!ip.IsPrivate() && !ip.IsLoopback()) {
		return errors.New("旧系统服务地址只能使用内网 IP")
	}
	if !strings.HasPrefix(config.APIPath, "/") || strings.ContainsAny(config.APIPath, "?#") {
		return errors.New("接口路径必须是以 / 开头的固定路径")
	}
	if config.TimeoutSeconds < 1 || config.TimeoutSeconds > 30 {
		return errors.New("请求超时只能设置为 1 至 30 秒")
	}
	return nil
}

func (s *Server) handleConfigGet(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	config := s.config
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, config)
}

func (s *Server) handleConfigSave(w http.ResponseWriter, r *http.Request) {
	var config Config
	if err := decodeJSON(r, &config, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	config = normalizeConfig(config)
	if err := validateConfig(config); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	data, _ := json.MarshalIndent(config, "", "  ")
	if err := os.MkdirAll(filepath.Dir(s.configPath), 0o755); err != nil {
		writeError(w, http.StatusInternalServerError, errors.New("无法创建配置目录"))
		return
	}
	if err := appdata.WriteConfig(s.configPath, data); err != nil {
		writeError(w, http.StatusInternalServerError, errors.New("保存旧系统配置失败"))
		return
	}
	s.mu.Lock()
	s.config = config
	s.mu.Unlock()
	s.log.Printf("INFO legacy_transfer_config_saved base=%s path=%s timeout=%d", config.BaseURL, config.APIPath, config.TimeoutSeconds)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	var input planRequest
	if err := decodeJSON(r, &input, 4<<20); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	result, err := buildPlan(input)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	result.ID, err = randomID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, errors.New("无法创建任务编号"))
		return
	}
	result.CreatedAt, result.ExpiresAt = time.Now(), time.Now().Add(planTTL)
	s.mu.Lock()
	s.cleanupPlansLocked()
	s.plans[result.ID] = result
	s.mu.Unlock()
	s.log.Printf("INFO legacy_transfer_plan_created plan=%s mode=%s barcodes=%d steps=%d duplicates=%d", result.ID, result.Mode, len(result.Jobs), result.TotalSteps, result.DuplicateCount)
	writeJSON(w, http.StatusOK, result)
}

func buildPlan(input planRequest) (plan, error) {
	input.Mode = strings.ToLower(strings.TrimSpace(input.Mode))
	if input.Mode == "" {
		input.Mode = "chain"
	}
	if input.Mode != "chain" && input.Mode != "single" {
		return plan{}, errors.New("执行模式只能是链式或单步")
	}
	inputs := input.Jobs
	if len(inputs) == 0 {
		inputs = make([]jobInput, 0, len(input.Barcodes))
		for _, barcode := range input.Barcodes {
			inputs = append(inputs, jobInput{Barcode: barcode, Start: input.Start, End: input.End, StartDir: input.StartDir, EndDir: input.EndDir})
		}
	}
	if len(inputs) == 0 {
		return plan{}, errors.New("至少需要一个条码")
	}
	if len(inputs) > maxBarcodes {
		return plan{}, fmt.Errorf("单批最多支持 %d 个条码", maxBarcodes)
	}
	var single operation
	var err error
	if input.Mode == "single" {
		single, err = buildSingleOp(input.SingleOut, input.SingleIn, input.SingleType)
		if err != nil {
			return plan{}, err
		}
	}
	result := plan{Mode: input.Mode, Jobs: make([]job, 0, len(inputs))}
	seen := make(map[string]bool, len(inputs))
	for i, item := range inputs {
		barcode := strings.TrimSpace(item.Barcode)
		if barcode == "" || len(barcode) > maxSNLength || strings.IndexFunc(barcode, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			return plan{}, fmt.Errorf("第 %d 个条码为空、超过 %d 字符或含控制字符", i+1, maxSNLength)
		}
		if seen[barcode] {
			result.DuplicateCount++
			continue
		}
		seen[barcode] = true
		var ops []operation
		display := ""
		if input.Mode == "single" {
			ops = []operation{single}
			display = fmt.Sprintf("单步 %s→%s %s · %s", single.OutProcessID, single.InProcessID, single.TypeClass, single.Name)
		} else {
			ops, err = buildChain(item.Start, item.End, item.StartDir, item.EndDir)
			if err != nil {
				return plan{}, fmt.Errorf("条码 %s：%w", barcode, err)
			}
			display = fmt.Sprintf("%s(%s) → %s(%s)", item.Start, strings.ToUpper(item.StartDir), item.End, strings.ToUpper(item.EndDir))
		}
		result.TotalSteps += len(ops)
		result.Jobs = append(result.Jobs, job{Barcode: barcode, Display: display, StepCount: len(ops), Ops: ops})
	}
	if len(result.Jobs) == 0 {
		return plan{}, errors.New("去除重复项后没有可执行条码")
	}
	return result, nil
}

func (s *Server) handleExecute(w http.ResponseWriter, r *http.Request) {
	var input struct {
		PlanID string `json:"planId"`
	}
	if err := decodeJSON(r, &input, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	input.PlanID = strings.TrimSpace(input.PlanID)
	s.mu.Lock()
	s.cleanupPlansLocked()
	if s.active != nil {
		s.mu.Unlock()
		writeError(w, http.StatusConflict, errors.New("已有旧系统拨交任务正在执行，请等待完成或先停止"))
		return
	}
	current, ok := s.plans[input.PlanID]
	if !ok {
		s.mu.Unlock()
		writeError(w, http.StatusNotFound, errors.New("任务不存在或已过期，请重新生成"))
		return
	}
	delete(s.plans, input.PlanID)
	ctx, cancel := context.WithCancel(r.Context())
	run := &activeRun{id: current.ID}
	s.active = run
	config := s.config
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		if s.active != nil && s.active.id == current.ID {
			s.active = nil
		}
		s.mu.Unlock()
	}()

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, errors.New("当前环境不支持实时进度"))
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	writeEvent(w, flusher, "started", map[string]any{"runId": current.ID, "barcodes": len(current.Jobs), "steps": current.TotalSteps})
	s.log.Printf("INFO legacy_transfer_started run=%s mode=%s barcodes=%d steps=%d", current.ID, current.Mode, len(current.Jobs), current.TotalSteps)

	succeeded, failed, completedSteps, totalSN, totalPC := 0, 0, 0, 0, 0
	for index, item := range current.Jobs {
		if ctx.Err() != nil || run.stop.Load() {
			writeEvent(w, flusher, "cancelled", map[string]any{"runId": current.ID, "completed": index, "succeeded": succeeded, "failed": failed})
			s.log.Printf("WARN legacy_transfer_cancelled run=%s completed=%d succeeded=%d failed=%d", current.ID, index, succeeded, failed)
			return
		}
		writeEvent(w, flusher, "barcodeStarted", map[string]any{"index": index, "barcode": item.Barcode, "display": item.Display, "steps": len(item.Ops)})
		barcodeSN, barcodePC := 0, 0
		failure := ""
		stopped := false
		for _, op := range item.Ops {
			if run.stop.Load() || ctx.Err() != nil {
				stopped = true
				break
			}
			response, status, err := s.call(ctx, config, item.Barcode, op)
			completedSteps++
			step := map[string]any{"barcode": item.Barcode, "step": op.Step, "name": op.Name, "out": op.OutProcessID, "in": op.InProcessID, "typeClass": op.TypeClass, "httpStatus": status}
			if err != nil {
				failure = fmt.Sprintf("第 %d 步 %s（%s → %s，%s）：%v", op.Step, op.Name, op.OutProcessID, op.InProcessID, op.TypeClass, err)
				step["status"], step["message"] = "failed", failure
				writeEvent(w, flusher, "step", step)
				s.log.Printf("WARN legacy_transfer_step_failed run=%s barcode=%s step=%d out=%s in=%s type=%s error=%q", current.ID, item.Barcode, op.Step, op.OutProcessID, op.InProcessID, op.TypeClass, failure)
				break
			}
			barcodeSN += response.TmpSNAffectedRows
			barcodePC += response.TmpPCAffectedRows
			step["tmpSn"], step["tmpPc"] = response.TmpSNAffectedRows, response.TmpPCAffectedRows
			if response.TmpSNAffectedRows <= 0 {
				failure = fmt.Sprintf("第 %d 步 %s：旧系统未更新条码记录（tmpSn=0），后续步骤未执行", op.Step, op.Name)
				step["status"], step["message"] = "failed", failure
				writeEvent(w, flusher, "step", step)
				s.log.Printf("WARN legacy_transfer_step_rejected run=%s barcode=%s step=%d out=%s in=%s type=%s tmpSn=%d tmpPc=%d", current.ID, item.Barcode, op.Step, op.OutProcessID, op.InProcessID, op.TypeClass, response.TmpSNAffectedRows, response.TmpPCAffectedRows)
				break
			}
			step["status"] = "success"
			writeEvent(w, flusher, "step", step)
			s.log.Printf("INFO legacy_transfer_step_completed run=%s barcode=%s step=%d out=%s in=%s type=%s tmpSn=%d tmpPc=%d", current.ID, item.Barcode, op.Step, op.OutProcessID, op.InProcessID, op.TypeClass, response.TmpSNAffectedRows, response.TmpPCAffectedRows)
		}
		totalSN, totalPC = totalSN+barcodeSN, totalPC+barcodePC
		status := "success"
		if stopped {
			status, failure = "stopped", "剩余步骤已停止，请核对最后成功的工序"
		} else if failure != "" {
			status = "failed"
			failed++
		} else {
			succeeded++
		}
		writeEvent(w, flusher, "barcodeDone", map[string]any{"index": index, "barcode": item.Barcode, "status": status, "message": failure, "tmpSn": barcodeSN, "tmpPc": barcodePC})
		if ctx.Err() != nil || run.stop.Load() {
			writeEvent(w, flusher, "cancelled", map[string]any{"runId": current.ID, "completed": index + 1, "succeeded": succeeded, "failed": failed})
			s.log.Printf("WARN legacy_transfer_cancelled run=%s completed=%d succeeded=%d failed=%d", current.ID, index+1, succeeded, failed)
			return
		}
	}
	writeEvent(w, flusher, "done", map[string]any{"runId": current.ID, "succeeded": succeeded, "failed": failed, "completedSteps": completedSteps, "totalSteps": current.TotalSteps, "tmpSn": totalSN, "tmpPc": totalPC})
	s.log.Printf("INFO legacy_transfer_completed run=%s succeeded=%d failed=%d steps=%d/%d tmpSn=%d tmpPc=%d", current.ID, succeeded, failed, completedSteps, current.TotalSteps, totalSN, totalPC)
}

func (s *Server) call(ctx context.Context, config Config, barcode string, op operation) (transferResponse, int, error) {
	payload, _ := json.Marshal(transferRequest{SNCode: barcode, OutProcessID: op.OutProcessID, InProcessID: op.InProcessID, TypeClass: op.TypeClass})
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(config.TimeoutSeconds)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, config.BaseURL+config.APIPath, bytes.NewReader(payload))
	if err != nil {
		return transferResponse{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := s.client.Do(req)
	if err != nil {
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return transferResponse{}, 0, errors.New("请求超时；结果可能已写入，请核查后再重试")
		}
		return transferResponse{}, 0, errors.New("旧系统请求失败：" + err.Error())
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return transferResponse{}, response.StatusCode, errors.New("读取旧系统响应失败")
	}
	if response.StatusCode != http.StatusOK {
		message := strings.TrimSpace(string(body))
		if len(message) > 300 {
			message = message[:300]
		}
		return transferResponse{}, response.StatusCode, fmt.Errorf("旧系统返回 HTTP %d：%s", response.StatusCode, message)
	}
	var result transferResponse
	if json.Unmarshal(body, &result) != nil {
		return transferResponse{}, response.StatusCode, errors.New("旧系统响应无法解析")
	}
	if result.SNCode != barcode || result.OutProcessID != op.OutProcessID || result.InProcessID != op.InProcessID || strings.ToUpper(result.TypeClass) != op.TypeClass {
		return transferResponse{}, response.StatusCode, errors.New("旧系统响应与当前条码或工序不匹配")
	}
	return result, response.StatusCode, nil
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	var input struct {
		RunID string `json:"runId"`
	}
	if err := decodeJSON(r, &input, 64<<10); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	active := s.active
	if active != nil && active.id == strings.TrimSpace(input.RunID) {
		active.stop.Store(true)
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"stopped": active != nil && active.id == strings.TrimSpace(input.RunID)})
}

func (s *Server) cleanupPlansLocked() {
	now := time.Now()
	for id, item := range s.plans {
		if now.After(item.ExpiresAt) {
			delete(s.plans, id)
		}
	}
}

func randomID() (string, error) {
	return smomclient.RandomIDErr(16)
}

func decodeJSON(r *http.Request, target any, limit int64) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("请求格式错误")
	}
	return nil
}

func writeEvent(w io.Writer, flusher http.Flusher, kind string, data any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"type": kind, "data": data})
	flusher.Flush()
}

func writeError(w http.ResponseWriter, status int, err error) {
	smomclient.WriteError(w, status, err)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	smomclient.WriteJSON(w, status, value)
}

var locationSlots = make(chan struct{}, 4)

func (s *Server) location(w http.ResponseWriter, r *http.Request) {
	var q struct{ Barcode string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&q) != nil || strings.TrimSpace(q.Barcode) == "" || len(q.Barcode) > 128 {
		http.Error(w, "invalid barcode", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	select {
	case locationSlots <- struct{}{}:
		defer func() { <-locationSlots }()
	case <-ctx.Done():
		http.Error(w, "timeout", 504)
		return
	}
	result := flowcompare.LookupLegacy(ctx, s.client, strings.TrimSpace(q.Barcode))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(result)
}
