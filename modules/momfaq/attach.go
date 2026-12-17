package momfaq

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"momfaq/internal/docs"
	"momfaq/internal/model"
)

// 附件（可交互 HTML）的存放与安全服务。
//
// 设计取舍：不做「内联 iframe 直接渲染」，而是「附件卡片 + 新标签页打开」。
// 理由：
//  1. 内联渲染要跟宿主抢样式、抢高度，还要处理脚本报错，体验会一直别扭；
//  2. 上传的 HTML 往往是别人给的整页文件（含自己的 CSS/JS），塞进答案里必然串味；
//  3. 独立页可以用 CSP sandbox 把它关进 opaque origin —— 脚本能跑，但读不到
//     工作台的 cookie / localStorage，也同源调不了 /api/*，这是内联做不到的。

var reHTMLName = regexp.MustCompile(`^[A-Za-z0-9._-]+\.html?$`)

// handleServeHTML 服务一个附件页，并把它关进沙箱。
func (a *App) handleServeHTML(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !reHTMLName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(a.htmlDir, name)
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveHTMLBytes(w, raw)
}
func serveHTMLBytes(w http.ResponseWriter, raw []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// allow-scripts 让它保留交互；不加 allow-same-origin → 独立 opaque origin，
	// 拿不到本站 cookie、读不了 localStorage、同源 fetch 会被拒。
	w.Header().Set("Content-Security-Policy",
		"sandbox allow-scripts allow-popups allow-forms allow-modals allow-popups-to-escape-sandbox; "+
			"default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' blob: data:; "+
			"style-src 'unsafe-inline'; img-src 'self' data: blob: https: http:; "+
			"media-src 'self' data: blob:; font-src data:; connect-src 'none'; "+
			"base-uri 'none'; form-action 'none'; object-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(raw)
}

// handleUploadHTML 接收一个 .html 文件，存成可引用的附件。
func (a *App) handleUploadHTML(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取上传文件失败: "+err.Error())
		return
	}
	defer file.Close()

	orig := filepath.Base(hdr.Filename)
	ext := strings.ToLower(filepath.Ext(orig))
	if ext != ".html" && ext != ".htm" {
		writeErr(w, http.StatusBadRequest, "只接受 .html / .htm 文件")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, 8<<20))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	base := strings.TrimSuffix(orig, filepath.Ext(orig))
	base = reSafeID.ReplaceAllString(base, "-")
	base = strings.Trim(base, "-.")
	if base == "" {
		base = "page"
	}
	if len(base) > 40 {
		base = base[:40]
	}
	name := base + "_" + time.Now().Format("060102150405") + "_" + strconv.Itoa(randSuffix()) + ".html"
	if err := os.MkdirAll(a.htmlDir, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.WriteFile(filepath.Join(a.htmlDir, name), raw, 0o644); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	title := htmlTitle(raw)
	if title == "" {
		title = base
	}
	log.Printf("[upload-html] name=%s bytes=%d title=%q", name, len(raw), title)
	writeJSON(w, http.StatusOK, map[string]any{
		"name":  name,
		"title": title,
		"size":  len(raw),
		"url":   "/html/" + name,
	})
}

// handleHTMLList 列出已有附件，方便复用同一份说明页。
func (a *App) handleHTMLList(w http.ResponseWriter, r *http.Request) {
	entries, _ := os.ReadDir(a.htmlDir)
	type item struct {
		Name  string `json:"name"`
		Title string `json:"title"`
		Size  int64  `json:"size"`
		Mtime int64  `json:"mtime"`
	}
	out := []item{}
	for _, e := range entries {
		if e.IsDir() || !reHTMLName.MatchString(e.Name()) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		title := e.Name()
		if raw, err := os.ReadFile(filepath.Join(a.htmlDir, e.Name())); err == nil {
			if t := htmlTitle(raw); t != "" {
				title = t
			}
		}
		out = append(out, item{Name: e.Name(), Title: title, Size: fi.Size(), Mtime: fi.ModTime().Unix()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mtime > out[j].Mtime })
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// htmlTitle 粗略取 <title>，只用于展示，不做解析。
func htmlTitle(raw []byte) string {
	s := string(raw)
	lower := strings.ToLower(s)
	i := strings.Index(lower, "<title")
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i:], ">")
	if j < 0 {
		return ""
	}
	rest := s[i+j+1:]
	k := strings.Index(strings.ToLower(rest), "</title>")
	if k < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:k])
}

// attachNamesInShare 汇总当前状态里被引用的附件名。
func attachNamesInShare(st *model.State) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, it := range st.Items {
		for _, tr := range it.Translations {
			for _, n := range docs.HTMLAttachRefs(tr.A) {
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// inlineAttach 把附件 base64 塞进单文件分享页：点击时前端用 blob 打开，离线可用。
// 返回改好的 HTML 与被内联成功的文件名。
func inlineAttach(html, htmlDir string, names []string) (string, []string) {
	bundles := map[string]string{}
	ok := []string{}
	for _, name := range names {
		if !docs.SafeAttachName(name) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(htmlDir, name))
		if err != nil {
			continue
		}
		bundles[name] = base64.StdEncoding.EncodeToString(raw)
		ok = append(ok, name)
		// 服务器地址在离线场景不可用，改成由脚本拦截
		html = strings.ReplaceAll(html, `href="/html/`+name+`"`, `href="#"`)
	}
	if len(bundles) == 0 {
		return html, ok
	}
	payload, _ := json.Marshal(bundles)
	tag := `<script id="htmlbundles" type="application/json">` + string(payload) + `</script>`
	if i := strings.LastIndex(html, "</body>"); i >= 0 {
		html = html[:i] + tag + "\n" + html[i:]
	} else {
		html += tag
	}
	return html, ok
}

// bundleAttach 让分享包里的附件走相对路径 html/xxx.html。
func bundleAttach(html string, names []string) string {
	for _, name := range names {
		if !docs.SafeAttachName(name) {
			continue
		}
		html = strings.ReplaceAll(html, `href="/html/`+name+`"`, `href="html/`+name+`"`)
	}
	return html
}
