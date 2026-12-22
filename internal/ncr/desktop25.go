package ncr

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"smom-helper-workbench/internal/fast25"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"sync"
	"time"
)

type desktop25 struct {
	reader     *server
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
		if !req.Probe && d.reader != nil {
			line = d.recoverRoute(ctx, line)
		}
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

// A missing selection grid must not turn a confirmed receipt into a failed scan.
// Recheck the same serial with the signed-in read-only trace service. Never issue
// a probe ticket from this path or change the desktop scan selection.
func (d *desktop25) recoverRoute(ctx context.Context, line []byte) []byte {
	var r map[string]any
	if json.Unmarshal(line, &r) != nil || r["completed"] != true || r["status"] != "readOnly" || r["canMeasure"] == true {
		return line
	}
	if msg, _ := r["error"].(string); msg != "" {
		return line
	}
	if r["nextProcess"] != "跨段路线待核实" && r["source"] != "反查待核实" && r["nextProcess"] != "上阶工序待确认" {
		return line
	}
	if r["source"] == "返修路线" || r["source"] == "异常状态" {
		return line
	}
	r["nextProcess"] = "未确认上阶工序"
	r["message"] = "流程卡与 MES 物料、工单或当前工序未能核对"
	fallback, err := json.Marshal(r)
	if err == nil {
		line = fallback
	}
	sn, _ := r["barcode"].(string)
	if !fastCode.MatchString(sn) {
		return line
	}
	c, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	row := d.reader.lookupBarcode(c, session(c).Token, sn, true, false)
	if row.Error != "" || row.MaterialCode == "" || row.MaterialCode != r["materialCode"] ||
		row.WorkOrder == "" || row.WorkOrder != r["workOrder"] || fast25.Name(row.Process) != fast25.Name(fmt.Sprint(r["process"])) {
		return line
	}
	if row.Completion == "已过站" && row.source25 == "当前路线" && row.NextProcess == "" && row.NextReason == "" {
		materials, err := d.reader.list25(c, session(c).Token, "/mdm/material/page?"+url.Values{"pageNo": {"1"}, "pageSize": {"50"}, "materialCode": {row.MaterialCode}}.Encode())
		var ids []string
		for _, m := range materials {
			if stringValue(m, "materialCode", "code") == row.MaterialCode && intValue(m, "id") > 0 {
				ids = append(ids, stringValue(m, "id"))
			}
		}
		if err == nil && len(ids) == 1 {
			node := d.reader.parent25(c, session(c).Token, obj25{"materialId": ids[0]}, &row)
			if node != nil {
				row.NextProcess = stringValue(node, "processName")
			}
		} else if err != nil {
			row.NextReason = "上级物料查询受阻 · " + safeError(err, session(c).Token)
		} else {
			row.NextReason = fmt.Sprintf("匹配到 %d 个物料版本", len(ids))
		}
	}
	evidence := fmt.Sprint(r["evidence"])
	note := "未找到可确认的上阶工单或工序"
	if row.source25 == "当前路线" && row.NextProcess != "" {
		r["nextProcess"] = row.NextProcess
		r["source"] = "当前路线"
		note = "MES 当前路线返回后续工序"
	}
	if row.source25 == "预计下一工序" && row.NextProcess != "" && row.targetMaterial != "" && row.NextReason == "" {
		r["nextProcess"] = row.NextProcess
		r["source"] = "预计下一工序"
		r["upperMaterial"] = row.targetMaterial
		r["upperOrder"] = row.targetOrder
		note = "已通过 MES 核对上阶物料与路线，仅供查询"
	} else if row.source25 == "上阶反查" && row.NextReason != "" {
		note = row.NextReason
		if note == "未匹配到上级 BOM" {
			r["source"] = note
		}
	} else if row.Completion == "未过站" {
		note = "接收节点已完成，产品过站状态尚未确认"
	} else if row.NextReason != "" {
		note += " · " + row.NextReason
	}
	r["message"] = note
	r["evidence"] = evidence + "\nMES 只读复核 " + row.Completion + " · " + row.source25 + " · " + row.NextReason + " · " + row.NextProcess
	out, err := json.Marshal(r)
	if err != nil {
		return line
	}
	return out
}
