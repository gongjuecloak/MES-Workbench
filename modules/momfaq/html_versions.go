package momfaq

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type htmlVersion struct {
	Number int    `json:"number"`
	Hash   string `json:"hash"`
	Size   int64  `json:"size"`
	Time   int64  `json:"time"`
	Author string `json:"author"`
	Source int    `json:"source"`
}

func htmlHash(b []byte) string               { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func (a *App) versionDir(name string) string { return filepath.Join(a.htmlDir, ".versions", name) }
func replaceHTMLFile(path string, data []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".faq-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(data)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// The index is staged before replacing the live file. A failed replacement
// leaves one unpublished entry, ignored on read and replaced on the next save.
func (a *App) htmlHistory(name string, raw []byte, mtime int64) ([]htmlVersion, error) {
	hash := htmlHash(raw)
	b, e := os.ReadFile(filepath.Join(a.versionDir(name), "index.json"))
	if os.IsNotExist(e) {
		return []htmlVersion{{1, hash, int64(len(raw)), mtime, "原始版本", 0}}, nil
	}
	var v []htmlVersion
	if e != nil || json.Unmarshal(b, &v) != nil || len(v) == 0 {
		return nil, fmt.Errorf("附件历史读取失败")
	}
	for i, x := range v {
		if x.Number != i+1 || len(x.Hash) != 64 {
			return nil, fmt.Errorf("版本索引异常")
		}
	}
	if len(v) > 1 && v[len(v)-1].Hash != hash {
		v = v[:len(v)-1]
	}
	if v[len(v)-1].Hash != hash {
		return nil, fmt.Errorf("附件与版本记录不一致，请核对文件")
	}
	return v, nil
}

func (a *App) versionBytes(name string, v htmlVersion) ([]byte, error) {
	b, e := os.ReadFile(filepath.Join(a.versionDir(name), strconv.Itoa(v.Number)+".bin"))
	if e != nil || htmlHash(b) != v.Hash {
		return nil, fmt.Errorf("历史版本缺失或校验失败")
	}
	return b, nil
}

func (a *App) handleHTMLVersions(w http.ResponseWriter, r *http.Request) {
	if requireRole(r, "admin") != nil {
		writeErr(w, 403, "仅管理员可管理附件版本")
		return
	}
	name := r.PathValue("name")
	if !reHTMLName.MatchString(name) {
		writeErr(w, 400, "附件名称无效")
		return
	}
	dir := a.versionDir(name)
	if r.Method == "POST" {
		if os.MkdirAll(dir, 0755) != nil {
			writeErr(w, 500, "无法创建版本目录")
			return
		}
		lock := filepath.Join(dir, "write.lock")
		if os.Mkdir(lock, 0700) != nil {
			writeErr(w, 409, "附件正在更新或目录不可写，请稍后刷新")
			return
		}
		defer os.Remove(lock)
	}
	path := filepath.Join(a.htmlDir, name)
	fi, e := os.Stat(path)
	if e != nil || !fi.Mode().IsRegular() {
		writeErr(w, 404, "附件不存在")
		return
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		writeErr(w, 500, "附件读取失败")
		return
	}
	versions, e := a.htmlHistory(name, raw, fi.ModTime().Unix())
	if e != nil {
		writeErr(w, 409, e.Error())
		return
	}
	current := versions[len(versions)-1]
	if r.Method == "GET" {
		w.Header().Set("Cache-Control", "no-store")
		if n := r.URL.Query().Get("preview"); n != "" {
			i, _ := strconv.Atoi(n)
			if i < 1 || i > len(versions) {
				writeErr(w, 404, "版本不存在")
				return
			}
			if i != current.Number {
				raw, e = a.versionBytes(name, versions[i-1])
				if e != nil {
					writeErr(w, 409, e.Error())
					return
				}
			}
			serveHTMLBytes(w, raw)
			return
		}
		writeJSON(w, 200, versions)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, (8<<20)+(64<<10))
	if r.ParseMultipartForm(8<<20) != nil {
		writeErr(w, 400, "请求无效或附件超过 8 MB")
		return
	}
	if r.FormValue("base") != strconv.Itoa(current.Number) || r.FormValue("hash") != current.Hash {
		writeErr(w, 409, "附件已更新，请刷新后重试")
		return
	}
	var next []byte
	source := 0
	if s := r.FormValue("restore"); s != "" {
		source, _ = strconv.Atoi(s)
		if source < 1 || source >= current.Number {
			writeErr(w, 400, "恢复版本无效")
			return
		}
		next, e = a.versionBytes(name, versions[source-1])
		if e != nil {
			writeErr(w, 409, e.Error())
			return
		}
	} else {
		file, h, err := r.FormFile("file")
		if err != nil {
			writeErr(w, 400, "请选择 HTML 文件")
			return
		}
		defer file.Close()
		ext := strings.ToLower(filepath.Ext(h.Filename))
		if (ext != ".html" && ext != ".htm") || h.Size < 1 || h.Size > 8<<20 {
			writeErr(w, 400, "请选择不超过 8 MB 的非空 HTML 文件")
			return
		}
		next, e = io.ReadAll(file)
		if e != nil {
			writeErr(w, 400, "读取上传文件失败")
			return
		}
	}
	hash := htmlHash(next)
	if hash == current.Hash {
		writeJSON(w, 200, map[string]bool{"changed": false})
		return
	}
	user, _ := currentUser(r)
	versions = append(versions, htmlVersion{current.Number + 1, hash, int64(len(next)), time.Now().Unix(), user.Name, source})
	index, _ := json.Marshal(versions)
	if replaceHTMLFile(filepath.Join(dir, strconv.Itoa(current.Number)+".bin"), raw) != nil || replaceHTMLFile(filepath.Join(dir, "index.json"), index) != nil || replaceHTMLFile(path, next) != nil {
		writeErr(w, 500, "版本保存失败，请检查目录权限并刷新")
		return
	}
	writeAudit(user.Name, user.Role, "html.version", fmt.Sprintf("%s v%d source=%d", name, len(versions), source))
	writeJSON(w, 200, map[string]bool{"changed": true})
}
