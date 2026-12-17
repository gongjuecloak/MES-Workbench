package ipqc

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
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

// TestInlineScriptSyntax 会调用 node --check 校验内联脚本。
// 页面脚本一旦语法出错，整块 JS 都不会执行，按钮全部静默失效，
// 而 Go 侧编译与测试完全看不出来，所以这里单独兜一道。
func TestInlineScriptSyntax(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("未安装 node，跳过前端脚本语法检查")
	}
	html, err := os.ReadFile(filepath.Join("web", "index.html"))
	if err != nil {
		t.Fatalf("读取页面失败: %v", err)
	}
	blocks := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindAllStringSubmatch(string(html), -1)
	checked := 0
	for index, block := range blocks {
		script := strings.TrimSpace(block[1])
		if script == "" {
			continue
		}
		file := filepath.Join(t.TempDir(), "inline.js")
		if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
			t.Fatalf("写入临时脚本失败: %v", err)
		}
		if output, err := exec.Command(node, "--check", file).CombinedOutput(); err != nil {
			t.Fatalf("第 %d 段内联脚本语法错误:\n%s", index+1, output)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("页面里没有找到可校验的内联脚本")
	}
}

type fixedConfig struct{ value smomauth.Config }

func (f fixedConfig) Config(*http.Request) (smomauth.Config, bool) { return f.value, true }

func testServer(upstream *httptest.Server) *server {
	return &server{
		auth:   fixedConfig{smomauth.Config{BaseURL: upstream.URL, TenantID: "1", Token: "shared-token"}},
		client: upstream.Client(),
		log:    log.New(io.Discard, "", 0),
		drafts: make(map[string]draft),
		grades: make(map[string]string),
	}
}

func writeUpstream(w http.ResponseWriter, data any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
}

