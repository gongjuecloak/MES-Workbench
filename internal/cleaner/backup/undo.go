package backup

// 撤销上一次执行：找出最近一份可撤销的备份，反向恢复。

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"sort"
	"strings"
)

func latestUndoable() (string, *backupManifest) {
	entries, err := os.ReadDir(appdata.DirBackups)
	if err != nil {
		return "", nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "backup-") {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, n := range names {
		m, err := readManifest(filepath.Join(appdata.DirBackups, n))
		if err != nil {
			continue
		}
		if m.Finished {
			return n, m
		}
	}
	return "", nil
}

// undoPreview 汇总一份备份里能还原什么（不连库，纯读本地文件）。
func undoPreview(dir string, m *backupManifest) map[string]any {
	entries, _ := loadBackupEntries(dir)
	type gkey struct{ table, seg string }
	agg := map[gkey]*rbGroup{}
	var order []gkey
	for _, e := range entries {
		k := gkey{e.Table, e.Seg}
		g := agg[k]
		if g == nil {
			g = &rbGroup{Table: e.Table, Seg: e.Seg}
			agg[k] = g
			order = append(order, k)
		}
		g.Rows++
		if len(g.Samples) < 3 && e.Serial != "" {
			g.Samples = append(g.Samples, e.Serial)
		}
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].table != order[j].table {
			return order[i].table < order[j].table
		}
		return order[i].seg < order[j].seg
	})
	groups := make([]rbGroup, 0, len(order))
	for _, k := range order {
		groups = append(groups, *agg[k])
	}
	out := map[string]any{
		"dir":      filepath.Base(dir),
		"stamp":    stampFromDir(filepath.Base(dir)),
		"groups":   groups,
		"counters": loadCounters(dir),
		"undoWord": undoWord(),
	}
	if m != nil {
		out["woNo"] = m.WoNo
		out["segPrefix"] = m.SegPrefix
		out["delRows"] = m.DelRows
		out["keepRows"] = m.KeepRows
		out["createdAt"] = m.CreatedAt
		out["opId"] = m.OpID
		out["planId"] = m.PlanID
		out["operator"] = m.Operator
		out["finished"] = m.Finished
	}
	return out
}

// undoWord 是撤销的确认词。撤销是纯 INSERT（已存在的跳过），风险低，
// 所以用一个固定但需要手打的词，重点是让人停下来一秒。
func undoWord() string { return "UNDO" }

// HandleUndoLast 一键撤销：把最近一次成功执行的备份整批插回，并还原计数值。
// dryRun=true 时只返回「会还原什么」，供前端弹窗展示。
func HandleUndoLast(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		Params  model.APIParams `json:"params"`
		Dir     string          `json:"dir"`
		Confirm string          `json:"confirm"`
		DryRun  bool            `json:"dryRun"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}

	var dir string
	var m *backupManifest
	if strings.TrimSpace(req.Dir) != "" {
		d, err := safeBackupDir(req.Dir)
		if err != nil {
			util.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		dir = d
		m, _ = readManifest(d)
	} else {
		name, mm := latestUndoable()
		if name == "" {
			util.WriteJSON(w, 404, map[string]string{"error": "没有可撤销的执行记录：还没有成功执行过清理，或备份目录已被清空。"})
			return
		}
		dir = filepath.Join(appdata.DirBackups, name)
		m = mm
	}

	_, mwarns, err := verifyManifest(dir)
	if err != nil {
		logx.LogError("撤销被拒绝：%v", err)
		util.WriteJSON(w, 409, map[string]any{"error": err.Error(), "code": "manifest"})
		return
	}

	if req.DryRun {
		out := undoPreview(dir, m)
		out["warnings"] = mwarns
		util.WriteJSON(w, 200, out)
		return
	}

	if !strings.EqualFold(strings.TrimSpace(req.Confirm), undoWord()) {
		util.WriteJSON(w, 400, map[string]any{
			"error": "请输入 " + undoWord() + " 确认撤销",
			"code":  "bad_confirm",
		})
		return
	}

	entries, err := loadBackupEntries(dir)
	if err != nil {
		util.WriteJSON(w, 500, map[string]string{"error": "读取备份失败：" + dbx.FriendlyErr(err)})
		return
	}
	if len(entries) == 0 && len(loadCounters(dir)) == 0 {
		util.WriteJSON(w, 400, map[string]string{"error": "这个备份里没有可插回的删除行（可能当时只改了计数值）。"})
		return
	}

	creds.FillCreds(&req.Params)
	logx.LogInfo("一键撤销请求: 备份=%s 行数=%d | %s", filepath.Base(dir), len(entries), logx.ConnSummary(req.Params))
	conn, ctx, _, cleanup, err := dbx.DialAndConnect(req.Params)
	if err != nil {
		logx.LogError("撤销连接失败: %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err)})
		return
	}
	defer cleanup()

	pf, perr := restorePreflight(ctx, conn, dir, entries)
	if perr != nil {
		logx.LogError("撤销被拒绝：预检失败 %v", perr)
		util.WriteJSON(w, 500, map[string]any{"error": "撤销前预检失败，未做任何修改：" + dbx.FriendlyErr(perr)})
		return
	}
	if !pf.Safe {
		logx.LogWarn("撤销被拒绝：预检发现阻断性问题")
		util.WriteJSON(w, 409, map[string]any{
			"error":     "撤销前预检未通过（字段不兼容或非空违规），已阻止，未做任何修改。",
			"code":      "preflight",
			"preflight": pf,
		})
		return
	}

	res, err := applyRestore(ctx, conn, dir, entries, true)
	if err != nil {
		logx.LogError("撤销失败，事务已回滚: %v", err)
		util.WriteJSON(w, 500, map[string]any{
			"error":   "撤销失败，事务已回滚：" + dbx.FriendlyErr(err),
			"steps":   res.Steps,
			"preSnap": res.PreSnap,
		})
		return
	}
	verification := verifyRestore(ctx, conn, entries, loadCounters(dir), true)
	for _, v := range verification {
		logx.LogInfo("撤销复核: %s", v)
	}
	logx.LogInfo("撤销完成：备份=%s，插回 %d 行，跳过 %d 行，还原计数 %d 条",
		filepath.Base(dir), res.Inserted, res.Skipped, res.Restored)
	util.WriteJSON(w, 200, map[string]any{
		"dir":          filepath.Base(dir),
		"inserted":     res.Inserted,
		"skipped":      res.Skipped,
		"restored":     res.Restored,
		"steps":        res.Steps,
		"preSnap":      res.PreSnap,
		"warnings":     mwarns,
		"preflight":    pf,
		"verification": verification,
	})
}
