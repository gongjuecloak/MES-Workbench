package httpapi

// 只读接口：抓号段、打印记录、影响预览，以及执行前的一致性重取。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/buildinfo"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

func handleDetect(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var ap model.APIParams
	if err := json.NewDecoder(r.Body).Decode(&ap); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	creds.FillCreds(&ap)
	p := toParams(ap)
	if strings.TrimSpace(p.WoNo) == "" {
		util.WriteJSON(w, 400, map[string]string{"error": "主工单号 wo_no 未填写：请先填工单号再抓取号段"})
		return
	}
	businessNo := p.BusinessNo
	if businessNo == "" {
		businessNo = p.WoNo
	}
	woNoSerial := p.WoNoSerial
	if woNoSerial == "" {
		woNoSerial = p.WoNo
	}
	logx.LogInfo("抓取号段请求: %s | wo_no=%s business_no=%s wo_no_serial=%s", logx.ConnSummary(ap), p.WoNo, businessNo, woNoSerial)

	conn, ctx, _, cleanup, err := dbx.DialAndConnect(ap)
	if err != nil {
		logx.LogError("抓取号段连接失败: %s | 原因: %v", logx.ConnSummary(ap), err)
		util.WriteJSON(w, 500, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err)})
		return
	}
	defer cleanup()

	queries := []struct {
		name string
		sql  string
		arg  string
	}{
		{"sys_label_print_record", `SELECT serial_number::text, COUNT(*) FROM "smom"."sys_label_print_record" WHERE business_no = $1 AND serial_number IS NOT NULL GROUP BY serial_number`, businessNo},
		{"mes_serial_no_flow", `SELECT serial_no::text, COUNT(*) FROM "smom"."mes_serial_no_flow" WHERE wo_no = $1 AND serial_no IS NOT NULL GROUP BY serial_no`, p.WoNo},
		{"mes_serial_no", `SELECT serial_no::text, COUNT(*) FROM "smom"."mes_serial_no" WHERE wo_no = $1 AND serial_no IS NOT NULL GROUP BY serial_no`, woNoSerial},
	}

	prefixRows := map[string]map[string]int{}
	samples := map[string][]string{}
	var order []string

	for _, q := range queries {
		rows, err := conn.Query(ctx, q.sql, q.arg)
		if err != nil {
			logx.LogWarn("抓号段：查询 %s 失败: %v", q.name, err)
			continue
		}
		n, total := 0, 0
		for rows.Next() {
			var sn string
			var cnt int
			if err := rows.Scan(&sn, &cnt); err != nil {
				continue
			}
			n++
			total += cnt
			pf := barcode.ParseSegmentPrefix(sn)
			if pf == "" {
				continue
			}
			if prefixRows[pf] == nil {
				prefixRows[pf] = map[string]int{}
				order = append(order, pf)
			}
			prefixRows[pf][q.name] += cnt
			if len(samples[pf]) < 3 {
				samples[pf] = append(samples[pf], sn)
			}
		}
		rows.Close()
		logx.LogInfo("抓号段：%s 取到 %d 个流水号 / %d 条记录", q.name, n, total)
	}

	resp := model.DetectResp{WorkOrder: p.WoNo}
	sort.Strings(order)
	for _, pf := range order {
		c := model.SegCandidate{Prefix: pf, Samples: samples[pf]}
		for name, cnt := range prefixRows[pf] {
			c.Sources = append(c.Sources, model.SegSource{Table: name, Rows: cnt})
		}
		sort.Slice(c.Sources, func(i, j int) bool { return c.Sources[i].Table < c.Sources[j].Table })
		rows, err := conn.Query(ctx, `SELECT id, seg_merge, current_seq FROM "smom"."sys_code_seq" WHERE seg_merge LIKE $1 ORDER BY id`, pf+"%")
		if err != nil {
			resp.Warnings = append(resp.Warnings, fmt.Sprintf("号段 %s 查询 sys_code_seq 失败: %v", pf, err))
		} else {
			for rows.Next() {
				var cs model.CodeSeqRow
				if err := rows.Scan(&cs.ID, &cs.SegMerge, &cs.CurrentSeq); err == nil {
					c.CodeSeqs = append(c.CodeSeqs, cs)
				}
			}
			rows.Close()
		}
		if len(c.CodeSeqs) == 0 {
			resp.Warnings = append(resp.Warnings, fmt.Sprintf("号段 %s 没有对应的 sys_code_seq 记录，无法重置流水号。", pf))
		}
		if len(c.CodeSeqs) > 1 {
			resp.Warnings = append(resp.Warnings, fmt.Sprintf("号段 %s 在 sys_code_seq 里有 %d 条记录（seg_merge 重复），必须选定具体一条再执行，否则可能同时改掉多条。", pf, len(c.CodeSeqs)))
		}
		resp.Segments = append(resp.Segments, c)
	}
	if len(resp.Segments) == 0 {
		resp.Warnings = append(resp.Warnings, "没有从任何一张表里抓到流水号，请确认工单号是否正确。")
	} else if len(resp.Segments) > 1 {
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("该工单涉及 %d 个不同号段，请确认要重置哪一个（流水号计数器按号段独立计数）。", len(resp.Segments)))
	}
	for _, wn := range resp.Warnings {
		logx.LogWarn("抓号段预警: %s", wn)
	}
	logx.LogInfo("抓取号段完成：工单 %s 得到 %d 个号段", p.WoNo, len(resp.Segments))
	util.WriteJSON(w, 200, resp)
}

