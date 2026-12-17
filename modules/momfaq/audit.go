package momfaq

// 审计日志：所有写操作记一行 JSONL（谁、何时、做了什么），管理员可查。
// 文件放 data/audit.log，跟内容目录走，天然进备份。

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"momfaq/internal/store"
)

type AuditEntry struct {
	Time string `json:"time"`
	User string `json:"user"`
	Role string `json:"role"`
	Act  string `json:"act"`  // POST /api/state 之类的摘要
	Path string `json:"path"` // 脱敏后的完整 URI
}

type Audit struct {
	mu    sync.Mutex
	path  string
	store *store.Store
}

func newAudit(st *store.Store, dataDir string) *Audit {
	return &Audit{path: filepath.Join(dataDir, "audit.log"), store: st}
}

var auditSkipPrefixes = []string{
	"/api/rev", "/api/events", "/api/health", "/api/share/track", "/api/search", "/api/me",
	// 保存走 handleSaveState 里的细粒度摘要（新增/修改/删除了哪些 ID），不再记一条裸 URI
	"/api/state",
	// 这些接口内部会写更具体的审计，避免一条操作记两遍。
	"/api/history/restore", "/api/revisions/restore", "/api/storage/repair", "/api/relations",
}

func auditRequest(u User, r *http.Request) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return
	}
	for _, p := range auditSkipPrefixes {
		if strings.HasPrefix(r.URL.Path, p) {
			return
		}
	}
	writeAudit(u.Name, u.Role, r.Method+" "+r.URL.Path, safeRequestURI(r))
}

// write 先写 SQLite（事实来源），再追加 audit.log（可移植副本）。
// 文件写失败不影响审计生效，只记日志。
func (a *Audit) write(user, role, act, detail string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := AuditEntry{Time: time.Now().Format("2006-01-02 15:04:05"), User: user, Role: role, Act: act, Path: detail}
	if a.store != nil {
		if err := a.store.AddAudit(user, role, act, detail); err != nil {
			log.Printf("[audit] 写入数据库失败: %v", err)
		}
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// ImportLegacy 首次升级时把旧 audit.log 导入数据库。
func (a *Audit) ImportLegacy() {
	if a.store == nil {
		return
	}
	f, err := os.Open(a.path)
	if err != nil {
		return
	}
	defer f.Close()
	rows := []store.AuditRow{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 512*1024)
	for sc.Scan() {
		var e AuditEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			rows = append(rows, store.AuditRow{Time: e.Time, User: e.User, Role: e.Role, Act: e.Act, Detail: e.Path})
		}
	}
	if n, err := a.store.ImportAuditIfEmpty(rows); err == nil && n > 0 {
		log.Printf("[audit] 已将 %d 条历史审计导入 SQLite", n)
	}
}

var globalAudit *Audit

func writeAudit(user, role, act, detail string) {
	if globalAudit != nil {
		globalAudit.write(user, role, act, detail)
	}
}

// handleAudit 管理员查看最近的操作记录。
func (a *App) handleAudit(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	limit := 400
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 2000 {
			limit = n
		}
	}
	rows, err := a.st.Audits(limit, strings.TrimSpace(r.URL.Query().Get("q")))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	entries := make([]AuditEntry, 0, len(rows))
	for _, r0 := range rows {
		entries = append(entries, AuditEntry{Time: r0.Time, User: r0.User, Role: r0.Role, Act: r0.Act, Path: r0.Detail})
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// handleAuditExport 导出全部审计记录为 CSV（带 BOM，Excel 直接打开不乱码）。
func (a *App) handleAuditExport(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	rows, err := a.st.AllAudits()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(rows) == 0 {
		writeErr(w, http.StatusNotFound, "还没有审计记录")
		return
	}
	csvEscape := func(s string) string {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		if strings.ContainsAny(s, ",\"\n") {
			return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
		}
		return s
	}
	var b strings.Builder
	b.WriteString("\uFEFF") // UTF-8 BOM
	b.WriteString("时间,用户,角色,操作,详情\n")
	for _, e := range rows {
		b.WriteString(csvEscape(e.Time) + "," + csvEscape(e.User) + "," + csvEscape(e.Role) + "," +
			csvEscape(e.Act) + "," + csvEscape(e.Detail) + "\n")
	}
	name := "audit-" + time.Now().Format("20060102_150405") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	io.WriteString(w, b.String())
	name2, _ := actorOf(r)
	writeAudit(name2, "admin", "audit.export", fmt.Sprintf("导出 %d 条审计记录", len(rows)))
}

// List only the configured production accounts.
func (a *App) handleUsers(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	a.admins.mu.RLock()
	defer a.admins.mu.RUnlock()
	name, _ := actorOf(r)
	a.admins.respond(w, name)
}

func actorOf(r *http.Request) (name, role string) {
	if u, ok := currentUser(r); ok {
		return u.Name, u.Role
	}
	return "未知", ""
}
