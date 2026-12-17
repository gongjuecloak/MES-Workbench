package upgrade

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func validConfig() requestConfig {
	return requestConfig{
		connectionConfig: connectionConfig{BaseURL: "http://192.168.30.31:48080/admin-api", TenantID: "11", Token: "token"},
		Barcodes:         []string{"A001", "A001", "A002"}, ProductionLineID: 31, ProductionLineName: "生产线",
		PlanStartDate: "2026-11-25", PlanFinishDate: "2026-12-02",
	}
}

func TestValidateConfigNormalizesBarcodes(t *testing.T) {
	config, err := validateConfig(validConfig())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(config.Barcodes, ","); got != "A001,A002" {
		t.Fatalf("barcodes = %q", got)
	}
}

func TestValidateConfigRejectsUnsafeInput(t *testing.T) {
	config := validConfig()
	config.Barcodes = []string{"A 001"}
	if _, err := validateConfig(config); err == nil {
		t.Fatal("barcode containing whitespace was accepted")
	}
	config = validConfig()
	config.BaseURL = "http://example.com/admin-api"
	if _, err := validateConfig(config); err == nil {
		t.Fatal("external service target was accepted")
	}
	config = validConfig()
	config.PlanFinishDate = time.Now().AddDate(2, 0, 0).Format("2006-01-02")
	if _, err := validateConfig(config); err == nil {
		t.Fatal("plan longer than one year was accepted")
	}
}

func TestParseCreatedID(t *testing.T) {
	for _, test := range []struct {
		raw  string
		want int64
	}{{"10415", 10415}, {`"10416"`, 10416}, {`{"id":10417}`, 10417}, {`{"workOrderId":"10418"}`, 10418}} {
		got, err := parseCreatedID(json.RawMessage(test.raw))
		if err != nil || got != test.want {
			t.Fatalf("parse %s = %d, %v", test.raw, got, err)
		}
	}
	if _, err := parseCreatedID(json.RawMessage(`{"ok":true}`)); err == nil {
		t.Fatal("ambiguous response was accepted")
	}
}

func TestMakeCreatePayload(t *testing.T) {
	config := validConfig()
	group := &orderGroup{BOMID: 10, BOMName: "BOM-A", MaterialID: 20, MaterialCode: "PARENT", MaterialName: "上阶", RouteID: 7, RouteName: "胶合", UnitID: 39, UnitName: "件", BarcodeCount: 2, PlanQty: 5, BOMDetails: []json.RawMessage{json.RawMessage(`{"id":1}`)}}
	body := makeCreatePayload(group, config)
	if body["planQty"] != 5 || body["workOrderStatus"] != "CF" || body["planStartDate"] != "2026-11-25T00:00:00+07:00" {
		t.Fatalf("unexpected payload: %#v", body)
	}
}

func TestWithPlanQtyCopiesAndValidates(t *testing.T) {
	source := &preview{Groups: []*orderGroup{{BOMID: 10, MaterialCode: "PARENT", BarcodeCount: 2, PlanQty: 2}}}
	updated, err := withPlanQty(source, map[string]int{"10": 8})
	if err != nil || updated.Groups[0].PlanQty != 8 || source.Groups[0].PlanQty != 2 {
		t.Fatalf("updated=%#v source=%#v err=%v", updated, source, err)
	}
	if _, err := withPlanQty(source, map[string]int{"10": 0}); err == nil {
		t.Fatal("zero plan quantity was accepted")
	}
}

