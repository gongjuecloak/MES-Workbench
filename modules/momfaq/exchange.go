package momfaq

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"momfaq/internal/docs"
	"momfaq/internal/model"
	"momfaq/internal/service"
)

type importRow struct {
	Q        string `json:"q"`
	A        string `json:"a"`
	Category string `json:"category"`
	Tags     string `json:"tags"`
	Status   string `json:"status"`
}

// handleImportRows 批量导入结构化行（CSV / Excel 由前端解析后传 JSON）。
func (a *App) handleImportRows(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Lang string      `json:"lang"`
		Rows []importRow `json:"rows"`
		Mode string      `json:"mode"` // append | replace
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.Rows) == 0 {
		writeErr(w, http.StatusBadRequest, "没有可导入的行")
		return
	}
	lang := body.Lang
	if lang == "" {
		st, _ := a.svc.Load()
		lang = st.MasterLang
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	st, err := a.svc.Load()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !st.HasLang(lang) {
		st.Languages = append(st.Languages, model.Language{Code: lang, Name: lang})
	}
	if body.Mode == "replace" {
		st.Items = []model.Item{}
	}

	added := 0
	for i, row := range body.Rows {
		q := strings.TrimSpace(row.Q)
		if q == "" {
			continue
		}
		cat := strings.TrimSpace(row.Category)
		if cat == "" {
			cat = "未分类"
		}
		status := row.Status
		if status != "synced" && status != "review" && status != "draft" {
			status = "draft"
		}
		tags := []string{}
		for _, t := range strings.FieldsFunc(row.Tags, func(r rune) bool { return r == ',' || r == '，' || r == ';' || r == '；' }) {
			if t = strings.TrimSpace(t); t != "" {
				tags = append(tags, t)
			}
		}
		tr := map[string]model.Translation{}
		for _, l := range st.Languages {
			tr[l.Code] = model.Translation{Q: "", A: "", QImages: []model.Image{}, Status: "draft"}
		}
		tr[lang] = model.Translation{Q: q, A: strings.TrimSpace(row.A), QImages: []model.Image{}, Status: status}
		st.Items = append(st.Items, model.Item{
			ID: model.NewItemID(i), Category: cat, Tags: tags,
			Translations: tr,
		})
		added++
	}
	st.Normalize()
	a.setActor(r)
	name, role := actorOf(r)
	if _, err := a.persistState(st, service.SaveOptions{Actor: name, Role: role, Kind: "import", Summary: "导入表格行"}); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	log.Printf("[import-rows] lang=%s added=%d", lang, added)
	fresh, _ := a.svc.Load()
	writeJSON(w, http.StatusOK, map[string]any{"added": added, "state": fresh, "meta": a.buildMeta()})
}

var (
	reDocxPara = regexp.MustCompile(`(?s)<w:p[ >].*?</w:p>`)
	reDocxText = regexp.MustCompile(`(?s)<w:t[^>]*>(.*?)</w:t>`)
)

// handleDocxImport 从 docx 里抽取纯文本段落（无需第三方库），粘到导入框继续编辑。
func handleDocxImport(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "缺少 file 字段")
		return
	}
	defer f.Close()
	zr, err := zip.NewReader(f, hdr.Size)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "不是有效的 docx: "+err.Error())
		return
	}
	xml := ""
	for _, zf := range zr.File {
		if zf.Name == "word/document.xml" {
			rc, err := zf.Open()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			raw, _ := io.ReadAll(rc)
			rc.Close()
			xml = string(raw)
			break
		}
	}
	if xml == "" {
		writeErr(w, http.StatusBadRequest, "docx 里没有 word/document.xml")
		return
	}
	lines := []string{}
	for _, p := range reDocxPara.FindAllString(xml, -1) {
		var b strings.Builder
		for _, m := range reDocxText.FindAllStringSubmatch(p, -1) {
			if len(m) > 1 {
				b.WriteString(html.UnescapeString(m[1]))
			}
		}
		if s := strings.TrimSpace(b.String()); s != "" {
			lines = append(lines, s)
		}
	}
	if len(lines) == 0 {
		writeErr(w, http.StatusBadRequest, "没有提取到文字段落")
		return
	}
	log.Printf("[docx-import] paragraphs=%d", len(lines))
	writeJSON(w, http.StatusOK, map[string]any{"text": strings.Join(lines, "\n\n")})
}