// handlePrintLog 只读：按工单号单独列出 mes_label_print_log 的打印批次。
// 单独开一个接口，是为了让「这批打印记录到底长什么样、要不要删」在执行前就能看清，
// 而不是非得跑一遍完整的清理查询才知道。
func handlePrintLog(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var ap model.APIParams
	if err := json.NewDecoder(r.Body).Decode(&ap); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	creds.FillCreds(&ap)
	p := toParams(ap)
	if strings.TrimSpace(p.WoNo) == "" {
		util.WriteJSON(w, 400, map[string]string{"error": "主工单号 wo_no 未填写：先填工单号才能查打印记录"})
		return
	}
	conn, ctx, _, cleanup, err := dbx.DialAndConnect(ap)
	if err != nil {
		logx.LogError("打印记录查询连接失败: %s | 原因: %v", logx.ConnSummary(ap), err)
		util.WriteJSON(w, 500, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err)})
		return
	}
	defer cleanup()

	var total int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM "smom"."mes_label_print_log" WHERE wo_no = $1`, p.WoNo).Scan(&total); err != nil {
		logx.LogError("打印记录统计失败: %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "统计 mes_label_print_log 失败：" + dbx.FriendlyErr(err)})
		return
	}
	o := model.Op{Key: "P1", Label: "mes_label_print_log（按 wo_no）", Kind: "select",
		SQL: `SELECT id, print_batch_no, start_serial_no, end_serial_no, total_count,
       template_code, template_name, printer_name, operator_name, print_reason,
       print_time, wo_no, status
  FROM "smom"."mes_label_print_log"
 WHERE wo_no = $1
 ORDER BY print_time, id
 LIMIT 500`,
		Args: []any{p.WoNo}}
	cols, rows, err := dbx.QueryRows(ctx, conn, o)
	if err != nil {
		logx.LogError("打印记录查询失败: %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "查询 mes_label_print_log 失败：" + dbx.FriendlyErr(err)})
		return
	}
	logx.LogInfo("打印记录预览：工单 %s 共 %d 条（返回 %d 行，只读）", p.WoNo, total, len(rows))
	util.WriteJSON(w, 200, map[string]any{
		"woNo":  p.WoNo,
		"cols":  cols,
		"rows":  rows,
		"total": total,
		"shown": len(rows),
		"sql":   `SELECT * FROM "smom"."mes_label_print_log" WHERE wo_no = $1`,
	})
}

func handlePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var ap model.APIParams
	if err := json.NewDecoder(r.Body).Decode(&ap); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	creds.FillCreds(&ap)
	p := toParams(ap)
	if strings.TrimSpace(p.WoNo) == "" {
		util.WriteJSON(w, 400, map[string]string{"error": "主工单号 wo_no 未填写：没有工单号就不知道要清理谁，请先填再查询"})
		return
	}
	// 未识别号段时不允许做「清理预览」：这时候的删除范围是整个工单，不是一次可核对的变更。
	// 例外：手工填了条码前缀（高级参数），范围同样被锁死，可以照常预览。
	if barcode.ResolveSegPrefix(p) == "" && strings.TrimSpace(p.SerialPrefix) == "" {
		logx.LogWarn("预览被拒绝：尚未识别号段，删除范围会覆盖整个工单")
		util.WriteJSON(w, 400, map[string]any{
			"error": "还没识别号段：这时删除会覆盖该工单下所有条码，不能当作一次可核对的变更。请先在「工单与条码范围」里抓取并选定号段。",
			"code":  "no_segment",
		})
		return
	}
	logx.LogInfo("预览请求: %s", logx.ConnSummary(ap))
	// 先做一次连通性检查：连不上就直接报「连接失败」，而不是让十来条 SQL 各自失败一遍。
	// 检查完立刻归还，把连接让给下面的并发分片。
	_, _, _, cleanupCheck, cerr := dbx.DialAndConnect(ap)
	if cerr != nil {
		logx.LogError("预览连接失败: %s | 原因: %v", logx.ConnSummary(ap), cerr)
		util.WriteJSON(w, 500, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(cerr)})
		return
	}
	cleanupCheck()
	logx.LogInfo("预览连接成功: %s", logx.ConnSummary(ap))

	selects, mutations := barcode.BuildOps(p)

	// 这十来条 SELECT 彼此独立，串行跑在 SSH 隧道下就是一轮轮往返。
	// 并发跑（最多 3 路，可用 MES_PREVIEW_CONCURRENCY 调成 1 回退串行），
	// 结果按原顺序落位，后面的推算与展示逻辑完全不用改。
	sels := make([]model.SelectResult, 0, len(selects))
	counts := map[string]int{}
	var softWarns []string

	raw := make([]model.SelectResult, len(selects))
	rawErr := make([]error, len(selects))
	sem := make(chan struct{}, dbx.PreviewConcurrency())
	var wg sync.WaitGroup
	for i, o := range selects {
		wg.Add(1)
		go func(i int, o model.Op) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			c, cctx, _, done, err := dbx.DialAndConnect(ap)
			if err != nil {
				rawErr[i] = err
				return
			}
			defer done()
			raw[i], rawErr[i] = dbx.CollectSelect(cctx, c, o, 200)
		}(i, o)
	}
	wg.Wait()

	for i, o := range selects {
		if err := rawErr[i]; err != nil {
			// 打印记录这张表在别的库里可能不存在：只降级成预警，不因此阻断整次核对。
			if o.Key == "S9" {
				logx.LogWarn("预览查询失败 [%s]: %v（已跳过）", o.Label, err)
				softWarns = append(softWarns, fmt.Sprintf("mes_label_print_log 查询失败，本次跳过这张表：%v", err))
				continue
			}
			logx.LogError("预览查询失败 [%s]: %v", o.Label, err)
			util.WriteJSON(w, 500, map[string]string{"error": fmt.Sprintf("%s 查询失败：%s", o.Label, dbx.FriendlyErr(err))})
			return
		}
		counts[o.Key] = raw[i].Count
		sels = append(sels, raw[i])
		logx.LogInfo("预览查询 [%s] 命中 %d 行", o.Key, raw[i].Count)
	}
	warns := append(softWarns, checkPrefixConsistency(p, sels)...)
	segP := barcode.ResolveSegPrefix(p)
	if p.SegSeqID == 0 && strings.TrimSpace(p.SegMergeExact) == "" && strings.TrimSpace(p.SegMergePrefix) == "" {
		warns = append(warns, "尚未选定要重置的号段：本次不会改动 sys_code_seq（流水号计数器）。如需重置，请先点「① 从工单抓取号段」并选中一条记录。")
	}

	// current_seq 重置值推算：以「条码唯一」为口径算出推荐值。
	// 用户没填这一项时直接采用推荐值（否则 U2 会带着空串进计划，执行必然失败），
	// 并且要用补好的参数重建变更语句 —— 计划指纹也得跟着变，前端填入同一个值才能对上。
	seqSug := barcode.BuildSeqSuggestion(p, sels)
	if seqSug != nil && !seqSug.NotApplicable && strings.TrimSpace(p.NewCurrentSeq) == "" {
		p.NewCurrentSeq = util.FormatInt(seqSug.Suggested)
		seqSug.AutoFilled = true
		_, mutations = barcode.BuildOps(p)
		warns = append(warns, fmt.Sprintf(
			"current_seq 没有填，已按条码去重推算为 %d（%s）。如果需要别的值，改完必须重新核对，旧计划会作废。",
			seqSug.Suggested, barcode.SeqBasisShort(seqSug)))
	}
	// 没选定具体号段记录时 U2 不会生成：填了也是白填，必须当场说清楚。
	if seqSug != nil && seqSug.NotApplicable && strings.TrimSpace(p.NewCurrentSeq) != "" {
		warns = append(warns, "你填了 current_seq，但还没有在号段列表里选中具体那一条记录，"+
			"本次执行不会改动 sys_code_seq（这个值不生效）。需要改就回去选一条再核对；不改就把这个值清空。")
	}
	// serial_count 同理：前端留空会传 -1，这里补上推荐值。
	// 绝不能把 -1 交给 U1 —— 那会把 pmc_wo.serial_count 写成负数。
	if p.NewSerialCount < 0 {
		if seqSug != nil && seqSug.HasSerial {
			p.NewSerialCount = int(seqSug.SerialSuggest)
			seqSug.SerialFilled = true
			warns = append(warns, fmt.Sprintf(
				"serial_count 没有填，已按「现值 − 本次删除数」推算为 %d（%s）。",
				seqSug.SerialSuggest, seqSug.SerialBasis))
		} else {
			p.NewSerialCount = 0
			warns = append(warns, "serial_count 没有填、也没读到 pmc_wo 的现值，先按 0 处理。"+
				"请确认这个工单删完之后确实一条条码都不剩。")
		}
		_, mutations = barcode.BuildOps(p)
	}
	if seqSug != nil {
		logx.LogInfo("current_seq 推算：现值 %d → 推荐 %d（删 %d 个唯一条码，剩 %d 个，最大流水 %d，依据 %s，自动填入=%v）",
			seqSug.OldSeq, seqSug.Suggested, seqSug.DelDistinct, seqSug.KeepRows, seqSug.KeepMax, seqSug.Mode, seqSug.AutoFilled)
	}

	plan := barcode.BuildPlan(mutations, counts)
	fuse := barcode.EvalFuse(plan)
	if fuse.Triggered {
		warns = append(warns, fmt.Sprintf(
			"本次将删除 %d 行，超过单次阈值 %d 行：执行时除了确认词，还要再输入工单号末四位。请再核对一遍号段是否选对。",
			fuse.DelRows, fuse.Limit))
	}
	for _, wn := range warns {
		logx.LogWarn("预警: %s", wn)
	}

	// 差异分析：每表命中/删除/保留、条码起止、跨表关联、计数器前后值。
	diff := barcode.BuildDiff(p, sels, plan)

	// 操作计划：后端持有，前端只拿 id。执行时用它比对，避免「核对之后再被改参数」。
	updSteps := 0
	for _, it := range plan {
		if strings.HasPrefix(it.Key, "U") {
			updSteps++
		}
	}
	pl := &barcode.ExecPlan{
		ID:          barcode.NewPlanID(),
		Fingerprint: barcode.FingerprintOf(p),
		WoNo:        p.WoNo,
		SegPrefix:   segP,
		Snapshot:    barcode.SnapshotOf(sels),
		Confirm:     barcode.ConfirmToken(segP),
		DelRows:     fuse.DelRows,
		KeepRows:    diff.KeepRows,
		UpdSteps:    updSteps,
		StepCount:   len(plan),
		DelPrintLog: p.DelPrintLog,
		CreatedAt:   time.Now(),
		ExpiresAt:   time.Now().Add(barcode.PlanTTL()),
		Operator:    util.OperatorName(),
	}
	barcode.PutPlan(pl)
	barcode.DiscardOtherPlans(pl.Fingerprint, pl.ID)

	logx.LogInfo("预览完成，共 %d 张表，变更计划 %d 条，预警 %d 条，预计删除 %d 行，计划 %s（%s 内有效）",
		len(sels), len(plan), len(warns), fuse.DelRows, pl.ID, barcode.HumanDuration(barcode.PlanTTL()))
	util.WriteJSON(w, 200, map[string]any{
		"selects":  sels,
		"plan":     plan,
		"warnings": warns,
		// snapshot 与 confirmWord 是执行阶段的凭据：
		// 执行时会重新算一遍快照，对不上就中止，避免「看完预览后数据又变了」。
		"snapshot":      barcode.SnapshotOf(sels),
		"confirmWord":   barcode.ConfirmToken(segP),
		"confirmHint":   confirmHint(segP),
		"fuse":          fuse,
		"diff":          diff,
		"seqSuggestion": seqSug,
		"planId":        pl.ID,
		"expiresAt":     pl.ExpiresAt.Format("2006-01-02 15:04:05"),
		"ttlSec":        int(time.Until(pl.ExpiresAt).Seconds()),
		"fingerprint":   pl.Fingerprint,
		"operator":      pl.Operator,
		"previewedAt":   buildinfo.NowStamp(),
	})
}

// refreshSelects 用同一批只读语句重新取一次实况，用于执行前的一致性校验。
// 只取行数即可（S8 是聚合结果，需要拿到那 3 行内容才能比对删/留）。
func refreshSelects(ctx context.Context, conn *pgx.Conn, selects []model.Op) ([]model.SelectResult, error) {
	out := make([]model.SelectResult, 0, len(selects))
	for _, o := range selects {
		maxRows := 0
		if o.Key == "S8" {
			maxRows = 10
		}
		sr, err := dbx.CollectSelect(ctx, conn, o, maxRows)
		if err != nil {
			// 与预览保持一致：打印记录表在别的库里可能不存在，降级而不是整次失败。
			if o.Key == "S9" {
				logx.LogWarn("执行前复核跳过 %s：%v", o.Label, err)
				continue
			}
			return nil, fmt.Errorf("%s 查询失败：%s", o.Label, dbx.FriendlyErr(err))
		}
		out = append(out, sr)
	}
	return out, nil
}
