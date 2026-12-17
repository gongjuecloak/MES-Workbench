package momfaq

// 存储治理接口：一致性检查、修复、保存日志、审核发布记录。
// 所有实际读写都由 internal/service 完成，这里只做权限与 JSON 包装。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func (a *App) handleStorageVerify(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "viewer"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	rep, err := a.svc.Verify()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (a *App) handleStorageRepair(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	var body struct {
		Mode string `json:"mode"` // sync | mark | version
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不合法")
		return
	}
	mode := strings.TrimSpace(body.Mode)
	if mode == "" {
		mode = "sync"
	}
	res, err := a.svc.Repair(mode)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	name, role := actorOf(r)
	writeAudit(name, role, "storage.repair", "mode="+mode)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res, "meta": a.buildMeta()})
}

func (a *App) handleStorageLogs(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	logs, err := a.svc.SaveLogs(atoiDefault(r.URL.Query().Get("limit"), 50))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": logs})
}

func (a *App) handlePublishRecords(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "viewer"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	item := strings.TrimSpace(r.URL.Query().Get("item"))
	recs, err := a.svc.PublishRecords(item, atoiDefault(r.URL.Query().Get("limit"), 100))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": recs})
}
