package logx

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"strings"
	"testing"
)

func TestAllAccounts(t *testing.T) {
	old, logs := appdata.DirData, appdata.DirLogs
	defer func() { appdata.DirData = old; appdata.DirLogs = logs }()
	appdata.DirData = t.TempDir()
	for _, name := range []string{"alice", "bob"} {
		appdata.DirLogs = name
		r := httptest.NewRequest("POST", "/api/apply?token=secret", strings.NewReader("secret"))
		Operation(httptest.NewRecorder(), r, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(409) }), "FAQ/LAN", func() string { return name })
	}
	for _, q := range []string{"", "bob"} {
		w := httptest.NewRecorder()
		operationHistory(w, httptest.NewRequest("GET", "/api/platform/log?q="+q, nil), filepath.Join(appdata.DirData, "local", "x.log"))
		s := w.Body.String()
		if !strings.Contains(s, "操作人") || !strings.Contains(s, "bob") || strings.Contains(s, "alice") != (q == "") || strings.Contains(s, "secret") || !strings.Contains(s, "409") {
			t.Fatal(s)
		}
	}
}
