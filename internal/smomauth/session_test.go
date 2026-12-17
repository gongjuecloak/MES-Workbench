package smomauth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLoginCreatesSharedHttpOnlySessionWithoutReturningToken(t *testing.T) {
	sessionFile := filepath.Join(t.TempDir(), "session.dat")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/system/auth/get-permission-info" || r.Header.Get("Authorization") != "Bearer secret-token" {
			t.Errorf("unexpected authentication request: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"id":12,"username":"operator01"}}}`))
	}))
	defer upstream.Close()
	targets[upstream.URL] = true
	defer delete(targets, upstream.URL)
	store := newStore(upstream.Client(), sessionFile)
	body := `{"baseUrl":"` + upstream.URL + `","tenantId":"11","token":"secret-token"}`
	recorder := httptest.NewRecorder()
	store.login(recorder, httptest.NewRequest(http.MethodPost, "/api/session/login", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || strings.Contains(recorder.Body.String(), "secret-token") {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].MaxAge <= 0 {
		t.Fatalf("expected one HttpOnly session cookie, got %#v", cookies)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	request.AddCookie(cookies[0])
	if config, ok := store.Config(request); !ok || config.Token != "secret-token" || config.TenantID != "11" {
		t.Fatalf("shared session was not available: %#v, %v", config, ok)
	}
	restarted := newStore(http.DefaultClient, sessionFile)
	if config, ok := restarted.Config(request); !ok || config.Token != "secret-token" || config.Account != "operator01" {
		t.Fatalf("encrypted session was not restored after restart: %#v, %v", config, ok)
	}
}

func TestRequireRejectsMissingSession(t *testing.T) {
	store := newStore(http.DefaultClient, filepath.Join(t.TempDir(), "session.dat"))
	handler := store.Require(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/upgrade/", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d", recorder.Code)
	}
}

func TestRequireVerifiedChecksPastedSessionBeforeLocalChanges(t *testing.T) {
	var checks atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checks.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/system/auth/get-permission-info" || r.Header.Get("Authorization") != "Bearer accepted" {
			_, _ = w.Write([]byte(`{"code":401,"data":null}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"id":1}}}`))
	}))
	defer upstream.Close()
	store := newStore(upstream.Client(), filepath.Join(t.TempDir(), "session.dat"))
	store.sessions["bad"] = Config{BaseURL: upstream.URL, TenantID: "11", Token: "unverified"}
	store.sessions["good"] = Config{BaseURL: upstream.URL, TenantID: "11", Token: "accepted"}
	handler := store.RequireVerified(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, test := range []struct {
		id   string
		want int
	}{{"bad", http.StatusUnauthorized}, {"good", http.StatusNoContent}, {"good", http.StatusNoContent}} {
		req := httptest.NewRequest(http.MethodPost, "/local/action", nil)
		req.AddCookie(&http.Cookie{Name: cookieName, Value: test.id})
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, req)
		if result.Code != test.want {
			t.Fatalf("session %q got %d want %d", test.id, result.Code, test.want)
		}
	}
	if got := checks.Load(); got != 2 {
		t.Fatalf("SMOM validation called %d times", got)
	}
}

func TestPasswordLoginCallsUpstreamOnce(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.Header.Get("tenant-id") != "11" || body["tenantName"] != "test" || body["rememberMe"] != true {
			t.Fatalf("unexpected login request: tenant=%q body=%#v", r.Header.Get("tenant-id"), body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"accessToken": "shared-token"}})
	}))
	defer upstream.Close()
	targets[upstream.URL] = true
	defer delete(targets, upstream.URL)

	store := newStore(upstream.Client(), filepath.Join(t.TempDir(), "session.dat"))
	body := `{"baseUrl":"` + upstream.URL + `","tenantId":"11","username":"user01","password":"pass01"}`
	recorder := httptest.NewRecorder()
	store.login(recorder, httptest.NewRequest(http.MethodPost, "/api/session/login", bytes.NewBufferString(body)))
	if recorder.Code != http.StatusOK || calls.Load() != 1 || strings.Contains(recorder.Body.String(), "shared-token") {
		t.Fatalf("status=%d calls=%d body=%s", recorder.Code, calls.Load(), recorder.Body.String())
	}
}

func TestVerifiedIdentityReplacesCachedAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer missing" {
			_, _ = w.Write([]byte(`{"code":0,"data":{"user":{}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"username":"operator01","id":9}}}`))
	}))
	defer server.Close()
	store := newStore(server.Client(), filepath.Join(t.TempDir(), "session.dat"))
	handler := store.RequireVerified(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg, ok := store.Config(r)
		if !ok || cfg.Account != "operator01" {
			t.Errorf("wrong verified identity %q", cfg.Account)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	for token, want := range map[string]int{"valid": 204, "missing": 401} {
		store.sessions[token] = Config{BaseURL: server.URL, TenantID: "1", Account: "zengxin", Token: token}
		req := httptest.NewRequest("GET", "/api/me", nil)
		req.AddCookie(&http.Cookie{Name: cookieName, Value: token})
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Errorf("%s: got %d want %d", token, res.Code, want)
		}
	}
}
