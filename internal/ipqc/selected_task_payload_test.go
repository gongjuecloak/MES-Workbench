package ipqc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// MES 前端在 create 时会把查询返回的 selectedProcessTaskId 原样带回。
// 现场案例 0226B300430K2600379：查询只回了任务 8895（没有 candidates），
// 我们之前没把 selectedProcessTaskId 带进 create 载荷，MES 就重新判断升阶方向，
// 报「多个升阶方向」，程序再自己猜一个别的工单任务，最后被判「条码不能在当前工序操作」。
func TestSubmitCarriesSelectedTaskFromLookup(t *testing.T) {
	var submitted map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "检验员一", "pieceId": 9, "pieceName": "品检员"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			fixture := lookupFixture("boolean", 1, nil, nil)
			fixture["mesSerialNoRespVO"] = map[string]any{
				"serialNo": "0226B300430K2600379", "materialCode": "61FK226DPNB43H",
				"woId": 1374, "woNo": "WORK2026091400059", "routeId": 4,
				"currentProcessId": 204, "currentProcessName": "裁切報工(Báo công cắt)", "currentStatus": "WG",
			}
			// MES 已替我们定位到任务 8895，但没有 candidates（不是分叉，是它自己选的）。
			fixture["selectedProcessTaskId"] = 8895
			task := fixture["processTaskRespVO"].(map[string]any)
			task["id"], task["taskNo"], task["woNo"] = 8895, "TSK20261029400202", "5134-261020049"
			task["materialCode"], task["routeId"], task["routeProcessId"] = "62FK226DPNB43H", 5, 1800
			writeUpstream(w, fixture)
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/qms/process-inspection-task/create":
			_ = json.NewDecoder(r.Body).Decode(&submitted)
			writeUpstream(w, 9901)
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)

	pre := httptest.NewRecorder()
	s.preflight(pre, httptest.NewRequest(http.MethodPost, "/api/preflight", bytes.NewBufferString(
		`{"barcode":"0226B300430K2600379","processId":207,"processName":"預型自檢","workstationId":102,"empId":111,"pieceId":9}`)))
	var response preflightResponse
	if pre.Code != http.StatusOK || json.Unmarshal(pre.Body.Bytes(), &response) != nil || response.DraftID == "" {
		t.Fatalf("预检失败: %d %s", pre.Code, pre.Body.String())
	}

	created := httptest.NewRecorder()
	s.submit(created, httptest.NewRequest(http.MethodPost, "/api/submit", bytes.NewBufferString(
		`{"draftId":"`+response.DraftID+`","values":[{"itemId":5,"actualValue":"1"}]}`)))
	if created.Code != http.StatusOK {
		t.Fatalf("提交失败: %d %s", created.Code, created.Body.String())
	}
	if submitted["selectedProcessTaskId"] != float64(8895) {
		t.Fatalf("create 载荷没带 MES 返回的 selectedProcessTaskId: %#v", submitted["selectedProcessTaskId"])
	}
	if submitted["id"] != float64(8895) {
		t.Fatalf("create 载荷的任务 id 不对: %#v", submitted["id"])
	}
}

// 升阶分叉里能认出「条码自己工单」的目标时，优先用它。
func TestPreferSameWorkOrder(t *testing.T) {
	options := []candidate{
		{TaskID: 1, WoNo: "5134-261107010", RouteID: 19, RemainingQty: 60},
		{TaskID: 2, WoNo: "UPGD20261133100078", RouteID: 5, RemainingQty: 5},
	}
	pick, ok := preferSameWorkOrder(options, "UPGD20261133100078")
	if !ok || pick.TaskID != 2 {
		t.Fatalf("应优先选同工单目标，实际 %+v %v", pick, ok)
	}
	if _, ok := preferSameWorkOrder(options, "WORK-NOT-IN-LIST"); ok {
		t.Fatal("工单不在候选里时不应返回目标")
	}
	if _, ok := preferSameWorkOrder(options, ""); ok {
		t.Fatal("条码没有工单号时不应返回目标")
	}
}

// 候选解析要认 remainingQty 为空时用计划-已完成-报废兜底。
func TestParseUpgradeTasks(t *testing.T) {
	raw := json.RawMessage(`{"list":[
		{"id":101,"taskNo":"T-101","woNo":"WO-A","materialCode":"MAT-X","routeId":5,"processId":207,"processSeq":1,"remainingQty":null,"planQty":120,"completedQty":75,"scrapQty":0},
		{"id":102,"taskNo":"T-102","woNo":"WO-B","materialCode":"MAT-X","routeId":19,"processId":207,"processSeq":1,"remainingQty":60}
	]}`)
	items := parseUpgradeTasks(raw, upgradeRef{MaterialCode: "MAT-X", RouteID: 5, Seq: 1})
	if len(items) != 2 {
		t.Fatalf("解析条数不对: %d", len(items))
	}
	if items[0].RemainingQty != 45 || items[1].RemainingQty != 60 {
		t.Fatalf("余量兜底不对: %+v", items)
	}
	if !strings.EqualFold(items[1].WoNo, "wo-b") {
		t.Fatalf("工单号没带出来: %+v", items[1])
	}
}
