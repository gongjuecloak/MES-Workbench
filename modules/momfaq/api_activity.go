package momfaq

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"momfaq/internal/model"
	"momfaq/internal/store"
)

// 事件类型：与前端「最近更改」的筛选项一一对应。
const (
	actCreate    = "create"
	actEdit      = "edit"
	actDelete    = "delete"
	actRestore   = "restore"
	actTranslate = "translate"
	actReview    = "review"
	actPublish   = "publish"
	actCategory  = "category"
	actTag       = "tag"
)

// langLabel 返回语种显示名（找不到就用代码）。
func langLabel(st *model.State, code string) string {
	if st != nil {
		for _, l := range st.Languages {
			if l.Code == code {
				if l.Name != "" {
					return l.Name
				}
				break
			}
		}
	}
	if code == "" {
		return "未知语种"
	}
	return code
}

// itemTitle 取某语种标题（缺失时退回主语言），用于事件快照。
func itemTitle(st *model.State, it *model.Item, lang string) string {
	if it == nil {
		return ""
	}
	if tr, ok := it.Translations[lang]; ok && strings.TrimSpace(tr.Q) != "" {
		return strings.TrimSpace(tr.Q)
	}
	if st != nil {
		if tr, ok := it.Translations[st.MasterLang]; ok {
			return strings.TrimSpace(tr.Q)
		}
	}
	return ""
}

// recordActivities 对比保存前后的状态，写入逐条知识的活动事件。
//
// 一次 PUT /api/state 可能是单条编辑，也可能是批量发布；这里按条目拆分，
// 保证「最近更改」看到的是「哪条知识发生了什么」，而不是「某人保存了一次」。
func (a *App) recordActivities(r *http.Request, prev, next *model.State, summary string, minor bool) {
	if next == nil {
		return
	}
	// 只在真正落盘成功后调用，act 来自当前请求的登录身份。
	actor := "本机用户"
	role := "admin"
	if name, rl := actorOf(r); name != "" {
		actor, role = name, rl
	}
	now := time.Now().Format(time.RFC3339)
	masterLang := next.MasterLang
	if masterLang == "" {
		masterLang = "zh"
	}
	summary = strings.TrimSpace(summary)

	prevByID := map[string]*model.Item{}
	if prev != nil {
		for i := range prev.Items {
			prevByID[prev.Items[i].ID] = &prev.Items[i]
		}
	}
	prevTrash := map[string]bool{}
	if prev != nil {
		for _, te := range prev.Trash {
			prevTrash[te.Item.ID] = true
		}
	}
	nextTrash := map[string]bool{}
	for _, te := range next.Trash {
		nextTrash[te.Item.ID] = true
	}

	evs := make([]store.Activity, 0, 16)
	add := func(kind, itemID, lang, text, cat string) {
		if len(evs) >= 200 { // 防御：一次批量操作不淹没最近更改
			return
		}
		if lang == "" {
			lang = masterLang
		}
		evs = append(evs, store.Activity{
			Type: kind, ItemID: itemID, Lang: lang, Actor: actor, Role: role,
			Summary: text, Minor: minor,
			Q:        itemTitle(next, nextItemByID(next, itemID), lang),
			Category: cat, CreatedAt: now,
		})
	}

	// 1) 新增 / 恢复
	for i := range next.Items {
		it := &next.Items[i]
		old, existed := prevByID[it.ID]
		if !existed {
			kind, text := actCreate, "新建知识"
			if prevTrash[it.ID] {
				kind, text = actRestore, "从回收站恢复"
			}
			add(kind, it.ID, masterLang, text, it.Category)
			continue
		}
		evs = append(evs, diffItemEvents(next, old, it, masterLang, actor, role, summary, minor, now)...)
	}

	// 2) 删除（回收站 / 永久删除）
	for i := range prevItems(prev) {
		old := &prev.Items[i]
		if nextItemByID(next, old.ID) != nil {
			continue
		}
		text := "移入回收站"
		if !nextTrash[old.ID] {
			text = "永久删除"
		}
		evs = append(evs, store.Activity{
			Type: actDelete, ItemID: old.ID, Lang: masterLang, Actor: actor, Role: role,
			Summary: text, Minor: minor, Q: itemTitle(prev, old, masterLang),
			Category: old.Category, CreatedAt: now,
		})
	}

	if len(evs) == 0 {
		return
	}
	if err := a.st.AddActivities(evs); err != nil {
		log.Printf("[activity] 写入失败: %v", err)
	}
}

// prevItems 让上面的循环在 prev 为 nil 时也不 panic。
func prevItems(st *model.State) []model.Item {
	if st == nil {
		return nil
	}
	return st.Items
}

