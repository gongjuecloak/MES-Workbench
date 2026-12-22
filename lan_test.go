package main

import (
	"net/http"
	"net/http/httptest"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"testing"
)

func TestLANAccess(t *testing.T) {
	if !lanAllowed("/ipqc/") || lanAllowed("/api/platform/connection") || lanAllowed("/api/update/install") {
		t.Fatal("wrong scope")
	}
	l := &lanManager{}
	r := httptest.NewRequest("POST", "http://localhost/api/lan", strings.NewReader("{}"))
	w := httptest.NewRecorder()
	l.control(http.NewServeMux(), smomauth.NewStore(http.DefaultClient), &faqHost{}, &updateManager{})(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestLANConnectionBoundary(t *testing.T) {
	if !lanAllowed("/api/server-check") {
		t.Fatal("missing fixed probe")
	}
	for _, path := range []string{"/api/platform/connection", "/api/platform/connection/test", "/api/platform/connection/unlock", "/api/platform/connection/keygen", "/api/platform/connection/save", "/api/platform/connection/probe", "/api/platform/connection/reset", "/api/lan"} {
		if lanAllowed(path) {
			t.Errorf("unexpected LAN management route %s", path)
		}
	}
}