func TestBuildPreviewRequiresAndAppliesParentBOMSelection(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch r.URL.Path {
		case "/system/line/page":
			data = map[string]any{"list": []any{map[string]any{"id": 31, "lineCode": "L1", "lineName": "生产线"}}}
		case "/mes/serial-no/getDataByScanCode":
			data = map[string]any{"materialId": 10, "materialCode": "CHILD", "materialName": "子件"}
		case "/project/bom/parent-list":
			data = map[string]any{"list": []any{map[string]any{"id": 101}, map[string]any{"id": 102}}}
		case "/project/bom/get":
			id := r.URL.Query().Get("id")
			materialID := map[string]int{"101": 201, "102": 202}[id]
			data = map[string]any{"id": id, "bomCode": "BOM-" + id, "bomName": "BOM " + id, "materialId": materialID, "bomDetails": []any{map[string]any{"id": 1}}}
		case "/mdm/material/get":
			id := r.URL.Query().Get("id")
			data = map[string]any{"id": id, "materialCode": "PARENT-" + id, "materialName": "上阶 " + id, "routeId": 7, "routeName": "胶合", "baseUnitId": 39, "baseUnitName": "件"}
		case "/pmc/work-order/page":
			data = map[string]any{"total": 0, "list": []any{}}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer upstream.Close()

	s := &server{client: upstream.Client()}
	config := validConfig()
	config.BaseURL = upstream.URL
	config.Barcodes = []string{"A001"}
	initial, err := s.buildPreview(t.Context(), config)
	if err != nil || initial.PendingSelections != 1 || initial.Eligible != 0 || len(initial.Groups) != 0 || len(initial.Rows[0].ParentOptions) != 2 {
		t.Fatalf("initial=%#v err=%v", initial, err)
	}

	config.ParentBOMSelections = map[string]int64{"A001": 102}
	selected, err := s.buildPreview(t.Context(), config)
	if err != nil || selected.PendingSelections != 0 || selected.Eligible != 1 || len(selected.Groups) != 1 || selected.Groups[0].BOMID != 102 || selected.Rows[0].ParentBOMID != 102 {
		t.Fatalf("selected=%#v err=%v", selected, err)
	}
}

func TestParentBOMsReadsEveryPage(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("pageNo")
		items := make([]any, 0, 50)
		if page == "1" {
			for id := 1; id <= 50; id++ {
				items = append(items, map[string]any{"id": id})
			}
		} else {
			items = append(items, map[string]any{"id": 51})
		}
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 51, "list": items}})
	}))
	defer upstream.Close()

	s := &server{client: upstream.Client()}
	items, err := s.parentBOMs(t.Context(), connectionConfig{BaseURL: upstream.URL, TenantID: "11", Token: "token"}, 10)
	if err != nil || len(items) != 51 || calls.Load() != 2 {
		t.Fatalf("items=%d calls=%d err=%v", len(items), calls.Load(), err)
	}
}

func TestPreviewEmptyCollectionsEncodeAsArrays(t *testing.T) {
	p := preview{Rows: make([]barcodeRow, 0), Groups: make([]*orderGroup, 0)}
	b, err := json.Marshal(p)
	if err != nil || strings.Contains(string(b), `"groups":null`) || strings.Contains(string(b), `"rows":null`) {
		t.Fatalf("preview encoded null collection: %s, %v", b, err)
	}
}

func TestSafeErrorRedactsToken(t *testing.T) {
	got := safeError(fmt.Errorf("upstream echoed secret-token"), "secret-token")
	if strings.Contains(got, "secret-token") || !strings.Contains(got, "[令牌已隐藏]") {
		t.Fatalf("token was not redacted: %q", got)
	}
}

func TestWaitForTasksAllowsAsyncCreation(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		total := 0
		if calls.Add(1) == 2 {
			total = 3
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"list": []any{}, "total": total}})
	}))
	defer upstream.Close()
	s := &server{client: upstream.Client()}
	count, err := s.waitForTasks(t.Context(), connectionConfig{BaseURL: upstream.URL, TenantID: "11", Token: "token"}, "GD1", nil)
	if err != nil || count != 3 || calls.Load() != 2 {
		t.Fatalf("count=%d calls=%d err=%v", count, calls.Load(), err)
	}
}

func TestExistingOrdersListsActiveExactMaterialOnly(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 3, "list": []any{
			map[string]any{"id": 1, "workOrderNo": "GD1", "materialCode": "PARENT", "workOrderStatus": "RL", "planQty": 12},
			map[string]any{"id": 2, "workOrderNo": "GD2", "materialCode": "PARENT", "workOrderStatus": "CO", "planQty": 5},
			map[string]any{"id": 3, "workOrderNo": "GD3", "materialCode": "OTHER", "workOrderStatus": "AP", "planQty": 8},
		}}})
	}))
	defer upstream.Close()
	s := &server{client: upstream.Client()}
	orders, err := s.existingOrders(t.Context(), connectionConfig{BaseURL: upstream.URL, TenantID: "11", Token: "token"}, "PARENT", nil)
	if err != nil || len(orders) != 1 || orders[0].WorkOrderNo != "GD1" || orders[0].PlanQty != "12" {
		t.Fatalf("orders=%#v err=%v", orders, err)
	}
}

