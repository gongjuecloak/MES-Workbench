package mesconv

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
)

func TestBrowser(t *testing.T) {
	if os.Getenv("MESCONV_UI_TEST") != "1" {
		t.Skip("requires Playwright and Edge")
	}
	old, logs, out := exeDirOverride, workbenchLogs, workbenchOutput
	defer func() { exeDirOverride, workbenchLogs, workbenchOutput = old, logs, out }()
	mux := http.NewServeMux()
	mux.Handle("/mesconv/", http.StripPrefix("/mesconv", Handler(t.TempDir())))
	mux.HandleFunc("GET /assets/tokens.css", func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Content-Type", "text/css") })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cmd := exec.Command("node", "browser.cjs", srv.URL)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, output)
	} else {
		t.Log(string(output))
	}
}
