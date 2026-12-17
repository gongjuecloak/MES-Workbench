package momfaq

import (
	"archive/zip"
	"bytes"
	"image"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/image/draw"
	"golang.org/x/image/webp"

	"momfaq/internal/docs"
)

// handleThumb 按需生成 320px 宽的 JPEG 缩略图，原图保持不动。
// 工作台卡片列表用它，点开放大时仍加载原图。
func (a *App) handleThumb(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !reSafeName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	srcPath := filepath.Join(a.imgDir, name)
	srcFi, err := os.Stat(srcPath)
	if err != nil || srcFi.IsDir() {
		http.NotFound(w, r)
		return
	}
	thumbDir := filepath.Join(a.imgDir, "thumbs")
	thumbPath := filepath.Join(thumbDir, name+".jpg")
	// 原图被覆盖后 mtime 会变，旧缩略图随即失效并重生成。
	if fi, err := os.Stat(thumbPath); err == nil && fi.Size() > 0 && !fi.ModTime().Before(srcFi.ModTime()) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
		http.ServeFile(w, r, thumbPath)
		return
	}
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	var src image.Image
	if strings.EqualFold(filepath.Ext(name), ".webp") {
		src, err = webp.Decode(bytes.NewReader(raw))
	} else {
		src, _, err = image.Decode(bytes.NewReader(raw))
	}
	if err != nil || src == nil {
		http.ServeFile(w, r, filepath.Join(a.imgDir, name))
		return
	}

	const targetW = 320
	b := src.Bounds()
	if b.Dx() <= targetW {
		// 小图直接转 JPEG 也不省多少，回退原图
		http.ServeFile(w, r, filepath.Join(a.imgDir, name))
		return
	}
	h := b.Dy() * targetW / b.Dx()
	dst := image.NewRGBA(image.Rect(0, 0, targetW, h))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 78}); err != nil {
		http.ServeFile(w, r, filepath.Join(a.imgDir, name))
		return
	}
	if err := os.MkdirAll(thumbDir, 0o755); err == nil {
		_ = os.WriteFile(thumbPath, buf.Bytes(), 0o644)
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.Write(buf.Bytes())
}

// handleQR 生成分享链接二维码，PDA 扫一下就能打开 FAQ。
func handleQR(w http.ResponseWriter, r *http.Request) {
	text := strings.TrimSpace(r.URL.Query().Get("text"))
	if text == "" {
		http.Error(w, "missing text", http.StatusBadRequest)
		return
	}
	png, err := qrcode.Encode(text, qrcode.Medium, 320)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(png)
}

// handleShareBundle 大图库场景：HTML + images/ 目录打 ZIP，图片走相对路径，不再撑爆单文件。
func (a *App) handleShareBundle(w http.ResponseWriter, r *http.Request) {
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

	resolve := func(src string) string {
		name := imageFileName(src)
		if name == "" {
			return src
		}
		return "images/" + name
	}
	html := docs.BuildShareHTML(st, lang, scope, resolve)
	attachNames := attachNamesInShare(st)
	html = bundleAttach(html, attachNames)

	texts := []string{}
	for _, it := range st.Items {
		for _, tr := range it.Translations {
			texts = append(texts, tr.A)
			for _, im := range tr.QImages {
				texts = append(texts, "![]("+im.Src+")")
			}
		}
	}
	names := docs.LocalImages(texts...)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	title := st.Titles[lang]
	if strings.TrimSpace(title) == "" {
		title = st.Titles[st.MasterLang]
	}
	fileName := strings.TrimSuffix(docs.Filename(title, lang), ".md") + "_分享页.html"
	fw, _ := zw.Create(fileName)
	fw.Write([]byte(html))
	for _, name := range names {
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
	for _, name := range attachNames {
		if !docs.SafeAttachName(name) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(a.htmlDir, name))
		if err != nil {
			continue
		}
		w3, err := zw.Create("html/" + name)
		if err != nil {
			continue
		}
		w3.Write(raw)
	}
	if err := zw.Close(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	zipName := strings.TrimSuffix(fileName, ".html") + "_含图片.zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition(zipName))
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.Write(buf.Bytes())
}