func nextItemByID(st *model.State, id string) *model.Item {
	if st == nil {
		return nil
	}
	for i := range st.Items {
		if st.Items[i].ID == id {
			return &st.Items[i]
		}
	}
	return nil
}

// diffItemEvents 逐语种比较同一条知识，产出编辑 / 翻译 / 审核 / 发布 / 分类 / 标签事件。
func diffItemEvents(st *model.State, old, cur *model.Item, master, actor, role, summary string, minor bool, now string) []store.Activity {
	out := []store.Activity{}
	base := store.Activity{
		ItemID: cur.ID, Actor: actor, Role: role, Minor: minor,
		Q: itemTitle(st, cur, master), Category: cur.Category, CreatedAt: now,
	}
	mk := func(kind, lang, text string) store.Activity {
		e := base
		e.Type, e.Lang, e.Summary = kind, lang, text
		if lang != "" && lang != master {
			// 非主语言的事件，标题快照换成该语种（缺失则回退主语言）
			e.Q = itemTitle(st, cur, lang)
		}
		return e
	}

	// 分类 / 标签是跨语种的元信息
	if old.Category != cur.Category {
		out = append(out, mk(actCategory, master, "分类："+dash(old.Category)+" → "+dash(cur.Category)))
	}
	if !sameStrings(old.Tags, cur.Tags) {
		out = append(out, mk(actTag, master, "标签："+strings.Join(cur.Tags, "、")))
	}

	langs := map[string]bool{}
	for l := range old.Translations {
		langs[l] = true
	}
	for l := range cur.Translations {
		langs[l] = true
	}
	sorted := make([]string, 0, len(langs))
	for l := range langs {
		sorted = append(sorted, l)
	}
	sort.Strings(sorted)

	for _, lang := range sorted {
		o, hadOld := old.Translations[lang]
		n, hasNew := cur.Translations[lang]
		if !hadOld && !hasNew {
			continue
		}
		contentChanged := !sameTranslationContent(o, n, hadOld && hasNew)
		statusChanged := hadOld && hasNew && !strings.EqualFold(o.Status, n.Status)

		if contentChanged {
			kind, text := actEdit, summary
			if lang != master {
				kind = actTranslate
				if text == "" {
					text = "更新" + langLabel(st, lang) + "译文"
				}
			}
			if text == "" {
				text = "更新内容"
			}
			out = append(out, mk(kind, lang, text))
		}
		if statusChanged {
			from, to := strings.ToLower(strings.TrimSpace(o.Status)), strings.ToLower(strings.TrimSpace(n.Status))
			switch {
			case to == "review":
				out = append(out, mk(actReview, lang, "提交审核"))
			case to == "synced":
				out = append(out, mk(actPublish, lang, "发布"))
			case from == "synced":
				out = append(out, mk(actEdit, lang, "撤回发布，转为"+statusLabel(to)))
			default:
				out = append(out, mk(actEdit, lang, "状态："+statusLabel(from)+" → "+statusLabel(to)))
			}
		}
	}
	// 只对「没有内容变化也没有状态变化」的条目补一条兜底，避免静默改动不可见
	if len(out) == 0 && itemFingerprint(old) != itemFingerprint(cur) {
		text := summary
		if text == "" {
			text = "更新条目信息"
		}
		out = append(out, mk(actEdit, master, text))
	}
	return out
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "未分类"
	}
	return s
}