func TestErrorHintTargetsPermissions(t *testing.T) {
	if got := errorHint(fmt.Errorf("POST /release 返回 HTTP 403")); !strings.Contains(got, "权限") {
		t.Fatalf("unexpected hint: %q", got)
	}
}

func TestResolveScanMaterialFindsNestedResponse(t *testing.T) {
	s := &server{}
	raw := json.RawMessage(`{"result":{"serialInfo":{"materialId":21642,"materialCode":"63FC2666SBB560AA","materialName":"成型前三角"}}}`)
	id, code, name, err := s.resolveScanMaterial(t.Context(), connectionConfig{}, raw)
	if err != nil || id != 21642 || code != "63FC2666SBB560AA" || name != "成型前三角" {
		t.Fatalf("id=%d code=%q name=%q err=%v", id, code, name, err)
	}
}

func TestResolveScanMaterialFallsBackToMaterialCode(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 1, "list": []any{
			map[string]any{"id": 21642, "materialCode": "63FC2666SBB560AA", "materialName": "成型前三角", "isLatest": 1},
		}}})
	}))
	defer upstream.Close()
	s := &server{client: upstream.Client()}
	raw := json.RawMessage(`[{"productCode":"63FC2666SBB560AA"}]`)
	id, code, name, err := s.resolveScanMaterial(t.Context(), connectionConfig{BaseURL: upstream.URL, TenantID: "1", Token: "token"}, raw)
	if err != nil || id != 21642 || code != "63FC2666SBB560AA" || name != "成型前三角" {
		t.Fatalf("id=%d code=%q name=%q err=%v", id, code, name, err)
	}
}

func TestResolveInputMaterialAcceptsExactMaterialCode(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/getDataByScanCode":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "msg": "未找到条码"})
		case "/mdm/material/page":
			if r.URL.Query().Get("materialCode") != "63FC2666SBB560AA" {
				t.Fatalf("unexpected material code: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 1, "list": []any{
				map[string]any{"id": 21642, "materialCode": "63FC2666SBB560AA", "materialName": "成型前三角", "isLatest": 1},
			}}})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := &server{client: upstream.Client()}
	id, code, name, inputType, err := s.resolveInputMaterial(t.Context(), connectionConfig{BaseURL: upstream.URL, TenantID: "1", Token: "token"}, "63FC2666SBB560AA")
	if err != nil || id != 21642 || code != "63FC2666SBB560AA" || name != "成型前三角" || inputType != "料号" {
		t.Fatalf("id=%d code=%q name=%q type=%q err=%v", id, code, name, inputType, err)
	}
}

func TestFriendlyEventsHideRawRequestNoise(t *testing.T) {
	lines := []string{
		`{"time":"2026-11-30T10:00:00+01:00","level":"INFO","event":"api_request","path":"/pmc/work-order/get","httpStatus":200}`,
		`{"time":"2026-11-30T10:00:00+01:00","level":"ERROR","event":"api_request","path":"/pmc/work-order/release","httpStatus":500,"error":"technical detail"}`,
		`{"time":"2026-11-30T10:00:01+01:00","level":"INFO","event":"work_order_created","materialCode":"64TEST","workOrderId":123}`,
		`{"time":"2026-11-30T10:00:02+01:00","level":"INFO","event":"group_completed","workOrderNo":"GD001","taskCount":6}`,
	}
	events := friendlyEvents(lines, 20)
	if len(events) != 2 || !strings.Contains(events[0].Message, "64TEST") || !strings.Contains(events[1].Message, "6 个工序任务") {
		t.Fatalf("unexpected events: %#v", events)
	}
}

func TestUIShowsTerminalExecutionNotice(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`id="jobNotice"`, `aria-live="polite"`, "上阶工单执行完成", "完成时间", "条码或料号", "输入明细", `class="event-list"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("upgrade UI missing %q", want)
		}
	}
}
