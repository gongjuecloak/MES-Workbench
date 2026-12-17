package flowcompare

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

type fixedAuth struct{ config smomauth.Config }

func (f fixedAuth) Config(*http.Request) (smomauth.Config, bool) { return f.config, true }

const legacyFixture = `<table id="Table1"><thead><tr><th>工段</th></tr></thead><tbody><tr><td>&#x6210;&#x578B;Thành hình</td><td>&#x5F85;&#x63A5;&#x6536;</td><td>&#x88C1;&#x5207;</td></tr></tbody></table>
<table id="Table2"><tbody><tr><td>&#x9810;&#x578B;</td><td>&#x6210;&#x578B;</td><td>Y</td><td>2026/11/29 10:00</td><td>2026/11/29 11:00</td></tr></tbody></table>
<table id="Table3"><tbody></tbody></table><label>無包裝紀錄</label>`

func TestParseLegacyFlowCard(t *testing.T) {
	result, err := parseLegacy(legacyFixture)
	if err != nil {
		t.Fatal(err)
	}
	if result.CurrentProcess != "成型Thành hình" || result.Status != "待接收" || len(result.Transfers) != 1 || result.Transfers[0].From != "預型" || len(result.Messages) != 1 {
		t.Fatalf("unexpected legacy parse: %#v", result)
	}
}

