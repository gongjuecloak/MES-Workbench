package backup

// 选择性恢复的执行：按预检结果把备份行写回，并复核行数与计数器。

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/audit"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const CounterDatabaseSQL = `SELECT current_database() || '@' || COALESCE(inet_server_addr()::text,'local') || ':' || COALESCE(inet_server_port()::text,'')`

func HandleRollbackApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		Params        model.APIParams `json:"params"`
		Dir           string          `json:"dir"`
		Confirm       string          `json:"confirm"`
		Groups        []rbGroupKey    `json:"groups"`
		RestoreCounts bool            `json:"restoreCounts"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	if req.Confirm != "CONFIRM" {
		logx.LogWarn("恢复被拒绝：未收到 CONFIRM（确认值=%q）", req.Confirm)
		util.WriteJSON(w, 400, map[string]string{"error": "需要输入 CONFIRM 才执行恢复"})
		return
	}
	if len(req.Groups) == 0 && !req.RestoreCounts {
		util.WriteJSON(w, 400, map[string]string{"error": "没有选择任何要恢复的内容"})
		return
	}
	dir, err := safeBackupDir(req.Dir)
	if err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	creds.FillCreds(&req.Params)
	logx.LogInfo("恢复请求（已确认 CONFIRM）: 备份目录=%s 分组=%d 还原计数=%v | %s",
		dir, len(req.Groups), req.RestoreCounts, logx.ConnSummary(req.Params))

	m, mwarns, err := verifyManifest(dir)
	if err != nil {
		logx.LogError("恢复被拒绝：%v", err)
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
	want := map[string]bool{}
	for _, g := range req.Groups {
		want[g.Table+"|"+g.Seg] = true
	}
	var picked []rbEntry
	for _, e := range entries {
		if want[e.Table+"|"+e.Seg] {
			picked = append(picked, e)
		}
	}

	conn, ctx, _, cleanup, err := dbx.DialAndConnect(req.Params)
	if err != nil {
		logx.LogError("恢复连接失败: %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err)})
		return
	}
	defer cleanup()

	// 真正动手前再预检一次：预览到执行之间库可能又变了。
	pf, perr := restorePreflight(ctx, conn, dir, picked)
	if perr != nil {
		logx.LogError("恢复被拒绝：预检失败 %v", perr)
		util.WriteJSON(w, 500, map[string]any{"error": "恢复前预检失败，未做任何修改：" + dbx.FriendlyErr(perr)})
		return
	}
	if !pf.Safe {
		logx.LogWarn("恢复被拒绝：预检发现阻断性问题（%d 项）", len(pf.Checks))
		util.WriteJSON(w, 409, map[string]any{
			"error":     "恢复前预检未通过（字段不兼容或非空违规），已阻止，未做任何修改。",
			"code":      "preflight",
			"preflight": pf,
		})
		return
	}

	res, err := applyRestore(ctx, conn, dir, picked, req.RestoreCounts)
	if err != nil {
		logx.LogError("恢复失败，事务已回滚: %v", err)
		util.WriteJSON(w, 500, map[string]any{
			"error":   "恢复失败，事务已回滚：" + dbx.FriendlyErr(err),
			"steps":   res.Steps,
			"preSnap": res.PreSnap,
		})
		return
	}
	// 恢复后复核：该回来的行是不是都回来了、计数器是不是真的回到原值。
	verification := verifyRestore(ctx, conn, picked, loadCounters(dir), req.RestoreCounts)
	for _, v := range verification {
		logx.LogInfo("恢复复核: %s", v)
	}
	logx.LogInfo("恢复成功：备份=%s，插入 %d 行，跳过 %d 行，还原计数 %d 条，回滚前快照=%s",
		filepath.Base(dir), res.Inserted, res.Skipped, res.Restored, res.PreSnap)
	undoEntry := audit.Entry{
		Op: "undo", OpID: res.PreSnap, BackupDir: filepath.Base(dir),
		Operator: util.OperatorName(), DelRows: res.Inserted, Steps: len(res.Steps), OK: true,
	}
	if m != nil {
		undoEntry.WoNo = m.WoNo
		undoEntry.SegPrefix = m.SegPrefix
	}
	_ = audit.Append(undoEntry)
	util.WriteJSON(w, 200, map[string]any{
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

// restoreResult 汇总一次恢复的结果。
type restoreResult struct {
	Inserted int
	Skipped  int
	Restored int
	Steps    []string
	PreSnap  string
}

// applyRestore 是恢复的核心：先把「将被覆盖的计数值」留一份快照，再在单事务里
// 把备份行插回（已存在的跳过），可选还原计数值。失败整体回滚。
func applyRestore(ctx context.Context, conn *pgx.Conn, dir string, picked []rbEntry, restoreCounts bool) (*restoreResult, error) {
	res := &restoreResult{}

	// 恢复本身也会改库，先把「将被还原的计数值现在是多少」留一份，
	// 避免恢复后又想退回去却没有依据。
	preDir := filepath.Join(appdata.DirBackups, "pre-rollback-"+time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(preDir, 0o755); err != nil {
		return res, fmt.Errorf("无法创建回滚前快照目录：%w", err)
	}
	var preLines []string
	preLines = append(preLines, "table,key,field,current_value")
	manifest, _ := readManifest(dir)
	for _, c := range loadCounters(dir) {
		var cur string
		var q string
		var arg any
		if c.Table == "pmc_wo" {
			q = `SELECT serial_count::text FROM "smom"."pmc_wo" WHERE wo_no = $1`
			arg = c.Key
		} else {
			idTxt := c.Key
			if i := strings.Index(idTxt, "（"); i > 0 {
				idTxt = idTxt[3:i]
			}
			q = `SELECT current_seq::text FROM "smom"."sys_code_seq" WHERE id = $1::text::bigint`
			arg = idTxt
		}
		if err := conn.QueryRow(ctx, q, arg).Scan(&cur); err != nil && manifest != nil && manifest.Extra["operation"] == "prefix_seq" {
			return res, fmt.Errorf("无法读取恢复前的流水号：%w", err)
		}
		preLines = append(preLines, fmt.Sprintf("%s,%s,%s,%s", c.Table, c.Key, c.Field, cur))
	}
	if err := os.WriteFile(filepath.Join(preDir, "counters-before.csv"), []byte(strings.Join(preLines, "\n")+"\n"), 0o644); err != nil {
		return res, fmt.Errorf("写入回滚前快照失败：%w", err)
	}
	res.PreSnap = preDir
	logx.LogInfo("恢复前快照已保存: %s", preDir)

	tx, err := conn.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("开启事务失败：%w", err)
	}
	defer tx.Rollback(ctx)

	byTable := map[string][]rbEntry{}
	var tableOrder []string
	for _, e := range picked {
		if _, ok := byTable[e.Table]; !ok {
			tableOrder = append(tableOrder, e.Table)
		}
		byTable[e.Table] = append(byTable[e.Table], e)
	}
	for _, tbl := range tableOrder {
		rows := byTable[tbl]
		cols := rows[0].Cols
		// 走 COPY 进临时表再由服务端转换类型：备份 CSV 里到处是字符串，
		// 逐行参数化 INSERT 会让驱动按二进制编码 string 到 integer/timestamp 列而报错。
		stage := "_rb_stage_" + tbl
		if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE TEMP TABLE %s (LIKE %s INCLUDING DEFAULTS) ON COMMIT DROP`,
			stage, barcode.QuoteTable(tbl))); err != nil {
			return res, fmt.Errorf("创建临时表 %s 失败：%w", stage, err)
		}
		var buf bytes.Buffer
		cw := csv.NewWriter(&buf)
		for _, e := range rows {
			if err := cw.Write(e.Row); err != nil {
				return res, fmt.Errorf("生成恢复数据失败：%w", err)
			}
		}
		cw.Flush()
		copySQL := fmt.Sprintf(`COPY %s (%s) FROM STDIN WITH (FORMAT csv, NULL '<NULL>')`,
			stage, barcode.QuoteCols(cols))
		if _, err := tx.Conn().PgConn().CopyFrom(ctx, &buf, copySQL); err != nil {
			return res, fmt.Errorf("导入临时表失败：%w", err)
		}
		var willIns int
		if err := tx.QueryRow(ctx, fmt.Sprintf(
			`SELECT count(*) FROM %s s WHERE NOT EXISTS (SELECT 1 FROM %s t WHERE t.id = s.id)`,
			stage, barcode.QuoteTable(tbl))).Scan(&willIns); err != nil {
			return res, fmt.Errorf("统计待插入行失败：%w", err)
		}
		tag, err := tx.Exec(ctx, fmt.Sprintf(
			`INSERT INTO %s (%s) SELECT %s FROM %s ON CONFLICT DO NOTHING`,
			barcode.QuoteTable(tbl), barcode.QuoteCols(cols), barcode.QuoteCols(cols), stage))
		if err != nil {
			return res, fmt.Errorf("恢复 %s 失败：%w", tbl, err)
		}
		ins := int(tag.RowsAffected())
		res.Inserted += ins
		res.Skipped += len(rows) - ins
		res.Steps = append(res.Steps, fmt.Sprintf("恢复 %s：备好 %d 行，实际插入 %d 行，跳过已存在 %d 行（预算 %d）",
			tbl, len(rows), ins, len(rows)-ins, willIns))
		logx.LogInfo("  %s", res.Steps[len(res.Steps)-1])
	}

	if restoreCounts {
		for _, c := range loadCounters(dir) {
			if manifest != nil && manifest.Extra["operation"] == "prefix_seq" {
				if err := restorePrefixCounter(ctx, tx, manifest, c); err != nil {
					return res, err
				}
				res.Restored++
				res.Steps = append(res.Steps, fmt.Sprintf("还原流水号 %s = %s", c.Key, c.OldVal))
				continue
			}
			var q string
			var args []any
			if c.Table == "pmc_wo" {
				q = `UPDATE "smom"."pmc_wo" SET serial_count = $1 WHERE wo_no = $2`
				args = []any{c.OldVal, c.Key}
			} else {
				idTxt := c.Key
				if i := strings.Index(idTxt, "（"); i > 0 {
					idTxt = idTxt[3:i]
				}
				q = `UPDATE "smom"."sys_code_seq" SET current_seq = $1 WHERE id = $2`
				args = []any{c.OldVal, idTxt}
			}
			tag, err := tx.Exec(ctx, q, args...)
			if err != nil {
				return res, fmt.Errorf("还原 %s 失败：%w", c.Table, err)
			}
			res.Restored += int(tag.RowsAffected())
			res.Steps = append(res.Steps, fmt.Sprintf("还原 %s %s.%s = %s（影响 %d 行）", c.Table, c.Key, c.Field, c.OldVal, tag.RowsAffected()))
			logx.LogInfo("  %s", res.Steps[len(res.Steps)-1])
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("提交失败：%w", err)
	}
	return res, nil
}

