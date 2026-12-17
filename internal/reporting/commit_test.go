package reporting

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"smom-helper-workbench/internal/smomauth"
	"testing"
)

func TestCommitResolved(t *testing.T) {
	calls := 0
	serverMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch r.URL.Path {
		case "/mes/process-task/getTaskDataById":
			data = map[string]any{"taskNo": "TASK-X", "id": 12}
		case "/mes/report-collect-config/getReportConfigDataByTaskNo":
			data = []any{}
		case "/mes/production-report-detail/commit-auto":
			calls++
			var body struct {
				Serials []struct {
					Task string `json:"candidateTaskNo"`
					SN   string `json:"serialNo"`
				} `json:"serialNos"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Serials) != 1 || body.Serials[0].Task != "TASK-X" || body.Serials[0].SN != "TEST001" {
				t.Error("wrong commit")
			}
			data = map[string]any{"successfulSerials": []any{map[string]any{"serialNo": "TEST001", "reportId": 91}}}
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer serverMock.Close()
	s := &server{client: serverMock.Client()}
	cfg := smomauth.Config{BaseURL: serverMock.URL, TenantID: "1", Token: "fixture"}
	input := scanInput{ScanCode: "TEST001", RequestID: "test-req", WorkstationCode: "WS001"}
	for _, raw := range []string{`{"serialNo":"OTHER","taskId":12}`, `{"serialNo":"TEST001","taskId":12}`} {
		_, e := s.commitResolved(context.Background(), cfg, input, "PROC-193", json.RawMessage(raw), scanResult{})
		if (raw[13] == 'O') != (e != nil) {
			t.Fatal(e)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestNestedTaskRef(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int64
	}{
		{`{"serial":{"serialNo":"SN1"},"selectedTask":{"id":71,"taskNo":"T1"}}`, 71},
		{`{"serial":{"serialNo":"SN1","processTaskId":"72"}}`, 72},
		{`{"serial":{"serialNo":"OTHER","taskId":72}}`, 0},
		{`{"id":204,"processId":204}`, 0},
		{`{"taskId":71,"selectedTask":{"id":72,"taskNo":"T2"}}`, 0},
	} {
		id, _, err := resolveTaskRef(json.RawMessage(tc.body), "SN1", "")
		if id != tc.want || (err == nil) != (tc.want > 0) {
			t.Fatal(tc, id, err)
		}
	}
}

func TestDetailChecks(t *testing.T) {
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{`{"processTaskRespVO":{"id":"6136","processId":"204","taskNo":"T1"}}`, true},
		{`{"id":6136,"taskNo":"T1","workstationCode":"WS002"}`, false},
		{`{"taskId":6137,"taskNo":"T1"}`, false},
		{`{"taskNo":"T2"}`, false},
		{`{"processId":205,"taskNo":"T1"}`, false},
		{`{"id":6136}`, false},
	} {
		_, err := checkTaskDetail(json.RawMessage(tc.raw), resolvedTask{TaskID: 6136, TaskNo: "T1"}, scanInput{ProcessID: 204, WorkstationCode: "WS001"}, "PROC-193")
		if (err == nil) != tc.ok {
			t.Fatal(tc, err)
		}
	}
}
