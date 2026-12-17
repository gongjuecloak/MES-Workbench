package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/smomauth"
)

type queueTestAccount struct{ account string }

func (a *queueTestAccount) Config(*http.Request) (smomauth.Config, bool) {
	return smomauth.Config{BaseURL: "https://example.invalid", TenantID: "11", Account: a.account}, true
}
func TestQueueIsolationAndStaleWrite(t *testing.T) {
	old := appdata.DirData
	appdata.DirData = t.TempDir()
	defer func() { appdata.DirData = old }()
	auth := &queueTestAccount{"alice"}
	h := queueStore(auth)
	send := func(method, module, owner, tag string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/api/task-queue?module="+module, strings.NewReader(`{"jobs":[{"items":["A"]}]}`))
		r.Header.Set("X-Queue-Owner", owner)
		r.Header.Set("If-Match", tag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return w
	}
	w := send("GET", "report", "", "", 200)
	var data struct{ Owner string }
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	tag := w.Header().Get("ETag")
	send("POST", "report", data.Owner, tag, 204)
	send("POST", "report", data.Owner, tag, 409)
	send("GET", "../invalid", "", "", 400)
	if !strings.Contains(send("GET", "transfer", "", "", 200).Body.String(), `"state":null`) {
		t.Fatal("module isolation")
	}
	if !strings.Contains(send("GET", "report", "", "", 200).Body.String(), `"items":["A"]`) {
		t.Fatal("missing queue")
	}
	auth.account = "bob"
	send("POST", "report", data.Owner, tag, 409)
	if !strings.Contains(send("GET", "report", "", "", 200).Body.String(), `"state":null`) {
		t.Fatal("owner isolation")
	}
}
