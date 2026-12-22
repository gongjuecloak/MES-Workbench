package httpapi

import (
	"errors"
	"html/template"
	"net/http"
	"strings"

	"smom-helper-workbench/internal/cleaner/backup"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/buildinfo"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/molding"
	"smom-helper-workbench/internal/smomauth"
)

func WorkspaceFragment() (string, error) {
	b, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		return "", err
	}
	page := string(b)
	start := strings.Index(page, `<div class="app">`)
	end := strings.Index(page, `<script src="/cleaner/app.js"`)
	if start < 0 || end <= start {
		return "", errors.New("条码修复页面缺少工作区边界")
	}
	fragment := strings.ReplaceAll(page[start:end], "{{.VersionShort}}", buildinfo.VersionLabel())
	return `<section id="cleanerWorkspace" class="cleaner-scope" hidden>` + fragment + `</section>`, nil
}

// Handler registers the cleaner in the shared workbench process.
func Handler(prefillDSN string, auth *smomauth.Store, client *http.Client) http.Handler {
	creds.StartRefresh()
	if err := creds.AutoUnlock(); err != nil {
		logx.LogWarn("连接信息未能加载：%v", err)
	}
	htmlBytes, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		panic("读取条码清理页面失败: " + err.Error())
	}
	tmpl, err := template.New("ui").Parse(string(htmlBytes))
	if err != nil {
		panic("解析条码清理页面失败: " + err.Error())
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = tmpl.Execute(w, struct {
			DSN          string
			Version      string
			VersionShort string
		}{prefillDSN, buildinfo.VersionDetail(), buildinfo.VersionLabel()})
	})
	mux.HandleFunc("/app.css", serveStatic("static/app.css", "text/css; charset=utf-8"))
	mux.HandleFunc("/app.js", serveStatic("static/app.js", "application/javascript; charset=utf-8"))
	mux.HandleFunc("/api/preview", handlePreview)
	mux.Handle("/api/apply", auth.RequireVerified(http.HandlerFunc(handleApply)))
	mux.Handle("POST /api/prefix-seq", auth.RequireVerified(prefixSeqHandler(auth, false)))
	mux.Handle("POST /api/prefix-seq/apply", auth.RequireVerified(prefixSeqHandler(auth, true)))
	mux.Handle("/api/plan/discard", auth.Require(http.HandlerFunc(barcode.HandlePlanDiscard)))
	mux.HandleFunc("/api/trace", handleTrace)
	mux.HandleFunc("/api/detect", handleDetect)
	mux.HandleFunc("/api/printlog", handlePrintLog)
	mux.HandleFunc("/api/audit", handleAudit)
	mux.HandleFunc("/api/backups", backup.HandleBackups)
	mux.HandleFunc("/api/rollback/preview", backup.HandleRollbackPreview)
	mux.Handle("/api/rollback/apply", auth.RequireVerified(http.HandlerFunc(backup.HandleRollbackApply)))
	mux.Handle("/api/rollback/undo-last", auth.RequireVerified(http.HandlerFunc(backup.HandleUndoLast)))
	mux.HandleFunc("/api/molding/preview", molding.HandleMoldingPreview(auth, client))
	mux.HandleFunc("/api/molding/apply", molding.HandleMoldingApply(auth, client))
	mux.Handle("GET /api/molding/progress", auth.Require(molding.HandleMoldingProgress(auth)))
	mux.Handle("GET /api/molding/history", auth.Require(http.HandlerFunc(molding.HandleMoldingHistory)))
	mux.Handle("GET /api/molding/batches", auth.Require(molding.HandleMoldingBatches(auth)))
	mux.Handle("POST /api/molding/reconcile", auth.Require(molding.HandleMoldingReconcile(auth, client)))
	return mux
}

func serveStatic(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := staticFS.ReadFile(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	}
}
