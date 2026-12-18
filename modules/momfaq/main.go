// momfaq —— 制造业 MOM 多语言 FAQ 工作台。
//
// 架构是「SQLite + Markdown 混合存储」：
//
//	content/  ——  正文的唯一事实来源：每条问答每种语言一个 .md，
//	              frontmatter 只留 id / lang / q / 图片引用，正文写在文件里。
//	SQLite    ——  结构化数据的唯一事实来源：知识 ID / 标题 / 分类 / 标签 / 关联 /
//	              多语言状态 / 历史版本元数据 / 讨论 / 审计 / 用户 / FTS5。
//	history/  ——  正文历史快照（不可变），revisions 表登记版本元数据。
//	dist/     ——  交付件：按语种合成的 MD + config JSON，给客户或归档用。
//
// 文件与数据库只能由 internal/service 的内容保存服务统一编排；
// 业务代码不允许出现 SQL，也不允许直接改写正文文件。
//
// 旧版是 3700 行单文件 HTML，状态在浏览器 IndexedDB 里；这里换成单二进制 + 文件系统。
package momfaq

import (
	"context"

	"crypto/subtle"

	"io/fs"
	"momfaq/internal/content"
	"momfaq/internal/logx"
	"momfaq/internal/model"
	"momfaq/internal/service"
	"momfaq/internal/store"
	"momfaq/web"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var version = "6.0.0"
var log = logx.Logger

// Open creates a private FAQ workspace. The host owns the HTTP listener and authentication.
func Open(baseDir, logDir, adminPath string) (http.Handler, func(), error) {
	admins, err := loadAdmins(adminPath)
	if err != nil {
		return nil, nil, err
	}
	for _, sub := range []string{"images", "html", "dist"} {
		if err := os.MkdirAll(filepath.Join(baseDir, sub), 0755); err != nil {
			return nil, nil, err
		}
	}
	writer, err := logx.Setup(logDir, 20<<20, false)
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(filepath.Join(baseDir, "momfaq.db"))
	if err != nil {
		writer.Close()
		return nil, nil, err
	}
	release := func() { st.Close(); writer.Close() }
	cs, err := content.New(filepath.Join(baseDir, "content"))
	if err != nil {
		release()
		return nil, nil, err
	}
	app := &App{
		admins: admins, st: st, cs: cs, dataDir: baseDir,
		imgDir:     filepath.Join(baseDir, "images"),
		htmlDir:    filepath.Join(baseDir, "html"),
		distDir:    filepath.Join(baseDir, "dist"),
		historyDir: filepath.Join(baseDir, "history"), historyKeep: 50,
		version: version, bootTime: time.Now(),
		logPath: writer.Path(), logger: writer,
		notifyCh: make(chan struct{}, 1), notifyCfg: loadNotify(baseDir),
	}
	app.svc = service.New(service.Deps{
		Store: st, Content: cs, DataDir: baseDir, HistoryDir: app.historyDir,
		HistoryKeep: app.historyKeep, Version: version,
		AfterSave: func(s *model.State) {
			if err := app.writeDist(s); err != nil {
				log.Printf("[save] dist failed: %v", err)
			}
		},
		Notify: app.notifyChange,
	})
	globalAudit = newAudit(st, logDir)

	if err := app.bootstrap(); err != nil {
		release()
		return nil, nil, err
	}
	globalAudit.ImportLegacy()
	if err := app.svc.Recover(); err != nil {
		release()
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { app.svc.BackfillRevisions() })
	wg.Go(app.ensureActivitySeed)
	wg.Go(func() { watchContent(ctx, app) })
	wg.Go(func() { autoBackupLoop(ctx, app, 24*time.Hour, 10, "") })
	return logRequests(app.authMiddleware(newMux(app))), func() { cancel(); wg.Wait(); release() }, nil
}

// bootstrap 首次启动时的顺序：
//  1. SQLite 已有结构化数据 → 直接使用（Markdown 正文是配套的正文层）；
//  2. 库为空、content/ 里有正文 → 按正文重建一次结构化骨架（迁移旧版本）；
//  3. 都没有 → 初始化空知识库。
func (a *App) bootstrap() error {
	meta, err := a.st.LoadMeta()
	if err != nil {
		return err
	}
	if len(meta.Items) > 0 || len(meta.Languages) > 0 {
		log.Printf("[momfaq] sqlite is metadata source: %d item(s)", len(meta.Items))
		if _, err := a.svc.RestoreBodiesFromLegacy(); err != nil {
			log.Printf("[recover] legacy body export failed: %v", err)
		}
		a.svc.FinalizeLegacyBodies()
		if _, err := a.svc.RegisterBaselineHashes(); err != nil {
			log.Printf("[momfaq] baseline hash registration failed: %v", err)
		}
		return nil
	}
	if a.cs.HasFiles() {
		if err := a.svc.ReindexFromFiles(); err != nil {
			return err
		}
		log.Printf("[momfaq] 已按内容目录完成首次结构化登记")
		return nil
	}
	st := model.DefaultState()
	if _, err := a.svc.Save(st, service.SaveOptions{
		Actor: "系统", Role: "system", Kind: "seed", Summary: "初始化空知识库",
	}); err != nil {
		return err
	}
	log.Printf("[momfaq] seeded %d item(s) -> content/", len(st.Items))
	return nil
}

// watchContent 每 2 秒比对一次内容目录：外部改了 MD，就重建索引并让前端刷新。
func watchContent(ctx context.Context, a *App) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		changed, err := a.cs.Scan()
		if err != nil || !changed {
			continue
		}
		res, err := a.svc.SyncFromDisk()
		if err != nil {
			log.Printf("[momfaq] sync after external change failed: %v", err)
			continue
		}
		log.Printf("[watch] external change absorbed files=%d rev=%d", len(res.Files), a.svc.Rev())
	}
}

