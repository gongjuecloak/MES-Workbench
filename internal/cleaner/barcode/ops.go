package barcode

// 业务模型与 SQL 构造：参数、查询/变更语句、号段解析。
// 这里决定「要动哪些行」，是全工具最需要小心阅读的地方。

import (
	"fmt"
	"regexp"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"strconv"
	"strings"
)

// BuildOps 按“注释顺序”构造只读查询与变更操作。
func BuildOps(p model.Params) (selects, mutations []model.Op) {
	businessNo := p.BusinessNo
	if businessNo == "" {
		businessNo = p.WoNo
	}
	woNoSerial := p.WoNoSerial
	if woNoSerial == "" {
		woNoSerial = p.WoNo
	}
	// 号段三选一（id > 完整 seg_merge > 前缀）。三者都空时必须跳过号段相关语句，
	// 否则 LIKE '%' 会匹配并重置库里所有号段的计数器 —— 灾难性误操作。
	hasSeg := p.SegSeqID > 0 || p.SegMergeExact != "" || strings.TrimSpace(p.SegMergePrefix) != ""

	// 删除范围必须锁定在「选定号段的条码前缀」内。
	// 同一张工单下可能同时存在多个号段的条码，若只按 business_no / wo_no 裸删，
	// 会把其它号段的条码一起删掉（用户已明确反馈此风险）。因此 SELECT 与 DELETE 共用同一 WHERE。
	segP := ResolveSegPrefix(p)
	likeSeg := segP + "%"

	whereS2, argsS2 := "WHERE business_no = $1", []any{businessNo}
	whereS3, argsS3 := "WHERE wo_no = $1", []any{p.WoNo}
	whereS4, argsS4 := "WHERE wo_no = $1", []any{woNoSerial}
	lblS2, lblS3, lblS4 := "按 business_no", "按 wo_no", "按 wo_no"
	if segP != "" {
		whereS2 += ` AND serial_number LIKE $2`
		argsS2 = append(argsS2, likeSeg)
		whereS3 += ` AND serial_no LIKE $2`
		argsS3 = append(argsS3, likeSeg)
		whereS4 += fmt.Sprintf(` AND %s LIKE $2`, p.SerialCol)
		argsS4 = append(argsS4, likeSeg)
		lblS2 = "business_no + 号段 " + segP
		lblS3 = "wo_no + 号段 " + segP
		lblS4 = "wo_no + 号段 " + segP
	}

	if p.SerialPrefix != "" {
		selects = append(selects, model.Op{Key: "S1", Label: "sys_label_print_record（按条码前缀）", Kind: "select",
			SQL:  `SELECT * FROM "smom"."sys_label_print_record" WHERE serial_number LIKE $1 ORDER BY serial_number`,
			Args: []any{p.SerialPrefix + "%"}})
	}
	selects = append(selects, model.Op{Key: "S2", Label: "sys_label_print_record（" + lblS2 + "）", Kind: "select",
		SQL: `SELECT * FROM "smom"."sys_label_print_record" ` + whereS2, Args: argsS2})
	selects = append(selects, model.Op{Key: "S3", Label: "mes_serial_no_flow（" + lblS3 + "）", Kind: "select",
		SQL: `SELECT * FROM "smom"."mes_serial_no_flow" ` + whereS3, Args: argsS3})
	selects = append(selects, model.Op{Key: "S4", Label: "mes_serial_no（" + lblS4 + "）", Kind: "select",
		SQL: `SELECT * FROM "smom"."mes_serial_no" ` + whereS4, Args: argsS4})
	// 打印记录：只按工单号查（这张表按批次记 print_batch_no 与起止流水号，
	// 没有逐条的 serial_no 列，没法号段过滤），所以永远单独列出来给用户看。
	selects = append(selects, model.Op{Key: "S9", Label: "mes_label_print_log（按 wo_no 打印记录）", Kind: "select",
		SQL:  `SELECT * FROM "smom"."mes_label_print_log" WHERE wo_no = $1 ORDER BY print_time, id`,
		Args: []any{p.WoNo}})
	// 号段范围核对：逐表给出「本次会删多少 / 会保留多少（其它号段）」，
	// 让「只删所选号段」这件事在执行前就能被看见。
	if segP != "" {
		selects = append(selects, model.Op{Key: "S8", Label: "号段范围核对（本号段 vs 其它号段）", Kind: "select",
			SQL: `SELECT 'sys_label_print_record' AS tbl,
       count(*) FILTER (WHERE serial_number LIKE $4) AS will_delete_this_seg,
       count(*) FILTER (WHERE serial_number IS NULL OR serial_number NOT LIKE $4) AS will_keep_other_seg,
       COALESCE(min(serial_number) FILTER (WHERE serial_number LIKE $4), '') AS del_min,
       COALESCE(max(serial_number) FILTER (WHERE serial_number LIKE $4), '') AS del_max
  FROM "smom"."sys_label_print_record" WHERE business_no = $1
UNION ALL
SELECT 'mes_serial_no_flow', count(*) FILTER (WHERE serial_no LIKE $4),
       count(*) FILTER (WHERE serial_no IS NULL OR serial_no NOT LIKE $4),
       COALESCE(min(serial_no) FILTER (WHERE serial_no LIKE $4), ''),
       COALESCE(max(serial_no) FILTER (WHERE serial_no LIKE $4), '')
  FROM "smom"."mes_serial_no_flow" WHERE wo_no = $2
UNION ALL
SELECT 'mes_serial_no', count(*) FILTER (WHERE serial_no LIKE $4),
       count(*) FILTER (WHERE serial_no IS NULL OR serial_no NOT LIKE $4),
       COALESCE(min(serial_no) FILTER (WHERE serial_no LIKE $4), ''),
       COALESCE(max(serial_no) FILTER (WHERE serial_no LIKE $4), '')
  FROM "smom"."mes_serial_no" WHERE wo_no = $3`,
			Args: []any{businessNo, p.WoNo, woNoSerial, likeSeg}})
	}
	if p.SerialPrefix != "" {
		selects = append(selects, model.Op{Key: "S5", Label: "mes_serial_no（按条码前缀）", Kind: "select",
			SQL:  fmt.Sprintf(`SELECT * FROM "smom"."mes_serial_no" WHERE %s LIKE $1`, p.SerialCol),
			Args: []any{p.SerialPrefix + "%"}})
	}
	// S10：推算 current_seq 应该重置成多少。
	//
	// current_seq 的语义是「本号段已经分配出去的最大流水号」，不是行数
	// （实测：某号段 current_seq=224 而库里只有 215 行，中间有洞）。
	// 所以重置值 = 删完之后、本号段在库里还剩下的最大流水号。
	// 这个定义不依赖「删的一定是尾部」，删中间号时结果等于原值，自然不会撞号。
	//
	// 两个集合都以「条码」为单位并跨表 UNION 去重：
	// 同一批条码在打印记录/流水表/序列号表各有记录，按行数算会重复计数。
	//
	// 流水号的起点必须取自 seg_merge 的前缀段（`2491X300470K26_00000_` → `2491X300470K26`），
	// 不能用条码前缀 segP —— 后者不含表示年份/期别的 `26`，直接截取会得到 2600224 这种假流水。
	if segP != "" {
		col := util.QuoteIdent(p.SerialCol)
		// 号段定位条件与 S7 完全一致（id > 完整 seg_merge > 前缀）。
		segCond, segArg := "seg_merge LIKE $5", any(p.SegMergePrefix+"%")
		switch {
		case p.SegSeqID > 0:
			segCond, segArg = "id = $5", p.SegSeqID
		case p.SegMergeExact != "":
			segCond, segArg = "seg_merge = $5", p.SegMergeExact
		}
		selects = append(selects, model.Op{Key: "S10", Label: "current_seq 重置值推算（按条码去重）", Kind: "select",
			SQL: `WITH seg AS (
   SELECT split_part(seg_merge, '_', 1) AS pf
     FROM "smom"."sys_code_seq"
    WHERE ` + segCond + `
    ORDER BY id
    LIMIT 1
), del AS (
   SELECT serial_number AS sn FROM "smom"."sys_label_print_record"
    WHERE serial_number LIKE $4 AND business_no = $1
    UNION
   SELECT serial_no FROM "smom"."mes_serial_no_flow"
    WHERE serial_no LIKE $4 AND wo_no = $2
    UNION
   SELECT ` + col + ` FROM "smom"."mes_serial_no"
    WHERE ` + col + ` LIKE $4 AND wo_no = $3
), keep AS (
   SELECT serial_number AS sn FROM "smom"."sys_label_print_record"
    WHERE serial_number LIKE $4 AND business_no IS DISTINCT FROM $1
    UNION
   SELECT serial_no FROM "smom"."mes_serial_no_flow"
    WHERE serial_no LIKE $4 AND wo_no IS DISTINCT FROM $2
    UNION
   SELECT ` + col + ` FROM "smom"."mes_serial_no"
    WHERE ` + col + ` LIKE $4 AND wo_no IS DISTINCT FROM $3
)
SELECT (SELECT count(*) FROM del) AS del_distinct,
       (SELECT count(*) FROM keep) AS keep_distinct,
       COALESCE((SELECT max(substring(k.sn FROM char_length(seg.pf) + 1)::bigint)
                   FROM keep k, seg
                  WHERE substring(k.sn FROM char_length(seg.pf) + 1) ~ '^[0-9]+$'), 0) AS keep_max,
       (SELECT min(substring(k.sn FROM char_length(seg.pf) + 1)::bigint)
          FROM keep k, seg
         WHERE substring(k.sn FROM char_length(seg.pf) + 1) ~ '^[0-9]+$') AS keep_min`,
			Args: []any{businessNo, p.WoNo, woNoSerial, likeSeg, segArg}})
	}
	selects = append(selects, model.Op{Key: "S6", Label: "pmc_wo 当前 serial_count", Kind: "select",
		SQL:  `SELECT wo_no, serial_count FROM "smom"."pmc_wo" WHERE wo_no = $1`,
		Args: []any{p.WoNo}})
	if hasSeg {
		switch {
		case p.SegSeqID > 0:
			selects = append(selects, model.Op{Key: "S7", Label: "sys_code_seq 当前 current_seq（按 id 精确）", Kind: "select",
				SQL:  `SELECT id, seg_merge, current_seq FROM "smom"."sys_code_seq" WHERE id = $1`,
				Args: []any{p.SegSeqID}})
		case p.SegMergeExact != "":
			selects = append(selects, model.Op{Key: "S7", Label: "sys_code_seq 当前 current_seq（按完整 seg_merge）", Kind: "select",
				SQL:  `SELECT id, seg_merge, current_seq FROM "smom"."sys_code_seq" WHERE seg_merge = $1`,
				Args: []any{p.SegMergeExact}})
		default:
			selects = append(selects, model.Op{Key: "S7", Label: "sys_code_seq 当前 current_seq", Kind: "select",
				SQL:  `SELECT id, seg_merge, current_seq FROM "smom"."sys_code_seq" WHERE seg_merge LIKE $1`,
				Args: []any{p.SegMergePrefix + "%"}})
		}
	}

	if p.SerialPrefix != "" {
		mutations = append(mutations, model.Op{Key: "D1", Label: "删除 sys_label_print_record（按条码前缀）", Kind: "delete",
			SQL:  `DELETE FROM "smom"."sys_label_print_record" WHERE serial_number LIKE $1`,
			Args: []any{p.SerialPrefix + "%"}})
	}
	mutations = append(mutations, model.Op{Key: "D2", Label: "删除 sys_label_print_record（" + lblS2 + "）", Kind: "delete",
		SQL: `DELETE FROM "smom"."sys_label_print_record" ` + whereS2, Args: argsS2})
	mutations = append(mutations, model.Op{Key: "D3", Label: "删除 mes_serial_no_flow（" + lblS3 + "）", Kind: "delete",
		SQL: `DELETE FROM "smom"."mes_serial_no_flow" ` + whereS3, Args: argsS3})
	mutations = append(mutations, model.Op{Key: "D4", Label: "删除 mes_serial_no（" + lblS4 + "）", Kind: "delete",
		SQL: `DELETE FROM "smom"."mes_serial_no" ` + whereS4, Args: argsS4})
	if p.SerialPrefix != "" {
		mutations = append(mutations, model.Op{Key: "D5", Label: "删除 mes_serial_no（按条码前缀）", Kind: "delete",
			SQL:  fmt.Sprintf(`DELETE FROM "smom"."mes_serial_no" WHERE %s LIKE $1`, p.SerialCol),
			Args: []any{p.SerialPrefix + "%"}})
	}
	// 打印记录是「可选项」：默认只查不删，用户勾了「同时删除打印记录」才生成这一步。
	// 注意范围是整张工单（WHERE wo_no），不受号段限制 —— 这张表没有逐条条码列。
	if p.DelPrintLog {
		mutations = append(mutations, model.Op{Key: "D6", Label: "删除 mes_label_print_log（按 wo_no 打印记录）", Kind: "delete",
			SQL:  `DELETE FROM "smom"."mes_label_print_log" WHERE wo_no = $1`,
			Args: []any{p.WoNo}})
	}
	mutations = append(mutations, model.Op{Key: "U1", Label: "恢复 pmc_wo.serial_count", Kind: "update",
		SQL:  `UPDATE "smom"."pmc_wo" SET serial_count = $1 WHERE wo_no = $2`,
		Args: []any{p.NewSerialCount, p.WoNo}})
	if hasSeg {
		// current_seq 是 integer 列：能解析成整数就传整数，避免 pgx 类型不匹配
		var seqVal any = p.NewCurrentSeq
		if n, e := strconv.ParseInt(strings.TrimSpace(p.NewCurrentSeq), 10, 64); e == nil {
			seqVal = n
		}
		switch {
		case p.SegSeqID > 0:
			mutations = append(mutations, model.Op{Key: "U2", Label: "重置 sys_code_seq.current_seq（按 id 精确）", Kind: "update",
				SQL:  `UPDATE "smom"."sys_code_seq" SET current_seq = $1 WHERE id = $2`,
				Args: []any{seqVal, p.SegSeqID}})
		case p.SegMergeExact != "":
			mutations = append(mutations, model.Op{Key: "U2", Label: "重置 sys_code_seq.current_seq（按完整 seg_merge）", Kind: "update",
				SQL:  `UPDATE "smom"."sys_code_seq" SET current_seq = $1 WHERE seg_merge = $2`,
				Args: []any{seqVal, p.SegMergeExact}})
		default:
			mutations = append(mutations, model.Op{Key: "U2", Label: "重置 sys_code_seq.current_seq", Kind: "update",
				SQL:  `UPDATE "smom"."sys_code_seq" SET current_seq = $1 WHERE seg_merge LIKE $2`,
				Args: []any{seqVal, p.SegMergePrefix + "%"}})
		}
	}

	return selects, mutations
}

