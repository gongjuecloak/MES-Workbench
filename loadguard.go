package main

import (
	"net/http"
	"path"
	"strings"
	"time"
)

// Both listeners use the same pools. A waiting request has not entered
// the business handler, so a busy response never replays a submission.
type requestPool struct {
	active, waiting chan struct{}
}

func newRequestPool(n int) requestPool {
	return requestPool{make(chan struct{}, n), make(chan struct{}, 2*n)}
}
func (p requestPool) acquire(r *http.Request) bool {
	if r.Context().Err() != nil {
		return false
	}
	select {
	case p.active <- struct{}{}:
		return true
	default:
	}
	select {
	case p.waiting <- struct{}{}:
		defer func() { <-p.waiting }()
	default:
		return false
	}
	timer := time.NewTimer(1500 * time.Millisecond)
	defer timer.Stop()
	select {
	case p.active <- struct{}{}:
		return true
	case <-timer.C:
		return false
	case <-r.Context().Done():
		return false
	}
}

type loadGuard struct {
	reads, writes, control, session requestPool
	faq                             bool
}

var workbenchLoad = loadGuard{newRequestPool(32), newRequestPool(16), newRequestPool(16), newRequestPool(8), false}
var faqLoad = loadGuard{newRequestPool(16), newRequestPool(6), newRequestPool(8), newRequestPool(4), true}

func (g loadGuard) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		url := r.URL.Path
		if !strings.Contains(url, "/api/") || (g.faq && (strings.Contains(url, "/events") || r.Header.Get("Accept") == "text/event-stream")) {
			next.ServeHTTP(w, r)
			return
		}
		p := g.writes
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			p = g.reads
		}
		switch path.Base(url) {
		case "stop", "cancel", "pause", "logout", "health", "status", "progress", "resume":
			p = g.control
		case "login":
			p = g.session
		case "preview", "query", "search", "lookup", "plan", "check", "detect", "trace", "list":
			p = g.reads
		}
		if !p.acquire(r) {
			if r.Context().Err() == nil {
				w.Header().Set("Retry-After", "2")
				w.Header().Set("Cache-Control", "no-store")
				writeJSON(w, 429, map[string]any{"error": "服务繁忙，本次请求尚未执行，请稍后重试", "started": false})
			}
			return
		}
		defer func() { <-p.active }()
		if r.Context().Err() == nil {
			next.ServeHTTP(w, r)
		}
	})
}
