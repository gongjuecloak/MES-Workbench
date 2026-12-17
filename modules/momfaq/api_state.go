package momfaq

import (
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"momfaq/internal/docs"
	"momfaq/internal/logx"
	"momfaq/internal/model"
	"momfaq/internal/service"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (a *App) handleState(w http.ResponseWriter, r *http.Request) {
	a.ensureIndex()
	st, err := a.svc.Load()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stateResponse{State: st, Meta: a.buildMeta(), Fps: fpsOf(st)})
}

// handleRev 给前端做轻量轮询：只回版本号和条目数，避免每 3 秒拉整包状态。
func (a *App) handleRev(w http.ResponseWriter, r *http.Request) {
	a.ensureIndex()
	items, _, _, _ := a.st.Stats()
	writeJSON(w, http.StatusOK, map[string]any{"rev": a.svc.Rev(), "items": items})
}

func (a *App) handleSaveState(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State   *model.State      `json:"state"`
		Rev     int64             `json:"rev"`
		BaseFps map[string]string `json:"baseFps"` // 客户端载入时每条问答的指纹，用于条目级冲突检测
		Summary string            `json:"summary"` // 编辑摘要（写入最近更改）
		Minor   bool              `json:"minor"`   // 标记为微小修改：默认在最近更改里折叠
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}
	if body.State == nil {
		writeErr(w, http.StatusBadRequest, "缺少 state 字段")
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	t0 := time.Now()
	a.setActor(r)
	body.State.Normalize()

	// 乐观并发：
	//   - 新前端（带 baseFps）：条目内容的外部改动走 reconcileSave 逐条合并 / 冲突，
	//     只拦截「配置级外部改动」（语种 / 分类 / 标题 / 选项）强制刷新；
	//   - 旧客户端（无 baseFps）：保留整包 409，防止外部改动被整包覆盖。
	revFresh := body.Rev == 0 || body.Rev == a.svc.Rev()
	prev, _ := a.svc.Load()
	if !revFresh && len(body.BaseFps) == 0 {
		st, _ := a.svc.Load()
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "内容目录已被外部修改，请刷新后再保存",
			"state": st,
			"meta":  a.buildMeta(),
			"fps":   fpsOf(st),
		})
		return
	}
	if !revFresh && (prev == nil || cfgFingerprint(prev) != cfgFingerprint(body.State)) {
		st, _ := a.svc.Load()
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "语种 / 分类 / 标题等配置已被外部修改，请刷新页面后再保存",
			"state": st,
			"meta":  a.buildMeta(),
			"fps":   fpsOf(st),
		})
		return
	}

	// 与磁盘上的旧状态对比：别人改过的条目不要被旧内容悄悄覆盖。
	// 双方都改了 → 409 让前端逐条决定；只有对方改了 → 保留对方的版本（merged）。
	merged := []string{}
	if prev != nil && len(body.BaseFps) > 0 {
		conflicts, keptServer := reconcileSave(prev, body.State, body.BaseFps)
		if len(conflicts) > 0 {
			st, _ := a.svc.Load()
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":     "部分条目已被其他人修改，请逐条选择保留哪个版本",
				"conflicts": conflicts,
				"state":     st,
				"meta":      a.buildMeta(),
				"fps":       fpsOf(st),
			})
			return
		}
		merged = keptServer
	}

	name, role := actorOf(r)
	res, err := a.persistState(body.State, service.SaveOptions{
		Actor: name, Role: role, Summary: body.Summary, Minor: body.Minor, Kind: "save",
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.writeSaveAudit(r, prev, body.State)
	a.recordActivities(r, prev, body.State, body.Summary, body.Minor)
	log.Printf("[save] items=%d files_written=%d merged=%d rev=%d total=%s",
		len(body.State.Items), res.FilesWritten, len(merged), a.svc.Rev(), time.Since(t0))

	st, err := a.svc.Load()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := actorOf(r); n != "" {
		a.notifyWebhook(n)
	}
	writeJSON(w, http.StatusOK, stateResponse{State: st, Meta: a.buildMeta(), Fps: fpsOf(st), Merged: merged})
}

// saveConflict 一次条目级冲突：双方（客户端与服务端）在同一 ID 上都有改动。
type saveConflict struct {
	ID     string      `json:"id"`
	Reason string      `json:"reason"` // edit=双方都改了内容 delete=客户端删除、服务端却在改
	Q      string      `json:"q"`      // 服务端当前的主语言标题
	YoursQ string      `json:"yoursQ"` // 客户端要写入的标题
	Item   *model.Item `json:"item"`   // 服务端完整版本（选「采用最新」时前端直接采用）
	FP     string      `json:"fp"`     // 服务端版本的指纹（解决冲突后回传，表示「我已见过最新」）
}

// reconcileSave 用 baseFps 做三方对比（客户端旧值 vs 服务端当前值 vs 客户端新值）：
//   - 客户端没改、服务端改了 → 用服务端版本顶替客户端的旧内容（merged），防止旧页面悄悄回滚别人的编辑
//   - 双方都改了 → 记为冲突，整体不落盘，由前端逐条决定保留谁
//   - 客户端删除、服务端却在改 → 记为冲突
//
// 返回冲突列表与被顶替为服务端版本的条目 ID。
func reconcileSave(prev, next *model.State, baseFps map[string]string) (conflicts []saveConflict, merged []string) {
	if prev == nil || next == nil {
		return nil, nil
	}
	incoming := map[int]*model.Item{}
	idx := map[string]int{}
	for i := range next.Items {
		incoming[i] = &next.Items[i]
		idx[next.Items[i].ID] = i
	}
	for i := range prev.Items {
		p := &prev.Items[i]
		curFp := itemFingerprint(p)
		base, tracked := baseFps[p.ID]
		j, ok := idx[p.ID]
		if ok {
			in := incoming[j]
			incFp := itemFingerprint(in)
			if tracked && curFp != base && incFp != base {
				conflicts = append(conflicts, saveConflict{
					ID: p.ID, Reason: "edit",
					Q: masterQ(prev, p), YoursQ: masterQ(next, in),
					Item: p, FP: curFp,
				})
				continue
			}
			if tracked && incFp == base && curFp != base {
				// 客户端没动这条，但服务端有新版本：顶替掉客户端的旧内容
				*in = *p
				merged = append(merged, p.ID)
			}
		} else if tracked {
			// 客户端载入时见过这条并删掉了：服务端没再改 → 是有意的删除，放行；
			// 服务端改过 → 冲突
			if curFp != base {
				conflicts = append(conflicts, saveConflict{
					ID: p.ID, Reason: "delete",
					Q: masterQ(prev, p), YoursQ: "（已删除）",
					Item: p, FP: curFp,
				})
			}
		} else {
			// 客户端没见过的条目（别人保存时新增的）：加回来，别误删
			next.Items = append(next.Items, *p)
			merged = append(merged, p.ID)
		}
	}
	return conflicts, merged
}

// cfgFingerprint 条目之外的配置部分（语种 / 分类 / 标题 / 选项）。
// 用于区分「外部改动只动了条目内容」与「外部改动碰了工作台配置」。
func cfgFingerprint(st *model.State) string {
	cp := *st
	cp.Items = nil
	cp.SavedAt = ""
	b, _ := json.Marshal(&cp)
	return string(b)
}

// masterQ 取一条问答在主语言下的标题，用于冲突弹窗里让人认出条目。
func masterQ(st *model.State, it *model.Item) string {
	if it == nil {
		return ""
	}
	return it.TranslationOf(st.MasterLang).Q
}

// fpsOf 给整份状态算指纹表，随 /api/state 与保存响应发给前端。
func fpsOf(st *model.State) map[string]string {
	if st == nil {
		return nil
	}
	m := make(map[string]string, len(st.Items))
	for i := range st.Items {
		m[st.Items[i].ID] = itemFingerprint(&st.Items[i])
	}
	return m
}

// persistState 是唯一的写路径：内容文件是事实来源，SQLite 只是索引。

// writeSaveAudit 把这次保存的变更摘要写进审计：新增 / 删除 / 修改了哪些问答。
// 摘要里最多列出 12 个 ID，避免审计行过长。
func (a *App) writeSaveAudit(r *http.Request, prev, next *model.State) {
	if prev == nil || next == nil {
		return
	}
	old := map[string]string{}
	for i := range prev.Items {
		it := &prev.Items[i]
		old[it.ID] = itemFingerprint(it)
	}
	newIDs := map[string]bool{}
	var added, removed, changed []string
	for i := range next.Items {
		it := &next.Items[i]
		newIDs[it.ID] = true
		if fp, ok := old[it.ID]; !ok {
			added = append(added, it.ID)
		} else if fp != itemFingerprint(it) {
			changed = append(changed, it.ID)
		}
	}
	for i := range prev.Items {
		if !newIDs[prev.Items[i].ID] {
			removed = append(removed, prev.Items[i].ID)
		}
	}
	if len(added)+len(removed)+len(changed) == 0 {
		return
	}
	clip := func(ids []string) string {
		if len(ids) > 12 {
			return strings.Join(ids[:12], ",") + fmt.Sprintf(" 等%d个", len(ids))
		}
		return strings.Join(ids, ",")
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, fmt.Sprintf("新增%d: %s", len(added), clip(added)))
	}
	if len(changed) > 0 {
		parts = append(parts, fmt.Sprintf("修改%d: %s", len(changed), clip(changed)))
	}
	if len(removed) > 0 {
		parts = append(parts, fmt.Sprintf("删除%d: %s", len(removed), clip(removed)))
	}
	name, role := actorOf(r)
	writeAudit(name, role, "save.items", strings.Join(parts, "；"))
}

