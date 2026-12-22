package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"smom-helper-workbench/internal/appconfig"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	cleanerhttp "smom-helper-workbench/internal/cleaner/httpapi"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/molding"
	"smom-helper-workbench/internal/customerlabel"
	"smom-helper-workbench/internal/fast25"
	"smom-helper-workbench/internal/flowcompare"
	"smom-helper-workbench/internal/gluecompare"
	"smom-helper-workbench/internal/ipqc"
	"smom-helper-workbench/internal/legacytransfer"
	"smom-helper-workbench/internal/matmove"
	"smom-helper-workbench/internal/mesconv"
	"smom-helper-workbench/internal/ncr"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/reporting"
	"smom-helper-workbench/internal/route"
	"smom-helper-workbench/internal/serialmove"
	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/transfer"
	"smom-helper-workbench/internal/upgrade"
	"smom-helper-workbench/internal/wipentry"
)

//go:embed web/index.html web/centers.js web/theme.css web/tokens.css web/shell.css web/localization.js web/loading.js web/operation-guides.js web/result-export.js web/queues.js web/translations.json web/translation-management.html web/translation-management.js CHANGELOG.md
var webFiles embed.FS

// staticAssets 是外壳用到的静态资源白名单，路径固定，不接受任意文件名。
var staticAssets = map[string]string{
	"centers.js":                  "web/centers.js",
	"tokens.css":                  "web/tokens.css",
	"theme.css":                   "web/theme.css",
	"shell.css":                   "web/shell.css",
	"loading.js":                  "web/loading.js",
	"localization.js":             "web/localization.js",
	"operation-guides.js":         "web/operation-guides.js",
	"queues.js":                   "web/queues.js",
	"result-export.js":            "web/result-export.js",
	"translations.json":           "web/translations.json",
	"translation-management.html": "web/translation-management.html",
	"translation-management.js":   "web/translation-management.js",
}

