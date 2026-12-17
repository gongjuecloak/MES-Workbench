package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"momfaq"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/smomauth"
)

// The Vue app owns root paths such as /api/state, /assets and /login.
// Keep it on its own loopback origin, inside the workbench process.
type faqHost struct {
	business   http.Handler
	origin     string
	server     *http.Server
	openMu     sync.Mutex
	handler    http.Handler
	release    func()
	stopEvents context.CancelFunc
}

func startFAQ(parent string, auth *smomauth.Store, updates *updateManager, logger *log.Logger) *faqHost {
	f := &faqHost{}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		logger.Printf("ERROR faq_listener_failed error=%q", err)
		return f
	}
	host := listener.Addr().String()
	events, stopEvents := context.WithCancel(context.Background())
	f.stopEvents = stopEvents
	f.origin = "http://" + host
	f.business = operations(auth, "FAQ", limitUploads(auth.RequireVerified(faqLoad.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, err := f.ensureOpen(func() (http.Handler, func(), error) {
			return momfaq.Open(filepath.Join(appdata.DirData, "faq"), filepath.Join(appdata.DirLogs, "faq"), appdata.ConfigPath("faq-admins.json"))
		}, logger)
		if err != nil {
			http.Error(w, "知识库启动失败。请检查工作台数据目录的连接和读写权限，刷新页面可重试。详情见工作台日志。", 503)
			return
		}
		config, ok := auth.Config(r)
		if !ok {
			http.Error(w, "请先登录 SMOM", 401)
			return
		}
		handler.ServeHTTP(w, momfaq.BindAccount(r, config.Account, config.TenantID))
	})))))
	verified := f.business
	guarded := updates.guard(verified)
	gate := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "Invalid host", 403)
			return
		}
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self' "+parent)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/api/events" {
			ctx, cancel := context.WithCancel(r.Context())
			stop := context.AfterFunc(events, cancel)
			defer stop()
			defer cancel()
			r = r.WithContext(ctx)
		}
		// SSE connections can outlive an update check. Only writes need the update lock.
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			verified.ServeHTTP(w, r)
			return
		}
		guarded.ServeHTTP(w, r)
	})
	f.server = &http.Server{Handler: http.NewCrossOriginProtection().Handler(gate), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second}
	go func() {
		if err := f.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Printf("ERROR faq_server_failed error=%q", err)
		}
	}()
	return f
}

func (f *faqHost) ensureOpen(open func() (http.Handler, func(), error), logger *log.Logger) (http.Handler, error) {
	f.openMu.Lock()
	defer f.openMu.Unlock()
	if f.handler != nil {
		return f.handler, nil
	}
	handler, release, err := open()
	if err != nil {
		logger.Printf("ERROR faq_open_failed error=%q", err)
		return nil, err
	}
	f.handler, f.release = handler, release
	logger.Print("INFO faq_started")
	return handler, nil
}

func (f *faqHost) launch(w http.ResponseWriter, r *http.Request) {
	if f.origin == "" {
		http.Error(w, "知识库服务不可用，请查看工作台日志。", 503)
		return
	}
	http.Redirect(w, r, f.origin+"/", http.StatusTemporaryRedirect)
}

func (f *faqHost) shutdown(ctx context.Context) {
	if f.server == nil {
		return
	}
	f.stopEvents()
	if err := f.server.Shutdown(ctx); err != nil {
		_ = f.server.Close()
		return
	}
	if f.release != nil {
		f.release()
	}
}

// Bound multipart memory across both local and LAN FAQ clients.
// Reject before invoking the handler so no partial update is applied.
func limitUploads(next http.Handler) http.Handler {
	slots := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && (r.URL.Path == "/api/images" || r.URL.Path == "/api/html" || strings.HasPrefix(r.URL.Path, "/api/html/versions/")) {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-r.Context().Done():
				return
			default:
				w.Header().Set("Retry-After", "3")
				writeJSON(w, 429, map[string]string{"error": "上传繁忙，请稍后重试"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
