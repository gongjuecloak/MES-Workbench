package gluecompare

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"smom-helper-workbench/internal/fast25"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"time"
)

//go:embed web/*
var files embed.FS
var serial = regexp.MustCompile("^[A-Za-z0-9._-]{4,72}$")

func Handler(auth *smomauth.Store) http.Handler {
	mux := http.NewServeMux()
	client := platform.NewHTTPClient()
	for _, path := range []string{"index.html", "app.mjs", "mes-reconcile.mjs", "audit.mjs", "style.css"} {
		route := "/" + path
		if path == "index.html" {
			route = "/{$}"
		}
		mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
			b, err := files.ReadFile("web/" + path)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			mime := "text/javascript"
			if strings.HasSuffix(path, "css") {
				mime = "text/css"
			}
			if strings.HasSuffix(path, "html") {
				mime = "text/html"
			}
			w.Header().Set("Content-Type", mime+"; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(b)
		})
	}
	mux.HandleFunc("POST /read", func(w http.ResponseWriter, r *http.Request) {
		if smomauth.IsLAN(r) || r.Header.Get("Origin") != "http://"+r.Host {
			http.Error(w, "请从本机工作台打开", 403)
			return
		}
		cfg, ok := auth.Config(r)
		if !ok || cfg.TenantID != "1" || strings.TrimSuffix(cfg.BaseURL, "/admin-api") != "http://192.168.30.31:48080" {
			http.Error(w, "请选择内网正式库", 403)
			return
		}
		var in struct {
			Day   string
			Stage string
			Mode  string
			Codes []string
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || !valid(in.Day, in.Mode, in.Codes) {
			http.Error(w, "请核对日期和条码", 400)
			return
		}
		if in.Stage == "" {
			in.Stage = "胶合"
		}
		if !validStage(in.Stage) {
			http.Error(w, "工段无效", 400)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if in.Mode == "new" {
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
			defer cancel()
			data, err := readStageReport(ctx, client, cfg, in.Day, in.Stage)
			item := map[string]any{"end": true}
			if err != nil {
				item["error"] = err.Error()
			} else {
				item["data"] = data
			}
			enc := json.NewEncoder(w)
			if enc.Encode(map[string]any{"side": "new", "payload": item}) == nil {
				_ = enc.Encode(map[string]bool{"done": true})
			}
			return
		}
		profile, ctx, release, ok := auth.PageContext(r)
		if !ok {
			http.Error(w, "工作台正在查询其他任务，请稍后再试", 409)
			return
		}
		defer release()
		if err := auth.WaitPage(r, ctx); err != nil {
			http.Error(w, "工作台页面尚未就绪", 409)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		arg := in.Stage
		if in.Mode == "history" {
			arg = strings.Join(in.Codes, "\n")
		}
		run := fast25.Input{Origin: fast25.LANPage, Profile: profile, Action: "glue-" + in.Mode, Batch: in.Day, Barcodes: arg}
		err := fast25.Run(ctx, run, func(line []byte) error {
			if !json.Valid(line) {
				return fmt.Errorf("页面数据无法解析")
			}
			if _, err := fmt.Fprintln(w, string(line)); err != nil {
				return err
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			return ctx.Err()
		})
		if err != nil && ctx.Err() == nil {
			json.NewEncoder(w).Encode(map[string]string{"fatal": "报表读取失败，请检查工作台登录和内网连接"})
		}
	})
	mux.HandleFunc("POST /excel", excel)
	return mux
}

func valid(day, mode string, codes []string) bool {
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return false
	}
	switch mode {
	case "new", "old":
		return len(codes) == 0
	case "history":
		if len(codes) < 1 || len(codes) > 10000 {
			return false
		}
		for _, sn := range codes {
			if !serial.MatchString(sn) {
				return false
			}
		}
		return true
	}
	return false
}
