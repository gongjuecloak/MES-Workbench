package barcode

// 差异分析：把「本次会动到什么」从一堆原始行，整理成运维能直接读懂的四块：
//
//   1. 每张表：命中多少行、预计删除多少、保留多少、条码起止范围、样例；
//   2. 计数器：改哪个字段、改之前是多少、改之后是多少；
//   3. 关联条码：同一个条码在哪几张表里都有记录（漏删/多删一眼可见）；
//   4. 合计：删除行数与标题栏/执行条上的数字始终一致。
//
// 所有数字都来自这次真实查询，不用示例值。

import (
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"sort"
	"strconv"
	"strings"
)

// keyTable 是查询 key 与真实表名的对应关系（S8 是聚合核对，不对应单表）。
var keyTable = map[string]string{
	"S1": "sys_label_print_record",
	"S2": "sys_label_print_record",
	"S3": "mes_serial_no_flow",
	"S4": "mes_serial_no",
	"S5": "mes_serial_no",
	"S6": "pmc_wo",
	"S7": "sys_code_seq",
	"S9": "mes_label_print_log",
}

// keyCategory 把业务记录、打印记录分开列 —— 前者按号段删，后者只能整单删。
func keyCategory(k string) string {
	if k == "S9" {
		return "printlog"
	}
	return "business"
}

// serialColumnOf 返回某个结果集里代表条码的列名。
func serialColumnOf(key, serialCol string) string {
	switch key {
	case "S1", "S2":
		return "serial_number"
	case "S3":
		return "serial_no"
	case "S4", "S5":
		if strings.TrimSpace(serialCol) == "" {
			return "serial_no"
		}
		return serialCol
	}
	return ""
}

type diffTable struct {
	Table    string   `json:"table"`
	Keys     []string `json:"keys"`
	Category string   `json:"category"`
	Hit      int      `json:"hit"`
	Delete   int      `json:"delete"`
	Keep     int      `json:"keep"`
	DelMin   string   `json:"delMin"`
	DelMax   string   `json:"delMax"`
	Samples  []string `json:"samples"`
	Note     string   `json:"note,omitempty"`
}

