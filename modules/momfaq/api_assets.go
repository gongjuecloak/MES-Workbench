package momfaq

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"momfaq/internal/docs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type brokenImage struct {
	ItemID string `json:"itemId"`
	Lang   string `json:"lang"`
	Src    string `json:"src"`
}

type assetReport struct {
	Broken     []brokenImage `json:"broken"`
	Orphans    []string      `json:"orphans"`
	BrokenHTML []brokenImage `json:"brokenHtml"`
	HTMLFiles  int           `json:"htmlFiles"`
	Referenced int           `json:"referenced"`
	Files      int           `json:"files"`
}

func imageFileName(src string) string {
	s := strings.TrimSpace(src)
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "data:") {
		return ""
	}
	for _, p := range []string{"./images/", "/images/", "images/"} {
		if strings.HasPrefix(s, p) {
			name := strings.TrimPrefix(s, p)
			if reSafeName.MatchString(name) {
				return name
			}
			return ""
		}
	}
	return ""
}

// assetReport 扫描全库：正文里的图片引用是否失效、磁盘上有没有没人引用的孤儿图。
func (a *App) assetReport() assetReport {
	rep := assetReport{Broken: []brokenImage{}, Orphans: []string{}}
	st, err := a.svc.Load()
	if err != nil {
		return rep
	}
	refs := map[string]bool{}
	for _, it := range st.Items {
		for lang, tr := range it.Translations {
			check := func(src string) {
				name := imageFileName(src)
				if name == "" {
					return
				}
				refs[name] = true
				if _, err := os.Stat(filepath.Join(a.imgDir, name)); err != nil {
					rep.Broken = append(rep.Broken, brokenImage{ItemID: it.ID, Lang: lang, Src: src})
				}
			}
			for _, im := range tr.QImages {
				check(im.Src)
			}
			for _, src := range docs.ImageRefs(tr.A) {
				check(src)
			}
		}
	}
	for _, it := range st.Items {
		for lang, tr := range it.Translations {
			for _, name := range docs.HTMLAttachRefs(tr.A) {
				if _, err := os.Stat(filepath.Join(a.htmlDir, name)); err != nil {
					rep.BrokenHTML = append(rep.BrokenHTML, brokenImage{ItemID: it.ID, Lang: lang, Src: name})
				}
			}
		}
	}
	if entries, err := os.ReadDir(a.htmlDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && reHTMLName.MatchString(e.Name()) {
				rep.HTMLFiles++
			}
		}
	}
	rep.Referenced = len(refs)
	entries, _ := os.ReadDir(a.imgDir)
	for _, e := range entries {
		if e.IsDir() || !reSafeName.MatchString(strings.ToLower(e.Name())) {
			continue
		}
		rep.Files++
		if !refs[e.Name()] {
			rep.Orphans = append(rep.Orphans, e.Name())
		}
	}
	sort.Strings(rep.Orphans)
	return rep
}

func (a *App) handleAssetCheck(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.assetReport())
}

// handleAssetCleanup 不删除文件，只把孤儿图移到 images/_trash/<时间戳>/。
func (a *App) handleAssetCleanup(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	rep := a.assetReport()
	if len(rep.Orphans) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"moved": 0, "trash": ""})
		return
	}
	trash := filepath.Join(a.imgDir, "_trash", time.Now().Format("20060102_150405"))
	if err := os.MkdirAll(trash, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	moved := 0
	a.imgMu.Lock()
	ix := loadImageIndex(a.imgDir)
	for _, name := range rep.Orphans {
		if err := os.Rename(filepath.Join(a.imgDir, name), filepath.Join(trash, name)); err != nil {
			log.Printf("[momfaq] move orphan %s failed: %v", name, err)
			continue
		}
		ix.remove(name)
		moved++
	}
	if moved > 0 {
		ix.save(a.imgDir)
	}
	a.imgMu.Unlock()
	log.Printf("[assets] moved=%d trash=%s", moved, trash)
	writeJSON(w, http.StatusOK, map[string]any{"moved": moved, "trash": trash})
}

func mimeByExt(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	default:
		return "image/webp"
	}
}

// handleExportHTML 把打印页里的图片全部内联成 data URL，产出一份可离线发给车间的单文件 HTML。
// handleExportHTML 生成「分享页」：单文件、图片内嵌、可搜索筛选、离线可看。

var allowedImgExt = map[string]bool{".webp": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true}

func (a *App) handleUploadImage(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "解析上传失败: "+err.Error())
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "缺少 file 字段")
		return
	}
	defer file.Close()
	if hdr.Size > 16<<20 {
		writeErr(w, http.StatusBadRequest, "图片超过 16MB，请先压缩")
		return
	}

	ext := strings.ToLower(filepath.Ext(hdr.Filename))
	if ext == "" {
		ext = ".png"
	}
	if !allowedImgExt[ext] {
		writeErr(w, http.StatusBadRequest, "不支持的图片格式: "+ext)
		return
	}
	kind := r.FormValue("kind")
	if kind != "q" {
		kind = "a"
	}
	raw, err := io.ReadAll(io.LimitReader(file, 16<<20))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.MkdirAll(a.imgDir, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	sum := sha1.Sum(raw)
	hashKey := hex.EncodeToString(sum[:])
	a.imgMu.Lock()
	ix := loadImageIndex(a.imgDir)
	reused := ix.find(hashKey, a.imgDir)
	name := reused
	if name == "" {
		name = fmt.Sprintf("%s_%s_%03d%s", kind, time.Now().Format("060102150405"), randSuffix(), ext)
		if err := os.WriteFile(filepath.Join(a.imgDir, name), raw, 0o644); err != nil {
			a.imgMu.Unlock()
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		ix.add(hashKey, name)
		ix.save(a.imgDir)
	}
	a.imgMu.Unlock()
	if reused != "" {
		log.Printf("[upload] dedup hit=%s kind=%s bytes=%d", name, kind, hdr.Size)
	} else {
		log.Printf("[upload] name=%s kind=%s bytes=%d", name, kind, hdr.Size)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"src": "./images/" + name,
		"url": "/images/" + name,
		"alt": strings.TrimSuffix(hdr.Filename, filepath.Ext(hdr.Filename)),
	})
}

func randSuffix() int {
	return int(time.Now().UnixNano()%997) + 100
}

// ---------------- 打印页 ----------------
