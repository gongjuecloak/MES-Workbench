package barcode

// 「sys_code_seq.current_seq 重置值」的推算。
//
// 背景：current_seq 是号段流水计数器，语义是「本号段已经分配出去的最大流水号」。
// 实测印证（smom 库）：号段 2491X300470K26_00000_ 的 current_seq=224，库里该号段
// 只有 215 行条码 —— 中间有洞，所以 current_seq 绝不能用「条码行数」推。
//
// 一条更关键的事实：号段是跨工单共享的。工单 5133-261026006 的条码只有 ...174，
// 而同一个号段的 current_seq 已经跑到 224，那 224 属于别的工单、还在库里正常使用。
// 这时若按「current_seq - 本次删除行数」重置成 223，下一台车就会拿到 224 重号。
//
// 所以这里的算法只有一句：
//
//	重置值 = 删完之后，本号段在库里还剩下的最大流水号
//
// 它天然满足「删尾部才回退、删中间不动」，也天然满足「以每个条码唯一为基础」：
// 删除集合与剩余集合都跨三张表 UNION 去重，一个条码只算一次。
//
// 用户仍然可以手动改成别的值（业务上确实可能有特例），界面会标出「手动」并
// 与推荐值并排对比；手改会让旧的操作计划立即作废（参数指纹变了）。

import (
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"strconv"
	"strings"
)

// seqSuggestion 是给界面看的推算结果，字段都带 json tag 直接下发。
type seqSuggestion struct {
	HasSeg      bool   `json:"hasSeg"`
	SegPrefix   string `json:"segPrefix"`
	SegMerge    string `json:"segMerge"`
	SeqID       string `json:"seqId"`
	HasOld      bool   `json:"hasOld"`
	OldSeq      int64  `json:"oldSeq"`
	DelDistinct int64  `json:"delDistinct"`
	KeepRows    int64  `json:"keepRows"`
	KeepMin     int64  `json:"keepMin"`
	KeepMax     int64  `json:"keepMax"`
	Suggested   int64  `json:"suggested"`
	Delta       int64  `json:"delta"`
	Mode        string `json:"mode"` // auto | keep | empty | empty_hold | inconsistent | unknown
	AutoFilled  bool   `json:"autoFilled"`
	Basis       string `json:"basis"`
	Risk        string `json:"risk"`
	MultiRow    bool   `json:"multiRow"`

	// pmc_wo.serial_count 的推荐值。它和 current_seq 不同：这个是工单级计数，
	// 语义是「本工单已生成多少个条码」，所以删掉 N 个就该减 N，而不是看库里剩下多少。
	HasSerial     bool   `json:"hasSerial"`
	OldSerial     int64  `json:"oldSerial"`
	SerialSuggest int64  `json:"serialSuggest"`
	SerialMode    string `json:"serialMode"` // auto | keep | zero | unknown
	SerialBasis   string `json:"serialBasis"`
	SerialFilled  bool   `json:"serialFilled"`

	// NotApplicable 表示「没有选定具体号段记录」：这时 U2 根本不会生成，
	// 界面上填 current_seq 是白填，必须明说，不能让人以为改了。
	NotApplicable bool `json:"notApplicable"`
}

// HasSegRef 判断参数里有没有能定位到 sys_code_seq 具体记录的号段信息。
// 只有 SegSeqID / 完整 seg_merge / seg_merge 前缀三者之一存在，才会生成 U2。
func HasSegRef(p model.Params) bool {
	return p.SegSeqID > 0 ||
		strings.TrimSpace(p.SegMergeExact) != "" ||
		strings.TrimSpace(p.SegMergePrefix) != ""
}

