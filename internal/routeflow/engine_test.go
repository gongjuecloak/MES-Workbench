package routeflow

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"smom-helper-workbench/internal/smomauth"
)

func TestParseHint(t *testing.T) {
	msg := "条码【239DB300K2602160】现在应在【膠合品檢(Kiểm tra dán keo)（PROC-210）】进行【检验】。你选的是【胶合-接收(Dán keo - Tiếp nhận)（PROC-284）】，请切换到对应工序后重新扫码。"
	h, ok := parseHint(msg)
	if !ok || h.code != "PROC-210" || h.verb != "检验" {
		t.Fatalf("解析失败：%+v ok=%v", h, ok)
	}
	if got := actionFromVerb(h.verb); got != actionInspect {
		t.Fatalf("动作应为检验，实际 %v", got)
	}
	cases := map[string]action{
		"接收":    actionReceive,
		"移转":    actionTransfer,
		"开工并报工": actionReport,
	}
	for verb, want := range cases {
		if got := actionFromVerb(verb); got != want {
			t.Fatalf("%s 应映射为 %v，实际 %v", verb, want, got)
		}
	}
	if _, ok := parseHint("条码不能在当前工序操作。请确认工序是否选对；"); ok {
		t.Fatal("没有指向信息时不应解析出工序")
	}
}

func TestActionFor(t *testing.T) {
	report := &node{ExecutionMode: "STANDARD", EnableReport: 1}
	receive := &node{ExecutionMode: "RECEIVE_ONLY"}
	transferOnly := &node{ExecutionMode: "TRANSFER_ONLY"}
	autoTransfer := &node{ExecutionMode: "STANDARD", EnableReport: 1, TransferMode: "AUTO"}
	manualTransfer := &node{ExecutionMode: "STANDARD", EnableReport: 1, TransferMode: "MANUAL"}

	tests := []struct {
		node   *node
		status string
		want   action
	}{
		{report, "JY", actionInspect},
		{report, "OK", actionReport},
		{report, "KG", actionReport},
		{receive, "CREATED", actionReceive},
		{transferOnly, "OK", actionTransfer},
		{autoTransfer, "WG", actionIdle},
		{manualTransfer, "WG", actionTransfer},
	}
	for _, tt := range tests {
		got, err := actionFor(tt.node, tt.status)
		if err != nil {
			t.Fatalf("%s/%s 不应报错：%v", tt.node.ExecutionMode, tt.status, err)
		}
		if got != tt.want {
			t.Fatalf("%s/%s 期望 %v，实际 %v", tt.node.ExecutionMode, tt.status, tt.want, got)
		}
	}
	if _, err := actionFor(report, "NG"); err == nil {
		t.Fatal("NG 状态应直接报错停止")
	}
}

func TestRouteNextFollowsNextIDs(t *testing.T) {
	rt := route{Nodes: []node{
		{ID: 1, ProcessID: 101, ProcessName: "裁切", NextIDs: "2"},
		{ID: 2, ProcessID: 102, ProcessName: "自检", NextIDs: "3"},
		{ID: 3, ProcessID: 103, ProcessName: "接收", NextIDs: ""},
	}}
	next := rt.next(rt.Nodes[0])
	if next == nil || next.ProcessID != 102 {
		t.Fatalf("应走到 102，实际 %+v", next)
	}
	if rt.next(rt.Nodes[2]) != nil {
		t.Fatal("末道工序不应再有下一站")
	}
	if byCode := rt.byCode("PROC-999"); byCode != nil {
		t.Fatal("不存在的工序编码不应命中")
	}
}

// TestDryRunWalksRoute 验证推演模式只读不写：假 SMOM 只要响应查询，
// 一旦出现写接口调用就判失败。
func TestDryRunWalksRoute(t *testing.T) {
	var wrote int
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/system/auth/login"):
			writeFake(w, 0, "", map[string]any{"accessToken": "t"})
		case strings.HasSuffix(r.URL.Path, "/mes/serial-no/getDataByScanCode"):
			writeFake(w, 0, "", map[string]any{"mesSerialNoRespVO": map[string]any{
				"serialNo": "SN1", "routeId": 7, "currentProcessId": 101, "currentStatus": "OK",
			}})
		case strings.HasSuffix(r.URL.Path, "/edm/route-process/list"):
			writeFake(w, 0, "", []map[string]any{
				{"id": 1, "processId": 101, "processSeq": 1, "processCode": "PROC-101", "processName": "裁切", "nextProcessIds": "2", "executionMode": "STANDARD", "enableReport": 1},
				{"id": 2, "processId": 102, "processSeq": 2, "processCode": "PROC-102", "processName": "自检", "nextProcessIds": "3", "executionMode": "STANDARD", "enableReport": 1},
				{"id": 3, "processId": 103, "processSeq": 3, "processCode": "PROC-103", "processName": "接收", "nextProcessIds": "", "executionMode": "RECEIVE_ONLY"},
			})
		case strings.HasSuffix(r.URL.Path, "/mes/serial-no/getMesSerialNoByCode"):
			writeFake(w, 0, "", map[string]any{
				"mesSerialNoRespVO": map[string]any{"currentStatus": "OK"},
				"processTaskRespVO": map[string]any{"id": 9},
			})
		default:
			if r.Method != http.MethodGet {
				wrote++
			}
			writeFake(w, 0, "", map[string]any{})
		}
	}))
	defer fake.Close()

	eng := &engine{api: &api{http: fake.Client(), log: log.New(io.Discard, "", 0)}, stations: map[int64]string{}}
	result := eng.runOne(context.Background(), smomauth.Config{BaseURL: fake.URL, TenantID: "1", Token: "t"}, task{
		barcode: "SN1", target: 103, dryRun: true,
	})
	if result.Bucket != "ok" {
		t.Fatalf("推演应成功，实际 %+v", result)
	}
	if len(result.Logs) != 3 || result.Logs[2].Action != string(actionReceive) {
		t.Fatalf("应推演出 3 站，实际 %+v", result.Logs)
	}
	if wrote != 0 {
		t.Fatalf("推演模式不应调用任何写接口，实际 %d 次", wrote)
	}
}

// TestResolveFallsBackToGlobalIndex 锁定「条码登记路线错挂」时的兜底：
// 登记路线上找不到工序，仍要能从全租户工序索引里取到节点配置继续推进。
func TestResolveFallsBackToGlobalIndex(t *testing.T) {
	warehouse := &node{ID: 9, ProcessID: 207, ProcessCode: "PROC-196", ProcessName: "預型自檢", WorkstationID: 101}
	e := &engine{
		byProcess: map[int64]*node{207: warehouse},
		byCodeIDx: map[string]*node{"PROC-196": warehouse},
	}
	rt := route{RouteID: 4, Nodes: []node{{ID: 1, ProcessID: 204, ProcessCode: "PROC-193"}}}

	if got := e.resolveNode(rt, 207); got == nil || got.ID != 9 {
		t.Fatalf("应回落到全局索引，实际 %+v", got)
	}
	if got := e.resolveCode(rt, "proc-196"); got == nil || got.ID != 9 {
		t.Fatalf("工序编码应不区分大小写回落到全局索引，实际 %+v", got)
	}
	if got := e.resolveNode(rt, 204); got == nil || got.ID != 1 {
		t.Fatalf("登记路线上已有的工序应优先命中，实际 %+v", got)
	}
	if got := e.resolveNode(rt, 999); got != nil {
		t.Fatalf("索引里没有的工序应返回空，实际 %+v", got)
	}
}

func writeFake(w http.ResponseWriter, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "msg": msg, "data": data})
}
