package molding

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseMoldingSerialsDeduplicatesInInputOrder(t *testing.T) {
	got, duplicates, err := parseMoldingSerials("A1234，A1234")
	if err != nil {
		t.Fatal(err)
	}
	if duplicates != 1 {
		t.Fatalf("duplicates=%d, want 1", duplicates)
	}
	want := []string{"A1234"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("serials=%v, want %v", got, want)
	}
}

func TestNewMoldingUUIDIsVersionFour(t *testing.T) {
	id, err := newMoldingUUID()
	if err != nil {
		t.Fatal(err)
	}
	if len(id) != 36 || id[14] != '4' || (id[19] != '8' && id[19] != '9' && id[19] != 'a' && id[19] != 'b') {
		t.Fatalf("invalid v4 UUID %q", id)
	}
}

func TestPostMoldingAPIUsesSharedLoginHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mes/molding-bind-order/complete-once" || r.Header.Get("Authorization") != "Bearer token-1" || r.Header.Get("tenant-id") != "11" {
			t.Fatalf("unexpected request path=%s auth=%q tenant=%q", r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("tenant-id"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"bindId": 9046}})
	}))
	defer server.Close()
	raw, err := postMoldingAPI(t.Context(), server.Client(), smomauth.Config{BaseURL: server.URL, TenantID: "11", Token: "token-1"}, "/mes/molding-bind-order/complete-once", map[string]any{"taskId": 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := stringField(raw, "bindId"); got != "9046" {
		t.Fatalf("bind id=%q", got)
	}
}

func TestScanMoldingPreviewUsesOfficialResultAndRawError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mes/molding-bind-order/scan-code" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["scanCode"] == "BAD01" {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "页面原始错误"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
			"scanType": "PRODUCT", "taskId": 42, "taskNo": "TSK42", "productInfo": map[string]any{"serialNo": body["scanCode"]},
		}})
	}))
	defer server.Close()
	resources := moldingResources{MoldCode: "M1", EmpID: 7, WorkstationID: 8}
	got, err := scanMoldingPreview(t.Context(), server.Client(), smomauth.Config{BaseURL: server.URL}, moldingCheck{SerialNo: "GOOD1"}, resources, 1)
	if err != nil || got.TaskID != 42 || got.Product.SerialNo != "GOOD1" {
		t.Fatalf("scan=%#v err=%v", got, err)
	}
	_, err = scanMoldingPreview(t.Context(), server.Client(), smomauth.Config{BaseURL: server.URL}, moldingCheck{SerialNo: "BAD01"}, resources, 1)
	if err == nil || err.Error() != "页面原始错误" {
		t.Fatalf("error=%v, want raw MES message", err)
	}
}

func TestStringFieldDoesNotUseUnrelatedResponseValues(t *testing.T) {
	raw := json.RawMessage(`{"scanType":"PRODUCT","taskId":45551,"nested":{"eventId":"scan-1"}}`)
	if got := stringField(raw, "scanEventId"); got != "" {
		t.Fatalf("scan event id=%q, want empty", got)
	}
	if got := stringField(raw, "eventId"); got != "scan-1" {
		t.Fatalf("nested event id=%q, want scan-1", got)
	}
}

func TestExecuteMoldingItemReportsAndUnbindsAfterRecheck(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		data := map[string]any{}
		switch r.URL.Path {
		case "/mes/molding-bind-order/complete-once":
			data = map[string]any{"bindId": 9046, "bindStatus": "BOUND"}
		case "/mes/molding-bind-order/unbind":
		case "/mes/molding-bind-order/get":
			data = map[string]any{"bindStatus": "UNBOUND"}
		default:
			t.Fatalf("unexpected API %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer server.Close()
	item := moldingPlanItem{Check: moldingCheck{SerialNo: "A1234", TaskID: 42, TaskNo: "T42"}}
	resources := moldingResources{TaskID: 42, MoldCode: "M1", EquipmentCode: "E1", EmpID: 7, WorkstationID: 8}
	var stages []moldingResult
	result := executeMoldingItem(t.Context(), server.Client(), smomauth.Config{BaseURL: server.URL}, item, resources, 1, func(row moldingResult) error {
		stages = append(stages, row)
		return nil
	}, nil)
	if result.Status != "success" || !result.Reported || !result.Unbound || result.BindID != "9046" {
		t.Fatalf("result=%#v", result)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls=%d, want 3", calls.Load())
	}
	if len(stages) != 2 || stages[0].Status != "unknown" || stages[0].RequestID == "" || stages[1].Status != "partial" || stages[1].BindID != "9046" || stages[0].RequestID != stages[1].RequestID {
		t.Fatalf("durable stages=%#v", stages)
	}
}

func TestConfirmMoldingUnboundReadsOfficialStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/mes/molding-bind-order/get" || r.URL.Query().Get("id") != "9046" {
			t.Fatalf("unexpected status request %s %s", r.Method, r.URL.String())
		}
		if r.Header.Get("Authorization") != "Bearer token-1" || r.Header.Get("tenant-id") != "1" {
			t.Fatal("status request did not reuse shared SMOM login")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"id": 9046, "bindStatus": "UNBOUND"}})
	}))
	defer server.Close()
	err := confirmMoldingUnbound(t.Context(), server.Client(), smomauth.Config{BaseURL: server.URL, TenantID: "1", Token: "token-1"}, "9046")
	if err != nil {
		t.Fatal(err)
	}
}

