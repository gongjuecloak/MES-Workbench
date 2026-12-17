package momfaq

// 分享页埋点与「内容缺口」面板：
//   POST /api/share/track  匿名上报（无需工作台口令，分享页的读者没有账号）
//   GET  /api/share/stats  编辑端拉取统计（editor 即可看）

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

func (a *App) handleShareTrack(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		Kind   string `json:"kind"` // search | view | feedback
		Kw     string `json:"kw"`
		ItemID string `json:"itemId"`
		Lang   string `json:"lang"`
		Ok     *bool  `json:"ok"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ok := body.Ok != nil && *body.Ok
	switch body.Kind {
	case "search":
		body.Kw = strings.TrimSpace(body.Kw)
		if len([]rune(body.Kw)) > 80 {
			body.Kw = string([]rune(body.Kw)[:80])
		}
		if body.Kw == "" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
	case "view", "feedback":
		if body.ItemID == "" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, "未知事件类型")
		return
	}
	if err := a.st.AddShareEvent(body.Kind, body.Kw, body.ItemID, body.Lang, ok); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleShareStats(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	st, err := a.st.ShareStats()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 顺手把零结果关键词映射成「已存在的相似条目数」，帮助判断是真缺口还是表述不同
	zero := []map[string]any{}
	for _, k := range st.ZeroKw {
		hits, _ := a.st.Search(k.Kw, 3)
		zero = append(zero, map[string]any{"kw": k.Kw, "n": k.N, "similar": len(hits)})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"zeroKw": zero, "topKw": st.TopKw, "views": st.Views, "feedback": st.Feedback,
		"total": st.Total, "generatedAt": time.Now().Format("2006-01-02 15:04"),
	})
}