func newMux(a *App) http.Handler {
	sub, err := fs.Sub(web.Assets, "assets")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))

	mux := http.NewServeMux()

	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		raw, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			http.Error(w, "index.html missing", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(raw)
	}
	mux.HandleFunc("GET /{$}", serveIndex)
	// SPA 页面路由回退：Vue Router history 模式下，刷新 /knowledge 等子路径也要返回 index.html。
	// 只匹配 isPageRoute 白名单，其他未注册路径仍走 404。
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if isPageRoute(r) {
			serveIndex(w, r)
			return
		}
		http.NotFound(w, r)
	})
	// Vite 产物结构：embed/assets/assets/app-xxx.js（二级 assets）。
	// 请求 /assets/app-xxx.js → StripPrefix 去掉一个 /assets/ → 剩 app-xxx.js，
	// 但文件在 FS 里的路径是 assets/app-xxx.js，所以不能再 StripPrefix，直接让
	// fileServer（根已是 embed 的 assets/）处理 /assets/ 前缀即可。
	mux.Handle("GET /assets/", noCache(fileServer))
	mux.Handle("GET /favicon.ico", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	// PWA 资源：icon / manifest / sw 位于 embed 的 assets/ 根，需显式注册。
	for _, name := range []string{"icon.svg", "manifest.webmanifest", "sw.js"} {
		f := name
		mux.HandleFunc("GET /"+f, func(w http.ResponseWriter, r *http.Request) {
			raw, err := fs.ReadFile(sub, f)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			if f == "manifest.webmanifest" {
				w.Header().Set("Content-Type", "application/manifest+json")
			}
			if f == "icon.svg" {
				w.Header().Set("Content-Type", "image/svg+xml")
			}
			if f == "sw.js" {
				w.Header().Set("Content-Type", "application/javascript")
			}
			w.Write(raw)
		})
	}

	mux.HandleFunc("GET /images/{name}", a.handleServeImage)
	mux.HandleFunc("GET /images/thumb/{name}", a.handleThumb)
	mux.HandleFunc("GET /html/{name}", a.handleServeHTML)
	mux.HandleFunc("GET /qr", handleQR)
	mux.HandleFunc("GET /api/events", a.handleEvents)
	mux.HandleFunc("POST /api/images", a.handleUploadImage)
	mux.HandleFunc("POST /api/html", a.handleUploadHTML)
	mux.HandleFunc("GET /api/html/list", a.handleHTMLList)
	mux.HandleFunc("GET /api/html/lib", a.handleHTMLLib)
	mux.HandleFunc("GET /api/html/versions/{name}", a.handleHTMLVersions)
	mux.HandleFunc("POST /api/html/versions/{name}", a.handleHTMLVersions)
	mux.HandleFunc("POST /api/html/delete", a.handleHTMLDelete)
	mux.HandleFunc("GET /api/me", a.handleMe)
	mux.HandleFunc("GET /api/audit", a.handleAudit)
	mux.HandleFunc("GET /api/audit/export", a.handleAuditExport)
	mux.HandleFunc("GET /api/users", a.handleUsers)
	mux.HandleFunc("POST /api/users", a.changeAdmin)
	mux.HandleFunc("POST /api/share/track", a.handleShareTrack)
	mux.HandleFunc("GET /api/share/stats", a.handleShareStats)
	mux.HandleFunc("GET /api/quality/queue", a.handleQualityQueue)
	mux.HandleFunc("GET /api/recent-changes", a.handleRecentChanges)
	mux.HandleFunc("GET /api/activity/item", a.handleItemActivity)
	mux.HandleFunc("GET /api/revisions", a.handleRevisions)
	mux.HandleFunc("GET /api/revisions/diff", a.handleRevisionDiff)
	mux.HandleFunc("POST /api/revisions/restore", a.handleRevisionRestore)
	mux.HandleFunc("GET /api/discussions", a.handleDiscussions)
	mux.HandleFunc("POST /api/discussions", a.handleCreateDiscussion)
	mux.HandleFunc("POST /api/discussions/reply", a.handleReplyDiscussion)
	mux.HandleFunc("POST /api/discussions/status", a.handleDiscussionStatus)
	mux.HandleFunc("POST /api/discussions/delete", a.handleDeleteDiscussion)

	// 系统日志：供「系统管理 → 系统日志」页面读运行日志（仅管理员）
	mux.HandleFunc("GET /api/logs", a.handleLogFiles)
	mux.HandleFunc("GET /api/logs/tail", a.handleLogTail)
	mux.HandleFunc("GET /api/logs/download", a.handleLogDownload)

	mux.HandleFunc("GET /api/state", a.handleState)
	mux.HandleFunc("PUT /api/state", a.handleSaveState)
	mux.HandleFunc("GET /api/rev", a.handleRev)
	mux.HandleFunc("GET /api/search", a.handleSearch)
	mux.HandleFunc("GET /api/assets/check", a.handleAssetCheck)
	mux.HandleFunc("POST /api/assets/cleanup", a.handleAssetCleanup)
	mux.HandleFunc("GET /api/validate", a.handleValidate)
	mux.HandleFunc("GET /api/storage/verify", a.handleStorageVerify)
	mux.HandleFunc("POST /api/storage/repair", a.handleStorageRepair)
	mux.HandleFunc("GET /api/storage/logs", a.handleStorageLogs)
	mux.HandleFunc("GET /api/publish/records", a.handlePublishRecords)
	mux.HandleFunc("/api/relations", a.handleRelations)
	mux.HandleFunc("GET /api/history", a.handleHistoryList)
	mux.HandleFunc("GET /api/history/preview", a.handleHistoryPreview)
	mux.HandleFunc("POST /api/history/restore", a.handleHistoryRestore)
	mux.HandleFunc("POST /api/render", a.handleRender)
	mux.HandleFunc("POST /api/ai/suggest", handleAI)
	mux.HandleFunc("POST /api/import/bundle", a.handleBundle)
	mux.HandleFunc("POST /api/md/import", a.handleImportMD)
	mux.HandleFunc("POST /api/import/rows", a.handleImportRows)
	mux.HandleFunc("POST /api/import/docx", handleDocxImport)
	mux.HandleFunc("POST /api/md/reload", a.handleReloadMD)
	mux.HandleFunc("POST /api/config/import", a.handleImportConfig)
	mux.HandleFunc("GET /api/export/md", a.handleExportMD)
	mux.HandleFunc("GET /api/export/zip", a.handleExportZIP)
	mux.HandleFunc("GET /api/export/config", a.handleExportConfig)
	mux.HandleFunc("GET /api/export/html", a.handleExportHTML)
	mux.HandleFunc("GET /api/export/share-bundle", a.handleShareBundle)
	mux.HandleFunc("GET /api/export/docx", a.handleDocxExport)
	mux.HandleFunc("GET /api/export/site", a.handleSiteExport)
	mux.HandleFunc("GET /share", func(w http.ResponseWriter, r *http.Request) {
		if !a.shareGate(w, r) {
			return
		}
		q := r.URL.Query()
		q.Set("inline", "1")
		q.Set("published", "1") // 阅读页只放已发布内容
		r.URL.RawQuery = q.Encode()
		a.handleExportHTML(w, r)
	})
	mux.HandleFunc("GET /api/health", a.handleHealth)
	mux.HandleFunc("GET /api/health/check", a.handleHealthCheck)
	mux.HandleFunc("GET /api/share/config", a.handleShareConfig)
	mux.HandleFunc("POST /api/share/config", a.handleShareConfig)
	mux.HandleFunc("GET /api/share/report", a.handleShareReport)
	mux.HandleFunc("GET /api/share/link", a.handleShareLink)
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
		// 供前端做「前端资源 vs 服务端」版本一致性自检（SW 缓存残留检测）
		writeJSON(w, http.StatusOK, map[string]any{"version": version})
	})
	mux.HandleFunc("GET /logs", a.handleLogsPage)
	mux.HandleFunc("GET /print", a.handlePrint)

	return mux
}

