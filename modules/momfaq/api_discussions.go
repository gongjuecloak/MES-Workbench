package momfaq

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"momfaq/internal/store"
)

// 讨论：知识的「讨论页」，与正文分开存储，权限与 Wiki 一致。
//   - viewer 只能读
//   - editor/admin 可以发起主题、回复
//   - 作者本人或 admin 可以标记已解决 / 删除

func (a *App) handleDiscussions(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "viewer"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	q := r.URL.Query()
	items, err := a.st.ListDiscussions(strings.TrimSpace(q.Get("item")), strings.TrimSpace(q.Get("status")),
		atoiDefault(q.Get("limit"), 100))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	open, resolved, _ := a.st.DiscussionStats(strings.TrimSpace(q.Get("item")))
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "open": open, "resolved": resolved})
}

func (a *App) handleCreateDiscussion(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, "只有编辑者及以上可以发起讨论")
		return
	}
	var body struct {
		ItemID  string `json:"itemId"`
		Lang    string `json:"lang"`
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	body.ItemID = strings.TrimSpace(body.ItemID)
	body.Title = strings.TrimSpace(body.Title)
	body.Content = strings.TrimSpace(body.Content)
	if body.ItemID == "" || body.Title == "" {
		writeErr(w, http.StatusBadRequest, "讨论标题与所属知识不能为空")
		return
	}
	name, _ := actorOf(r)
	if name == "" {
		name = "本机用户"
	}
	if len([]rune(body.Title)) > 120 {
		writeErr(w, http.StatusBadRequest, "标题请控制在 120 字以内")
		return
	}
	id, err := a.st.CreateDiscussion(store.Discussion{
		ItemID: body.ItemID, Lang: body.Lang, Title: body.Title,
		Content: body.Content, CreatedBy: name,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (a *App) handleReplyDiscussion(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, "只有编辑者及以上可以回复")
		return
	}
	var body struct {
		ID      int64  `json:"id"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	body.Content = strings.TrimSpace(body.Content)
	if body.ID == 0 || body.Content == "" {
		writeErr(w, http.StatusBadRequest, "缺少讨论 ID 或内容为空")
		return
	}
	if _, err := a.st.GetDiscussion(body.ID); err != nil {
		writeErr(w, http.StatusNotFound, "讨论不存在")
		return
	}
	name, _ := actorOf(r)
	if name == "" {
		name = "本机用户"
	}
	reply, err := a.st.AddReply(body.ID, body.Content, name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reply": reply})
}

func (a *App) handleDiscussionStatus(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	var body struct {
		ID     int64  `json:"id"`
		Status string `json:"status"` // open | resolved
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if body.Status != "open" && body.Status != "resolved" {
		writeErr(w, http.StatusBadRequest, "状态只能是 open 或 resolved")
		return
	}
	d, err := a.st.GetDiscussion(body.ID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "讨论不存在")
		return
	}
	// 只有作者或管理员能改变状态
	name, role := actorOf(r)
	if role != "admin" && d.CreatedBy != name {
		writeErr(w, http.StatusForbidden, "只有发起人或管理员可以改变讨论状态")
		return
	}
	if err := a.st.SetDiscussionStatus(body.ID, body.Status); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleDeleteDiscussion(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	var body struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || body.ID == 0 {
		writeErr(w, http.StatusBadRequest, "缺少讨论 ID")
		return
	}
	d, err := a.st.GetDiscussion(body.ID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "讨论不存在")
		return
	}
	name, role := actorOf(r)
	if role != "admin" && d.CreatedBy != name {
		writeErr(w, http.StatusForbidden, "只有发起人或管理员可以删除讨论")
		return
	}
	if err := a.st.DeleteDiscussion(body.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