func TestProcessesUseInspectionTypeAndSharedAccountStation(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer shared-token" || r.Header.Get("tenant-id") != "1" {
			t.Fatal("shared session headers missing")
		}
		switch r.URL.Path {
		case "/mes/process-task/getReportableProcessList":
			if r.URL.Query().Get("processType") != "INSPECTION" {
				t.Fatalf("unexpected process type: %s", r.URL.RawQuery)
			}
			writeUpstream(w, []map[string]any{{"id": 213, "processCode": "PROC-202", "processName": "成型水检", "workstationId": 102}})
		case "/system/auth/get-permission-info":
			writeUpstream(w, map[string]any{"user": map[string]any{"id": 70}})
		case "/system/user-workstation/list":
			writeUpstream(w, []map[string]any{{"workstationId": 102, "stationCode": "WS002", "workstationName": "成型", "isDefault": 1, "status": 1}})
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	recorder := httptest.NewRecorder()
	testServer(upstream).processes(recorder, httptest.NewRequest(http.MethodGet, "/api/processes", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"processCode":"PROC-202"`) || !strings.Contains(recorder.Body.String(), `"workstationCode":"WS002"`) {
		t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestPreflightPositionMismatch(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 222, "pieceId": 9}})
		case "/mes/serial-no/getMesSerialNoByCode":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": -1, "msg": "条码不能在当前工序操作"})
		case "/mes/serial-no/getDataByScanCode":
			writeUpstream(w, map[string]any{"mesSerialNoRespVO": map[string]any{"serialNo": r.URL.Query().Get("scanCode"), "currentProcessId": 267, "currentStatus": "JY", "woNo": "WO-TEST"}})
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	rec := httptest.NewRecorder()
	testServer(upstream).preflight(rec, httptest.NewRequest(http.MethodPost, "/api/preflight", strings.NewReader(`{"barcode":"SN-1","processId":267,"workstationId":102,"empId":222,"pieceId":9}`)))
	for _, term := range []string{"267", "JY", "WO-TEST", "条码不能在当前工序操作"} {
		if !strings.Contains(rec.Body.String(), term) {
			t.Fatal(rec.Body.String())
		}
	}
}

func TestPreflightLoadsRequiredInspectionItems(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{
				{"empId": 111, "empName": "检验员一", "pieceId": 9, "pieceName": "品检员"},
				{"empId": 222, "empName": "检验员二", "pieceId": 9, "pieceName": "品检员"},
			})
		case "/mes/serial-no/getMesSerialNoByCode":
			if r.Method != http.MethodGet || r.URL.Query().Get("inspectionStage") != "IPQC" || r.URL.Query().Get("allowTaskSelection") != "true" {
				t.Fatalf("unexpected lookup: %s %s", r.Method, r.URL.RawQuery)
			}
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	body := `{"barcode":"SN-1","processId":213,"processName":"成型水检","workstationId":102,"selectedTaskId":0,"empId":222,"pieceId":9}`
	recorder := httptest.NewRecorder()
	s := testServer(upstream)
	s.preflight(recorder, httptest.NewRequest(http.MethodPost, "/api/preflight", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"ready"`) || !strings.Contains(recorder.Body.String(), `"itemCode":"ITEM0004"`) || !strings.Contains(recorder.Body.String(), `"draftId"`) {
		t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
	}
	var response preflightResponse
	if json.Unmarshal(recorder.Body.Bytes(), &response) != nil || s.drafts[response.DraftID].Responsibility.EmpID == nil || *s.drafts[response.DraftID].Responsibility.EmpID != 222 {
		t.Fatalf("selected inspector was not stored in draft: %s", recorder.Body.String())
	}
}

func TestPreflightReusesResponsibilityListPerProcess(t *testing.T) {
	var employeeCalls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			atomic.AddInt32(&employeeCalls, 1)
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "pieceId": 9, "pieceName": "品检员"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)
	body := `{"barcode":"SN-1","processId":213,"processName":"成型水检","workstationId":102}`
	for i := 0; i < 3; i++ {
		recorder := httptest.NewRecorder()
		s.preflight(recorder, httptest.NewRequest(http.MethodPost, "/api/preflight", bytes.NewBufferString(body)))
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"ready"`) {
			t.Fatalf("preflight %d failed: %s", i+1, recorder.Body.String())
		}
	}
	if calls := atomic.LoadInt32(&employeeCalls); calls != 1 {
		t.Fatalf("检验员列表应只在首次 preflight 拉取一次，实际 %d 次", calls)
	}
}

func TestSubmitCreatesOfficialIPQCRecord(t *testing.T) {
	var submitted map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "pieceId": 9, "pieceName": "品检员"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/qms/process-inspection-task/create":
			if r.Method != http.MethodPost {
				t.Fatalf("unexpected method: %s", r.Method)
			}
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			writeUpstream(w, 8801)
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)
	draftID := createDraft(t, s)
	body := `{"draftId":"` + draftID + `","values":[{"itemId":5,"actualValue":"1","remark":""}]}`
	recorder := httptest.NewRecorder()
	s.submit(recorder, httptest.NewRequest(http.MethodPost, "/api/submit", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"inspectionId":8801`) || submitted["serialNo"] != "SN-1" || submitted["inspectionResult"] != "OK" || submitted["workstationId"] != float64(102) {
		t.Fatalf("unexpected submit: status=%d response=%s payload=%#v", recorder.Code, recorder.Body.String(), submitted)
	}
	list, ok := submitted["list"].([]any)
	if !ok || len(list) != 1 || list[0].(map[string]any)["actualValue"] != float64(1) || list[0].(map[string]any)["isQualified"] != float64(1) {
		t.Fatalf("unexpected detail list: %#v", submitted["list"])
	}
}

func TestSubmitDefaultsBooleanItemToOK(t *testing.T) {
	var submitted map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "pieceId": 9, "pieceName": "品检员"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/qms/process-inspection-task/create":
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			writeUpstream(w, 8802)
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)
	draftID := createDraft(t, s)
	recorder := httptest.NewRecorder()
	// 页面上 ON/NG 项目默认选中 OK；这里模拟未提交该项目的场景，后端应同样按 OK 处理。
	s.submit(recorder, httptest.NewRequest(http.MethodPost, "/api/submit", bytes.NewBufferString(`{"draftId":"`+draftID+`"}`)))
	if recorder.Code != http.StatusOK || submitted["inspectionResult"] != "OK" || submitted["isPassed"] != float64(1) {
		t.Fatalf("boolean item was not defaulted to OK: status=%d response=%s payload=%#v", recorder.Code, recorder.Body.String(), submitted)
	}
	list, ok := submitted["list"].([]any)
	if !ok || len(list) != 1 || list[0].(map[string]any)["actualValue"] != float64(1) || list[0].(map[string]any)["isQualified"] != float64(1) {
		t.Fatalf("unexpected detail list: %#v", submitted["list"])
	}
}

