package momfaq

import (
	"archive/zip"
	"encoding/base64"
	"encoding/json"
	"momfaq/internal/docs"
	"momfaq/internal/model"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func (a *App) handleExportMD(w http.ResponseWriter, r *http.Request) {
	st, ok := a.loadStateOrFail(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	lang := q.Get("lang")
	if lang == "" {
		lang = st.MasterLang
	}
	var langs []string
	if v := q.Get("langs"); v != "" {
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				langs = append(langs, s)
			}
		}
	}
	md := docs.Build(st, lang, langs)
	title := st.Titles[lang]
	if strings.TrimSpace(title) == "" {
		title = st.Titles[st.MasterLang]
	}
	name := docs.Filename(title, lang)
	if q.Get("inline") == "1" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(md))
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", contentDisposition(name))
	w.Write([]byte(md))
}

func (a *App) handleExportConfig(w http.ResponseWriter, r *http.Request) {
	st, ok := a.loadStateOrFail(w)
	if !ok {
		return
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", contentDisposition("mom_faq_config.json"))
	w.Write(raw)
}

// ---------------- 图片治理 ----------------

func (a *App) handleExportHTML(w http.ResponseWriter, r *http.Request) {
	st, ok := a.loadStateOrFail(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	lang := q.Get("lang")
	if lang == "" || lang == "COMBINED" {
		lang = st.MasterLang
	}
	scope := q.Get("scope")
	if scope == "" {
		scope = "ALL"
	}
	// 在线阅读页只放「已发布」内容：草稿/待审核不该被外部读者看到。
	// 内部导出（md/zip/docx/站点包）不过滤，仍然是全量。
	if publishedOnly(q.Get("published")) {
		before := len(st.Items)
		kept := make([]model.Item, 0, before)
		for _, it := range st.Items {
			if isPublished(it, lang, st.MasterLang) {
				kept = append(kept, it)
			}
		}
		st.Items = kept
		log.Printf("[share] published-only: lang=%s kept=%d/%d", lang, len(kept), before)
	}
	cache := map[string]string{}
	resolve := func(src string) string {
		name := imageFileName(src)
		if name == "" {
			return src
		}
		if data, ok := cache[name]; ok {
			return data
		}
		raw, err := os.ReadFile(filepath.Join(a.imgDir, name))
		if err != nil {
			return src
		}
		data := "data:" + mimeByExt(name) + ";base64," + base64.StdEncoding.EncodeToString(raw)
		cache[name] = data
		return data
	}

	html := docs.BuildShareHTML(st, lang, scope, resolve)
	// 单文件分享页：附件也一起内联，点开时用 blob 打开，离线仍可用。
	attachNames := attachNamesInShare(st)
	html, inlined := inlineAttach(html, a.htmlDir, attachNames)
	if len(attachNames) > len(inlined) {
		log.Printf("[share] %d 个附件缺失，未能内联", len(attachNames)-len(inlined))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if q.Get("inline") != "1" {
		title := st.Titles[lang]
		if strings.TrimSpace(title) == "" {
			title = st.Titles[st.MasterLang]
		}
		name := strings.TrimSuffix(docs.Filename(title, lang), ".md") + "_分享页.html"
		w.Header().Set("Content-Disposition", contentDisposition(name))
	}
	w.Write([]byte(html))
}

func (a *App) handleExportZIP(w http.ResponseWriter, r *http.Request) {
	st, ok := a.loadStateOrFail(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	mode := q.Get("mode") // separate | combined
	if mode == "" {
		mode = "separate"
	}
	var langs []string
	for _, s := range strings.Split(q.Get("langs"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			langs = append(langs, s)
		}
	}
	if len(langs) == 0 {
		langs = []string{st.MasterLang}
	}

	type zipEntry struct {
		name string
		data []byte
	}
	entries := []zipEntry{}
	imgRefs := []string{}
	if mode == "combined" {
		md := docs.Build(st, "COMBINED", langs)
		entries = append(entries, zipEntry{docs.Filename(st.Titles[st.MasterLang], "COMBINED"), []byte(docs.AttachToRelative(md))})
		imgRefs = append(imgRefs, collectImagesForLangs(st, langs)...)
	} else {
		for _, l := range langs {
			md := docs.Build(st, l, nil)
			title := st.Titles[l]
			if strings.TrimSpace(title) == "" {
				title = st.Titles[st.MasterLang]
			}
			entries = append(entries, zipEntry{docs.Filename(title, l), []byte(docs.AttachToRelative(md))})
			imgRefs = append(imgRefs, collectImagesForLangs(st, []string{l})...)
		}
	}
	cfg, _ := json.MarshalIndent(st, "", "  ")
	entries = append(entries, zipEntry{"mom_faq_config.json", cfg})

	zipName := docs.Filename(st.Titles[st.MasterLang], "bundle")
	zipName = strings.TrimSuffix(zipName, ".md") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition(zipName))

	// 直接往响应流写 ZIP，不再先把整包塞进内存缓冲区。
	zw := zip.NewWriter(w)
	writeFile := func(name string, raw []byte) {
		fw, err := zw.Create(name)
		if err != nil {
			return
		}
		_, _ = fw.Write(raw)
	}
	for _, e := range entries {
		writeFile(e.name, e.data)
	}
	for _, name := range attachNamesInShare(st) {
		if !docs.SafeAttachName(name) {
			continue
		}
		if raw, err := os.ReadFile(filepath.Join(a.htmlDir, name)); err == nil {
			writeFile("html/"+name, raw)
		}
	}
	seen := map[string]bool{}
	for _, name := range imgRefs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if !reSafeName.MatchString(name) {
			continue
		}
		if data, err := os.ReadFile(filepath.Join(a.imgDir, name)); err == nil {
			writeFile("images/"+name, data)
		}
	}
	if err := zw.Close(); err != nil {
		log.Printf("[export-zip] close: %v", err)
	}
}
func collectImagesForLangs(st *model.State, langs []string) []string {
	texts := []string{}
	for _, it := range st.Items {
		for _, l := range langs {
			tr := it.TranslationOf(l)
			texts = append(texts, tr.A)
			for _, im := range tr.QImages {
				texts = append(texts, "![]("+im.Src+")")
			}
		}
	}
	return docs.LocalImages(texts...)
}

// ---------------- 导入 ----------------

// ---------------- 发布 / 分享可见性 ----------------

// publishedOnly 判断是否只要「已发布」内容。
// 只有在线阅读页（/share）会显式带 published=1；内部导出默认全量，不能误过滤。
func publishedOnly(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "published":
		return true
	default:
		return false
	}
}

// isPublished 判断某条目在给定语种下是否已发布（synced）。
// 该语种没有译文时退回主语言状态，避免整篇在阅读页消失。
func isPublished(it model.Item, lang, master string) bool {
	tr, ok := it.Translations[lang]
	if !ok || strings.TrimSpace(tr.Q) == "" {
		tr, ok = it.Translations[master]
	}
	if !ok {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(tr.Status), "synced")
}
