package molding

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"testing"
)

func mesFirstTestConfig() platform.MoldingConfig {
	return platform.MoldingConfig{
		Mode: "mes-first", TargetProcess: "入模成型", EmpID: 876, WorkstationID: 102,
		EquipmentCode: "8CXXXXXXXX-X", GenericMold: "FCM-XXX-XXX-X", FormingProcess: "210",
	}
}

func mesFirstTestTask(scenario string) map[string]any {
	id := 42
	if scenario == "mismatch" {
		id = 123
	}
	return map[string]any{
		"id": id, "taskNo": "TSK123", "materialId": "M1", "materialCode": "MAT1", "processId": "210",
	}
}

// mesFirstMockServer 复刻 OneClickMolding.cs Test.Run 的四个场景中的三个资源解析场景。
func mesFirstMockServer(t *testing.T, scenario string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case strings.HasSuffix(r.URL.Path, "/scan-code"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mold, _ := body["moldCode"].(string)
			serial, _ := body["scanCode"].(string)
			if scenario == "mismatch" && mold == "FCM-XXX-XXX-X" {
				write(map[string]any{"code": 500, "msg": "工序任务【TSK123】要求的模具不一致"})
				return
			}
			if mold == "SPECIAL-A" && scenario == "mismatch" {
				write(map[string]any{"code": 500, "msg": "模具 SPECIAL-A 使用中"})
				return
			}
			taskID := 42
			if scenario == "mismatch" {
				taskID = 123
			}
			write(map[string]any{"code": 0, "data": map[string]any{
				"taskId": taskID, "taskNo": "TSK123", "processId": "210",
				"productInfo": map[string]any{"serialNo": serial},
			}})
		case strings.HasSuffix(r.URL.Path, "/process-task/get"):
			write(map[string]any{"code": 0, "data": mesFirstTestTask(scenario)})
		case strings.HasSuffix(r.URL.Path, "/process-task/page"):
			write(map[string]any{"code": 0, "data": map[string]any{
				"list": []any{mesFirstTestTask(scenario)}, "total": 1,
			}})
		case strings.HasSuffix(r.URL.Path, "/molding-bind-order/page"):
			busy := []any{}
			if scenario == "mismatch" {
				busy = append(busy, map[string]any{"moldId": 1, "moldCode": "SPECIAL-A", "bindStatus": "BOUND"})
			}
			if scenario == "allbusy" {
				busy = append(busy,
					map[string]any{"moldId": 1, "moldCode": "SPECIAL-A", "bindStatus": "BOUND"},
					map[string]any{"moldId": 2, "moldCode": "SPECIAL-B", "bindStatus": "BOUND"})
			}
			write(map[string]any{"code": 0, "data": map[string]any{"list": busy, "total": len(busy)}})
		case strings.HasSuffix(r.URL.Path, "/mold-product/page"):
			if scenario == "generic" {
				write(map[string]any{"code": 0, "data": map[string]any{"list": []any{}, "total": 0}})
				return
			}
			write(map[string]any{"code": 0, "data": map[string]any{
				"list": []any{
					map[string]any{"materialId": "M1", "moldCode": "SPECIAL-A", "cavityNo": 1, "status": "1"},
					map[string]any{"materialId": "M1", "moldCode": "SPECIAL-B", "cavityNo": 2, "status": "1"},
				}, "total": 2,
			}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			write(map[string]any{"code": 404, "msg": "not found"})
		}
	}))
}