func TestSearchQueriesBothSourcesAndComparesStage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/legacy" && (r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("tenant-id") != "1") {
			t.Fatalf("shared session headers missing on %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/trc/trace-resolve/resolve":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"traceType": "SERIAL", "traceCode": "SN1"}})
		case "/trc/serial-trace/detail":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{
				"serialNo": "SN1", "product": map[string]any{"productCode": "P1", "productName": "产品", "productStatusName": "生产中", "qualityStatusName": "正常", "nextProcessName": "入模成型(Đưa vào khuôn định hình)"},
				"businessPosition":  map[string]any{"processName": "入模成型", "workstationName": "成型", "materialCode": "M1", "routeName": "成型路线", "workOrder": map[string]any{"woNo": "WO1"}},
				"productionHistory": []map[string]any{{"seq": 1, "woNo": "WO1", "processName": "入模成型", "statusName": "已完成"}},
			}})
		case "/mes/serial-no/getDataByScanCode":
			if r.Method != http.MethodGet || r.URL.Query().Get("scanCode") != "SN1" {
				t.Errorf("unexpected live serial lookup: %s %s", r.Method, r.URL)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"sn": map[string]any{"serialNo": "SN1", "nextProcessName": "成型水检"}}})
		case "/trc/serial-trace/flows":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 1, "list": []map[string]any{{"operationTime": 1795846392534, "flowType": "process", "flowTypeName": "工序流转", "woNo": "WO1", "processName": "入模成型", "operatorName": "张三", "qualityStatusName": "合格"}}}})
		case "/trc/serial-trace/inspections":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 1, "list": []map[string]any{{"inspectionTime": 1795846392534, "inspectionTypeName": "正常", "processName": "入模成型", "taskNo": "IPQC1", "inspectionPlanName": "成型检验", "inspectionResultName": "OK", "inspectorName": "李四", "sourceType": "IPQC", "itemDone": 1, "itemTotal": 1}}}})
		case "/trc/serial-trace/inspection-detail":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"workstationName": "成型工位", "taskStatusName": "待审核", "items": []map[string]any{{"itemCode": "ITEM1", "itemName": "重量", "stdValue": "500", "lowerLimit": "490", "upperLimit": "510", "actualValue": "501", "isQualified": 1, "isKeyItem": 1}}}})
		case "/legacy":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, legacyFixture)
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()

	s := &server{auth: fixedAuth{smomauth.Config{BaseURL: upstream.URL, TenantID: "1", Token: "token"}}, client: upstream.Client(), log: log.New(io.Discard, "", 0), legacyURL: upstream.URL + "/legacy"}
	recorder := httptest.NewRecorder()
	s.search(recorder, httptest.NewRequest(http.MethodPost, "/api/search", bytes.NewBufferString(`{"code":"SN1"}`)))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"state":"same"`) || !strings.Contains(recorder.Body.String(), `"workOrder":"WO1"`) || !strings.Contains(recorder.Body.String(), `"received":"Y"`) || !strings.Contains(recorder.Body.String(), `"flowTypeName":"工序流转"`) || !strings.Contains(recorder.Body.String(), `"taskNo":"IPQC1"`) || !strings.Contains(recorder.Body.String(), `"actualValue":"501"`) || !strings.Contains(recorder.Body.String(), `"nextProcess":"成型水检"`) {
		t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestResolveNextProcessSuppressesStaleTraceAndUsesExplicitPendingHistory(t *testing.T) {
	reported := productionRow{Seq: 3, WorkOrder: "WO1", Process: "入模成型", Status: "已报工"}
	pending := productionRow{Seq: 4, WorkOrder: "WO1", Process: "成型水检", Status: "待检验"}
	for _, tt := range []struct {
		name, live, next, source string
		history                  []productionRow
	}{
		{"实查结果与已报工冲突", "入模成型", "", "待确认", []productionRow{reported}},
		{"实时没有返回可用值", "", "", "待确认", nil},
		{"履历明确下一步待检验", "入模成型", "成型水检", "同工单生产履历", []productionRow{reported, pending}},
		{"履历下一步有不同候选", "入模成型", "", "待确认", []productionRow{reported, pending, {Seq: 4, WorkOrder: "WO1", Process: "成型外观检查", Status: "待检验"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := smomResult{WorkOrder: "WO1", ProductionHistory: tt.history}
			result.resolveNextProcess(tt.live, "入模成型")
			if result.NextProcess != tt.next || result.NextProcessSource != tt.source {
				t.Fatalf("next=%q source=%q", result.NextProcess, result.NextProcessSource)
			}
		})
	}
}

func TestTracePositionDistinguishesMoldingReceiptAndTransferOut(t *testing.T) {
	for _, tt := range []struct {
		name            string
		rework          int
		report          productionRow
		flow            flowRecord
		wantReported    bool
		wantTransferred bool
	}{
		{name: "成型接收后仍待入模", flow: flowRecord{Process: "成型-接收", WorkOrder: "WO1", TransferInTime: 100, TransferOutTime: 90}},
		{name: "同工单报工", report: productionRow{Process: "入模成型", WorkOrder: "WO1", Status: "已完成"}, wantReported: true},
		{name: "同工单成型转出", flow: flowRecord{Process: "成型-移轉(Chuyển đi)", WorkOrder: "WO1", TransferOutTime: 100}, wantTransferred: true},
		{name: "其他工单", report: productionRow{Process: "入模成型", WorkOrder: "WO2", Status: "已完成"}, flow: flowRecord{Process: "成型-移转", WorkOrder: "WO2", TransferOutTime: 100}},
		{name: "未完成", report: productionRow{Process: "入模成型", WorkOrder: "WO1", Status: "待报工"}, flow: flowRecord{Process: "成型-移转", WorkOrder: "WO1"}},
		{name: "返工", rework: 1, report: productionRow{Process: "入模成型", WorkOrder: "WO1", Status: "已完成"}, flow: flowRecord{Process: "成型-移转", WorkOrder: "WO1", TransferOutTime: 100}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := smomResult{WorkOrder: "WO1", CurrentProcess: "成型-接收", NextProcess: "入模成型(Đưa vào khuôn định hình)", ReworkCount: tt.rework, ProductionHistory: []productionRow{tt.report}, FlowRecords: []flowRecord{tt.flow}}
			result.markPositionHistory()
			if result.CurrentReported || result.NextReported != tt.wantReported || result.MoldingTransferred != tt.wantTransferred {
				t.Fatalf("current reported=%v next reported=%v transferred=%v", result.CurrentReported, result.NextReported, result.MoldingTransferred)
			}
		})
	}
}

func TestPageOffersSingleQueryAndTabbedSources(t *testing.T) {
	body, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"流程卡对比查询", "查询并对比", "关键位置对比", `role="tablist"`, "comparison-table", "SMOM 流程卡", "旧流程卡", "过站记录", "检验任务与项目记录", "实际下一工序", "actualValue", "api/search", "/assets/theme.css"} {
		if !strings.Contains(string(body), marker) {
			t.Fatalf("page missing %q", marker)
		}
	}
}
