package legacytransfer

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFullSequenceAndChainBoundaries(t *testing.T) {
	if got := len(fullSequence()); got != 13 {
		t.Fatalf("fullSequence length = %d, want 13", got)
	}
	chain, err := buildChain("F001", "F007", "T", "R")
	if err != nil || len(chain) != 12 {
		t.Fatalf("full chain = %d, %v", len(chain), err)
	}
	same, err := buildChain("F003", "F003", "R", "T")
	if err != nil || len(same) != 2 || same[0].TypeClass != "R" || same[1].TypeClass != "T" {
		t.Fatalf("same-station chain = %#v, %v", same, err)
	}
	if _, err := buildChain("F007", "F007", "T", "T"); err == nil {
		t.Fatal("F007 transfer should be rejected")
	}
}

func TestBuildPlanDeduplicatesBarcodes(t *testing.T) {
	result, err := buildPlan(planRequest{Mode: "chain", Barcodes: []string{"SN1", "SN1", "SN2"}, Start: "F001", StartDir: "T", End: "F002", EndDir: "R"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Jobs) != 2 || result.DuplicateCount != 1 || result.TotalSteps != 4 {
		t.Fatalf("unexpected plan: %#v", result)
	}
}

func TestExecutionStopsFailedBarcodeAndContinuesBatch(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request transferRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		calls[request.SNCode]++
		mu.Unlock()
		rows := 1
		if request.SNCode == "FAIL" {
			rows = 0
		}
		_ = json.NewEncoder(w).Encode(transferResponse{SNCode: request.SNCode, OutProcessID: request.OutProcessID, InProcessID: request.InProcessID, TypeClass: request.TypeClass, TmpSNAffectedRows: rows, TmpPCAffectedRows: rows})
	}))
	defer legacy.Close()

	s := &Server{client: legacy.Client(), log: log.New(io.Discard, "", 0), plans: make(map[string]plan), config: Config{BaseURL: legacy.URL, APIPath: "/", TimeoutSeconds: 2}}
	result, err := buildPlan(planRequest{Mode: "chain", Barcodes: []string{"FAIL", "OK"}, Start: "F001", StartDir: "T", End: "F002", EndDir: "R"})
	if err != nil {
		t.Fatal(err)
	}
	result.ID, result.ExpiresAt = "plan-1", time.Now().Add(time.Minute)
	s.plans[result.ID] = result

	recorder := httptest.NewRecorder()
	s.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/execute", strings.NewReader(`{"planId":"plan-1"}`)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("execute status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	mu.Lock()
	failCalls, okCalls := calls["FAIL"], calls["OK"]
	mu.Unlock()
	if failCalls != 1 || okCalls != 2 {
		t.Fatalf("calls = %#v, want FAIL=1 OK=2", calls)
	}
	if !strings.Contains(recorder.Body.String(), `"type":"done"`) || !strings.Contains(recorder.Body.String(), `"failed":1`) || !strings.Contains(recorder.Body.String(), `"succeeded":1`) {
		t.Fatalf("unexpected stream: %s", recorder.Body.String())
	}
}

func TestCallRejectsMismatchedResponse(t *testing.T) {
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(transferResponse{SNCode: "OTHER", OutProcessID: "F001", InProcessID: "F002", TypeClass: "T", TmpSNAffectedRows: 1})
	}))
	defer legacy.Close()
	s := &Server{client: legacy.Client()}
	_, _, err := s.call(t.Context(), Config{BaseURL: legacy.URL, APIPath: "/", TimeoutSeconds: 2}, "SN1", operation{OutProcessID: "F001", InProcessID: "F002", TypeClass: "T"})
	if err == nil || !strings.Contains(err.Error(), "不匹配") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestConfigAllowsOnlyPrivateService(t *testing.T) {
	if err := validateConfig(defaultConfig()); err != nil {
		t.Fatal(err)
	}
	if err := validateConfig(Config{BaseURL: "https://example.com", APIPath: "/api", TimeoutSeconds: 10}); err == nil {
		t.Fatal("public service URL should be rejected")
	}
}

func TestPageContainsPlanExecuteAndStop(t *testing.T) {
	body, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"旧系统自助拨交", `id="makePlan"`, `id="execute"`, `id="stop"`, "response.body.getReader"} {
		if !strings.Contains(string(body), marker) {
			t.Fatalf("page missing %q", marker)
		}
	}
}

func TestSingleAllDestinations(t *testing.T) {
	for _, in := range processOrder {
		for _, kind := range []string{"T", "R"} {
			op, err := buildSingleOp("F005", in, kind)
			if err != nil || op.Step != 1 || op.OutProcessID != "F005" || op.InProcessID != in || op.TypeClass != kind {
				t.Fatal(in, kind, op, err)
			}
		}
	}
	if _, err := buildSingleOp("F005", "F008", "R"); err == nil {
		t.Fatal("invalid destination")
	}
}
