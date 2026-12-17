package ipqc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// SMOM 的责任记录是「扫员工码」时登记的，不扫就没有；create 会报
// 「未找到责任记录，请先扫描员工或团队，以及工种」。
// 所以提交前必须先按现场所选人员扫一次码，且顺序必须在 create 之前。
func TestSubmitRegistersResponsibilityBeforeCreate(t *testing.T) {
	var mu sync.Mutex
	var order []string
	var barcodeScans []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		order = append(order, r.URL.Path)
		if r.URL.Path == "/mes/serial-no/lookup-by-code" && r.URL.Query().Get("inputCode") == "SN-1" {
			barcodeScans = append(barcodeScans, r.URL.RawQuery)
		}
		mu.Unlock()
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{
				"empId": 111, "empCode": "EMP066", "empName": "曾鑫",
				"pieceId": 9, "pieceCode": "QC000", "pieceName": "品檢員",
			}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/mes/serial-no/lookup-by-code":
			inputCode := r.URL.Query().Get("inputCode")
			if r.URL.Query().Get("processId") != "213" {
				t.Fatalf("扫码没带工序: %s", r.URL.RawQuery)
			}
			switch inputCode {
			case "EMP066":
				// 扫员工码登记责任记录。
				writeUpstream(w, map[string]any{"type": "EMP"})
			case "SN-1":
				// 复刻界面：用条码 + taskId + processId 把条码定位到检验工序。
				if r.URL.Query().Get("taskId") == "" {
					t.Fatalf("条码扫码没带任务: %s", r.URL.RawQuery)
				}
				writeUpstream(w, map[string]any{"type": "SN"})
			default:
				t.Fatalf("意外的扫码 inputCode: %s", r.URL.RawQuery)
			}
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/qms/process-inspection-task/create":
			writeUpstream(w, 9902)
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)

	pre := httptest.NewRecorder()
	s.preflight(pre, httptest.NewRequest(http.MethodPost, "/api/preflight", bytes.NewBufferString(
		`{"barcode":"SN-1","processId":213,"processName":"成型水检","workstationId":102,"empId":111,"pieceId":9}`)))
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

	mu.Lock()
	defer mu.Unlock()
	scanAt, createAt := strings.LastIndex(strings.Join(order, ","), "/mes/serial-no/lookup-by-code"), strings.LastIndex(strings.Join(order, ","), "/qms/process-inspection-task/create")
	if scanAt < 0 {
		t.Fatal("提交前没有登记责任记录")
	}
	if scanAt > createAt {
		t.Fatalf("登记责任记录应在 create 之前: %v", order)
	}
	// 界面扫描必做的一步：用条码+taskId+processId 调 lookup-by-code 把条码定位到检验工序。
	// 缺这一步 MES 会判「条码不能在当前工序操作」。
	if len(barcodeScans) == 0 {
		t.Fatal("提交前没有用条码做扫码定位：create 会被 MES 判「不能在当前工序操作」")
	}
	q, _ := url.ParseQuery(barcodeScans[0])
	if q.Get("inputCode") != "SN-1" || q.Get("taskId") == "" || q.Get("processId") != "213" {
		t.Fatalf("条码扫码参数应为 inputCode+taskId+processId，实际 %s", barcodeScans[0])
	}
}
