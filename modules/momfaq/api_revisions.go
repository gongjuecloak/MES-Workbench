package momfaq

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"momfaq/internal/store"
)

// revisionEntry 一条知识某个语种的一次版本记录。
//
// v6 起版本元数据来自 SQLite 的 revisions 表，正文来自不可变的历史快照文件；
// 「current」是当前正文与最新版本不一致时额外展示的一行。
type revisionEntry struct {
	Name      string `json:"name"` // v<版本号> / current
	VersionNo int    `json:"versionNo,omitempty"`
	VersionID int64  `json:"versionId,omitempty"`
	At        string `json:"at"`
	Actor     string `json:"actor,omitempty"`
	Role      string `json:"role,omitempty"`
	Lang      string `json:"lang"`
	Bytes     int    `json:"bytes"`
	First     bool   `json:"first"`
	Current   bool   `json:"current"`
	Summary   string `json:"summary,omitempty"`
	Kind      string `json:"kind,omitempty"`
}

func revName(v int) string { return "v" + strconv.Itoa(v) }

func fmtRevTime(s string) string {
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Local().Format("2006-01-02 15:04:05")
	}
	return s
}

func (a *App) handleRevisions(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "viewer"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "缺少 id")
		return
	}
	lang := strings.TrimSpace(r.URL.Query().Get("lang"))
	limit := atoiDefault(r.URL.Query().Get("limit"), 100)
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	list, total, err := a.svc.Revisions(store.RevisionFilter{ItemID: id, Lang: lang, Limit: limit})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]revisionEntry, 0, len(list)+1)
	langs := map[string]bool{}
	for i := range list {
		rv := list[i]
		out = append(out, revisionEntry{
			Name: revName(rv.VersionNo), VersionNo: rv.VersionNo, VersionID: rv.ID,
			At: fmtRevTime(rv.CreatedAt), Actor: rv.Actor, Role: rv.Role, Lang: rv.Lang,
			Bytes: int(rv.Bytes), First: rv.VersionNo == 1, Summary: rv.Summary, Kind: rv.Kind,
		})
		langs[rv.Lang] = true
	}
	// 当前正文尚未形成新版本（例如被外部编辑且还没同步）时，补一条 current。
	wantLangs := []string{}
	if lang != "" {
		wantLangs = []string{lang}
	} else {
		for l := range langs {
			wantLangs = append(wantLangs, l)
		}
		if st, err := a.svc.Load(); err == nil {
			for _, l := range st.Languages {
				if !langs[l.Code] {
					wantLangs = append(wantLangs, l.Code)
				}
			}
		}
	}
	current := 0
	for _, code := range wantLangs {
		body, ok := a.svc.CurrentBody(id, code)
		if !ok {
			continue
		}
		latest := latestRevisionOf(list, code)
		if latest != nil && latest.ContentHash == body.Hash {
			continue
		}
		out = append(out, revisionEntry{
			Name: "current", At: time.Now().Format("2006-01-02 15:04:05"),
			Lang: code, Bytes: int(body.Bytes), Current: true, First: latest == nil,
		})
		current++
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "langs": sortedLangs(langs), "total": total + current})
}

func sortedLangs(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for l := range m {
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}

func latestRevisionOf(list []store.Revision, lang string) *store.Revision {
	var best *store.Revision
	for i := range list {
		if list[i].Lang != lang {
			continue
		}
		if best == nil || list[i].VersionNo > best.VersionNo {
			best = &list[i]
		}
	}
	return best
}

func (a *App) handleRevisionDiff(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "viewer"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	q := r.URL.Query()
	id := strings.TrimSpace(q.Get("id"))
	name := strings.TrimSpace(q.Get("name"))
	lang := strings.TrimSpace(q.Get("lang"))
	if id == "" || name == "" {
		writeErr(w, http.StatusBadRequest, "缺少 id 或 name")
		return
	}
	if name == "current" {
		body, ok := a.svc.CurrentBody(id, lang)
		if !ok {
			writeErr(w, http.StatusNotFound, "当前没有该语种的正文")
			return
		}
		before := ""
		if list, _, err := a.svc.Revisions(store.RevisionFilter{ItemID: id, Lang: lang, Limit: 1}); err == nil && len(list) > 0 {
			if _, raw, err := a.svc.RevisionContent(list[0].ID); err == nil {
				before = string(raw)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"name": "current", "at": time.Now().Format("2006-01-02 15:04:05"),
			"lang": lang, "before": before, "after": string(encodeRevisionBody(body.Q, body.A)),
			"created": before == "",
		})
		return
	}
	version, _ := strconv.Atoi(strings.TrimPrefix(name, "v"))
	var rev *store.Revision
	var raw []byte
	var err error
	if version > 0 {
		rev, raw, err = a.svc.RevisionContentByNo(id, lang, version)
	} else if vid, e := strconv.ParseInt(name, 10, 64); e == nil {
		rev, raw, err = a.svc.RevisionContent(vid)
	}
	if err != nil || rev == nil {
		writeErr(w, http.StatusNotFound, "版本不存在")
		return
	}
	before := ""
	if prev, prevRaw, e := a.svc.RevisionContentByNo(id, rev.Lang, rev.VersionNo-1); e == nil && prev != nil {
		before = string(prevRaw)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": revName(rev.VersionNo), "at": fmtRevTime(rev.CreatedAt),
		"actor": rev.Actor, "lang": rev.Lang, "before": before, "after": string(raw),
		"created": rev.VersionNo == 1, "summary": rev.Summary,
	})
}

func encodeRevisionBody(q, a string) []byte {
	q = strings.ReplaceAll(strings.ReplaceAll(q, "\r", ""), "\n", " ")
	return []byte(fmt.Sprintf("---\nq: %s\n---\n\n%s\n", q, strings.TrimRight(a, "\n")))
}

// handleRevisionRestore 把某条历史版本恢复成新版本（不覆盖、不删除旧历史）。
func (a *App) handleRevisionRestore(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	var body struct {
		VersionID int64  `json:"versionId"`
		ItemID    string `json:"itemId"`
		Lang      string `json:"lang"`
		Version   int    `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不合法")
		return
	}
	id := body.VersionID
	if id == 0 {
		if body.ItemID == "" || body.Version <= 0 {
			writeErr(w, http.StatusBadRequest, "缺少 versionId，或 itemId + version")
			return
		}
		rev, _, err := a.svc.RevisionContentByNo(body.ItemID, body.Lang, body.Version)
		if err != nil || rev == nil {
			writeErr(w, http.StatusNotFound, "版本不存在")
			return
		}
		id = rev.ID
	}
	name, role := actorOf(r)
	prev, _ := a.svc.Load()
	st, rev, err := a.svc.RestoreRevision(id, name, role)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if prev != nil {
		a.recordActivities(r, prev, st, fmt.Sprintf("恢复至版本 v%d", rev.VersionNo), false)
	}
	writeAudit(name, role, "revision.restore", fmt.Sprintf("%s/%s ← v%d（生成新版本）", rev.ItemID, rev.Lang, rev.VersionNo))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "state": st, "meta": a.buildMeta(),
		"restoredFrom": map[string]any{"itemId": rev.ItemID, "lang": rev.Lang, "version": rev.VersionNo},
	})
}