// itemFingerprint 摘要一条问答是否被改动：标题 + 回答 + 截图数足够代表内容变化。
// 语种按字典序遍历，保证同一内容算出同一指纹。
func itemFingerprint(it *model.Item) string {
	h := sha1.New()
	enc := json.NewEncoder(h)
	enc.Encode(it.Category)
	enc.Encode(it.Tags)
	enc.Encode(it.Collapsed)
	enc.Encode(it.ReviewDays)
	langs := make([]string, 0, len(it.Translations))
	for lang := range it.Translations {
		langs = append(langs, lang)
	}
	sort.Strings(langs)
	for _, lang := range langs {
		tr := it.Translations[lang]
		enc.Encode(lang)
		enc.Encode(tr.Q)
		enc.Encode(tr.A)
		enc.Encode(len(tr.QImages))
		enc.Encode(tr.Status)
		enc.Encode(tr.Owner)
		enc.Encode(tr.Due)
		enc.Encode(tr.Note)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (a *App) handleRender(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State  *model.State `json:"state"`
		Lang   string       `json:"lang"`
		Langs  []string     `json:"langs"`
		Format string       `json:"format"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
		return
	}
	st := body.State
	if st == nil {
		var err error
		if st, err = a.svc.Load(); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	st.Normalize()
	lang := body.Lang
	if lang == "" {
		lang = st.MasterLang
	}
	md := docs.Build(st, lang, body.Langs)

	title := st.Titles[lang]
	if strings.TrimSpace(title) == "" {
		title = st.Titles[st.MasterLang]
	}
	imgCount := 0
	for _, it := range st.Items {
		for _, tr := range it.Translations {
			imgCount += len(tr.QImages)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"markdown": md,
		"html":     docs.RenderMarkdown(docs.AbsolutizeImages(md)),
		"filename": docs.Filename(title, lang),
		"stats": map[string]int{
			"items":      len(st.Items),
			"images":     imgCount,
			"categories": len(st.CategoryList()),
		},
	})
}

func (a *App) handleLogsPage(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	lines := 300
	if v := r.URL.Query().Get("lines"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 2000 {
			lines = n
		}
	}
	// logPath 是启动时的路径，滚动后用 Writer 的当前路径；只读末尾，不整份载入内存。
	logPath := a.logPath
	if a.logger != nil {
		logPath = a.logger.Path()
	}
	tail := logx.ReadTail(logPath, lines)
	shown := 0
	if tail != "" {
		shown = strings.Count(tail, "\n") + 1
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><title>momfaq 运行日志</title>
<style>body{margin:0;background:#0f172a;color:#e2e8f0;font:12px/1.7 ui-monospace,Consolas,monospace;padding:20px}
h1{font:600 15px/1.4 -apple-system,"Microsoft YaHei",sans-serif;margin:0 0 12px;color:#93c5fd}
pre{margin:0;white-space:pre-wrap;word-break:break-all}</style></head><body>
<h1>momfaq 运行日志 · ` + docs.EscapeHTML(logPath) + ` · 最近 ` + fmt.Sprint(shown) + ` 行</h1>
<pre>` + docs.EscapeHTML(tail) + `</pre></body></html>`))
}

// handleSearch 走 SQLite FTS5（trigram 支持中文子串），结果带条目标题与高亮片段。
func (a *App) handleSearch(w http.ResponseWriter, r *http.Request) {
	a.ensureIndex()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	hits, err := a.st.Search(q, 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	st, _ := a.svc.Load()
	titles := map[string]string{}
	for _, it := range st.Items {
		titles[it.ID] = it.TranslationOf(st.MasterLang).Q
	}
	out := make([]map[string]any, 0, len(hits))
	for _, h := range hits {
		out = append(out, map[string]any{
			"itemId":  h.ItemID,
			"lang":    h.Lang,
			"title":   titles[h.ItemID],
			"snippet": h.Snippet,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"query": q, "hits": out})
}

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	items, trs, imgs, err := a.st.Stats()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"version":      a.version,
		"uptimeSec":    int(time.Since(a.bootTime).Seconds()),
		"db":           a.st.Path(),
		"items":        items,
		"translations": trs,
		"images":       imgs,
	})
}

// ---------------- 小工具 ----------------
