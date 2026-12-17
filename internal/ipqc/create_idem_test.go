package ipqc

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"smom-helper-workbench/internal/smomauth"
)

// 整批重跑时同一「任务+条码」会被再次提交。幂等缓存应让第二次直接命中，
// MES 只收到一次 create，避免重复写检验记录。
func TestCreateIdempotentAcrossSubmits(t *testing.T) {
	var createCalls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "pieceId": 9, "pieceName": "品檢員"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/qms/process-inspection-task/create":
			atomic.AddInt32(&createCalls, 1)
			writeUpstream(w, 9601)
		default:
			writeUpstream(w, map[string]any{})
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)

	submit := func() {
		draftID := createDraft(t, s)
		rec := httptest.NewRecorder()
		s.submit(rec, httptest.NewRequest(http.MethodPost, "/api/submit",
			bytes.NewBufferString(`{"draftId":"`+draftID+`","values":[{"itemId":5,"actualValue":"1"}]}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("提交失败: %d %s", rec.Code, rec.Body.String())
		}
	}
	submit()
	submit() // 同一任务+条码重跑

	if got := atomic.LoadInt32(&createCalls); got != 1 {
		t.Fatalf("同一任务+条码应只写一次 MES，实际 create 调用 %d 次", got)
	}
}

func TestCreateIdemKeyIgnoresNonPayload(t *testing.T) {
	cfg := smomauth.Config{BaseURL: "http://idem.test", TenantID: "1", Token: "x"}
	body := map[string]any{"id": 4295, "serialNo": "SN-IDEM-X", "remark": "第一次"}
	k1 := createIdemKey(cfg, body)
	body2 := map[string]any{"id": 4295, "serialNo": "SN-IDEM-X", "remark": "重跑改了备注"}
	k2 := createIdemKey(cfg, body2)
	if k1 == "" || k1 != k2 {
		t.Fatalf("幂等键应只由任务+条码决定，实际 %q vs %q", k1, k2)
	}
	body3 := map[string]any{"id": 9999, "serialNo": "SN-IDEM-X"}
	if createIdemKey(cfg, body3) == k1 {
		t.Fatal("不同任务应产生不同幂等键")
	}
	cfg.TenantID = "2"
	if createIdemKey(cfg, body) == k1 {
		t.Fatal("不同租户应产生不同幂等键")
	}
}

// 并发重放时也只能真正写一次。
func TestCreateIdempotentConcurrent(t *testing.T) {
	var createCalls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mes/serial-no/emp-piece/list":
			writeUpstream(w, []map[string]any{{"empId": 111, "empName": "曾鑫", "pieceId": 9, "pieceName": "品檢員"}})
		case "/mes/serial-no/getMesSerialNoByCode":
			writeUpstream(w, lookupFixture("boolean", 1, nil, nil))
		case "/mes/serial-no/lookup-by-code":
			writeUpstream(w, map[string]any{"type": "SCAN"})
		case "/edm/defect-level/list":
			writeUpstream(w, []map[string]any{{"levelCode": "A", "levelName": "良品", "sortOrder": 1}})
		case "/qms/process-inspection-task/create":
			atomic.AddInt32(&createCalls, 1)
			writeUpstream(w, 9602)
		default:
			writeUpstream(w, map[string]any{})
		}
	}))
	defer upstream.Close()
	s := testServer(upstream)

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			draftID := createDraft(t, s)
			rec := httptest.NewRecorder()
			s.submit(rec, httptest.NewRequest(http.MethodPost, "/api/submit",
				bytes.NewBufferString(`{"draftId":"`+draftID+`","values":[{"itemId":5,"actualValue":"1"}]}`)))
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&createCalls); got != 1 {
		t.Fatalf("并发重放应只写一次 MES，实际 create 调用 %d 次", got)
	}
}