type counterDelta struct {
	Table   string `json:"table"`
	Key     string `json:"key"`
	Field   string `json:"field"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Changed bool   `json:"changed"`
	Found   bool   `json:"found"`
	Note    string `json:"note,omitempty"`
}

type linkGroup struct {
	Serial string   `json:"serial"`
	Tables []string `json:"tables"`
}

type diffResult struct {
	Tables       []diffTable    `json:"tables"`
	Counters     []counterDelta `json:"counters"`
	Links        []linkGroup    `json:"links"`
	LinkTotal    int            `json:"linkTotal"`
	DelRows      int            `json:"delRows"`
	KeepRows     int            `json:"keepRows"`
	HitRows      int            `json:"hitRows"`
	SampleLimits int            `json:"sampleLimit"`
}

// BuildDiff 由「只读结果 + 变更计划 + 参数」推导差异分析。
func BuildDiff(p model.Params, sels []model.SelectResult, plan []model.PlanItem) diffResult {
	out := diffResult{SampleLimits: p.SampleLimit}

	delByKey := map[string]int{}
	for _, it := range plan {
		if strings.HasPrefix(it.Key, "D") {
			if sKey, ok := DKeyToSKey[it.Key]; ok {
				delByKey[sKey] += it.EstCount
			}
		}
	}

	// S8 给出「本号段会删 / 其它号段会留」以及本号段的条码起止，比逐行统计更准。
	type scopeRow struct{ del, keep int }
	scope := map[string]scopeRow{}
	scopeMin := map[string]string{}
	scopeMax := map[string]string{}
	if s8 := model.FindSel(sels, "S8"); s8 != nil {
		ci := model.ColIndex(s8.Cols)
		for _, row := range s8.Rows {
			tbl := model.Cell(row, ci, "tbl")
			if tbl == "" {
				continue
			}
			d, _ := strconv.Atoi(model.Cell(row, ci, "will_delete_this_seg"))
			k, _ := strconv.Atoi(model.Cell(row, ci, "will_keep_other_seg"))
			scope[tbl] = scopeRow{del: d, keep: k}
			mn := model.Cell(row, ci, "del_min")
			mx := model.Cell(row, ci, "del_max")
			if mn != "" && mn != "<NULL>" {
				scopeMin[tbl] = mn
			}
			if mx != "" && mx != "<NULL>" {
				scopeMax[tbl] = mx
			}
		}
	}

	// 按表聚合：S1/S2、S4/S5 各指向同一张表，必须合并成一行，否则看起来像两张表。
	order := []string{}
	byTable := map[string]*diffTable{}
	for _, s := range sels {
		// 计数器（pmc_wo / sys_code_seq）单独成表，不混在「业务记录」里，否则会被当成要删的行。
		if s.Key == "S6" || s.Key == "S7" {
			continue
		}
		tbl := keyTable[s.Key]
		if tbl == "" {
			continue
		}
		dt := byTable[tbl]
		if dt == nil {
			dt = &diffTable{Table: tbl, Category: keyCategory(s.Key)}
			byTable[tbl] = dt
			order = append(order, tbl)
		}
		dt.Keys = append(dt.Keys, s.Key)
		dt.Hit += s.Count
		dt.Delete += delByKey[s.Key]
		if dt.Category != "printlog" && keyCategory(s.Key) == "printlog" {
			dt.Category = "printlog"
		}
		// 条码样例：按该表自己的条码列取
		if col := serialColumnOf(s.Key, p.SerialCol); col != "" {
			ci := model.ColIndex(s.Cols)
			for _, row := range s.Rows {
				v := model.Cell(row, ci, col)
				if v == "" || v == "<NULL>" {
					continue
				}
				if len(dt.Samples) < 4 && !util.ContainsStr(dt.Samples, v) {
					dt.Samples = append(dt.Samples, v)
				}
			}
		}
		// 打印记录没有逐条条码，用批次起止流水号当样例
		if s.Key == "S9" {
			ci := model.ColIndex(s.Cols)
			for _, row := range s.Rows {
				st := model.Cell(row, ci, "start_serial_no")
				en := model.Cell(row, ci, "end_serial_no")
				if st == "" && en == "" {
					continue
				}
				v := strings.TrimSpace(st + " ~ " + en)
				if len(dt.Samples) < 4 && !util.ContainsStr(dt.Samples, v) {
					dt.Samples = append(dt.Samples, v)
				}
			}
		}
	}

	for _, tbl := range order {
		dt := byTable[tbl]
		if sc, ok := scope[tbl]; ok {
			// 号段核对里，删除数就是「本号段命中」，保留数是「其它号段」。
			if sc.del > 0 || sc.keep > 0 {
				dt.Delete = sc.del
				dt.Keep = sc.keep
			}
			if v, ok := scopeMin[tbl]; ok {
				dt.DelMin = v
			}
			if v, ok := scopeMax[tbl]; ok {
				dt.DelMax = v
			}
		}
		if dt.Keep == 0 && dt.Hit > dt.Delete {
			dt.Keep = dt.Hit - dt.Delete
		}
		if dt.Delete > dt.Hit && dt.Category != "printlog" {
			// S1+S2 两条删除语句可能命中同一行，这里按「上限」呈现。
			dt.Note = "该表有两条删除语句（按前缀 / 按工单号），可能有重叠；实际删除数以执行为准。"
		}
		// 打印记录按整张工单处理，它的「保留」和上面「其它号段保留」
		// 不是一回事，写一句说明，免得对着 KPI 犯嘀咕。
		if dt.Category == "printlog" {
			if dt.Delete == 0 && dt.Hit > 0 {
				dt.Note = "删除勾选没开：这张表整批不动，所以这次全部算保留。"
			} else if dt.Delete > 0 {
				dt.Note = "打印记录按整张工单删除，不按号段切分。"
			}
		}
		// 打印记录的样例本身就是「批次起止」，再塞进「条码起止」列会变成
		// 「A ~ B ~」，所以这张表只留样例、起止列留空。
		if dt.DelMin == "" && dt.Category != "printlog" && len(dt.Samples) > 0 {
			dt.DelMin = dt.Samples[0]
		}
		out.DelRows += dt.Delete
		// 打印记录不按号段删，它的「保留」不是「其它号段」，不计入号段保留合计。
		if dt.Category != "printlog" {
			out.KeepRows += dt.Keep
		}
		out.HitRows += dt.Hit
		out.Tables = append(out.Tables, *dt)
	}

	out.Counters = buildCounters(p, sels)
	out.Links, out.LinkTotal = buildLinks(sels, p.SerialCol)
	return out
}

// buildCounters 列出「计数器要改成什么」，并把改动前后的值并排放。
func buildCounters(p model.Params, sels []model.SelectResult) []counterDelta {
	var out []counterDelta

	if s6 := model.FindSel(sels, "S6"); s6 != nil {
		ci := model.ColIndex(s6.Cols)
		cd := counterDelta{Table: "pmc_wo", Field: "serial_count",
			Key: strings.TrimSpace(p.WoNo), After: strconv.Itoa(p.NewSerialCount)}
		if len(s6.Rows) > 0 {
			cd.Found = true
			cd.Before = model.Cell(s6.Rows[0], ci, "serial_count")
			if len(s6.Rows) > 1 {
				cd.Note = "该工单在 pmc_wo 里有 " + strconv.Itoa(len(s6.Rows)) + " 条记录，UPDATE 会同时改到。"
			}
		} else {
			cd.Before = "（库中无此工单）"
			cd.Note = "pmc_wo 里找不到这个工单：更新语句影响 0 行。"
		}
		cd.Changed = cd.Found && cd.Before != cd.After
		out = append(out, cd)
	}

	if s7 := model.FindSel(sels, "S7"); s7 != nil {
		ci := model.ColIndex(s7.Cols)
		cd := counterDelta{Table: "sys_code_seq", Field: "current_seq", After: strings.TrimSpace(p.NewCurrentSeq)}
		if len(s7.Rows) > 0 {
			cd.Found = true
			id := model.Cell(s7.Rows[0], ci, "id")
			seg := model.Cell(s7.Rows[0], ci, "seg_merge")
			cd.Key = "id=" + id + "（" + seg + "）"
			cd.Before = model.Cell(s7.Rows[0], ci, "current_seq")
			if len(s7.Rows) > 1 {
				cd.Note = "匹配到 " + strconv.Itoa(len(s7.Rows)) + " 条 sys_code_seq；执行时请用 id 精确锁定一条。"
			}
		} else {
			cd.Key = "（未匹配到号段）"
			cd.Before = "（无）"
		}
		cd.Changed = cd.Found && cd.Before != cd.After
		out = append(out, cd)
	}
	return out
}

// RepairCodes 仅用于成功提交后的结果，不包括保留行、打印区间或计数器。
func RepairCodes(sels []model.SelectResult, plan []model.PlanItem, serialCol string) []string {
	targets := make(map[string]bool)
	for _, step := range plan {
		if step.EstCount > 0 {
			targets[DKeyToSKey[step.Key]] = true
		}
	}
	seen := make(map[string]bool)
	var codes []string
	for _, sel := range sels {
		col := serialColumnOf(sel.Key, serialCol)
		if !targets[sel.Key] || col == "" {
			continue
		}
		index := model.ColIndex(sel.Cols)
		for _, row := range sel.Rows {
			code := model.Cell(row, index, col)
			if code != "" && code != "<NULL>" && !seen[code] {
				codes = append(codes, code)
				seen[code] = true
			}
		}
	}
	return codes
}

// buildLinks 按条码把多张表的记录归到一组：同一个条码在 3 张表里都有 = 三处都要清干净。
func buildLinks(sels []model.SelectResult, serialCol string) ([]linkGroup, int) {
	idx := map[string]map[string]bool{}
	for _, s := range sels {
		tbl := keyTable[s.Key]
		col := serialColumnOf(s.Key, serialCol)
		if tbl == "" || col == "" {
			continue
		}
		ci := model.ColIndex(s.Cols)[col]
		if ci < 0 {
			continue
		}
		for _, row := range s.Rows {
			v := strings.TrimSpace(row[ci])
			if v == "" || v == "<NULL>" {
				continue
			}
			if idx[v] == nil {
				idx[v] = map[string]bool{}
			}
			// S1/S2、S4/S5 指向同一张表，按表名去重
			idx[v][tbl] = true
		}
	}
	out := make([]linkGroup, 0, len(idx))
	for serial, tbls := range idx {
		g := linkGroup{Serial: serial}
		for t := range tbls {
			g.Tables = append(g.Tables, t)
		}
		sort.Strings(g.Tables)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Tables) != len(out[j].Tables) {
			return len(out[i].Tables) > len(out[j].Tables)
		}
		return out[i].Serial < out[j].Serial
	})
	total := len(out)
	if len(out) > 80 {
		out = out[:80]
	}
	return out, total
}

// ---------------- 小工具 ----------------