func TestMultipleUpgradeDirectionsSubmitSelectedTask(t *testing.T) {
	var submitted map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "pieceId": 9, "pieceName": "品检员"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			if r.URL.Query().Get("selectedProcessTaskId") == "" {
				writeUpstream(w, map[string]any{"inspectionTaskCandidates": []map[string]any{
					{"taskId": 7001, "taskNo": "TASK-1", "woNo": "WO-1", "materialCode": "MAT-1", "materialName": "方向一"},
					{"taskId": 7002, "taskNo": "TASK-2", "woNo": "WO-2", "materialCode": "MAT-2", "materialName": "方向二"},
				}})
				return
			}
			if r.URL.Query().Get("selectedProcessTaskId") != "7002" {
				t.Fatalf("unexpected selected task: %s", r.URL.RawQuery)
			}
			fixture := lookupFixture("boolean", 1, nil, nil)
			fixture["selectedProcessTaskId"] = 7002
			task := fixture["processTaskRespVO"].(map[string]any)
			task["id"], task["taskNo"], task["woNo"], task["materialCode"] = 7002, "TASK-2", "WO-2", "MAT-2"
			writeUpstream(w, fixture)
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/qms/process-inspection-task/create":
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			writeUpstream(w, 8802)
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)

	first := httptest.NewRecorder()
	s.preflight(first, httptest.NewRequest(http.MethodPost, "/api/preflight", bytes.NewBufferString(`{"barcode":"SN-1","processId":213,"processName":"成型水检","workstationId":102}`)))
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"status":"needs_selection"`) || !strings.Contains(first.Body.String(), "不同料号") {
		t.Fatalf("directions were not offered: %d %s", first.Code, first.Body.String())
	}

	selected := httptest.NewRecorder()
	s.preflight(selected, httptest.NewRequest(http.MethodPost, "/api/preflight", bytes.NewBufferString(`{"barcode":"SN-1","processId":213,"processName":"成型水检","workstationId":102,"selectedTaskId":7002}`)))
	var response preflightResponse
	if selected.Code != http.StatusOK || json.Unmarshal(selected.Body.Bytes(), &response) != nil || response.DraftID == "" {
		t.Fatalf("selected direction was not loaded: %d %s", selected.Code, selected.Body.String())
	}

	created := httptest.NewRecorder()
	s.submit(created, httptest.NewRequest(http.MethodPost, "/api/submit", bytes.NewBufferString(`{"draftId":"`+response.DraftID+`","values":[{"itemId":5,"actualValue":"1"}]}`)))
	if created.Code != http.StatusOK || submitted["selectedProcessTaskId"] != float64(7002) || submitted["id"] != float64(7002) || submitted["materialCode"] != "MAT-2" {
		t.Fatalf("selected direction was not locked in create payload: %d %s %#v", created.Code, created.Body.String(), submitted)
	}
}

func TestSubmitRejectsNumericValueOutsideConfiguredRange(t *testing.T) {
	created := false
	min, max := 1.0, 10.0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "pieceId": 9}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("number", 1, min, max))
		case "/qms/process-inspection-task/create":
			created = true
			writeUpstream(w, 1)
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)
	draftID := createDraft(t, s)
	body := `{"draftId":"` + draftID + `","values":[{"itemId":5,"actualValue":"11","remark":""}]}`
	recorder := httptest.NewRecorder()
	s.submit(recorder, httptest.NewRequest(http.MethodPost, "/api/submit", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusBadRequest || created || !strings.Contains(recorder.Body.String(), "超出允许范围") {
		t.Fatalf("out-of-range value was not blocked: status=%d body=%s created=%v", recorder.Code, recorder.Body.String(), created)
	}
}

func TestFinalMaterialMustMatchLoadedOptions(t *testing.T) {
	s := &server{}
	item := standard{DataType: "enums", OptionSource: "WORK_ORDER_OUTPUT_MATERIALS"}
	item.WorkOrderOutputs = append(item.WorkOrderOutputs, struct {
		MaterialCode string `json:"materialCode"`
		MaterialName string `json:"materialName"`
	}{MaterialCode: "MAT-OK"})
	if _, err := s.judge(t.Context(), smomauth.Config{}, []standard{item}, "MAT-BAD"); err == nil || !strings.Contains(err.Error(), "最终物料") {
		t.Fatalf("unknown material option was accepted: %v", err)
	}
	result, err := s.judge(t.Context(), smomauth.Config{}, []standard{item}, "MAT-OK")
	if err != nil || result.IsQualified != 1 {
		t.Fatalf("valid material option was rejected: result=%#v err=%v", result, err)
	}
}

func TestChooseResponsibilityUsesRequestedInspector(t *testing.T) {
	emp1, emp2, piece := int64(111), int64(222), int64(9)
	items := []responsibility{
		{EmpID: &emp1, EmpName: "检验员一", PieceID: &piece, PieceName: "品检员"},
		{EmpID: &emp2, EmpName: "检验员二", PieceID: &piece, PieceName: "品检员"},
	}
	selected, err := chooseResponsibility(items, emp2, 0, piece)
	if err != nil || selected.EmpID == nil || *selected.EmpID != emp2 {
		t.Fatalf("selected=%#v err=%v", selected, err)
	}
	if _, err := chooseResponsibility(items, 0, 0, 0); err == nil || !strings.Contains(err.Error(), "请选择") {
		t.Fatalf("multiple inspectors should require a selection: %v", err)
	}
}

func TestIPQCPageUsesTwoPhaseBatchFlow(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, marker := range []string{"批量加载条码", "填写必填项", "批量提交过站", "Promise.all", "单条失败不会停止后续条码", "应用全部", `id="responsibility"`, "selectedResponsibility", "empId:r?.empId", "待选目标料号", "选择目标料号", "/assets/theme.css"} {
		if !strings.Contains(s, marker) {
			t.Fatalf("IPQC UI missing %q", marker)
		}
	}
}

func createDraft(t *testing.T, s *server) string {
	t.Helper()
	body := `{"barcode":"SN-1","processId":213,"processName":"成型水检","workstationId":102,"selectedTaskId":0}`
	recorder := httptest.NewRecorder()
	s.preflight(recorder, httptest.NewRequest(http.MethodPost, "/api/preflight", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("preflight failed: %s", recorder.Body.String())
	}
	var response preflightResponse
	if json.Unmarshal(recorder.Body.Bytes(), &response) != nil || response.DraftID == "" {
		t.Fatalf("draft id missing: %s", recorder.Body.String())
	}
	return response.DraftID
}

func lookupFixture(dataType string, required int, min, max any) map[string]any {
	return map[string]any{
		"mesSerialNoRespVO": map[string]any{"serialNo": "SN-1", "materialCode": "MAT-1"},
		"processTaskRespVO": map[string]any{
			"id": 7001, "taskNo": "TASK-1", "woId": 8001, "woNo": "WO-1", "processId": 213, "processName": "成型水检", "routeId": 6, "routeProcessId": 1816,
			"productId": 9001, "productCode": "MAT-1", "materialId": 9101, "materialCode": "MAT-1",
			"inspectionPlanRespVO": map[string]any{
				"id": 2139, "planCode": "STD-1", "planName": "通用检验方案", "planVer": "1",
				"itemListByItemId": [][]map[string]any{{{
					"itemId": 5, "itemCode": "ITEM0004", "itemName": "外观", "dataType": dataType, "isRequired": required,
					"minVal": min, "maxVal": max, "stdValue": 5, "levelCode": "A", "levelName": "良品", "defectId": 256,
				}}},
			},
		},
	}
}

// 同料号多条路线（或多张工单）按 BOM 是同一个目标，应自动选中，不打扰现场。
func TestSameMaterialMultipleRoutesAutoPicks(t *testing.T) {
	picked := ""
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "pieceId": 9, "pieceName": "品检员"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			if r.URL.Query().Get("selectedProcessTaskId") == "" {
				writeUpstream(w, map[string]any{"inspectionTaskCandidates": []map[string]any{
					{"taskId": 7001, "taskNo": "TASK-1", "woNo": "WO-1", "materialCode": "MAT-1", "routeId": 19, "remainingQty": 8},
					{"taskId": 7002, "taskNo": "TASK-2", "woNo": "WO-2", "materialCode": "MAT-1", "routeId": 5, "remainingQty": 3},
				}})
				return
			}
			picked = r.URL.Query().Get("selectedProcessTaskId")
			fixture := lookupFixture("boolean", 1, nil, nil)
			fixture["selectedProcessTaskId"] = 7001
			writeUpstream(w, fixture)
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)
	recorder := httptest.NewRecorder()
	s.preflight(recorder, httptest.NewRequest(http.MethodPost, "/api/preflight", bytes.NewBufferString(`{"barcode":"SN-1","processId":213,"processName":"成型水检","workstationId":102}`)))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"draftId"`) || picked != "7001" {
		t.Fatalf("同料号应自动选余量最大的方向：status=%d picked=%q body=%s", recorder.Code, picked, recorder.Body.String())
	}
}

