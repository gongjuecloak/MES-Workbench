package molding

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
)

type batchTransport func(*http.Request) (*http.Response, error)

func (transport batchTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestMoldingBatchKeepsUnknownResultAndBlocksRepeat(t *testing.T) {
	root, session, audit, logs := appdata.DirData, appdata.SessionFile, appdata.AuditFile, appdata.DirLogs
	appdata.DirData = t.TempDir()
	appdata.DirLogs = filepath.Join(appdata.DirData, "logs")
	appdata.SessionFile = filepath.Join(appdata.DirData, "session.dat")
	appdata.AuditFile = filepath.Join(appdata.DirData, "audit.jsonl")
	t.Cleanup(func() {
		appdata.DirData, appdata.SessionFile, appdata.AuditFile, appdata.DirLogs = root, session, audit, logs
	})

	const base = "http://192.168.30.31:48080/admin-api"
	const id = "MP-12345678-9abc-4def-abcd-ef1234567890"
	const serial = "DEMO-1234"
	config := smomauth.Config{BaseURL: base, TenantID: "11"}
	var reports int
	var requestID string
	client := &http.Client{Transport: batchTransport(func(r *http.Request) (*http.Response, error) {
		body := ""
		switch strings.TrimPrefix(r.URL.Path, "/admin-api") {
		case "/system/auth/get-permission-info":
			body = `{"code":0,"data":{"user":{"id":1,"username":"test-operator"}}}`
		case "/mes/molding-bind-order/scan-code":
			body = `{"code":0,"data":{"taskId":42,"taskNo":"TSK42","processId":"210","productInfo":{"serialNo":"` + serial + `"}}}`
		case "/mes/process-task/get":
			body = `{"code":0,"data":{"id":42,"taskNo":"TSK42","materialId":123,"processId":"210"}}`
		case "/mes/molding-bind-order/page":
			body = `{"code":0,"data":{"list":[],"total":0}}`
		case "/mdm/mold-product/page":
			body = `{"code":0,"data":{"list":[],"total":0}}`
		case "/mes/molding-bind-order/complete-once":
			reports++
			var request struct{ RequestID string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Fatal(err)
			}
			requestID = request.RequestID
			batch, err := loadMoldingBatch(id, config)
			if err != nil || batch.Items[0].Status != "unknown" || batch.Items[0].RequestID != requestID || requestID == "" {
				t.Fatalf("no durable request before MES dispatch: batch=%#v err=%v", batch, err)
			}
			return nil, io.ErrUnexpectedEOF
		default:
			t.Fatalf("unexpected upstream request %s", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	store := smomauth.NewStore(client)
	mux := http.NewServeMux()
	store.Register(mux)
	login := httptest.NewRecorder()
	mux.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/api/session/login", strings.NewReader(`{"baseUrl":"`+base+`","tenantId":"11","token":"test-token"}`)))
	if login.Code != http.StatusOK {
		t.Fatalf("login status=%d", login.Code)
	}
	cookie := login.Result().Cookies()[0]
	call := func(handler http.Handler, body string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/molding/test", strings.NewReader(body))
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	settings := platform.MoldingConfigSnapshot()
	putMoldingPlan(&moldingPlan{
		ID: id, BaseURL: base, TenantID: "11", Config: settings,
		ExpiresAt: time.Now().Add(time.Minute), Fingerprint: moldingFingerprint([]string{serial}, moldingRequest{EmpCode: "EMP01"}),
		Items: []moldingPlanItem{{Resources: moldingResources{EmpID: 42, EmpCode: "EMP01"}, Check: moldingCheck{SerialNo: serial}}},
	})
	t.Cleanup(func() { moldingPlanMu.Lock(); delete(moldingPlans, id); moldingPlanMu.Unlock() })
	body := `{"planId":"` + id + `","serials":"` + serial + `","empCode":"EMP01"}`
	if response := call(HandleMoldingApply(store, client), body); response.Code != http.StatusOK {
		t.Fatalf("apply=%d %s", response.Code, response.Body)
	}
	batch, err := loadMoldingBatch(id, config)
	if err != nil || batch.FinishedAt.IsZero() || batch.Items[0].Status != "unknown" || batch.Items[0].RequestID != requestID {
		t.Fatalf("batch=%#v err=%v", batch, err)
	}
	if response := call(HandleMoldingApply(store, client), body); response.Code != http.StatusConflict || reports != 1 {
		t.Fatalf("repeat=%d reports=%d", response.Code, reports)
	}
	preview := call(HandleMoldingPreview(store, client), body)
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), `"errorSource":"history"`) {
		t.Fatalf("preview=%d %s", preview.Code, preview.Body)
	}
	if _, err := loadMoldingBatch(id, smomauth.Config{BaseURL: base, TenantID: "1"}); err == nil {
		t.Fatal("batch was accessible under another tenant")
	}
}

func TestClaimMoldingPlanRejectsChangedSettingsAndConcurrentUse(t *testing.T) {
	const id = "test-claim"
	serials := []string{"DEMO-1234"}
	request := moldingRequest{EmpCode: "EMP01"}
	config := smomauth.Config{BaseURL: "http://example.test", TenantID: "11"}
	settings := mesFirstTestConfig()
	putMoldingPlan(&moldingPlan{ID: id, BaseURL: config.BaseURL, TenantID: config.TenantID, Config: settings, ExpiresAt: time.Now().Add(time.Minute), Fingerprint: moldingFingerprint(serials, request)})
	t.Cleanup(func() { moldingPlanMu.Lock(); delete(moldingPlans, id); moldingPlanMu.Unlock() })
	changed := settings
	changed.WorkstationID++
	if _, err := claimMoldingPlan(id, serials, request, config, changed); err == nil {
		t.Fatal("changed work station was accepted")
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Go(func() {
			if _, err := claimMoldingPlan(id, serials, request, config, settings); err == nil {
				successes.Add(1)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("claimed %d times", successes.Load())
	}
}
