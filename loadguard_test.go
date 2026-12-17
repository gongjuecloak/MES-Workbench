package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestMixedAssistantBurst(t *testing.T) {
	g := loadGuard{newRequestPool(2), newRequestPool(2), newRequestPool(1), newRequestPool(1), false}
	entered := make(chan bool, 100)
	unblock := make(chan bool)
	var writes atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path != "/report/api/stop" {
			writes.Add(1)
			entered <- true
			<-unblock
		}
		w.WriteHeader(204)
	})
	local, lan := g.wrap(handler), g.wrap(handler)
	request := func(h http.Handler, method, url string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, url, nil))
		return w.Code
	}
	done := make(chan int, 100)
	paths := []string{"/ipqc/api/apply", "/report/api/apply", "/transfer/api/execute", "/upgrade/api/apply", "/mold-link/api/apply"}
	for i := 0; i < 100; i++ {
		h := []http.Handler{local, lan}[i%2]
		url := paths[i%len(paths)]
		go func() { done <- request(h, "POST", url) }()
	}
	timeout := time.After(5 * time.Second)
	for i := 0; i < 94; i++ {
		select {
		case code := <-done:
			if code != 429 {
				t.Errorf("unexpected %d", code)
			}
		case <-timeout:
			close(unblock)
			t.Fatal("burst stalled")
		}
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-timeout:
			close(unblock)
			t.Fatal("worker unavailable")
		}
	}
	if request(local, "GET", "/ipqc/api/query") != 204 || request(lan, "POST", "/report/api/stop") != 204 || request(local, "GET", "/transfer/api/progress") != 204 {
		t.Error("control blocked")
	}
	close(unblock)
	for i := 0; i < 6; i++ {
		select {
		case code := <-done:
			if code != 204 {
				t.Errorf("waiting request %d", code)
			}
		case <-timeout:
			t.Fatal("slot leak")
		}
	}
	if writes.Load() != 6 {
		t.Fatal("unexpected submissions", writes.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	local.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/report/api/apply", nil).WithContext(ctx))
	if writes.Load() != 6 {
		t.Fatal("cancelled request submitted")
	}
}