var reSafeName = regexp.MustCompile(`^[A-Za-z0-9._\-]+\.(webp|png|jpg|jpeg|gif)$`)

var reSafeID = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func (a *App) handleServeImage(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !reSafeName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(a.imgDir, name)
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	// 附件页跑在 opaque origin（CSP sandbox），读同源图片算跨源请求，
	// 不加这个头，沙箱页里的 <img src="/images/..."> 会被浏览器拦掉。
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	http.ServeFile(w, r, p)
}

func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}

func logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		h.ServeHTTP(rec, r)
		if strings.HasPrefix(r.URL.Path, "/api/") || rec.status >= 400 {
			log.Printf("[http] %s %s -> %d bytes=%d %s from=%s", r.Method, safeRequestURI(r),
				rec.status, rec.bytes, time.Since(start).Round(time.Millisecond), r.RemoteAddr)
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	r.bytes += len(p)
	return r.ResponseWriter.Write(p)
}

// Flush 让 SSE 能穿过访问日志中间件；否则 http.Flusher 断言会失败。
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap 让 http.ResponseController 等标准库工具能找到底层 ResponseWriter。
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// safeRequestURI 抹掉 URL 里的口令再写日志 / 展示，token 不能留在日志和 /logs 页面里。
func safeRequestURI(r *http.Request) string {
	q := r.URL.Query()
	if q.Has("token") {
		q.Set("token", "***")
	}
	u := *r.URL
	u.RawQuery = q.Encode()
	return u.RequestURI()
}

func tokenEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
func csrfOK(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	if r.Header.Get("X-Requested-With") == "XMLHttpRequest" {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // 非浏览器客户端
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}
