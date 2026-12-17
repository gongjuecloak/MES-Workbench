package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"smom-helper-workbench/internal/smomauth"
)

func TestFAQWorkbenchGate(t *testing.T) {
	auth := &smomauth.Store{}
	host := startFAQ("http://127.0.0.1:8080", auth, &updateManager{}, log.New(io.Discard, "", 0))
	defer host.shutdown(context.Background())
	if !strings.HasPrefix(host.origin, "http://127.0.0.1:") {
		t.Fatal("FAQ needs a loopback listener")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /faq/{$}", host.launch)
	h := securityHeadersWithFAQ(protectWorkbench(mux, auth), host.origin)
	for _, path := range []string{"/", "/faq/"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if path == "/" && !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-src 'self' "+host.origin+";") {
			t.Fatal("invalid FAQ frame policy")
		}
		if path == "/faq/" && w.Code != 401 {
			t.Fatal("unauthenticated launch")
		}
	}
	res, err := http.Get(host.origin + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 401 || host.handler != nil {
		t.Fatal("FAQ opened without SMOM session")
	}
}

func TestFAQOpenRetriesAfterFailure(t *testing.T) {
	f := &faqHost{}
	logger := log.New(io.Discard, "", 0)
	calls := 0
	open := func() (http.Handler, func(), error) {
		calls++
		if calls == 1 {
			return nil, nil, io.ErrUnexpectedEOF
		}
		return http.NotFoundHandler(), func() {}, nil
	}
	if _, err := f.ensureOpen(open, logger); err == nil {
		t.Fatal("missing initial error")
	}
	for range 2 {
		if h, err := f.ensureOpen(open, logger); h == nil || err != nil {
			t.Fatal("retry failed")
		}
	}
	if calls != 2 {
		t.Fatalf("open called %d times", calls)
	}
}