var DKeyToSKey = map[string]string{
	"D1": "S1", "D2": "S2", "D3": "S3", "D4": "S4", "D5": "S5", "D6": "S9", "U1": "S6", "U2": "S7",
}

func BuildPlan(mutations []model.Op, counts map[string]int) []model.PlanItem {
	items := make([]model.PlanItem, 0, len(mutations))
	for i, o := range mutations {
		est := 0
		if sKey, ok := DKeyToSKey[o.Key]; ok {
			if c, ok := counts[sKey]; ok {
				est = c
			}
		}
		items = append(items, model.PlanItem{Seq: i + 1, Key: o.Key, Label: o.Label, SQL: o.SQL, Args: o.Args, EstCount: est})
	}
	return items
}

// serialNumRe 匹配「号段前缀 + 26 + 纯数字流水」，如 2392A595ABGF2600071 → 前缀 2392A595ABGF。
var serialNumRe = regexp.MustCompile(`^(.+?)26(\d+)$`)

// segMergeRe 匹配 sys_code_seq.seg_merge 的「前缀 + 26 + _流水_」结构，如 2392A595ABGF26_00000_。
var segMergeRe = regexp.MustCompile(`^(.+?)26_\d+_?$`)

// ParseSegmentPrefix 从流水号解析号段前缀，解析不出返回空串。
func ParseSegmentPrefix(serial string) string {
	s := strings.TrimSpace(serial)
	if s == "" {
		return ""
	}
	if m := serialNumRe.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	if k := strings.Index(s, "26"); k > 0 {
		return s[:k]
	}
	return ""
}

// ResolveSegPrefix 解析出「删除范围」用的条码前缀。
// 优先级：前端点选的号段前缀 > 由完整 seg_merge 反推（2392A595ABGF26_00000_ → 2392A595ABGF）> 手填前缀。
// 返回空串表示"尚不知道号段"，此时所有删除都不得按工单裸删（否则会删掉同工单其它号段的条码）。
func ResolveSegPrefix(p model.Params) string {
	if s := strings.TrimSpace(p.SegPrefix); s != "" {
		return s
	}
	if s := strings.TrimSpace(p.SegMergeExact); s != "" {
		if m := segMergeRe.FindStringSubmatch(s); m != nil {
			return m[1]
		}
		if k := strings.Index(s, "26"); k > 0 {
			return s[:k]
		}
	}
	return strings.TrimSpace(p.SegMergePrefix)
}

func QuoteTable(t string) string { return `"smom"."` + t + `"` }

func QuoteCols(cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = `"` + c + `"`
	}
	return strings.Join(q, ",")
}
