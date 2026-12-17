package transfer

import (
	"bytes"
	"encoding/json"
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

func TestProcessesUsesSharedLoginAndDirection(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mes/process-task/getReportableProcessList" || r.URL.Query().Get("transferType") != "TRANSFER_IN" {
			t.Fatalf("unexpected request: %s", r.URL.String())
		}
		if r.Header.Get("Authorization") != "Bearer shared-token" || r.Header.Get("tenant-id") != "1" {
			t.Fatal("shared session headers missing")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": []map[string]any{{"id": 252, "processCode": "PROC-264", "processName": "成型-接收"}}})
	}))
	defer upstream.Close()
	recorder := httptest.NewRecorder()
	testServer(upstream).processes(recorder, httptest.NewRequest(http.MethodGet, "/api/processes?type=TRANSFER_IN", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "PROC-264") {
		t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestIdentifyUsesLegacyQuickScanContext(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mes/process-transfer-order/scan" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["serialNo"] != "E009" || body["processId"] != float64(254) || body["parentTransferId"] != float64(0) {
			t.Fatalf("unexpected identify body: %#v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"emp": map[string]any{"id": 9, "empCode": "E009", "empName": "员工甲"}}})
	}))
	defer upstream.Close()
	body := `{"scanCode":"E009","transferType":"TRANSFER_OUT","processId":254,"processName":"成型-移转"}`
	recorder := httptest.NewRecorder()
	testServer(upstream).identify(recorder, httptest.NewRequest(http.MethodPost, "/api/identify", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"kind":"EMPLOYEE"`) || !strings.Contains(recorder.Body.String(), "员工甲") {
		t.Fatalf("unexpected identify response: %s", recorder.Body.String())
	}
}

func TestExecuteScansThenSubmitsWithoutConfirmation(t *testing.T) {
	const eventID = "0123456789abcdef0123456789abcdef"
	var scanCalls, detailCalls, submitCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/process-transfer-order/scan":
			scanCalls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["serialNo"] != "SN-1" || body["transferType"] != "TRANSFER_OUT" || body["empId"] != float64(9) || body["parentTransferId"] != float64(0) {
				t.Fatalf("unexpected scan body: %#v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"doc": map[string]any{"id": 88, "docNo": "YZ202611280001"}, "sn": map[string]any{"id": 1, "serialNo": "SN-1"}}})
		case "/mes/process-transfer/list":
			detailCalls++
			if r.URL.Query().Get("fromProcessId") != "254" || r.URL.Query().Get("parentTransferId") != "0" {
				t.Fatalf("unexpected detail query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": []map[string]any{{"id": 1, "serialNo": "SN-1", "taskId": 3, "woNo": "WO-1", "ignored": "drop"}}})
		case "/mes/process-transfer-order/submit":
			submitCalls++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			lines := body["lines"].([]any)
			if body["empName"] != "员工甲" || len(lines) != 1 || lines[0].(map[string]any)["ignored"] != nil {
				t.Fatalf("unexpected submit body: %#v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": true})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	body := `{"transferType":"TRANSFER_OUT","processId":254,"processName":"成型-移转","scanCode":"SN-1","scanEventId":"` + eventID + `","empId":9,"empName":"员工甲"}`
	recorder := httptest.NewRecorder()
	testServer(upstream).execute(recorder, httptest.NewRequest(http.MethodPost, "/api/execute", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || scanCalls != 1 || detailCalls != 1 || submitCalls != 1 || !strings.Contains(recorder.Body.String(), `"status":"success"`) || !strings.Contains(recorder.Body.String(), `"docNo":"YZ202611280001"`) {
		t.Fatalf("unexpected result: status=%d scan=%d details=%d submit=%d body=%s", recorder.Code, scanCalls, detailCalls, submitCalls, recorder.Body.String())
	}
}

func TestExecuteStopsForAmbiguousTask(t *testing.T) {
	const eventID = "abcdef0123456789abcdef0123456789"
	var submitCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mes/process-transfer-order/submit" {
			submitCalls++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
			"doc": map[string]any{"id": 91}, "receiveTaskCandidates": []map[string]any{{"taskId": 1, "taskNo": "T1"}, {"taskId": 2, "taskNo": "T2"}},
		}})
	}))
	defer upstream.Close()
	body := `{"transferType":"TRANSFER_IN","processId":252,"processName":"成型-接收","scanCode":"SN-2","scanEventId":"` + eventID + `","teamId":7,"teamName":"班组甲"}`
	recorder := httptest.NewRecorder()
	testServer(upstream).execute(recorder, httptest.NewRequest(http.MethodPost, "/api/execute", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || submitCalls != 0 || !strings.Contains(recorder.Body.String(), `"status":"needs_selection"`) || !strings.Contains(recorder.Body.String(), `"taskNo":"T2"`) {
		t.Fatalf("ambiguous task was not returned safely: %s", recorder.Body.String())
	}
}

func TestExecuteAutoSelectsOnlyTask(t *testing.T) {
	const eventID = "11111111111111111111111111111111"
	var scans int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/process-transfer-order/scan":
			scans++
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if scans == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"receiveTaskCandidates": []map[string]any{{"taskId": 77, "taskNo": "T77"}}}})
				return
			}
			if body["targetTaskId"] != float64(77) {
				t.Fatalf("single task was not selected: %#v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"doc": map[string]any{"id": 99, "docNo": "JS202611280002"}, "sn": map[string]any{"id": 5, "serialNo": "SN-3"}}})
		case "/mes/process-transfer/list":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": []map[string]any{{"id": 5, "serialNo": "SN-3"}}})
		case "/mes/process-transfer-order/submit":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": true})
		}
	}))
	defer upstream.Close()
	body := `{"transferType":"TRANSFER_IN","processId":252,"processName":"成型-接收","scanCode":"SN-3","scanEventId":"` + eventID + `","empId":9,"empName":"员工甲"}`
	recorder := httptest.NewRecorder()
	testServer(upstream).execute(recorder, httptest.NewRequest(http.MethodPost, "/api/execute", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || scans != 2 || !strings.Contains(recorder.Body.String(), `"status":"success"`) || !strings.Contains(recorder.Body.String(), `"docNo":"JS202611280002"`) {
		t.Fatalf("single task was not completed: scans=%d body=%s", scans, recorder.Body.String())
	}
}

func TestTransferChoiceMaterials(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s", r.URL)
		}
		switch r.URL.Path {
		case "/mes/serial-no/getDataByScanCode":
			if r.URL.Query().Get("scanCode") != "A+1" {
				t.Error("wrong serial")
			}
			io.WriteString(w, `{"code":0,"data":{"mesSerialNoRespVO":{"serialNo":"A+1","materialCode":"SRC"}}}`)
		case "/mdm/material/page":
			io.WriteString(w, `{"code":0,"data":{"list":[{"materialCode":"B2","materialName":"wrong"},{"materialCode":"B","materialName":"车架"}]}}`)
		case "/mes/process-task/get":
			io.WriteString(w, `{"code":0,"data":{"materialCode":"C","materialName":"前叉"}}`)
		default:
			t.Errorf("unknown request %s", r.URL)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)
	cfg, _ := s.auth.Config(nil)
	scan := scanResponse{SN: &transferLine{SerialNo: "other", MaterialCode: "wrong"}, ReceiveTaskCandidates: []taskChoice{
		{ID: 1, MaterialCode: "A", MaterialName: "车把"}, {ID: 2, MaterialCode: "B"}, {ID: 3},
	}}
	out := executeResponse{Options: optionsFor(scan)}
	s.describeChoices(t.Context(), cfg, "A+1", scan, &out)
	if out.SourceMaterialCode != "SRC" || out.Options[0].MaterialName != "车把" || out.Options[1].MaterialName != "车架" || out.Options[2].MaterialCode != "C" || out.Options[2].MaterialName != "前叉" {
		t.Fatalf("unexpected metadata: %#v", out)
	}
}

func TestTransferPageSupportsRapidScanning(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, marker := range []string{"当前账号可用工序", "快速扫码 / 批量粘贴", "parseBarcodes", "失败不影响后续条码", "docNo", "processQueue()", "needs_selection", "/assets/theme.css"} {
		if !strings.Contains(s, marker) {
			t.Fatalf("transfer UI missing %q", marker)
		}
	}
}
