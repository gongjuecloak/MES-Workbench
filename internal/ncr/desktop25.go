package ncr

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"smom-helper-workbench/internal/fast25"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"sync"
	"time"
)

type desktop25 struct {
	policyFile string
	assigned   probeGrant
	auth       *smomauth.Store
	profile    string
	mu         sync.Mutex
	owner      [32]byte
	batch      string
	until      time.Time
}
type request25 struct {
	Barcodes    string `json:"barcodes"`
	Probe       bool   `json:"probe"`
	Batch       string `json:"batch"`
	Parallelism int    `json:"parallelism"`
}

func (d *desktop25) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if !net.ParseIP(host).IsLoopback() || r.Header.Get("Origin") != "http://"+r.Host || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeError(w, 403, fmt.Errorf("请从本机工作台打开条码状态查询"))
		return
	}
	var req request25
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req) != nil || req.Barcodes == "" || strings.Count(req.Barcodes, "\n") >= 10000 || req.Parallelism < 1 || req.Parallelism > 12 {
		writeError(w, 400, fmt.Errorf("请输入 1 至 10000 条条码，并发数为 1 至 12"))
		return
	}
	cfg := session(r.Context())
	if cfg.TenantID != "1" {
		writeError(w, 403, fmt.Errorf("当前条码查询仅启用正式库"))
		return
	}
	if !d.mu.TryLock() {
		writeError(w, 409, fmt.Errorf("工作台正在处理另一批条码"))
		return
	}
	defer d.mu.Unlock()
	profile, ctx, release, ok := d.auth.PageContext(r)
	if !ok {
		writeError(w, 409, fmt.Errorf("登录已切换或有查询尚未结束"))
		return
	}
	defer release()
	owner := owner25(cfg)
	grant, allowed := d.grant(r)
	if req.Probe && (!allowed || grant != d.assigned) {
		writeError(w, 403, fmt.Errorf("实测权限或责任人员已变化，请重新查询"))
		return
	}
	if req.Probe && (d.profile != profile || time.Now().After(d.until) || d.owner != owner || d.batch == "" || req.Batch != d.batch) {
		writeError(w, 409, fmt.Errorf("批次已失效，请重新查询后勾选实测"))
		return
	}

	d.batch = ""
	opts := fast25.Input{Barcodes: req.Barcodes, Probe: req.Probe, Batch: req.Batch, Parallelism: req.Parallelism}
	opts.Origin = strings.TrimSuffix(cfg.BaseURL, "/admin-api")
	if opts.Origin == "http://192.168.30.31:48080" {
		opts.Origin = fast25.LANPage
	}
	opts.Profile = profile
	opts.OperatorID = grant.EmployeeID
	opts.OperatorName = grant.EmployeeName
	d.assigned = grant
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var next string
	if !req.Probe {
		json.NewEncoder(w).Encode(map[string]any{"total": strings.Count(req.Barcodes, "\n") + 1, "note": "正在准备流程卡页面", "probePolicy": probeAccess(grant, allowed)})
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
	if err := d.auth.WaitPage(r, ctx); err != nil {
		json.NewEncoder(w).Encode(map[string]string{"fatal": "条码页准备已中止，请确认当前登录状态"})
		return
	}
	err := fast25.Run(ctx, opts, func(line []byte) error {
		var event struct {
			Done  bool
			Fatal string
			Batch string
			Halt  bool
		}
		if err := json.Unmarshal(line, &event); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if event.Done && !event.Halt {
			next = event.Batch
		}
		if _, err := fmt.Fprintln(w, string(line)); err != nil {
			return err
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return nil
	})
	if err != nil {
		json.NewEncoder(w).Encode(map[string]string{"fatal": err.Error()})
		return
	}
	d.profile = profile
	d.owner = owner
	d.batch = next
	d.until = time.Now().Add(30 * time.Minute)
}