func TestConfirmMoldingUnboundRetriesBriefly(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		status := "BOUND"
		if calls.Add(1) > 1 {
			status = "UNBOUND"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"bindStatus": status}})
	}))
	defer server.Close()
	if err := confirmMoldingUnbound(t.Context(), server.Client(), smomauth.Config{BaseURL: server.URL}, "9046"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("status calls=%d, want 2", calls.Load())
	}
}

func TestParseMoldingSerialsAllowsSpecialCharacters(t *testing.T) {
	got, _, err := parseMoldingSerials("8818D2UD385.5P2601793")
	if err != nil {
		t.Fatalf("带点号的条码不该被拒: %v", err)
	}
	if len(got) != 1 || got[0] != "8818D2UD385.5P2601793" {
		t.Fatalf("条码被改写: %v", got)
	}
	got, _, err = parseMoldingSerials("A/B(C)#1_09.5")
	if err != nil || len(got) != 1 {
		t.Fatalf("常见特殊字符应放行: %v %v", got, err)
	}
}

func TestParseMoldingSerialsRejectsUnsafeInput(t *testing.T) {
	if _, _, err := parseMoldingSerials("A1234'); DELETE FROM x; --"); err == nil {
		t.Fatal("expected invalid serial error")
	}
}

func TestParseMoldingSerialsLimit(t *testing.T) {
	parts := make([]string, moldingMaxSerials+1)
	for i := range parts {
		parts[i] = fmt.Sprintf("SN%06d", i)
	}
	if _, _, err := parseMoldingSerials(strings.Join(parts, "\n")); err == nil {
		t.Fatal("expected limit error")
	}
}

func TestMoldingFingerprintChangesWithOrderOrContent(t *testing.T) {
	req := moldingRequest{MoldCode: "M1", CavityNo: 1, EquipmentCode: "E1", EmpCode: "P1"}
	a := moldingFingerprint([]string{"A1234", "B5678"}, req)
	b := moldingFingerprint([]string{"B5678", "A1234"}, req)
	c := moldingFingerprint([]string{"A1234", "C9012"}, req)
	if a == b || a == c {
		t.Fatal("fingerprint must bind exact ordered input")
	}
}

func TestMoldingFingerprintUsesEmployeeNotBrowserResources(t *testing.T) {
	a := moldingFingerprint([]string{"A1234"}, moldingRequest{MoldCode: "M1", CavityNo: 1, EquipmentCode: "E1", EmpCode: "P1"})
	b := moldingFingerprint([]string{"A1234"}, moldingRequest{MoldCode: "M2", CavityNo: 1, EquipmentCode: "E1", EmpCode: "P1"})
	c := moldingFingerprint([]string{"A1234"}, moldingRequest{MoldCode: "M2", CavityNo: 1, EquipmentCode: "E1", EmpCode: "P2"})
	if a != b || a == c {
		t.Fatal("plan must use server-selected resources and bind the employee")
	}
}

func TestCountMoldingResultsSeparatesAllOutcomes(t *testing.T) {
	success, failed, partial := countMoldingResults([]moldingResult{{Status: "success"}, {Status: "failed"}, {Status: "partial"}, {Status: "failed"}})
	if success != 1 || failed != 2 || partial != 1 {
		t.Fatalf("counts=%d/%d/%d", success, failed, partial)
	}
}

func TestExecutableMoldingItemsSkipsPreviewFailures(t *testing.T) {
	items := []moldingPlanItem{
		{Check: moldingCheck{SerialNo: "READY-1"}},
		{Check: moldingCheck{SerialNo: "DONE"}, Error: "已经完成入模成型报工"},
		{Check: moldingCheck{SerialNo: "WRONG-NEXT"}, Error: "下一道工序与成型校验规则不匹配"},
		{Check: moldingCheck{SerialNo: "READY-2"}},
	}
	ready := executableMoldingItems(items)
	if len(ready) != 2 || ready[0].Check.SerialNo != "READY-1" || ready[1].Check.SerialNo != "READY-2" {
		t.Fatalf("ready=%#v", ready)
	}
}

