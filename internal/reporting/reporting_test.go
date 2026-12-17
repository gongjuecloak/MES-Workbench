package reporting

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"smom-helper-workbench/internal/smomauth"
)

type fixedConfig struct{ value smomauth.Config }

func (f fixedConfig) Config(*http.Request) (smomauth.Config, bool) { return f.value, true }

func testServer(upstream *httptest.Server) *server {
	return &server{
		auth:   fixedConfig{smomauth.Config{BaseURL: upstream.URL, TenantID: "1", Token: "shared-token"}},
		client: upstream.Client(),
		log:    log.New(io.Discard, "", 0),
	}
}

func writeUpstream(w http.ResponseWriter, data any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
}

func TestProcessesUseSharedLoginAndAccountContext(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer shared-token" || r.Header.Get("tenant-id") != "1" {
			t.Fatal("shared session headers missing")
		}
		switch r.URL.Path {
		case "/mes/process-task/getReportableProcessList":
			if r.URL.Query().Get("processType") != "DISPATCH" {
				t.Fatalf("unexpected process query: %s", r.URL.RawQuery)
			}
			writeUpstream(w, []map[string]any{{"id": 204, "processCode": "PROC-193", "processName": "裁切报工", "processType": "DISPATCH", "workstationId": 100}})
		case "/system/auth/get-permission-info":
			writeUpstream(w, map[string]any{"user": map[string]any{"id": 70}})
		case "/system/user-workstation/list":
			if r.URL.Query().Get("userId") != "70" {
				t.Fatalf("unexpected workstation query: %s", r.URL.RawQuery)
			}
			writeUpstream(w, []map[string]any{{"workstationId": 100, "stationCode": "WS001", "workstationName": "裁切", "isDefault": 1, "status": 1}})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	recorder := httptest.NewRecorder()
	testServer(upstream).processes(recorder, httptest.NewRequest(http.MethodGet, "/api/processes", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"processCode":"PROC-193"`) || !strings.Contains(recorder.Body.String(), `"workstationCode":"WS001"`) {
		t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestExecuteResolveOperationScanAndReturnsReportIDs(t *testing.T) {
	const requestID = "01234567-89ab-4cde-8fab-0123456789ab"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mes/serial-no/resolve-operation-scan" || r.Method != http.MethodPost {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body) != 4 || body["operationType"] != "REPORT" || body["processCode"] != "PROC-193" || body["workstationCode"] != "WS001" || body["scanCode"] != "SN-1" {
			t.Fatalf("unexpected scan body: %#v", body)
		}
		writeUpstream(w, map[string]any{
			"requestId": requestID, "status": "COMPLETED", "message": "报工完成", "successCount": 1,
			"successfulSerials": []map[string]any{{"serialNo": "SN-1", "taskId": 88, "taskNo": "T88", "woNo": "WO-1", "reportId": 9001, "reportDetailIds": []int64{9101}}},
		})
	}))
	defer upstream.Close()
	body := `{"requestId":"` + requestID + `","scanCode":"SN-1","processId":204,"processCode":"PROC-193","processName":"裁切报工","workstationCode":"WS001","selectedTaskNo":""}`
	recorder := httptest.NewRecorder()
	testServer(upstream).execute(recorder, httptest.NewRequest(http.MethodPost, "/api/execute", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"success"`) || !strings.Contains(recorder.Body.String(), `"reportId":9001`) || !strings.Contains(recorder.Body.String(), `"reportDetailIds":[9101]`) {
		t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestExecuteAutoSelectsTheOnlyReportTask(t *testing.T) {
	const requestID = "11111111-1111-4111-8111-111111111111"
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mes/process-task/getTaskDataById" {
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"taskNo": "T77"}})
			return
		}
		if r.URL.Path == "/mes/report-collect-config/getReportConfigDataByTaskNo" {
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": []any{}})
			return
		}
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if calls == 1 {
			writeUpstream(w, map[string]any{"status": "NEEDS_SELECTION", "matches": []map[string]any{{"serialNo": "SN-2", "needsSelection": true, "candidates": []map[string]any{{"id": 77, "taskNo": "T77", "woNo": "WO-2"}}}}})
			return
		}
		if r.URL.Path != "/mes/production-report-detail/commit-auto" || body["requestId"] != requestID || !strings.Contains(fmt.Sprint(body["serialNos"]), "candidateTaskNo:T77") {
			t.Fatalf("unexpected commit: %v", body)
		}
		writeUpstream(w, map[string]any{"status": "COMPLETED", "successfulSerials": []map[string]any{{"serialNo": "SN-2", "taskId": 77, "taskNo": "T77", "reportId": 9002, "reportDetailIds": []int64{9102}}}})
	}))
	defer upstream.Close()
	body := `{"requestId":"` + requestID + `","scanCode":"SN-2","processId":204,"processCode":"PROC-193","processName":"裁切报工","workstationCode":"WS001","selectedTaskNo":""}`
	recorder := httptest.NewRecorder()
	testServer(upstream).execute(recorder, httptest.NewRequest(http.MethodPost, "/api/execute", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || calls != 2 || !strings.Contains(recorder.Body.String(), `"status":"success"`) {
		t.Fatalf("unexpected result: calls=%d body=%s", calls, recorder.Body.String())
	}
}

func TestExecuteDoesNotGuessRequiredCollectionData(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeUpstream(w, map[string]any{"status": "INPUT_REQUIRED", "serial": map[string]any{"serialNo": "SN-3", "taskId": 9, "taskNo": "T9", "configurationVersion": "v1"}})
	}))
	defer upstream.Close()
	body := `{"requestId":"22222222-2222-4222-8222-222222222222","scanCode":"SN-3","processId":204,"processCode":"PROC-193","processName":"裁切报工","workstationCode":"WS001","selectedTaskNo":""}`
	recorder := httptest.NewRecorder()
	testServer(upstream).execute(recorder, httptest.NewRequest(http.MethodPost, "/api/execute", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"needs_input"`) || !strings.Contains(recorder.Body.String(), "未自动填写") {
		t.Fatalf("collection fields were not stopped safely: %s", recorder.Body.String())
	}
}

func TestReportingPageSupportsBatchQueue(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, marker := range []string{"当前账号可用工序", "批量条码", "parseBarcodes", "processQueue()", "busy=false;updateCounters();updateReady();processQueue()", "失败不会中断后续队列", "needs_input", "跳过该条并继续", "/assets/theme.css"} {
		if !strings.Contains(s, marker) {
			t.Fatalf("reporting UI missing %q", marker)
		}
	}
}
