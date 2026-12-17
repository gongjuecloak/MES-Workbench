package ncr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"smom-helper-workbench/internal/smomauth"
)

func TestBatchRunCreatesTwoNCRsAndOneDisposal(t *testing.T) {
	var created, checked, disposed atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := any(true)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/qms/ncr-product/create":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if serials, ok := body["serialNos"].([]any); !ok || len(serials) != 1 || serials[0] != "SN002" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": -1, "msg": "bad serials"})
				return
			}
			created.Store(true)
		case r.Method == http.MethodGet && r.URL.Path == "/qms/ncr-product/page":
			list := []any{}
			barcode := r.URL.Query().Get("serialNo")
			if barcode == "SN001" || barcode == "SN002" && created.Load() {
				id := int64(101)
				if barcode == "SN002" {
					id = 102
				}
				item := map[string]any{"id": id, "serialNo": barcode}
				if checked.Load() {
					item["ncrNo"] = "NCR-" + barcode
				}
				list = append(list, item)
			}
			data = map[string]any{"list": list, "total": len(list)}
		case r.Method == http.MethodGet && r.URL.Path == "/qms/ncr-scope/list":
			id := int64(201)
			if r.URL.Query().Get("ncrProductId") == "102" {
				id = 202
			}
			data = []any{map[string]any{"id": id}}
		case r.Method == http.MethodPost && r.URL.Path == "/qms/ncr-product/batch-disposal-check":
			checked.Store(true)
		case r.Method == http.MethodPost && r.URL.Path == "/qms/ncr-disposal/batch-create-with-details":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			ids, idsOK := body["ncrProductIds"].([]any)
			plans, plansOK := body["plans"].([]any)
			if !idsOK || len(ids) != 2 || !plansOK || len(plans) != 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": -1, "msg": "bad disposal batch"})
				return
			}
			disposed.Store(true)
		case r.Method == http.MethodGet && r.URL.Path == "/qms/ncr-disposal/page":
			if disposed.Load() {
				data = map[string]any{"list": []any{map[string]any{"id": 55, "disposalNo": "DIS-1", "disposalType": "REWORK", "reworkRoutingId": 28}}}
			} else {
				data = map[string]any{"list": []any{}}
			}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer upstream.Close()
	ctx := context.WithValue(context.Background(), configKey{}, smomauth.Config{BaseURL: upstream.URL, TenantID: "2", Token: "token"})

	dir := t.TempDir()
	logger := openEventLogger(dir)
	if logger == nil {
		t.Fatal("failed to create event logger")
	}
	s := &server{client: upstream.Client()}
	p := &preview{
		Barcodes: []string{"SN001", "SN002"}, Rows: []barcodePreview{{Barcode: "SN001", UnitID: 39, ExistingNCRID: 101}, {Barcode: "SN002", UnitID: 39}},
		Defects: []defectOption{{ID: 256}}, RouteID: 28, RouteCode: "PROC-285", DisposerID: 111, token: "token",
	}
	result := &runResult{RecordDir: dir, Items: []runItem{{Barcode: "SN001"}, {Barcode: "SN002"}}}
	err := s.run(ctx, p, result, logger)
	logger.close()
	if err != nil || result.DisposalID != 55 || len(result.Items) != 2 || result.Items[1].NCRProductID != 102 || result.Items[0].NCRNo != "NCR-SN001" {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	logBytes, err := os.ReadFile(filepath.Join(dir, eventLogFile))
	if err != nil || !strings.Contains(string(logBytes), "batch-create-with-details") {
		t.Fatalf("event log missing disposal request: %v %s", err, logBytes)
	}
	for _, name := range []string{"ncr-create-request.json", "rework-disposal-request.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
}

func TestQueryIsReadOnlyAndKeepsPerBarcodeResults(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer session-token" || r.Header.Get("tenant-id") != "2" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		var data any
		switch r.URL.Path {
		case "/mes/serial-no/getDataByScanCode":
			if r.URL.Query().Get("scanCode") == "A" {
				data = map[string]any{"mesSerialNoRespVO": map[string]any{"serialNo": "A", "currentProcessId": 251, "currentProcessName": "補磨接收 (Tiếp nhận mài bổ sung)", "nextProcessId": 252, "routeId": 7, "currentStatus": "TC", "woNo": "WO-1", "materialCode": "MAT"}}
			}
		case "/edm/route-process/list":
			data = []map[string]any{{"processId": 252, "processType": "INSPECTION"}}
		case "/mes/serial-no/getMesSerialNoByCode":
			if r.URL.Query().Get("processId") != "252" || r.URL.Query().Get("code") != "A" || r.URL.Query().Get("inspectionStage") != "IPQC" {
				t.Errorf("unexpected probe: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 123, "msg": "Previous transfer required"})
			return
		case "/trc/serial-trace/detail":
			data = map[string]any{
				"serialNo": "A", "product": map[string]any{"nextProcessName": "移转"},
				"businessPosition": map[string]any{"processName": "补磨接收", "lastChangeTime": 1795846492534},
			}
		case "/trc/serial-trace/flows":
			data = map[string]any{"total": 2, "list": []any{
				map[string]any{"flowType": "process", "processName": "成型", "operationTime": 1795846392534},
				map[string]any{"flowType": "transfer", "processName": "补磨接收", "transferInTime": 1795846492534, "operationTime": 1795846492534},
			}}
		case "/qms/ncr-product/page":
			if r.URL.Query().Get("serialNo") != "A" {
				t.Errorf("unexpected NCR lookup: %s", r.URL.RawQuery)
			}
			data = map[string]any{"list": []any{map[string]any{"id": 5, "serialNo": "A", "ncrNo": "NCR-1", "handlingStatus": "PENDING"}}}
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer upstream.Close()
	s := &server{client: upstream.Client()}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader(`{"barcodes":"A，B,A"}`))
	ctx := context.WithValue(req.Context(), configKey{}, smomauth.Config{BaseURL: upstream.URL, TenantID: "2", Token: "session-token"})
	s.query(rec, req.WithContext(ctx))
	var rows []barcodeStatus
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &rows) != nil || len(rows) != 2 {
		t.Fatalf("unexpected batch response: %d %s", rec.Code, rec.Body.String())
	}
	if rows[0].Barcode != "A" || !strings.Contains(rows[0].Process, "補磨接收") || rows[0].NextProcess != "移转" ||
		rows[0].Completion != "已过站" || rows[0].LastOperation != 1795846492534 ||
		rows[0].NextAvailability != "不可进行" || !strings.Contains(rows[0].NextReason, "Previous transfer required") ||
		rows[0].Status != "TC" || rows[0].NCRNo != "NCR-1" ||
		rows[0].Error != "" || rows[1].Barcode != "B" || rows[1].Error == "" {
		t.Fatalf("unexpected barcode results: %+v", rows)
	}
	stream := httptest.NewRecorder()
	streamReq := httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader(`{"barcodes":"A,B"}`))
	streamReq.Header.Set("Accept", "application/x-ndjson")
	s.query(stream, streamReq.WithContext(ctx))
	decoder := json.NewDecoder(stream.Body)
	for completed := 0; completed <= 2; completed++ {
		var progress struct{ Completed, Total int }
		if err := decoder.Decode(&progress); err != nil || progress.Completed != completed || progress.Total != 2 {
			t.Fatalf("unexpected progress: %+v, %v", progress, err)
		}
	}
	var terminal struct{ Rows []barcodeStatus }
	if err := decoder.Decode(&terminal); err != nil || len(terminal.Rows) != 2 ||
		terminal.Rows[0].Barcode != "A" || terminal.Rows[1].Barcode != "B" {
		t.Fatalf("unexpected terminal event: %+v, %v", terminal, err)
	}
}

func TestNextOperation(t *testing.T) {
	for _, test := range []struct {
		node              map[string]any
		operation, filter string
	}{
		{map[string]any{"processType": "DISPATCH"}, "完工报工", "processType=DISPATCH"},
		{map[string]any{"isInspection": "1"}, "IPQC", ""},
		{map[string]any{"executionMode": "RECEIVE_ONLY", "isInspection": "1"}, "仅接收", "transferType=TRANSFER_IN"},
		{map[string]any{"executionMode": "TRANSFER_ONLY"}, "仅移转", "transferType=TRANSFER_OUT"},
	} {
		operation, filter := nextOperation(test.node)
		if operation != test.operation || filter.Encode() != test.filter {
			t.Fatalf("unexpected operation: %s %s", operation, filter.Encode())
		}
	}
}

func TestNonInspectionCheckUsesReadOnlyOperationList(t *testing.T) {
	for _, test := range []struct {
		mode, processType, filter, label, status string
	}{
		{"STANDARD", "DISPATCH", "processType=DISPATCH", "完工报工", "WG"},
		{"STANDARD", "DISPATCH", "processType=DISPATCH", "完工报工", "KG"},
		{"STANDARD", "DISPATCH", "processType=DISPATCH", "完工报工", "JY"},
		{"RECEIVE_ONLY", "", "transferType=TRANSFER_IN", "仅接收", "WG"},
		{"TRANSFER_ONLY", "", "transferType=TRANSFER_OUT", "仅移转", "WG"},
	} {
		t.Run(test.filter+"/"+test.status, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("query attempted to write: %s %s", r.Method, r.URL.Path)
					http.Error(w, "method", http.StatusMethodNotAllowed)
					return
				}
				var data any
				switch r.URL.Path {
				case "/edm/route-process/list":
					data = []map[string]any{{"processId": 252, "executionMode": test.mode, "processType": test.processType}}
				case "/mes/process-task/page":
					if test.processType != "DISPATCH" || r.URL.Query().Get("woNo") != "WO1" {
						t.Errorf("wrong task lookup: %s", r.URL)
					}
					data = map[string]any{"total": 1, "list": []map[string]any{{"woNo": "WO1", "processId": 252, "taskStatus": 3, "remainingQty": 2}}}
				case "/mes/process-task/getReportableProcessList":
					if r.URL.RawQuery != test.filter {
						t.Errorf("unexpected operation filter: %s", r.URL.RawQuery)
					}
					data = []map[string]any{{"id": 252}}
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.Error(w, "path", http.StatusNotFound)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
			}))
			defer upstream.Close()
			s := server{client: upstream.Client()}
			ctx := context.WithValue(t.Context(), configKey{}, smomauth.Config{BaseURL: upstream.URL, TenantID: "2", Token: "token"})
			row := barcodeStatus{WorkOrder: "WO1"}
			s.checkNextProcess(ctx, "token", map[string]any{"serialNo": "TEST", "currentStatus": test.status, "nextProcessId": "252", "routeId": "7"}, "", 0, &row)
			if row.NextOperation != test.label || row.NextAvailability != "只读预检通过" || row.NextReason != "" {
				t.Fatalf("unexpected result: %+v", row)
			}
		})
	}
}

func TestInlineScriptSyntax(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("未安装 Node.js")
	}
	scripts := regexp.MustCompile(`(?s)<script>(.*?)</script>`)
	for _, path := range []string{"web/index.html", "web/status.html", "web/i18n.js"} {
		html, err := webFiles.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		blocks := scripts.FindAllSubmatch(html, -1)
		if strings.HasSuffix(path, ".js") {
			blocks = [][][]byte{{nil, html}}
		}
		if len(blocks) == 0 {
			t.Fatalf("%s 缺少内联脚本", path)
		}
		for _, block := range blocks {
			cmd := exec.Command(node, "--check")
			cmd.Stdin = strings.NewReader(string(block[1]))
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v: %s", path, err, output)
			}
		}
	}
}