// 阶段接收后的新工单，process_task.product_id 为空（实测 GD20261233700012/14 全是 NULL）。
// 原样提交 MES 会用 trans_key=PRODUCT_NOT_EXISTS 拒掉（页面显示「产品不存在」），
// 所以 preflight 要按工单料号回查产品档案并补进草稿。
func TestPreflightFillsMissingProductID(t *testing.T) {
	var submitted map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "pieceId": 9, "pieceName": "品检员"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			fixture := lookupFixture("boolean", 1, nil, nil)
			task := fixture["processTaskRespVO"].(map[string]any)
			delete(task, "productId")
			delete(task, "productCode")
			task["materialCode"] = "62FC2494LHB540AA"
			writeUpstream(w, fixture)
		case "/edm/product/list":
			if r.URL.Query().Get("productCode") != "62FC2494LHB540AA" {
				t.Fatalf("unexpected product query: %s", r.URL.RawQuery)
			}
			writeUpstream(w, []map[string]any{{"id": 11471, "productCode": "62FC2494LHB540AA", "productName": "預型前三角 FCM-2494,540mm"}})
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/qms/process-inspection-task/create":
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			writeUpstream(w, 8803)
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)

	recorder := httptest.NewRecorder()
	s.preflight(recorder, httptest.NewRequest(http.MethodPost, "/api/preflight", bytes.NewBufferString(`{"barcode":"SN-1","processId":213,"processName":"成型水检","workstationId":102}`)))
	var response preflightResponse
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &response) != nil || response.DraftID == "" {
		t.Fatalf("preflight failed: %d %s", recorder.Code, recorder.Body.String())
	}

	created := httptest.NewRecorder()
	s.submit(created, httptest.NewRequest(http.MethodPost, "/api/submit", bytes.NewBufferString(`{"draftId":"`+response.DraftID+`"}`)))
	if created.Code != http.StatusOK || submitted["productId"] != float64(11471) || submitted["productCode"] != "62FC2494LHB540AA" {
		t.Fatalf("product id was not filled: %d %s %#v", created.Code, created.Body.String(), submitted)
	}
}

