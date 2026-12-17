package momfaq

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"momfaq/internal/model"
	"momfaq/internal/service"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var bundleAsset = regexp.MustCompile("^(images/[a-zA-Z0-9_.-]+[.](png|jpg|jpeg|webp|gif)|html/[a-zA-Z0-9_.-]+[.]html?)$")
var bundleKey = regexp.MustCompile("^[A-Za-z0-9_-]+$")

func readBundle(z *zip.Reader) (*model.State, map[string][]byte, error) {
	files := map[string][]byte{}
	left := int64(128 << 20)
	for _, entry := range z.File {
		n := entry.Name
		if n != "mom_faq_config.json" && !bundleAsset.MatchString(n) {
			continue
		}
		if _, ok := files[n]; ok || entry.UncompressedSize64 > uint64(left) {
			return nil, nil, errors.New("附件重名或解压内容超过 128 MB")
		}
		f, err := entry.Open()
		if err != nil {
			return nil, nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, left+1))
		f.Close()
		if err != nil || int64(len(data)) > left {
			return nil, nil, errors.New("无法读取附件 " + n)
		}
		files[n] = data
		left -= int64(len(data))
	}
	var st model.State
	if json.Unmarshal(files["mom_faq_config.json"], &st) != nil || len(st.Items) == 0 {
		return nil, nil, errors.New("请选择含 mom_faq_config.json 和问答的原始导出 ZIP")
	}
	delete(files, "mom_faq_config.json")
	if !bundleKey.MatchString(st.MasterLang) || !st.HasLang(st.MasterLang) {
		return nil, nil, errors.New("主语言无效")
	}
	for _, l := range st.Languages {
		if !bundleKey.MatchString(l.Code) {
			return nil, nil, errors.New("语言代码无效")
		}
	}
	seen := map[string]bool{}
	for _, it := range st.Items {
		if !bundleKey.MatchString(it.ID) || seen[it.ID] || strings.TrimSpace(it.TranslationOf(st.MasterLang).Q) == "" {
			return nil, nil, errors.New("问题编号重复、无效或缺少主语言标题")
		}
		seen[it.ID] = true
		for lang := range it.Translations {
			if !st.HasLang(lang) {
				return nil, nil, errors.New("未定义的语言 " + lang)
			}
		}
	}
	st.Trash = nil
	st.Normalize()
	return &st, files, nil
}
func mergeFAQBundle(dst, src *model.State) (added, skipped int) {
	if len(dst.Items) == 0 && len(dst.Trash) == 0 {
		*dst = *src
		return len(src.Items), 0
	}
	for _, l := range src.Languages {
		if !dst.HasLang(l.Code) {
			dst.Languages = append(dst.Languages, l)
		}
	}
	for _, v := range src.Categories {
		if !slices.Contains(dst.Categories, v) {
			dst.Categories = append(dst.Categories, v)
		}
	}
	for _, v := range src.TagLibrary {
		if !slices.Contains(dst.TagLibrary, v) {
			dst.TagLibrary = append(dst.TagLibrary, v)
		}
	}
	ids := map[string]bool{}
	questions := map[string]bool{}
	for _, it := range dst.Items {
		ids[it.ID] = true
		questions[strings.TrimSpace(it.TranslationOf(src.MasterLang).Q)] = true
	}
	for _, v := range dst.Trash {
		ids[v.Item.ID] = true
	}
	for _, it := range src.Items {
		if ids[it.ID] || questions[strings.TrimSpace(it.TranslationOf(src.MasterLang).Q)] {
			skipped++
			continue
		}
		dst.Items = append(dst.Items, it)
		added++
	}
	return
}
func (a *App) handleBundle(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
	f, h, err := r.FormFile("file")
	if err != nil {
		writeErr(w, 400, "请选择 100 MB 以内的 ZIP")
		return
	}
	defer f.Close()
	z, err := zip.NewReader(f, h.Size)
	if err != nil {
		writeErr(w, 400, "ZIP 文件无法打开")
		return
	}
	src, files, err := readBundle(z)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st, ok := a.loadStateOrFail(w)
	if !ok {
		return
	}
	added, skipped := mergeFAQBundle(st, src)
	pending := map[string][]byte{}
	for name, data := range files {
		p := filepath.Join(a.dataDir, filepath.FromSlash(name))
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			writeErr(w, 400, "无效附件名")
			return
		}
		old, e := os.ReadFile(p)
		if os.IsNotExist(e) {
			pending[p] = data
			continue
		}
		if e != nil || !bytes.Equal(old, data) {
			writeErr(w, 409, fmt.Sprintf("附件冲突，未覆盖 %s", name))
			return
		}
	}
	for p, data := range pending {
		out, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			writeErr(w, 500, e.Error())
			return
		}
		_, e = out.Write(data)
		closeErr := out.Close()
		if e != nil || closeErr != nil {
			os.Remove(p)
			writeErr(w, 500, "附件保存失败")
			return
		}
	}
	if added > 0 {
		a.setActor(r)
		name, role := actorOf(r)
		if _, err = a.persistState(st, service.SaveOptions{Actor: name, Role: role, Kind: "import", Summary: "合并 FAQ 导出包"}); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	log.Printf("[import-bundle] added=%d skipped=%d assets=%d", added, skipped, len(pending))
	writeJSON(w, 200, map[string]int{"added": added, "skipped": skipped, "assets": len(pending)})
}