func main() {
	if handled, err := fixedStart(); handled {
		if err != nil {
			startupError(err)
		}
		return
	}

	if err := initWorkbenchData(); err != nil {
		startupError(err)
		return
	}
	go func() {
		if err := syncDesktopShortcut(context.Background(), false); err != nil {
			log.Printf("desktop shortcut refresh failed: %v", err)
		}
	}()
	logx.InitLogger()
	if sharedInstance != "" {
		finishBrowseLog := logx.StartBrowseLog()
		defer finishBrowseLog()
	}
	for _, warning := range appconfig.Warnings() {
		logx.LogWarn("配置项被忽略：%s", warning)
	}
	dbx.StartPoolJanitor()
	appLog := logx.StandardLogger()

	listener, pageURL, err := listenForWorkbench()
	if err != nil {
		startupError(err)
		return
	}
	if listener == nil {
		_ = openBrowser(pageURL)
		return
	}
	client := platform.NewHTTPClient()
	auth := smomauth.NewStore(client)
	auth.SetPageLogin(fast25.PageLogin{})
	legacyTransfer := legacytransfer.New(appLog, client)
	upgradeRunner := upgrade.NewServer(auth, appLog, client)
	routeRunner := route.NewServer(auth, appLog, client)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", index)
	mux.HandleFunc("GET /assets/", assets)
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": appconfig.AppName, "instance": sharedInstance})
	})
	mux.HandleFunc("GET /api/platform/changelog", changelog)
	mux.HandleFunc("POST /api/platform/desktop-shortcut", createDesktopShortcut)
	updates := &updateManager{}
	faq := startFAQ(pageURL, auth, updates, appLog)
	mux.HandleFunc("GET /faq/{$}", faq.launch)
	updates.register(mux)
	go func() {
		updates.check()
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			updates.check()
		}
	}()
	auth.Register(mux)
	mux.Handle("POST /api/server-check", auth.RequireVerified(http.HandlerFunc(creds.ServerCheck)))
	registerCenters(mux, auth)
	mux.Handle("POST /api/diagnose", auth.Require(http.HandlerFunc(upgradeRunner.Diagnose)))
	platform.Register(mux)
	legacyTransfer.RegisterPlatform(mux)
	mux.Handle("/api/task-queue", auth.Require(queueStore(auth)))
	mux.Handle("/mold-link/", http.StripPrefix("/mold-link", auth.Require(upgradeRunner.MoldHandler())))
	mux.Handle("/bom-tree/", http.StripPrefix("/bom-tree", auth.Require(upgradeRunner.BOMHandler())))
	mux.Handle("/material-trace/", http.StripPrefix("/material-trace", auth.Require(upgradeRunner.TraceHandler())))
	mux.Handle("/upgrade/", http.StripPrefix("/upgrade", auth.Require(upgradeRunner.Handler())))
	mux.Handle("/route/", http.StripPrefix("/route", auth.Require(routeRunner.Handler())))
	mux.Handle("/transfer/", http.StripPrefix("/transfer", auth.Require(transfer.Handler(auth, appLog, client))))
	mux.Handle("/legacy-transfer/", http.StripPrefix("/legacy-transfer", auth.Require(legacyTransfer.Handler())))
	mux.Handle("/report/", http.StripPrefix("/report", auth.Require(reporting.Handler(auth, appLog, client))))
	mux.Handle("/ipqc/", http.StripPrefix("/ipqc", auth.Require(ipqc.Handler(auth, appLog, client))))
	mux.Handle("/customer-label/", http.StripPrefix("/customer-label", customerlabel.Handler(auth, appLog, client)))
	mux.Handle("/serial-move/", http.StripPrefix("/serial-move", serialmove.Handler(auth, appLog, client)))
	mux.Handle("/material-move/", http.StripPrefix("/material-move", matmove.Handler(auth, appLog, client)))
	mux.Handle("/mesconv/", http.StripPrefix("/mesconv", auth.Require(mesconv.Handler(appdata.DirData))))
	mux.Handle("/ncr/", http.StripPrefix("/ncr", ncr.Handler(auth, client, appdata.RuntimeDir())))
	mux.Handle("/wip-import/", http.StripPrefix("/wip-import", auth.Require(wipentry.Handler(auth, appLog, client))))
	mux.Handle("/glue-compare/", http.StripPrefix("/glue-compare", auth.Require(gluecompare.Handler(auth))))
	mux.Handle("POST /flow-compare/api/forecast", auth.Require(http.HandlerFunc(upgradeRunner.Forecast)))
	mux.Handle("/flow-compare/", http.StripPrefix("/flow-compare", auth.Require(flowcompare.Handler(auth, appLog, client))))
	mux.Handle("/cleaner/", http.StripPrefix("/cleaner", cleanerhttp.Handler(os.Getenv("MES_DSN"), auth, client)))

	fleet := startFleet(auth, updates)
	defer close(fleet.done)
	mux.HandleFunc("GET /api/fleet", fleet.status)
	mux.HandleFunc("POST /api/fleet/notice", fleet.publish)
	mesh := &meshManager{}
	defer mesh.stop()
	meshReady := make(chan struct{})
	go func() { defer close(meshReady); mesh.autoStart() }()
	defer func() { <-meshReady }()
	mux.Handle("POST /api/easytier", auth.RequireVerified(http.HandlerFunc(mesh.control)))
	lan := &lanManager{}
	defer lan.stop()
	if err := lan.startDefault(mux, auth, faq, updates); err != nil {
		appLog.Printf("WARN LAN startup: %v", err)
	}
	mux.Handle("POST /api/lan", auth.Require(http.HandlerFunc(lan.control(mux, auth, faq, updates))))
	appLog.Printf("INFO workbench_started address=%s", listener.Addr())
	server := &http.Server{
		Handler:           operations(auth, "workbench", securityHeadersWithFAQ(protectWorkbench(updates.guard(mux), auth), faq.origin)),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(listener) }()
	if os.Getenv("SMOM_WORKBENCH_NO_BROWSER") == "" {
		_ = openBrowser(pageURL)
	}
	trayErr := runTray(pageURL)
	molding.StopStartingBatches()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdownErr := server.Shutdown(ctx)
	faq.shutdown(ctx)
	upgradeRunner.Stop()
	routeRunner.Stop()
	dbx.CloseAllConns()
	serveErr := <-serveDone
	appLog.Printf("INFO workbench_stopped")
	if trayErr != nil {
		appLog.Printf("ERROR tray_start_failed error=%v", trayErr)
	}
	if shutdownErr != nil {
		appLog.Printf("ERROR workbench_shutdown_failed error=%v", shutdownErr)
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		appLog.Printf("ERROR workbench_server_failed error=%v", serveErr)
	}
}

func protectWorkbench(next http.Handler, auth *smomauth.Store) http.Handler {
	next = workbenchLoad.wrap(next)
	protected := auth.RequireVerified(next)
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/api/session/login" || path == "/api/session" || path == "/api/session/logout" ||
			((r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				(path == "/" || path == "/api/health" || path == "/api/update" || path == "/cleaner/app.js" || path == "/cleaner/app.css" ||
					strings.HasPrefix(path, "/assets/") && !strings.HasSuffix(path, ".html"))) {
			next.ServeHTTP(w, r)
			return
		}
		protected.ServeHTTP(w, r)
	}))
}