// 候选全是同一个料号时，自动选过还失败就不是「选料号」的问题。
// 这里模拟 MES 先报升阶歧义、按同料号自动选任务后又报「条码不能在当前工序操作」，
// 助手应把真实原因透出去，而不是弹一个料号全相同的选择框。
func TestSameMaterialAutoPickFailureSurfacesRealError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "pieceId": 9, "pieceName": "品检员"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/mes/serial-no/getDataByScanCode":
			writeUpstream(w, map[string]any{"mesSerialNoRespVO": map[string]any{"serialNo": "SN-1", "currentProcessId": 501, "currentProcessName": "返修接收"}})
		case "/edm/product/list":
			writeUpstream(w, []map[string]any{{"id": 9001, "productCode": "MAT-1"}})
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/mes/process-task/page":
			writeUpstream(w, map[string]any{"total": 2, "list": []map[string]any{
				{"id": 17001, "taskNo": "TSK-1", "woNo": "WO-A", "materialCode": "MAT-1", "routeId": 19, "processId": 207, "processSeq": 1, "remainingQty": nil},
				{"id": 17002, "taskNo": "TSK-2", "woNo": "WO-B", "materialCode": "MAT-1", "routeId": 5, "processId": 207, "processSeq": 1, "remainingQty": nil},
			}})
		case "/qms/process-inspection-task/create":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, picked := body["selectedProcessTaskId"]; picked {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": -1, "msg": "条码不能在当前工序操作。请确认工序是否选对；"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": -1, "msg": "工单 WO-A 完成后存在多个升阶方向：[MAT-1/19/1, MAT-1/5/1]，系统无法自动选择，请手动选择下一阶任务"})
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)
	draftID := createDraft(t, s)
	recorder := httptest.NewRecorder()
	s.submit(recorder, httptest.NewRequest(http.MethodPost, "/api/submit", bytes.NewBufferString(`{"draftId":"`+draftID+`"}`)))
	body := recorder.Body.String()
	if recorder.Code != http.StatusConflict || !strings.Contains(body, "条码不能在当前工序操作") || !strings.Contains(body, "返修接收") || strings.Contains(body, "needs_selection") {
		t.Fatalf("真实失败原因应直接透出：status=%d body=%s", recorder.Code, body)
	}
}

func TestSubmitStopsWhenBarcodeScanFails(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "pieceId": 9}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelName": "良品", "sortOrder": 1}})
		case "/mes/serial-no/lookup-by-code":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": -1, "msg": "条码不能在当前工序操作"})
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)
	draftID := createDraft(t, s)
	rec := httptest.NewRecorder()
	s.submit(rec, httptest.NewRequest(http.MethodPost, "/api/submit", bytes.NewBufferString(`{"draftId":" `+draftID+` "}`)))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "条码不能在当前工序操作") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
