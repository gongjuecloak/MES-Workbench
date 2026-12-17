package ipqc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// goldenStep 是界面标准报文里的一步（从 testdata 读取）。
type goldenStep struct {
	Order  int               `json:"order"`
	Path   string            `json:"path"`
	Method string            `json:"method"`
	Params map[string]string `json:"params"`
	Why    string            `json:"why"`
}

type goldenDoc struct {
	Name     string       `json:"name"`
	Source   string       `json:"source"`
	Steps    []goldenStep `json:"steps"`
	Variants []string     `json:"invariants"`
}

type capturedRequest struct {
	Path   string
	Method string
	Query  url.Values
	Body   map[string]any
}

// TestWorkbenchMatchesGoldenSequence 让工作台页面提交的实际请求序列与
// 界面真实报文对照。MES 升级改了扫码动作时，这里会先失败，提醒同步更新
// golden 文件和代码，而不是等到现场过站报错才发现。
func TestWorkbenchMatchesGoldenSequence(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "golden_ipqc_sequence.json"))
	if err != nil {
		t.Fatalf("读取 golden 报文失败: %v", err)
	}
	var golden goldenDoc
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("解析 golden 报文失败: %v", err)
	}

	var mu sync.Mutex
	var captured []capturedRequest
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil && r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		mu.Lock()
		captured = append(captured, capturedRequest{Path: r.URL.Path, Method: r.Method, Query: r.URL.Query(), Body: body})
		mu.Unlock()
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "empCode": "EMP066", "pieceId": 9, "pieceCode": "QC000", "pieceName": "品檢員"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/qms/process-inspection-task/create":
			writeUpstream(w, 9401)
		default:
			writeUpstream(w, map[string]any{})
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)

	draftID := createDraft(t, s)
	recorder := httptest.NewRecorder()
	s.submit(recorder, httptest.NewRequest(http.MethodPost, "/api/submit",
		bytes.NewBufferString(`{"draftId":"`+draftID+`","values":[{"itemId":5,"actualValue":"1"}]}`)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("提交失败: %d %s", recorder.Code, recorder.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()

	// 每条 golden 步骤都能在工作台实际请求里找到，且关键参数一致。
	for _, step := range golden.Steps {
		idx := findRequest(captured, step)
		if idx < 0 {
			t.Errorf("golden 第 %d 步 %s %s 在工作台请求中缺失（%s）", step.Order, step.Method, step.Path, step.Why)
			continue
		}
		got := captured[idx]
		for key, want := range step.Params {
			if !goldenParamMatches(key, want, got) {
				t.Errorf("golden 第 %d 步参数 %s=%q 不匹配，实际请求 %s %s", step.Order, key, want, got.Method, got.Path)
			}
		}
	}

	// 顺序不变量：create 必须排在条码 lookup-by-code 之后。
	barcodeLookup, create := -1, -1
	for i, req := range captured {
		if req.Path == "/mes/serial-no/lookup-by-code" && req.Query.Get("inputCode") == "SN-1" {
			barcodeLookup = i
		}
		if req.Path == "/qms/process-inspection-task/create" {
			if _, present := req.Body["selectedProcessTaskId"]; present {
				t.Error("MES 未返回选中任务时，创建请求不应包含 selectedProcessTaskId")
			}
			create = i
		}
	}
	if barcodeLookup < 0 {
		t.Fatal("工作台提交前没有用条码调 lookup-by-code")
	}
	if create < 0 {
		t.Fatal("工作台没有调用 create")
	}
	if barcodeLookup > create {
		t.Fatalf("条码定位必须在 create 之前，实际顺序 lookup=%d create=%d", barcodeLookup, create)
	}

	// 参数不变量：lookup-by-code.taskId == create.id。
	var lookupTask, createID string
	for _, req := range captured {
		if req.Path == "/mes/serial-no/lookup-by-code" && req.Query.Get("inputCode") == "SN-1" {
			lookupTask = req.Query.Get("taskId")
		}
		if req.Path == "/qms/process-inspection-task/create" {
			if id, ok := req.Body["id"].(float64); ok {
				createID = strconv.FormatInt(int64(id), 10)
			}
		}
	}
	if lookupTask == "" || lookupTask != createID {
		t.Errorf("lookup-by-code.taskId(%q) 应等于 create.id(%q)", lookupTask, createID)
	}
}

func findRequest(captured []capturedRequest, step goldenStep) int {
	for i, req := range captured {
		if req.Path != step.Path || !strings.EqualFold(req.Method, step.Method) {
			continue
		}
		// 对 lookup-by-code 区分扫条码还是扫员工码。
		if step.Path == "/mes/serial-no/lookup-by-code" {
			if want := step.Params["inputCode"]; want == "$BARCODE" && req.Query.Get("inputCode") != "SN-1" {
				continue
			}
		}
		return i
	}
	return -1
}

func goldenParamMatches(key, want string, got capturedRequest) bool {
	switch want {
	case "$BARCODE":
		if key == "inputCode" || key == "code" {
			return got.Query.Get(key) == "SN-1"
		}
		return got.Query.Get(key) == "SN-1" || (got.Body != nil && got.Body["serialNo"] == "SN-1")
	case "$PROCESS_ID":
		return got.Query.Get(key) == "213" || (got.Body != nil && got.Body["processId"] == float64(213))
	case "$TASK_ID":
		return got.Query.Get(key) != "" || (got.Body != nil && got.Body["id"] != nil)
	default:
		return got.Query.Get(key) == want || (got.Body != nil && got.Body[key] == want)
	}
}