func statusLabel(s string) string {
	switch s {
	case "draft":
		return "草稿"
	case "review":
		return "待审核"
	case "synced":
		return "已发布"
	case "archived":
		return "已归档"
	case "":
		return "未设置"
	}
	return s
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameTranslationContent(a, b model.Translation, both bool) bool {
	if !both {
		return false
	}
	if a.Q != b.Q || a.A != b.A || len(a.QImages) != len(b.QImages) {
		return false
	}
	for i := range a.QImages {
		if a.QImages[i].Src != b.QImages[i].Src || a.QImages[i].Alt != b.QImages[i].Alt {
			return false
		}
	}
	return true
}

// ---------------- HTTP ----------------

// handleRecentChanges 最近更改列表。
// 参数：days（1/3/7/14/30，默认 7）、limit（50/100/250，默认 100）、actor、lang、
// category、type、item、minor=1（包含微小修改）。
func (a *App) handleRecentChanges(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "viewer"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	q := r.URL.Query()
	days := atoiDefault(q.Get("days"), 7)
	if days <= 0 || days > 365 {
		days = 7
	}
	limit := atoiDefault(q.Get("limit"), 100)
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	f := store.ActivityFilter{
		ItemID:     strings.TrimSpace(q.Get("item")),
		Actor:      strings.TrimSpace(q.Get("actor")),
		Lang:       strings.TrimSpace(q.Get("lang")),
		Category:   strings.TrimSpace(q.Get("category")),
		Type:       strings.TrimSpace(q.Get("type")),
		SinceUnix:  time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix(),
		IncludeMin: q.Get("minor") == "1",
		Limit:      limit,
	}
	items, err := a.st.Activities(f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	actors, _ := a.st.ActivityActors(f.SinceUnix)
	total, _ := a.st.ActivityCount(f.SinceUnix, f.IncludeMin)
	st, _ := a.svc.Load()
	names := map[string]string{}
	if st != nil {
		for _, l := range st.Languages {
			names[l.Code] = l.Name
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     total,
		"actors":    actors,
		"days":      days,
		"limit":     limit,
		"langNames": names,
	})
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// handleItemActivity 单条知识的活动记录（详情页「页面信息」用）。
func (a *App) handleItemActivity(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "viewer"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "缺少 id")
		return
	}
	items, err := a.st.Activities(store.ActivityFilter{ItemID: id, IncludeMin: true, Limit: 50})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// ensureActivitySeed 首次升级时，用历史快照补齐最近更改。
//
// 老版本没有 activity 表，但每次保存都会留下 history/<快照>/：
//   - content/…    保存前的内容
//   - _after/…     保存后的内容
//   - _meta.json   操作人
//
// 对比两者找出真正变化的条目，生成一条 edit 事件。只扫最近 40 个快照，避免启动变慢。
func (a *App) ensureActivitySeed() {
	if n, err := a.st.ActivityCount(0, true); err != nil || n > 0 {
		return
	}
	entries, err := os.ReadDir(a.historyDir)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && reSnapshotName.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) > 40 {
		names = names[len(names)-40:]
	}
	evs := []store.Activity{}
	for _, name := range names {
		dir := filepath.Join(a.historyDir, name)
		at := time.Now()
		if t, err := time.ParseInLocation("20060102_150405", name, time.Local); err == nil {
			at = t
		}
		meta := snapshotMeta{}
		if raw, err := os.ReadFile(filepath.Join(dir, "_meta.json")); err == nil {
			_ = json.Unmarshal(raw, &meta)
		}
		if meta.At != "" {
			if t, err := time.Parse(time.RFC3339, meta.At); err == nil {
				at = t
			}
		}
		afterRoot := filepath.Join(dir, "_after")
		if _, err := os.Stat(afterRoot); err != nil {
			continue // 老快照没有保存后版本，跳过
		}
		_ = filepath.WalkDir(afterRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(afterRoot, p)
			rel = filepath.ToSlash(rel)
			m := reSnapshotFile.FindStringSubmatch(rel)
			if m == nil {
				return nil
			}
			lang, id := m[1], strings.TrimSuffix(m[2], ".md")
			before, err1 := os.ReadFile(filepath.Join(dir, rel))
			after, err2 := os.ReadFile(p)
			if err2 != nil {
				return nil
			}
			if err1 == nil && string(before) == string(after) {
				return nil // 没变
			}
			q, cat := mdTitleCategory(after)
			evs = append(evs, store.Activity{
				Type: actEdit, ItemID: id, Lang: lang, Actor: meta.User, Role: meta.Role,
				Summary: "历史保存", Q: q, Category: cat,
				CreatedAt: at.Format(time.RFC3339),
			})
			return nil
		})
	}
	if len(evs) == 0 {
		return
	}
	if n, err := a.st.BackfillActivities(evs); err != nil {
		log.Printf("[activity] 回填失败: %v", err)
	} else if n > 0 {
		log.Printf("[activity] 已从历史快照回填 %d 条最近更改", n)
	}
}

// mdTitleCategory 从 Markdown frontmatter 里取标题与分类，用于历史回填时的事件快照。
// 只扫前 40 行，不引入 YAML 依赖。
func mdTitleCategory(raw []byte) (title, category string) {
	lines := strings.Split(string(raw), "\n")
	if len(lines) > 40 {
		lines = lines[:40]
	}
	inFront := false
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "---" {
			if inFront {
				break
			}
			inFront = true
			continue
		}
		if !inFront {
			continue
		}
		if strings.HasPrefix(t, "q:") && title == "" {
			title = strings.TrimSpace(strings.TrimPrefix(t, "q:"))
			title = strings.Trim(title, "\"'")
		}
		if strings.HasPrefix(t, "category:") && category == "" {
			category = strings.TrimSpace(strings.TrimPrefix(t, "category:"))
			category = strings.Trim(category, "\"'")
		}
	}
	return title, category
}
