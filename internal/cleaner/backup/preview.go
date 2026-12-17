package backup

// 选择性恢复的只读预览：能恢复哪些行、属于哪个号段、库里是否已存在。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"sort"
)

func HandleRollbackPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		Params model.APIParams `json:"params"`
		Dir    string          `json:"dir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	dir, err := safeBackupDir(req.Dir)
	if err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	creds.FillCreds(&req.Params)
	logx.LogInfo("恢复预览请求: 备份目录=%s | %s", dir, logx.ConnSummary(req.Params))

	// 先验完整性：CSV 被手工改过、拷贝时截断了，都不该拿去「恢复」。
	// 校验不过直接拒绝，不给「先看完再决定」的机会 —— 脏数据插回库里比不恢复更糟。
	manifest, mwarns, err := verifyManifest(dir)
	if err != nil {
		logx.LogError("恢复预览被拒绝：%v", err)
		util.WriteJSON(w, 409, map[string]any{"error": err.Error(), "code": "manifest"})
		return
	}
	for _, wn := range mwarns {
		logx.LogWarn("备份提示: %s", wn)
	}

	entries, err := loadBackupEntries(dir)
	if err != nil {
		util.WriteJSON(w, 500, map[string]string{"error": "读取备份失败：" + dbx.FriendlyErr(err)})
		return
	}
	if len(entries) == 0 {
		warning := "该备份里没有可恢复的删除行。"
		if manifest != nil && manifest.Extra["operation"] == "prefix_seq" {
			warning = "这份备份只恢复流水号。执行时会核对调整后的值 " + manifest.Extra["expectedSeq"] + "；现值变化时会停止。"
		}
		util.WriteJSON(w, 200, map[string]any{"dir": filepath.Base(dir), "groups": []rbGroup{}, "counters": loadCounters(dir), "warnings": append(mwarns, warning)})
		return
	}

	conn, ctx, _, cleanup, err := dbx.DialAndConnect(req.Params)
	if err != nil {
		logx.LogError("恢复预览连接失败: %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err)})
		return
	}
	defer cleanup()

	// 按 (表,号段) 聚合，并统计库里已存在的行数。
	type gkey struct{ table, seg string }
	agg := map[gkey]*rbGroup{}
	idsByTable := map[string][]string{}
	for _, e := range entries {
		k := gkey{e.Table, e.Seg}
		if agg[k] == nil {
			agg[k] = &rbGroup{Table: e.Table, Seg: e.Seg}
		}
		agg[k].Rows++
		if len(agg[k].Samples) < 3 && e.Serial != "" {
			agg[k].Samples = append(agg[k].Samples, e.Serial)
		}
		idsByTable[e.Table] = append(idsByTable[e.Table], e.ID)
	}
	for tbl, ids := range idsByTable {
		exist := existingIDs(ctx, conn, tbl, ids)
		for k, g := range agg {
			if k.table != tbl {
				continue
			}
			cnt := 0
			for _, e := range entries {
				if e.Table == tbl && e.Seg == k.seg && exist[e.ID] {
					cnt++
				}
			}
			g.Exists = cnt
		}
	}

	groups := make([]rbGroup, 0, len(agg))
	for _, g := range agg {
		groups = append(groups, *g)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Table != groups[j].Table {
			return groups[i].Table < groups[j].Table
		}
		return groups[i].Seg < groups[j].Seg
	})
	var warnings []string
	warnings = append(warnings, mwarns...)
	for _, g := range groups {
		if g.Exists > 0 {
			warnings = append(warnings, fmt.Sprintf("%s 号段「%s」里有 %d 行在库中已存在，恢复时会自动跳过（ON CONFLICT DO NOTHING）。", g.Table, segOrBare(g.Seg), g.Exists))
		}
	}

	// 恢复前预检：主键冲突、唯一约束冲突、字段兼容性、非空违规。
	// 放在预览阶段，是为了让人在点「执行恢复」之前就知道会有多少行被跳过。
	pf, perr := restorePreflight(ctx, conn, dir, entries)
	if perr != nil {
		logx.LogWarn("恢复前预检失败（预览继续）：%v", perr)
		warnings = append(warnings, "恢复前预检没跑完："+dbx.FriendlyErr(perr))
	}
	if pf != nil && !pf.Safe {
		warnings = append(warnings, "预检发现阻断性问题，直接恢复会失败；请先看「恢复前检查」里的红色项。")
	}

	logx.LogInfo("恢复预览完成: 备份=%s，%d 个分组，共 %d 行", filepath.Base(dir), len(groups), len(entries))
	util.WriteJSON(w, 200, map[string]any{
		"dir":       filepath.Base(dir),
		"stamp":     stampFromDir(filepath.Base(dir)),
		"groups":    groups,
		"counters":  loadCounters(dir),
		"warnings":  warnings,
		"preflight": pf,
	})
}

type rbGroupKey struct {
	Table string `json:"table"`
	Seg   string `json:"seg"`
}

// HandleRollbackApply 用备份把选中的行插回库，并在同一事务里可选还原计数值。
// HandleRollbackApply 用备份把选中的行插回库，并在同一事务里可选还原计数值。
//
// 恢复的确认词故意保持固定的 CONFIRM：它做的是「把东西放回去」，破坏性远低于删除，
// 出事时人已经够慌，不该再让人去查一个动态口令。真正的防呆在下游 —— 只插不覆盖
// （ON CONFLICT DO NOTHING），且先存回滚前快照。
