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