const docxContentType = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`

const docxRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`

// handleDocxExport 生成最小可用的 docx（纯文字段落），便于在 Word 里继续排版。
func (a *App) handleDocxExport(w http.ResponseWriter, r *http.Request) {
	st, ok := a.loadStateOrFail(w)
	if !ok {
		return
	}
	lang := r.URL.Query().Get("lang")
	if lang == "" || lang == "COMBINED" {
		lang = st.MasterLang
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	b.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	for _, line := range strings.Split(docs.Build(st, lang, nil), "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "<summary>") {
			s = strings.ReplaceAll(s, "<summary>", "")
			s = strings.ReplaceAll(s, "</summary>", "")
			s = strings.ReplaceAll(s, "<strong>", "")
			s = strings.ReplaceAll(s, "</strong>", "")
		}
		if s == "" || strings.HasPrefix(s, "!") || strings.HasPrefix(s, "<") || strings.HasPrefix(s, "</") {
			continue
		}
		s = strings.TrimLeft(s, "#>*-0123456789. ")
		if s == "" {
			continue
		}
		s = strings.ReplaceAll(s, "`", "")
		s = strings.ReplaceAll(s, "_", "")
		s = strings.ReplaceAll(s, "&", "&amp;")
		s = strings.ReplaceAll(s, "<", "&lt;")
		s = strings.ReplaceAll(s, ">", "&gt;")
		b.WriteString("<w:p><w:r><w:t xml:space=\"preserve\">" + s + "</w:t></w:r></w:p>")
	}
	b.WriteString(`</w:body></w:document>`)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range map[string]string{
		"[Content_Types].xml": docxContentType,
		"_rels/.rels":         docxRels,
		"word/document.xml":   b.String(),
	} {
		fw, err := zw.Create(name)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		fw.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	title := st.Titles[lang]
	if strings.TrimSpace(title) == "" {
		title = st.Titles[st.MasterLang]
	}
	name := strings.TrimSuffix(docs.Filename(title, lang), ".md") + ".docx"
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	w.Header().Set("Content-Disposition", contentDisposition(name))
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.Write(buf.Bytes())
}

// handleSiteExport 导出可直接丢到任意静态托管的小站点：index.html + images/。
func (a *App) handleSiteExport(w http.ResponseWriter, r *http.Request) {
	st, ok := a.loadStateOrFail(w)
	if !ok {
		return
	}
	lang := r.URL.Query().Get("lang")
	if lang == "" || lang == "COMBINED" {
		lang = st.MasterLang
	}
	resolve := func(src string) string {
		name := imageFileName(src)
		if name == "" {
			return src
		}
		return "images/" + name
	}
	html := docs.BuildShareHTML(st, lang, "ALL", resolve)
	html = bundleAttach(html, attachNamesInShare(st))

	texts := []string{}
	for _, it := range st.Items {
		for _, tr := range it.Translations {
			texts = append(texts, tr.A)
			for _, im := range tr.QImages {
				texts = append(texts, "![]("+im.Src+")")
			}
		}
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, _ := zw.Create("index.html")
	fw.Write([]byte(html))
	for _, name := range docs.LocalImages(texts...) {
		raw, err := os.ReadFile(filepath.Join(a.imgDir, name))
		if err != nil {
			continue
		}
		w2, err := zw.Create("images/" + name)
		if err != nil {
			continue
		}
		w2.Write(raw)
	}
	for _, name := range attachNamesInShare(st) {
		if !docs.SafeAttachName(name) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(a.htmlDir, name))
		if err != nil {
			continue
		}
		if w3, err := zw.Create("html/" + name); err == nil {
			w3.Write(raw)
		}
	}
	if err := zw.Close(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition("momfaq-static-site.zip"))
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.Write(buf.Bytes())
}