func TestMoldingResourcesForCheckKeepsMatchedResourceAndRefreshesTask(t *testing.T) {
	base := moldingResources{MoldCode: "M1", EquipmentCode: "E1", EmpCode: "P1", TaskID: 1, MaterialCode: "OLD"}
	got := moldingResourcesForCheck(base, moldingCheck{TaskID: 42, TaskNo: "T42", WorkstationID: 8, MaterialID: 9, MaterialCode: "NEW", ProductCode: "P"})
	if got.MoldCode != "M1" || got.EquipmentCode != "E1" || got.EmpCode != "P1" || got.TaskID != 42 || got.MaterialCode != "NEW" {
		t.Fatalf("resources=%#v", got)
	}
}

func TestValidateMoldingStateLeavesStatusToOfficialScan(t *testing.T) {
	check := moldingCheck{CurrentStatus: "WG", PassStatus: "", CurrentProcess: "預型自檢", NextProcess: ""}
	validateMoldingState(&check, "入模成型")
	if check.ErrorCode != "" || check.ExpectedProcess != "入模成型" {
		t.Fatalf("official scan should decide eligibility: %#v", check)
	}
}

func TestMoldingProgressCountsEachOutcome(t *testing.T) {
	planID := "test-progress"
	startMoldingProgress(planID, 4, smomauth.Config{})
	updateMoldingProgress(planID, moldingResult{SerialNo: "A1234", Status: "success"})
	updateMoldingProgress(planID, moldingResult{SerialNo: "B1234", Status: "failed"})
	updateMoldingProgress(planID, moldingResult{SerialNo: "C1234", Status: "partial"})
	updateMoldingProgress(planID, moldingResult{SerialNo: "D1234", Status: "unknown"})
	finishMoldingProgress(planID)
	got, ok := getMoldingProgress(planID)
	if !ok || !got.Done || got.Completed != 4 || got.Success != 1 || got.Failed != 1 || got.Partial != 1 || got.Unknown != 1 || got.Current != "D1234" {
		t.Fatalf("progress=%#v ok=%v", got, ok)
	}
}

func TestSelectMoldAutomaticallyChoosesFreeRealMold(t *testing.T) {
	items := []moldingMoldCandidate{
		{Code: "BUSY", Free: false, OccupiedBy: "MB1"},
		{Code: "FCM-XXX-XXX-X", Free: true, Fallback: true},
		{Code: "FCM-9977-550", Free: true},
	}
	got, err := selectMold(items, "")
	if err != nil || got.Code != "FCM-9977-550" {
		t.Fatalf("selected=%#v err=%v", got, err)
	}
}

func TestMoldingPreviewRequiresEmployeeBeforeConnecting(t *testing.T) {
	body, _ := json.Marshal(moldingRequest{Serials: "A1234"})
	req := httptest.NewRequest(http.MethodPost, "/api/molding/preview", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	HandleMoldingPreview(nil, nil)(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "员工编码") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestMoldingUIContainsRequiredInputsAndEndpoints(t *testing.T) {
	// 前端拆成 index.html（结构）+ app.js（脚本）两个源文件，两边都要看：
	// 输入框 id 在 html 里，接口路径在 js 里。
	var b strings.Builder
	// 前端资源在 internal/httpapi/static；测试工作目录是本包目录，所以用相对路径读。
	for _, name := range []string{"../httpapi/static/index.html", "../httpapi/static/app.js"} {
		data, err := os.ReadFile(filepath.Join(name))
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", name, err)
		}
		b.Write(data)
	}
	html := b.String()
	for _, want := range []string{
		`id="view-molding"`, `<textarea id="moldingSerials"`, `id="moldingEmpCode"`,
		`id="moldingHistory"`, `/api/molding/preview`, `/api/molding/apply`,
		`/api/molding/progress`, `/api/molding/history`, `aria-live="polite"`, `完成时间`, `最多 5000 个条码`,
		`核对执行队列`, `共用资源会依次复用`, `共用模具和设备将依次执行`, `核对跳过`, `结果待核实`,
		`/api/molding/batches`, `/api/molding/reconcile`, `复制筛选条码`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("UI missing %s", want)
		}
	}
	if strings.Contains(html, `id="moldingConfirm"`) || strings.Contains(html, "moldingState.confirmWord") {
		t.Fatal("成型过站仍要求填写确认词")
	}
	if strings.Contains(html, `id="moldingMoldCode"`) || strings.Contains(html, `id="moldingEquipmentCode"`) {
		t.Fatal("成型批量作业仍要求浏览器提交单一模具或设备")
	}
}
