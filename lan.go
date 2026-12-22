package main

import (
	"encoding/json"
	"fmt"

	"net"
	"net/http"
	"path"
	"slices"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"sync"
	"time"
)

type lanManager struct {
	mu              sync.Mutex
	servers         []*http.Server
	auth            *smomauth.Store
	address, faqURL string
}

func (l *lanManager) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closeAll()
}
func (l *lanManager) closeAll() {
	for _, s := range l.servers {
		_ = s.Close()
	}
	if l.auth != nil {
		l.auth.ClearLAN()
	}
	l.servers = nil
	l.address = ""
	l.faqURL = ""

}
func lanIPs() []string {
	var ips []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ip, _, e := net.ParseCIDR(a.String())
		if e == nil && ip.To4() != nil && ip.IsPrivate() {
			ips = append(ips, ip.String())
		}
	}
	return ips
}
func (l *lanManager) control(mux http.Handler, auth *smomauth.Store, faq *faqHost, updates *updateManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if !net.ParseIP(host).IsLoopback() || smomauth.IsLAN(r) {
			http.Error(w, "仅主机可操作", 403)
			return
		}
		var req struct{ Action, IP string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil {
			http.Error(w, "invalid", 400)
			return
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		ips := lanIPs()
		switch req.Action {
		case "stop":
			l.closeAll()
		case "start":
			if !slices.Contains(ips, req.IP) || faq.business == nil {
				writeJSON(w, 400, map[string]string{"error": "请检查内网地址与 FAQ 服务"})
				return
			}
			if l.address == "" {
				if err := l.start(req.IP, mux, auth, faq, updates); err != nil {
					writeJSON(w, 500, map[string]string{"error": err.Error()})
					return
				}
			}
		case "status":
		default:
			http.Error(w, "invalid", 400)
			return
		}
		writeJSON(w, 200, map[string]any{"ips": ips, "url": l.address, "faq": l.faqURL})
	}
}
func lanAllowed(p string) bool {
	if strings.Contains(p, "\\") || path.Clean(p) != strings.TrimSuffix(p, "/") && p != "/" {
		return false
	}
	switch p {
	case "/api/server-check", "/api/diagnose", "/api/fleet", "/", "/api/session", "/api/session/login", "/api/session/logout", "/api/task-queue", "/api/update", "/api/platform/version", "/api/platform/changelog", "/cleaner/app.css", "/cleaner/app.js", "/faq/":
		return true
	}
	for _, prefix := range []string{"/assets/", "/ipqc/", "/report/", "/transfer/", "/ncr/", "/flow-compare/", "/customer-label/", "/serial-move/", "/material-move/", "/material-trace/", "/mold-link/", "/wip-import/", "/upgrade/", "/route/", "/legacy-transfer/"} {
		if strings.HasPrefix(p, prefix) {
			return !strings.HasPrefix(p, "/route/change") && !strings.Contains(p, "/resume") && !strings.Contains(p, "/change-")
		}
	}
	return false
}
func (l *lanManager) start(ip string, mux http.Handler, auth *smomauth.Store, faq *faqHost, updates *updateManager) error {
	mainHost := net.JoinHostPort(ip, "18880")
	faqHost := net.JoinHostPort(ip, "18881")
	a, e := net.Listen("tcp4", mainHost)
	if e != nil {
		return e
	}
	b, e := net.Listen("tcp4", faqHost)
	if e != nil {
		a.Close()
		return e
	}
	mainURL, faqURL := "http://"+mainHost, "http://"+faqHost
	l.auth = auth
	l.address = mainURL
	l.faqURL = faqURL

	work := operations(auth, "workbench", securityHeadersWithFAQ(protectWorkbench(updates.guard(mux), auth), faqURL))
	knowledge := http.NewCrossOriginProtection().Handler(updates.guard(faq.business))
	for _, ln := range []net.Listener{a, b} {
		host := ln.Addr().String()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			peer, _, _ := net.SplitHostPort(r.RemoteAddr)
			if r.Host != host || !net.ParseIP(peer).IsPrivate() {
				http.Error(w, "仅供内网访问", 403)
				return
			}
			r = smomauth.LANRequest(r)
			if host == faqHost {
				w.Header().Set("Content-Security-Policy", "frame-ancestors 'self' "+mainURL)
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				knowledge.ServeHTTP(w, r)
				return
			}
			if !lanAllowed(r.URL.Path) || r.URL.RawPath != "" && strings.Contains(strings.ToLower(r.URL.RawPath), "%2f") {
				http.Error(w, "仅主机可操作", 403)
				return
			}
			if r.URL.Path == "/faq/" {
				http.Redirect(w, r, faqURL+"/", 307)
				return
			}
			work.ServeHTTP(w, r)
		})
		s := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second}
		l.servers = append(l.servers, s)
		go s.Serve(ln)
	}
	return nil
}

func (l *lanManager) startDefault(mux http.Handler, auth *smomauth.Store, faq *faqHost, updates *updateManager) error {
	ips := lanIPs()
	if len(ips) == 0 || faq == nil || faq.business == nil {
		return fmt.Errorf("没有可用的内网地址或 FAQ 服务")
	}
	ip := ips[0]
	if c, e := net.Dial("udp4", "192.0.2.1:9"); e == nil {
		preferred := c.LocalAddr().(*net.UDPAddr).IP.String()
		c.Close()
		if slices.Contains(ips, preferred) {
			ip = preferred
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.address != "" {
		return nil
	}
	return l.start(ip, mux, auth, faq, updates)
}