func TestMesFirstResolveMatchesOneClickScenarios(t *testing.T) {
	cases := []struct {
		scenario   string
		wantMold   string
		wantCavity int
	}{
		{"preferred", "SPECIAL-B", 2},
		{"generic", "FCM-XXX-XXX-X", 1},
		{"mismatch", "SPECIAL-B", 2},
	}
	for _, tc := range cases {
		t.Run(tc.scenario, func(t *testing.T) {
			server := mesFirstMockServer(t, tc.scenario)
			defer server.Close()
			cfg := mesFirstTestConfig()
			config := smomauth.Config{BaseURL: server.URL, TenantID: "1", Token: "token"}
			resources, cavity, err := mesFirstResolve(t.Context(), server.Client(), config, cfg,
				moldingCheck{SerialNo: "MOCK123", ProductCode: "P1"}, moldingResources{EmpID: 42, EmpCode: "EMP01"}, "SPECIAL-B")
			if err != nil {
				t.Fatal(err)
			}
			if resources.MoldCode != tc.wantMold || cavity != tc.wantCavity {
				t.Fatalf("mold=%q cavity=%d, want %q/%d", resources.MoldCode, cavity, tc.wantMold, tc.wantCavity)
			}
			if resources.EmpID != 42 || resources.WorkstationID != cfg.WorkstationID || resources.EquipmentCode != cfg.EquipmentCode {
				t.Fatalf("fixed resources not applied: %#v", resources)
			}
			if resources.TaskID <= 0 || resources.TaskNo == "" {
				t.Fatalf("task not resolved: %#v", resources)
			}
		})
	}
}

func TestMesFirstResolveRejectsBusyMoldsAndNoFixedFallback(t *testing.T) {
	server := mesFirstMockServer(t, "allbusy")
	defer server.Close()
	cfg := mesFirstTestConfig()
	config := smomauth.Config{BaseURL: server.URL, TenantID: "1", Token: "token"}
	_, _, err := mesFirstResolve(t.Context(), server.Client(), config, cfg,
		moldingCheck{SerialNo: "MOCK123", ProductCode: "P1", MaterialID: 1}, moldingResources{EmpID: 42, EmpCode: "EMP01"}, "")
	if err == nil || !strings.Contains(err.Error(), "占用") {
		t.Fatalf("err=%v, want 占用错误", err)
	}
	if strings.Contains(err.Error(), cfg.GenericMold) {
		t.Fatalf("全部占用时不应回退到固定补报模具：%v", err)
	}
}

func TestMesFirstResolveRejectsWrongProcess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/scan-code") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"taskId": 42, "processId": "999", "productInfo": map[string]any{"serialNo": "MOCK123"},
			}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "msg": "not found"})
	}))
	defer server.Close()
	_, _, err := mesFirstResolve(t.Context(), server.Client(), smomauth.Config{BaseURL: server.URL},
		mesFirstTestConfig(), moldingCheck{SerialNo: "MOCK123"}, moldingResources{EmpID: 42, EmpCode: "EMP01"}, "")
	if err == nil || !strings.Contains(err.Error(), "工序") {
		t.Fatalf("err=%v", err)
	}
}

func TestStringFieldPrefersExplicitKeyOrder(t *testing.T) {
	raw := json.RawMessage(`{"id":1,"moldingBindId":3,"bindId":2}`)
	if got := stringField(raw, "bindId", "moldingBindId", "id"); got != "2" {
		t.Fatalf("bind id=%q, want 2", got)
	}
	if got := stringField(raw, "moldingBindId", "id"); got != "3" {
		t.Fatalf("fallback id=%q, want 3", got)
	}
}

func TestConfirmMoldingUnboundReportsFailureWhenNeverReleased(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"bindStatus": "BOUND"}})
	}))
	defer server.Close()
	if err := confirmMoldingUnbound(t.Context(), server.Client(), smomauth.Config{BaseURL: server.URL}, "1"); err == nil {
		t.Fatal("解绑未确认时应返回错误")
	}
}

func TestNoEmployeeFallback(t *testing.T) {
	_, _, err := mesFirstResolve(t.Context(), nil, smomauth.Config{}, platform.MoldingConfig{EmpID: 876}, moldingCheck{}, moldingResources{}, "")
	if err == nil {
		t.Fatal("missing employee accepted")
	}
}
