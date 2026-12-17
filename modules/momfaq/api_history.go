package momfaq

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"momfaq/internal/content"
	"momfaq/internal/model"
	"momfaq/internal/service"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// 新增后缀 _2/_3 是同一秒内多次保存的避让；旧快照仍匹配。
	reSnapshotName = regexp.MustCompile(`^\d{8}_\d{6}(_\d+)?$`)
	// 快照里正文的相对路径是 <lang>/<id>.md（没有 content/ 前缀）。
	reSnapshotFile = regexp.MustCompile(`^([A-Za-z0-9_-]+)/([A-Za-z0-9_.-]+)\.md$`)
)

type historySnapshot struct {
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
	User      string `json:"user,omitempty"`
	Role      string `json:"role,omitempty"`
}

// snapshotMeta 是快照目录里的 _meta.json：记录这次保存是谁做的。
type snapshotMeta struct {
	User string `json:"user"`
	Role string `json:"role"`
	At   string `json:"at"`
}

type historyFile struct {
	File   string `json:"file"`
	Status string `json:"status"` // changed | added | removed | same
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

func (a *App) historyDirSafe(name string) (string, bool) {
	if !reSnapshotName.MatchString(name) || strings.Contains(name, "..") {
		return "", false
	}
	p := filepath.Join(a.historyDir, name)
	fi, err := os.Stat(p)
	if err != nil || !fi.IsDir() {
		return "", false
	}
	return p, true
}

// skipHistRel 快照目录里的非内容文件：元信息与 _after/（保存后版本）不参与对比 / 恢复。
func skipHistRel(rel string) bool {
	return rel == "_meta.json" || rel == "_after" || strings.HasPrefix(rel, "_after/")
}

func (a *App) handleHistoryList(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(a.historyDir)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []historySnapshot{}})
		return
	}
	out := []historySnapshot{}
	for _, e := range entries {
		if !e.IsDir() || !reSnapshotName.MatchString(e.Name()) {
			continue
		}
		s := historySnapshot{Name: e.Name(), CreatedAt: e.Name()}
		if t, err := time.ParseInLocation("20060102_150405", e.Name(), time.Local); err == nil {
			s.CreatedAt = t.Format("2006-01-02 15:04:05")
		}
		_ = filepath.WalkDir(filepath.Join(a.historyDir, e.Name()), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(filepath.Join(a.historyDir, e.Name()), p)
			if skipHistRel(filepath.ToSlash(rel)) {
				return nil
			}
			s.Files++
			if fi, err := d.Info(); err == nil {
				s.Bytes += fi.Size()
			}
			return nil
		})
		if raw, err := os.ReadFile(filepath.Join(a.historyDir, e.Name(), "_meta.json")); err == nil {
			var m snapshotMeta
			if json.Unmarshal(raw, &m) == nil {
				s.User, s.Role = m.User, m.Role
			}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// handleHistoryPreview 对比快照内容，返回逐文件的状态与片段。三种模式：
//   - mode=batch（默认）：本次保存的完整变更集 —— before=快照根（保存前），after=_after/（保存后）。
//     老快照没有 _after 的文件退回用当前内容。
//   - mode=current：与当前内容目录对比。
//   - vs=<快照名>：与另一个快照对比。
func (a *App) handleHistoryPreview(w http.ResponseWriter, r *http.Request) {
	dir, ok := a.historyDirSafe(r.URL.Query().Get("at"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "快照不存在或名称不合法")
		return
	}
	mode := r.URL.Query().Get("mode")
	compareDir := a.cs.Dir()
	compareLabel := "current"
	useBatch := false
	if vs := r.URL.Query().Get("vs"); vs != "" {
		d2, ok2 := a.historyDirSafe(vs)
		if !ok2 {
			writeErr(w, http.StatusBadRequest, "对比目标快照不存在或名称不合法")
			return
		}
		compareDir = d2
		compareLabel = vs
	} else if mode == "batch" {
		useBatch = true
		compareLabel = "batch"
	}
	clip := 4000
	if v := r.URL.Query().Get("clip"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 20000 {
			clip = n
		}
	}
	// compare 集合：batch 模式下是「快照根 ∪ _after」，其余是对比目录的 md/taxonomy
	compare := map[string]string{}
	_ = filepath.WalkDir(compareDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "_meta.json" {
			return nil
		}
		name := d.Name()
		if name != "_taxonomy.json" && !strings.HasSuffix(name, ".md") {
			return nil
		}
		rel, _ := filepath.Rel(compareDir, p)
		if raw, err := os.ReadFile(p); err == nil {
			compare[filepath.ToSlash(rel)] = string(raw)
		}
		return nil
	})
	if useBatch {
		// 保存后的版本覆盖进 compare；快照里没有的文件（本次新增）从这里来
		afterDir := filepath.Join(dir, "_after")
		_ = filepath.WalkDir(afterDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(afterDir, p)
			if raw, err := os.ReadFile(p); err == nil {
				compare[filepath.ToSlash(rel)] = string(raw)
			}
			return nil
		})
	}
	before := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if skipHistRel(filepath.ToSlash(rel)) {
			return nil
		}
		if raw, err := os.ReadFile(p); err == nil {
			before[filepath.ToSlash(rel)] = string(raw)
		}
		return nil
	})
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range compare {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	out := []historyFile{}
	for _, k := range names {
		b, hasB := before[k]
		cur, hasC := compare[k]
		f := historyFile{File: k}
		switch {
		case !hasC:
			f.Status = "removed"
		case !hasB:
			f.Status = "added"
		case b == cur:
			f.Status = "same"
		default:
			f.Status = "changed"
		}
		if f.Status != "same" {
			f.Before, f.After = clipText(b, clip), clipText(cur, clip)
		}
		out = append(out, f)
	}
	writeJSON(w, http.StatusOK, map[string]any{"at": r.URL.Query().Get("at"), "vs": compareLabel, "files": out})
}

