package main

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUploadBurst(t *testing.T) {
	release := make(chan struct{})
	var admitted, limited atomic.Int32
	var wg sync.WaitGroup
	h := limitUploads(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			return
		}
		admitted.Add(1)
		<-release
	}))
	finished := make(chan bool, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", "/api/images", nil))
			if w.Code == 429 {
				limited.Add(1)
			}
			finished <- true
		}()
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for i := 0; i < 96; i++ {
		select {
		case <-finished:
		case <-timer.C:
			close(release)
			t.Fatal("burst stalled")
		}
	}
	read := httptest.NewRecorder()
	h.ServeHTTP(read, httptest.NewRequest("GET", "/api/images", nil))
	close(release)
	wg.Wait()
	if read.Code != 200 || limited.Load() != 96 || admitted.Load() != 4 {
		t.Fatalf("admitted %d limited %d", admitted.Load(), limited.Load())
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/html", nil))
	if admitted.Load() != 5 {
		t.Fatal("slot leaked")
	}
}
