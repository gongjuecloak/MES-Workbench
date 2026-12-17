package smomclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"smom-helper-workbench/internal/smomauth"
)

func TestRequestSetsHeadersAndUnwrapsEnvelope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("tenant-id"); got != "11" {
			t.Errorf("tenant-id = %q", got)
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"id":7}}`))
	}))
	defer server.Close()
	cfg := smomauth.Config{BaseURL: server.URL, TenantID: "11", Token: "test-token"}
	data, err := Get(context.Background(), server.Client(), cfg, "/probe")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"id":7}` {
		t.Fatalf("data = %s", data)
	}
}

func TestGetRetriesGatewayErrors(t *testing.T) {
	old := RetryDelays
	RetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { RetryDelays = old }()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":true}`))
	}))
	defer server.Close()
	cfg := smomauth.Config{BaseURL: server.URL, TenantID: "1", Token: "t"}
	if _, err := Get(context.Background(), server.Client(), cfg, "/probe"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestPostNeverRetries(t *testing.T) {
	old := RetryDelays
	RetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { RetryDelays = old }()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusGatewayTimeout)
	}))
	defer server.Close()
	cfg := smomauth.Config{BaseURL: server.URL, TenantID: "1", Token: "t"}
	if _, err := Post(context.Background(), server.Client(), cfg, "/write", map[string]any{"id": 1}); err == nil {
		t.Fatal("expected error")
	}
	if calls.Load() != 1 {
		t.Fatalf("POST was replayed %d times", calls.Load())
	}
}

func TestSafeErrorMasksToken(t *testing.T) {
	got := SafeError(errors.New("upstream echoed secret-token"), "secret-token")
	if got != "upstream echoed [令牌已隐藏]" {
		t.Fatalf("SafeError = %q", got)
	}
}