func clipText(s string, n int) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if len(s) > n {
		return s[:n] + "\n…（已截断）"
	}
	return s
}

// handleHistoryRestore 从历史快照恢复正文。
//
// v6 起恢复不再直接覆盖文件：它把快照里的正文并入当前状态，再走内容保存服务，
// 因此每次恢复都会产生新的版本号与新快照，旧历史永远不会被删除或覆盖。
// 结构化字段（分类 / 标签 / 状态 / 负责人）不从快照回滚——它们的事实来源是数据库。
func (a *App) handleHistoryRestore(w http.ResponseWriter, r *http.Request) {
	var body struct {
		At      string   `json:"at"`
		Mode    string   `json:"mode"`    // patch(默认) | strict
		Files   []string `json:"files"`   // 可选：只恢复这些文件
		Confirm string   `json:"confirm"` // 兼容旧前端；strict 不再删除文件
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不合法")
		return
	}
	mode := body.Mode
	if mode == "" {
		mode = "patch"
	}
	if mode != "patch" && mode != "strict" {
		writeErr(w, http.StatusBadRequest, "mode 只支持 patch / strict")
		return
	}
	dir, ok := a.historyDirSafe(body.At)
	if !ok {
		writeErr(w, http.StatusBadRequest, "快照不存在或名称不合法")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	backupPath := filepath.Join(a.dataDir, "backups", "before-history-"+time.Now().Format("20060102_150405")+".zip")
	if err := os.MkdirAll(filepath.Dir(backupPath), 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, _, err := backupTo(a.dataDir, backupPath); err != nil {
		writeErr(w, http.StatusInternalServerError, "恢复前备份失败: "+err.Error())
		return
	}

	wanted := map[string]bool{}
	for _, f := range body.Files {
		wanted[filepath.ToSlash(f)] = true
	}
	st, err := a.svc.Load()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	prev := st
	restored := []string{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if skipHistRel(rel) || !strings.HasSuffix(rel, ".md") {
			return nil
		}
		if len(wanted) > 0 && !wanted[rel] {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		parts := strings.SplitN(rel, "/", 2)
		if len(parts) != 2 {
			return nil
		}
		lang := parts[0]
		id := strings.TrimSuffix(parts[1], ".md")
		doc, err := content.DecodeBody(raw, lang, id)
		if err != nil {
			return nil
		}
		idx := -1
		for i := range st.Items {
			if st.Items[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			// 快照里的条目现在不存在：按最小元数据恢复，历史正文不丢。
			st.Items = append(st.Items, model.Item{
				ID: id, Category: "未分类", Tags: []string{},
				Translations: map[string]model.Translation{},
			})
			idx = len(st.Items) - 1
		}
		it := &st.Items[idx]
		tr := it.Translations[lang]
		tr.Q, tr.A, tr.QImages = doc.Q, doc.A, doc.QImages
		if tr.Status == "" {
			tr.Status = "draft"
		}
		it.Translations[lang] = tr
		restored = append(restored, rel)
		return nil
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取快照文件失败: "+err.Error())
		return
	}
	if len(wanted) > 0 && len(restored) == 0 {
		writeErr(w, http.StatusNotFound, "快照里没有指定的文件")
		return
	}
	name, role := actorOf(r)
	summary := fmt.Sprintf("从历史快照 %s 恢复 %d 个正文文件", body.At, len(restored))
	if _, err := a.svc.Save(st, service.SaveOptions{
		Actor: name, Role: role, Summary: summary, Kind: "restore", Force: true,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "恢复失败: "+err.Error())
		return
	}
	fresh, _ := a.svc.Load()
	if fresh != nil {
		a.recordActivities(r, prev, fresh, fmt.Sprintf("从快照 %s 恢复", body.At), false)
	}
	writeAudit(name, role, "history.restore", fmt.Sprintf("at=%s 恢复 %d 个文件（生成新版本）", body.At, len(restored)))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "at": body.At, "mode": mode, "restored": restored,
		"backup": backupPath, "note": "恢复已生成新的历史版本，原历史保持不变",
		"state": fresh, "meta": a.buildMeta(),
	})
}

// handleValidate 做服务端结构体检：补充前端质检看不到的格式 / 断链 / 重复问题。
func (a *App) handleValidate(w http.ResponseWriter, r *http.Request) {
	a.ensureIndex()
	type issue struct {
		Kind   string `json:"kind"`
		ItemID string `json:"itemId,omitempty"`
		Lang   string `json:"lang,omitempty"`
		Detail string `json:"detail"`
	}
	out := []issue{}
	if docIssues, err := a.cs.VerifyDocs(); err == nil {
		for _, s := range docIssues {
			out = append(out, issue{Kind: "结构", Detail: s})
		}
	} else {
		out = append(out, issue{Kind: "结构", Detail: "读取内容目录失败: " + err.Error()})
	}
	if rep, err := a.svc.Verify(); err == nil {
		for _, is := range rep.Issues {
			out = append(out, issue{Kind: "存储一致性", ItemID: is.ItemID, Lang: is.Lang,
				Detail: is.Kind + " " + is.Path + " " + is.Detail})
		}
	} else {
		out = append(out, issue{Kind: "存储一致性", Detail: "检查失败: " + err.Error()})
	}
	st, err := a.svc.Load()
	if err == nil {
		seen := map[string]bool{}
		for _, it := range st.Items {
			if seen[it.ID] {
				out = append(out, issue{Kind: "重复ID", ItemID: it.ID, Detail: it.ID})
			}
			seen[it.ID] = true
			tr, ok := it.Translations[st.MasterLang]
			if !ok || strings.TrimSpace(tr.Q) == "" {
				out = append(out, issue{Kind: "缺主语言", ItemID: it.ID, Lang: st.MasterLang, Detail: it.ID})
			}
		}
		rep := a.assetReport()
		for _, b := range rep.BrokenHTML {
			out = append(out, issue{Kind: "附件断链", ItemID: b.ItemID, Lang: b.Lang, Detail: b.Src})
		}
		for _, o := range rep.Orphans {
			out = append(out, issue{Kind: "孤儿图片", Detail: o})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"issues": out})
}