func index(w http.ResponseWriter, _ *http.Request) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "页面加载失败", http.StatusInternalServerError)
		return
	}
	cleaner, err := cleanerhttp.WorkspaceFragment()
	if err != nil {
		http.Error(w, "条码修复模块加载失败", http.StatusInternalServerError)
		return
	}
	b = []byte(strings.Replace(string(b), "<!-- CLEANER_WORKSPACE -->", cleaner, 1))
	// 登录下拉框的服务地址由编译期白名单生成，前端不再各自硬编码一份。
	// 外壳登录框与条码模块设置页各有一份，必须全部替换。
	b = []byte(strings.ReplaceAll(string(b), "<!-- SMOM_TARGETS -->", smomTargetOptions()))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

// smomTargetOptions 生成登录框下拉选项。只有内网正式地址允许账号密码登录，
// 外网地址在选项上直接标注「仅令牌」，避免现场误填密码。
func smomTargetOptions() string {
	var sb strings.Builder
	defaultURL := appconfig.Load().SMOMBaseURL
	for _, t := range appconfig.Targets() {
		label := strings.TrimPrefix(strings.TrimPrefix(t.BaseURL, "http://"), "https://")
		label = strings.TrimSuffix(label, "/admin-api")
		if t.AllowPasswordAuth {
			label += "（内网 · 账号密码或令牌）"
		} else {
			label += "（外网 · 仅支持粘贴令牌）"
		}
		selected := ""
		if t.BaseURL == defaultURL {
			selected = " selected"
		}
		allow := "0"
		if t.AllowPasswordAuth {
			allow = "1"
		}
		sb.WriteString(`<option value="` + html.EscapeString(t.BaseURL) + `" data-allow-password="` + allow + `"` + selected + `>` + html.EscapeString(label) + `</option>`)
	}
	return sb.String()
}

func assets(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/assets/")
	path, ok := staticAssets[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	b, err := webFiles.ReadFile(path)
	if err != nil {
		http.Error(w, "样式加载失败", http.StatusInternalServerError)
		return
	}
	switch {
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case strings.HasSuffix(name, ".json"):
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	case strings.HasSuffix(name, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b)
}

func changelog(w http.ResponseWriter, _ *http.Request) {
	b, err := webFiles.ReadFile("CHANGELOG.md")
	if err != nil {
		http.Error(w, "更新记录加载失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(b)
}

func listenForWorkbench() (net.Listener, string, error) {
	if sharedInstance != "" {
		// Keep Windows user profiles on separate loopback ports even on a terminal server.
		var seed uint32
		for _, c := range sharedInstance {
			seed = seed*31 + uint32(c)
		}
		for i := 0; i < 16; i++ {
			addr := fmt.Sprintf("127.0.0.1:%d", 20000+(int(seed%24000)+i)%24000)
			if listener, url, err := listenAt(addr, sharedInstance); err == nil {
				return listener, url, nil
			}
		}
		return nil, "", errors.New("无法分配本地工作台端口")
	}
	return listenAt(appconfig.ListenAddr(), "")
}
func listenAt(addr, instance string) (net.Listener, string, error) {
	pageURL := "http://" + addr
	client := &http.Client{Timeout: 700 * time.Millisecond}
	if response, err := client.Get(pageURL + "/api/health"); err == nil {
		defer response.Body.Close()
		var result struct {
			App      string `json:"app"`
			Instance string `json:"instance"`
		}
		if response.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(response.Body, 1024)).Decode(&result) == nil && result.App == appconfig.AppName && result.Instance == instance {
			return nil, pageURL, nil
		}
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, "", fmt.Errorf("端口 %s 已被其他程序占用", addr)
	}
	return listener, pageURL, nil
}

func securityHeaders(next http.Handler) http.Handler {
	return securityHeadersWithFAQ(next, "")
}

func securityHeadersWithFAQ(next http.Handler, origin string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		frames := "'self'"
		if r.URL.Path == "/" && origin != "" {
			frames += " " + origin
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; frame-src "+frames+"; frame-ancestors 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func operations(auth *smomauth.Store, source string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg, _ := auth.Config(r)
		user := cfg.Account
		label := source + "/local"
		if smomauth.IsLAN(r) {
			label = source + "/LAN"
		}
		if r.URL.Path == "/api/session/login" {
			user = ""
			r = smomauth.ObserveLogin(r, func(name string) { user = name })
		}
		logx.Operation(w, r, h, label, func() string { return user })
	})
}
