package momfaq

// 文件库：HTML 附件的统一管理入口。
//   GET  /api/html/list  保留原样（兼容旧弹窗）
//   GET  /api/html/lib   库视图：文件 + 被引用次数
//   POST /api/html/delete 删除文件（被引用时需 force，或先解除引用）

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"momfaq/internal/docs"
)

type LibItem struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Title   string `json:"title"`
	Size    int64  `json:"size"`
	Mtime   int64  `json:"mtime"`
	Refs    int    `json:"refs"` // 被多少条问答引用（跨语种计 1）
}

// htmlRefCounts 统计每个附件名被多少条目引用（一条目多语种引用只算一次）。
func (a *App) htmlRefCounts() map[string]int {
	st, err := a.svc.Load()
	if err != nil {
		return map[string]int{}
	}
	perItem := map[string]map[string]bool{}
	count := func(itemID, answer string) {
		for _, n := range docs.HTMLAttachRefs(answer) {
			if perItem[itemID] == nil {
				perItem[itemID] = map[string]bool{}
			}
			perItem[itemID][n] = true
		}
	}
	for i := range st.Items {
		for _, tr := range st.Items[i].Translations {
			count(st.Items[i].ID, tr.A)
		}
	}
	out := map[string]int{}
	for _, refs := range perItem {
		for n := range refs {
			out[n]++
		}
	}
	return out
}

func (a *App) handleHTMLLib(w http.ResponseWriter, r *http.Request) {
	refs := a.htmlRefCounts()
	entries, _ := os.ReadDir(a.htmlDir)
	out := []LibItem{}
	for _, e := range entries {
		if e.IsDir() || !reHTMLName.MatchString(e.Name()) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		version := 0
		title := e.Name()
		if raw, err := os.ReadFile(filepath.Join(a.htmlDir, e.Name())); err == nil {
			if v, err := a.htmlHistory(e.Name(), raw, fi.ModTime().Unix()); err == nil {
				version = len(v)
			}
			if t := htmlTitle(raw); t != "" {
				title = t
			}
		}
		out = append(out, LibItem{
			Version: version, Name: e.Name(), Title: title, Size: fi.Size(),
			Mtime: fi.ModTime().Unix(), Refs: refs[e.Name()],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Refs != out[j].Refs {
			return out[i].Refs > out[j].Refs
		}
		return out[i].Mtime > out[j].Mtime
	})
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (a *App) handleHTMLDelete(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	var body struct {
		Name  string `json:"name"`
		Force bool   `json:"force"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Name = filepath.Base(strings.TrimSpace(body.Name))
	if !reHTMLName.MatchString(body.Name) {
		writeErr(w, http.StatusBadRequest, "非法文件名")
		return
	}
	if !body.Force {
		if n := a.htmlRefCounts()[body.Name]; n > 0 {
			writeErr(w, http.StatusConflict, "该页面正被 "+strconv.Itoa(n)+" 条问答引用；确认要连引用一起清掉请带 force=true")
			return
		}
	}
	if err := os.Remove(filepath.Join(a.htmlDir, body.Name)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if u, ok := currentUser(r); ok {
		writeAudit(u.Name, u.Role, "html.delete", body.Name)
	}
	log.Printf("[html-lib] deleted %s", body.Name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