func restorePrefixCounter(ctx context.Context, tx pgx.Tx, manifest *backupManifest, c rbCounter) error {
	if !manifest.Finished || c.Table != "sys_code_seq" || c.Field != "current_seq" {
		return fmt.Errorf("流水号备份尚未完成或格式不符")
	}
	var database string
	if err := tx.QueryRow(ctx, CounterDatabaseSQL).Scan(&database); err != nil || database != manifest.Extra["database"] {
		return fmt.Errorf("恢复连接的数据库与备份时不同")
	}
	old, oldErr := strconv.ParseInt(c.OldVal, 10, 64)
	id, idErr := strconv.ParseInt(counterID(c.Key), 10, 64)
	expected, expectedErr := strconv.ParseInt(manifest.Extra["expectedSeq"], 10, 64)
	if oldErr != nil || idErr != nil || expectedErr != nil || id <= 0 || old < 0 || expected < 0 || manifest.Extra["prefix"] == "" {
		return fmt.Errorf("流水号备份缺少有效的号段或计数值")
	}
	tag, err := tx.Exec(ctx, `UPDATE smom.sys_code_seq s SET current_seq=$1
		WHERE s.id=$2 AND s.seg_merge=$3 AND s.current_seq=$4
		AND COALESCE(to_jsonb(s)->>'tenant_id', (
			SELECT r.tenant_id::text FROM smom.sys_code_rule r WHERE r.id::text =
			COALESCE(to_jsonb(s)->>'rule_id',to_jsonb(s)->>'code_rule_id',to_jsonb(s)->>'generation_rule_id')
		)) = $5
		AND ($1 >= $4 OR NOT EXISTS (
			SELECT 1 FROM smom.mes_serial_no n WHERE n.tenant_id::text=$5
			AND (starts_with(n.serial_no,$6) OR starts_with(n.serial_no,regexp_replace(s.seg_merge,'_[0-9]+_?$',''))
			OR n.generation_rule_id::text=COALESCE(to_jsonb(s)->>'rule_id',to_jsonb(s)->>'code_rule_id',to_jsonb(s)->>'generation_rule_id'))
		))`, old, id, manifest.SegPrefix, expected, manifest.Extra["tenant"], manifest.Extra["prefix"])
	if err != nil {
		return fmt.Errorf("还原流水号失败：%w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("流水号已变化、号段归属不符，或范围内已有条码，无法恢复")
	}
	return nil
}

// latestUndoable 找最近一次「执行成功」的备份目录。
// 只认 backup-* 且 manifest 标记 finished 的：失败回滚的那次没删掉东西，不需要撤销。