// BuildSeqSuggestion 从 S10（推算）与 S7（现值）两份查询结果里得出结论。
// 拿不到 S10（没选号段）时返回 nil，界面就不显示推荐值。
func BuildSeqSuggestion(p model.Params, sels []model.SelectResult) *seqSuggestion {
	s10 := model.FindSel(sels, "S10")
	if s10 == nil {
		return nil
	}
	sug := &seqSuggestion{HasSeg: true, SegPrefix: ResolveSegPrefix(p)}
	sug.NotApplicable = !HasSegRef(p)

	ci := model.ColIndex(s10.Cols)
	if len(s10.Rows) > 0 {
		sug.DelDistinct = parseInt64(model.Cell(s10.Rows[0], ci, "del_distinct"))
		sug.KeepRows = parseInt64(model.Cell(s10.Rows[0], ci, "keep_distinct"))
		sug.KeepMax = parseInt64(model.Cell(s10.Rows[0], ci, "keep_max"))
		sug.KeepMin = parseInt64(model.Cell(s10.Rows[0], ci, "keep_min"))
	}

	if s7 := model.FindSel(sels, "S7"); s7 != nil {
		sug.MultiRow = len(s7.Rows) > 1
		if len(s7.Rows) > 0 {
			c7 := model.ColIndex(s7.Cols)
			if v := strings.TrimSpace(model.Cell(s7.Rows[0], c7, "current_seq")); v != "" {
				sug.HasOld = true
				sug.OldSeq = parseInt64(v)
			}
			sug.SegMerge = model.Cell(s7.Rows[0], c7, "seg_merge")
			sug.SeqID = model.Cell(s7.Rows[0], c7, "id")
		}
	}

	// pmc_wo.serial_count 的推荐值：它是工单级计数（本工单已生成多少个），
	// 所以删掉 N 个就减 N —— 与 current_seq 那种「全局号段计数器」是两回事。
	if s6 := model.FindSel(sels, "S6"); s6 != nil && len(s6.Rows) > 0 {
		c6 := model.ColIndex(s6.Cols)
		if v := strings.TrimSpace(model.Cell(s6.Rows[0], c6, "serial_count")); v != "" {
			sug.HasSerial = true
			sug.OldSerial = parseInt64(v)
			sug.SerialSuggest = sug.OldSerial - sug.DelDistinct
			if sug.SerialSuggest < 0 {
				sug.SerialSuggest = 0
			}
			switch {
			case sug.OldSerial == 0:
				sug.SerialMode = "zero"
				sug.SerialBasis = "pmc_wo.serial_count 现值就是 0，本次不需要改。"
			case sug.DelDistinct == 0:
				sug.SerialMode = "keep"
				sug.SerialBasis = "本次没有要删除的条码，serial_count 维持 " + util.FormatInt(sug.OldSerial) + " 不变。"
			default:
				sug.SerialMode = "auto"
				sug.SerialBasis = "现值 " + util.FormatInt(sug.OldSerial) + " − 本次删除 " +
					util.FormatInt(sug.DelDistinct) + " 个条码 = " + util.FormatInt(sug.SerialSuggest) + "。"
				if sug.OldSerial < sug.DelDistinct {
					sug.SerialBasis += "（现值比删除数还小，说明这个计数此前就不准，按 0 处理）"
				}
			}
		}
	}

	sug.Suggested = sug.KeepMax
	switch {
	case sug.KeepRows == 0 && sug.HasOld && sug.OldSeq > 0:
		// 库里已经一条不剩，但计数器还停在 OldSeq —— 这些号是真发出去过的
		// （打印记录被删、标签还在产线或已贴到车上），只是记录没了。
		// 此时回 0 等于把已经用掉的号重新发一遍，必然重号，所以保守维持原值。
		sug.Suggested = sug.OldSeq
		sug.Mode = "empty_hold"
		sug.Basis = "本次删掉 " + util.FormatInt(sug.DelDistinct) + " 个条码后，本号段库里剩下 0 个；" +
			"但计数器已经分配到 " + util.FormatInt(sug.OldSeq) + "，说明这些号此前确实发出过。" +
			"为避免与已打印的标签重号，建议维持 " + util.FormatInt(sug.OldSeq) + " 不动。"
		sug.Risk = "确实要整段作废、从 00001 重新发号时，才手动改成 0；改之前请确认这个号段此前发出的标签全部作废。"
	case sug.KeepRows == 0:
		sug.Suggested = 0
		sug.Mode = "empty"
		sug.Basis = "本号段的 " + util.FormatInt(sug.DelDistinct) + " 个条码这次全部会被删掉，删完剩下 0 个，" +
			"且计数器本来就没用起来（现值 0），所以 current_seq 重置为 0，下一条从 1 开始发。"
		sug.Risk = "整段清零：执行前请确认这个号段确实不再复用。如果还要用，重置成 0 会让新条码从 00001 重发。"
	case !sug.HasOld:
		sug.Mode = "unknown"
		sug.Basis = "没有读到这个号段的 current_seq 现值，只能按剩余条码的最大流水 " + util.FormatInt(sug.KeepMax) + " 给建议。"
	default:
		switch {
		case sug.OldSeq > sug.KeepMax:
			sug.Mode = "auto"
			sug.Basis = "按条码去重后：本次删掉 " + util.FormatInt(sug.DelDistinct) + " 个条码，本号段库里还剩 " +
				util.FormatInt(sug.KeepRows) + " 个，最大流水 " + util.FormatInt(sug.KeepMax) + "；current_seq 从 " +
				util.FormatInt(sug.OldSeq) + " 回退到 " + util.FormatInt(sug.KeepMax) + "。"
		case sug.OldSeq == sug.KeepMax:
			sug.Mode = "keep"
			sug.Basis = "本次删的 " + util.FormatInt(sug.DelDistinct) + " 个条码不在尾部：本号段库里还有流水 " +
				util.FormatInt(sug.KeepMax) + " 正在使用，所以 current_seq 维持 " + util.FormatInt(sug.OldSeq) +
				" 不变（调小会让现存条码重号）。"
			sug.Risk = "号段被多个工单共用时属于正常情况；如果你确实要整段作废，需要连其它工单的条码一起清理。"
		default:
			sug.Mode = "inconsistent"
			sug.Basis = "数据对不上：current_seq 只有 " + util.FormatInt(sug.OldSeq) + "，但库里本号段已经存在流水 " +
				util.FormatInt(sug.KeepMax) + "。"
			sug.Risk = "建议先人工查一下 sys_code_seq 与条码表为何不一致，再决定重置值；直接按建议值写回会把计数器调大。"
		}
	}
	sug.Delta = sug.Suggested - sug.OldSeq
	if sug.MultiRow {
		// 注意：推荐值只按第一条（按 id 排序）算，但 U2 的 seg_merge LIKE 会命中全部匹配行。
		// 两者范围不一致，属于必须先说清楚的风险，不能写成「只有第一条会被更新」。
		sug.Risk = strings.TrimSpace(sug.Risk + " 该号段在 sys_code_seq 里匹配到多条记录：" +
			"推荐值只按第一条（id 最小）计算，而重置语句会更新全部匹配记录。" +
			"执行前请在号段列表里选中具体那一条（按 id 精确）再核对。")
	}
	return sug
}

// SeqBasisShort 是给预警行用的一句话摘要（完整依据在 Basis 里）。
func SeqBasisShort(s *seqSuggestion) string {
	if s == nil {
		return ""
	}
	switch s.Mode {
	case "auto":
		return "删掉 " + util.FormatInt(s.DelDistinct) + " 个条码后本号段还剩 " + util.FormatInt(s.KeepRows) +
			" 个，最大流水 " + util.FormatInt(s.KeepMax)
	case "keep":
		return "删的不是尾部，流水 " + util.FormatInt(s.KeepMax) + " 仍在使用，维持原值"
	case "empty":
		return "整个号段将被清空，重置为 0"
	case "empty_hold":
		return "库里已无该号段条码，但计数器已分配到 " + util.FormatInt(s.OldSeq) + "，维持原值避免重号"
	case "inconsistent":
		return "计数器与库中条码不一致，建议人工确认"
	default:
		return "按剩余条码的最大流水推算"
	}
}

func parseInt64(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return n
}
