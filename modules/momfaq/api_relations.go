package momfaq

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// handleRelations 知识关联的读写。关系存 SQLite，正文与分类不受影响。
func (a *App) handleRelations(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "viewer"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	switch r.Method {
	case http.MethodGet:
		item := strings.TrimSpace(r.URL.Query().Get("item"))
		if item == "" {
			writeErr(w, http.StatusBadRequest, "缺少 item")
			return
		}
		rels, err := a.st.ListRelations(item)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": rels})
	case http.MethodPost:
		if err := requireRole(r, "editor"); err != nil {
			writeErr(w, http.StatusForbidden, err.Error())
			return
		}
		var body struct {
			ItemID string `json:"itemId"`
			ToID   string `json:"toId"`
			Kind   string `json:"kind"`
			Action string `json:"action"` // add | remove
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "请求体不合法")
			return
		}
		body.ItemID = strings.TrimSpace(body.ItemID)
		body.ToID = strings.TrimSpace(body.ToID)
		if body.ItemID == "" || body.ToID == "" || body.ItemID == body.ToID {
			writeErr(w, http.StatusBadRequest, "需要两条不同的知识")
			return
		}
		ok1, _ := a.st.ItemExists(body.ItemID)
		ok2, _ := a.st.ItemExists(body.ToID)
		if !ok1 || !ok2 {
			writeErr(w, http.StatusNotFound, "知识不存在")
			return
		}
		name, role := actorOf(r)
		if body.Action == "remove" {
			if err := a.st.RemoveRelation(body.ItemID, body.ToID, body.Kind); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeAudit(name, role, "relation.remove", body.ItemID+" → "+body.ToID)
		} else {
			rels, _ := a.st.ListRelations(body.ItemID)
			out := 0
			for _, x := range rels {
				if x.FromID == body.ItemID {
					out++
				}
			}
			if out >= 20 {
				writeErr(w, http.StatusBadRequest, "单条知识最多关联 20 条")
				return
			}
			if err := a.st.AddRelation(body.ItemID, body.ToID, body.Kind, name); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeAudit(name, role, "relation.add", body.ItemID+" → "+body.ToID)
		}
		rels, _ := a.st.ListRelations(body.ItemID)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": rels})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "只支持 GET / POST")
	}
}
