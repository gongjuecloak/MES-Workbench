package backup

// 恢复前的预检与恢复后的复核。
//
// 恢复不是「把 CSV 塞回去」就完事：备份是几天前做的，库的结构、唯一索引、已有数据
// 都可能已经变了。这里在真正插入之前，把「会冲突 / 会缺字段 / 会违反非空」先摊开，
// 恢复之后再数一遍，确认「该回来的都回来了」。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// BackupTables 返回所有会被备份/恢复的业务表（去重、稳定顺序）。
func BackupTables() []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range []string{"S1", "S2", "S3", "S4", "S5", "S6", "S7", "S9"} {
		t := model.BackupTargets[k].Table
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

// SchemaFingerprints 给每张表算一个「结构指纹」：列名 + 类型 + 是否可空。
// 备份时记下来，恢复时再算一遍，结构变了就不该照原样插回去。
func SchemaFingerprints(ctx context.Context, conn *pgx.Conn, tables []string) (map[string]string, error) {
	out := map[string]string{}
	for _, t := range tables {
		rows, err := conn.Query(ctx, `SELECT column_name, data_type, is_nullable
  FROM information_schema.columns
 WHERE table_schema = 'smom' AND table_name = $1
 ORDER BY ordinal_position`, t)
		if err != nil {
			return nil, err
		}
		var lines []string
		for rows.Next() {
			var name, typ, nullable string
			if err := rows.Scan(&name, &typ, &nullable); err != nil {
				rows.Close()
				return nil, err
			}
			lines = append(lines, name+":"+typ+":"+nullable)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(lines) == 0 {
			continue
		}
		sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
		out[t] = hex.EncodeToString(sum[:8])
	}
	return out, nil
}

// preflightCheck 是预检里的一条结论。level: ok / warn / error。
type preflightCheck struct {
	Level  string `json:"level"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type preflightResult struct {
	Checks     []preflightCheck `json:"checks"`
	Safe       bool             `json:"safe"`
	WillInsert int              `json:"willInsert"`
	WillSkip   int              `json:"willSkip"`
	Tables     int              `json:"tables"`
}

func (r *preflightResult) add(level, title, detail string) {
	r.Checks = append(r.Checks, preflightCheck{Level: level, Title: title, Detail: detail})
	if level == "error" {
		r.Safe = false
	}
}

type uniqueIdx struct {
	Name string
	Cols []string
}

// uniqueIndexes 列出目标表上的唯一索引（不含主键、不含部分索引）。
func uniqueIndexes(ctx context.Context, conn *pgx.Conn, table string) ([]uniqueIdx, error) {
	rows, err := conn.Query(ctx, `SELECT i.relname, a.attname
  FROM pg_index x
  JOIN pg_class c ON c.oid = x.indrelid
  JOIN pg_class i ON i.oid = x.indexrelid
  JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN generate_subscripts(x.indkey, 1) AS k(ord) ON true
  JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = x.indkey[k.ord]
 WHERE n.nspname = 'smom' AND c.relname = $1
   AND x.indisunique AND NOT x.indisprimary AND x.indpred IS NULL
 ORDER BY i.relname, k.ord`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uniqueIdx
	for rows.Next() {
		var name, col string
		if err := rows.Scan(&name, &col); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].Name != name {
			out = append(out, uniqueIdx{Name: name})
		}
		out[len(out)-1].Cols = append(out[len(out)-1].Cols, col)
	}
	return out, rows.Err()
}

// tableColumns 读出目标表当前的全部列（用于判断备份 CSV 与库是否还兼容）。
func tableColumns(ctx context.Context, conn *pgx.Conn, table string) (cols []string, notNull []string, err error) {
	rows, err := conn.Query(ctx, `SELECT column_name, is_nullable, column_default
  FROM information_schema.columns
 WHERE table_schema = 'smom' AND table_name = $1
 ORDER BY ordinal_position`, table)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, nullable string
		var dflt *string
		if err := rows.Scan(&name, &nullable, &dflt); err != nil {
			return nil, nil, err
		}
		cols = append(cols, name)
		if nullable == "NO" && dflt == nil {
			notNull = append(notNull, name)
		}
	}
	return cols, notNull, rows.Err()
}

// restorePreflight 在一个只读事务里把备份行先导入临时表，逐项检查冲突。
// 临时表在事务回滚时自动消失，对正式表没有任何写入。
func restorePreflight(ctx context.Context, conn *pgx.Conn, dir string, picked []rbEntry) (*preflightResult, error) {
	res := &preflightResult{Safe: true}
	byTable := map[string][]rbEntry{}
	var order []string
	for _, e := range picked {
		if _, ok := byTable[e.Table]; !ok {
			order = append(order, e.Table)
		}
		byTable[e.Table] = append(byTable[e.Table], e)
	}
	res.Tables = len(order)

	curSchema, _ := SchemaFingerprints(ctx, conn, order)
	if m, err := readManifest(dir); err == nil && len(m.SchemaHash) > 0 {
		var changed []string
		for t, h := range m.SchemaHash {
			if cur, ok := curSchema[t]; ok && cur != h {
				changed = append(changed, t)
			}
		}
		if len(changed) > 0 {
			sort.Strings(changed)
			res.add("warn", "表结构与备份时不一致",
				"这些表的列/类型有变化："+strings.Join(changed, "、")+"。字段仍能对上就继续；对不上会在下面报错。")
		} else {
			res.add("ok", "表结构与备份时一致", "已比对 "+strconv.Itoa(len(m.SchemaHash))+" 张表的列与类型指纹。")
		}
	} else {
		res.add("warn", "备份没有表结构指纹", "这是旧版本生成的备份，跳过结构比对，只做字段兼容与冲突检查。")
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	allCompat := true
	for _, tbl := range order {
		rows := byTable[tbl]
		cols := rows[0].Cols
		curCols, notNull, err := tableColumns(ctx, conn, tbl)
		if err != nil {
			res.add("error", tbl+"：读表结构失败", err.Error())
			continue
		}
		if len(curCols) == 0 {
			res.add("error", tbl+"：库里找不到这张表", "恢复会把行插到不存在的表上，已阻止。")
			allCompat = false
			continue
		}
		curSet := map[string]bool{}
		for _, c := range curCols {
			curSet[c] = true
		}
		var missing []string
		for _, c := range cols {
			if !curSet[c] {
				missing = append(missing, c)
			}
		}
		if len(missing) > 0 {
			allCompat = false
			res.add("error", tbl+"：备份里有库中已不存在的列",
				"缺失列："+strings.Join(missing, "、")+"。请先确认表结构，或改用导出前的结构恢复。")
			continue
		}

		stage := "_pf_stage_" + tbl
		if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE TEMP TABLE %s (LIKE %s INCLUDING DEFAULTS) ON COMMIT DROP`,
			stage, barcode.QuoteTable(tbl))); err != nil {
			res.add("error", tbl+"：创建临时表失败", dbx.FriendlyErr(err))
			continue
		}
		var buf bytes.Buffer
		cw := csv.NewWriter(&buf)
		for _, e := range rows {
			if len(e.Row) != len(cols) {
				continue
			}
			_ = cw.Write(e.Row)
		}
		cw.Flush()
		copySQL := fmt.Sprintf(`COPY %s (%s) FROM STDIN WITH (FORMAT csv, NULL '<NULL>')`, stage, barcode.QuoteCols(cols))
		if _, err := tx.Conn().PgConn().CopyFrom(ctx, &buf, copySQL); err != nil {
			res.add("error", tbl+"：备份数据装不进临时表", "可能有字段类型对不上："+dbx.FriendlyErr(err))
			allCompat = false
			continue
		}

		var pk int
		if err := tx.QueryRow(ctx, fmt.Sprintf(
			`SELECT count(*) FROM %s s JOIN %s t ON t.id = s.id`, stage, barcode.QuoteTable(tbl))).Scan(&pk); err != nil {
			res.add("warn", tbl+"：主键冲突检查失败", dbx.FriendlyErr(err))
		} else if pk > 0 {
			res.add("warn", tbl+"：有 "+strconv.Itoa(pk)+" 行主键已存在",
				"这些行恢复时会自动跳过（不会覆盖库里现有的行）。")
			res.WillSkip += pk
		}

		// 唯一约束冲突：这些行如果硬插会报错；实际执行是 ON CONFLICT DO NOTHING，
		// 所以它们会被静默跳过 —— 提前说出来，避免「恢复完发现少了几行」。
		if idxs, ierr := uniqueIndexes(ctx, conn, tbl); ierr == nil {
			for _, idx := range idxs {
				if len(idx.Cols) == 0 {
					continue
				}
				var conds []string
				for _, c := range idx.Cols {
					conds = append(conds, fmt.Sprintf(`t.%s = s.%s`, util.QuoteIdent(c), util.QuoteIdent(c)))
				}
				q := fmt.Sprintf(`SELECT count(*) FROM %s s WHERE EXISTS (SELECT 1 FROM %s t WHERE %s AND t.id <> s.id)`,
					stage, barcode.QuoteTable(tbl), strings.Join(conds, " AND "))
				var n int
				if err := tx.QueryRow(ctx, q).Scan(&n); err != nil {
					continue
				}
				if n > 0 {
					res.add("warn", tbl+"：唯一约束 "+idx.Name+" 有 "+strconv.Itoa(n)+" 行冲突",
						"冲突列："+strings.Join(idx.Cols, "、")+"。这些行会被跳过，恢复后请核对数量。")
					res.WillSkip += n
				}
			}
		}

		for _, c := range notNull {
			var n int
			if err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s s WHERE s.%s IS NULL`, stage, util.QuoteIdent(c))).Scan(&n); err != nil {
				continue
			}
			if n > 0 {
				allCompat = false
				res.add("error", tbl+"："+c+" 有 "+strconv.Itoa(n)+" 行为空",
					"该列不允许为空，硬插会整批失败。请先修好备份再恢复。")
			}
		}
	}

	if allCompat && res.Safe {
		res.add("ok", "字段兼容性检查通过", "备份里的列在库中都存在，且没有非空违规。")
	}
	// willInsert 用「备份行数 - 预计跳过」估算，执行时以真实影响行数为准。
	total := len(picked)
	res.WillInsert = total - res.WillSkip
	if res.WillInsert < 0 {
		res.WillInsert = 0
	}
	return res, nil
}

// verifyRestore 在恢复提交之后复核：备份里的 id 是否都回到库里、计数器是否等于目标值。
func verifyRestore(ctx context.Context, conn *pgx.Conn, picked []rbEntry, counters []rbCounter, restoreCounts bool) []string {
	var lines []string
	byTable := map[string][]string{}
	for _, e := range picked {
		byTable[e.Table] = append(byTable[e.Table], e.ID)
	}
	tables := make([]string, 0, len(byTable))
	for t := range byTable {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	for _, tbl := range tables {
		var nums []int64
		for _, s := range byTable[tbl] {
			if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
				nums = append(nums, n)
			}
		}
		if len(nums) == 0 {
			continue
		}
		var got int
		if err := conn.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE id = ANY($1)`, barcode.QuoteTable(tbl)), nums).Scan(&got); err != nil {
			lines = append(lines, "✗ "+tbl+" 复核失败："+dbx.FriendlyErr(err))
			continue
		}
		if got == len(nums) {
			lines = append(lines, fmt.Sprintf("✓ %s：备份的 %d 行现在都在库中", tbl, len(nums)))
		} else {
			lines = append(lines, fmt.Sprintf("✗ %s：备份 %d 行，库里只找到 %d 行（可能有行被跳过）", tbl, len(nums), got))
		}
	}
	if restoreCounts {
		for _, c := range counters {
			var cur string
			var q string
			var arg any
			if c.Table == "pmc_wo" {
				q = `SELECT serial_count::text FROM "smom"."pmc_wo" WHERE wo_no = $1`
				arg = c.Key
			} else {
				q = `SELECT current_seq::text FROM "smom"."sys_code_seq" WHERE id = $1`
				arg = counterID(c.Key)
			}
			if err := conn.QueryRow(ctx, q, arg).Scan(&cur); err != nil {
				lines = append(lines, "✗ "+c.Table+"."+c.Field+" 复核失败："+dbx.FriendlyErr(err))
				continue
			}
			if strings.TrimSpace(cur) == strings.TrimSpace(c.OldVal) {
				lines = append(lines, fmt.Sprintf("✓ %s.%s = %s（已还原到执行前）", c.Table, c.Field, cur))
			} else {
				lines = append(lines, fmt.Sprintf("✗ %s.%s 现在是 %s，目标是 %s", c.Table, c.Field, cur, c.OldVal))
			}
		}
	}
	return lines
}

// counterID 从 "id=12（2392A...）" 里取回 id。
func counterID(key string) string {
	s := strings.TrimSpace(key)
	if strings.HasPrefix(s, "id=") {
		s = s[3:]
	}
	if i := strings.Index(s, "（"); i > 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
