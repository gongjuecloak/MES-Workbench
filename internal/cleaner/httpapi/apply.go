package httpapi

// 执行接口与它的把关规则：计划作废、操作员、确认词、号段一致性告警。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/audit"
	"smom-helper-workbench/internal/cleaner/backup"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"strconv"
	"strings"
	"time"
)

// counterVal 从查询结果里取某个表某个字段的第一行值（用于审计的「改动前/后」）。
func counterVal(sels []model.SelectResult, key, col string) string {
	sr := model.FindSel(sels, key)
	if sr == nil || len(sr.Rows) == 0 {
		return ""
	}
	return strings.TrimSpace(model.Cell(sr.Rows[0], model.ColIndex(sr.Cols), col))
}

// confirmHint 给前端显示「要输入什么」，避免只给一个词却不知道它是哪来的。
func confirmHint(segPrefix string) string {
	seg := strings.TrimSpace(segPrefix)
	if seg == "" {
		return "请先选定号段"
	}
	return "号段 " + seg + " 的末 4 位（" + barcode.ConfirmToken(seg) + "）"
}

// checkPrefixConsistency 核对「删除范围」是否符合预期：
// 已选定号段时，确认该号段在本工单下确有条码，并明确告知有多少其它号段的条码被保留；
// 未选定号段时，明确警告删除会覆盖该工单下所有号段。
func checkPrefixConsistency(p model.Params, sels []model.SelectResult) []string {
	segP := barcode.ResolveSegPrefix(p)
	var warns []string

	// 打印记录一旦勾选删除，范围就是整张工单，无法按号段收窄 —— 必须显式说出来。
	if p.DelPrintLog {
		n := 0
		for _, sr := range sels {
			if sr.Key == "S9" {
				n = sr.Count
			}
		}
		warns = append(warns, fmt.Sprintf(
			"已勾选「同时删除打印记录」：mes_label_print_log 会按工单号 %s 整单删除 %d 行。"+
				"这张表按批次记录起止流水号、没有逐条条码列，所以无法像其它表那样只删所选号段；"+
				"只想清号段、保留打印记录的话，请取消勾选。", p.WoNo, n))
	}

	if segP == "" {
		var hits []string
		for _, sr := range sels {
			if (sr.Key == "S2" || sr.Key == "S3" || sr.Key == "S4") && sr.Count > 0 {
				hits = append(hits, fmt.Sprintf("%s %d 条", sr.Label, sr.Count))
			}
		}
		if len(hits) > 0 {
			warns = append(warns, "⚠ 未选定号段：本次删除会覆盖该工单下【所有号段】的条码（"+
				strings.Join(hits, "、")+"）。若只想清某一个号段，请先点「从工单抓取号段」并选定一条。")
		}
		return warns
	}

	for _, sr := range sels {
		if sr.Key != "S8" {
			continue
		}
		ci := map[string]int{}
		for i, c := range sr.Cols {
			ci[c] = i
		}
		di, ki, ti := ci["will_delete_this_seg"], ci["will_keep_other_seg"], ci["tbl"]
		totalDel, totalKeep := 0, 0
		var keepDetail []string
		for _, row := range sr.Rows {
			if ti >= len(row) || di >= len(row) || ki >= len(row) {
				continue
			}
			d, _ := strconv.Atoi(row[di])
			k, _ := strconv.Atoi(row[ki])
			totalDel += d
			totalKeep += k
			if k > 0 {
				keepDetail = append(keepDetail, fmt.Sprintf("%s %d 条", row[ti], k))
			}
		}
		if totalDel == 0 {
			warns = append(warns, fmt.Sprintf(
				"所选号段「%s」在该工单下没有任何条码可删（将删除 0 条）。该工单下还有其它号段 %d 条会被保留，请确认是否选错了号段。",
				segP, totalKeep))
		} else if totalKeep > 0 {
			warns = append(warns, fmt.Sprintf(
				"删除范围已限定为号段「%s」：将删 %d 条；同工单下另有其它号段 %d 条（%s）会被保留、不会删除。",
				segP, totalDel, totalKeep, strings.Join(keepDetail, "、")))
		}
	}
	return warns
}

// applyRequest 是执行请求。三道闸都要带齐：
//   - PlanID    预览时后端签发的操作计划（必填，一次性、带有效期）
//   - Confirm   动态确认词（所选号段的末 4 位）
//   - WoConfirm 删除量超过阈值时的工单号末四位
//
// IdemKey 用来防网络重试：同一个键重复提交只会真正执行一次。
type applyRequest struct {
	Params    model.APIParams   `json:"params"`
	PlanID    string            `json:"planId"`
	IdemKey   string            `json:"idemKey"`
	Confirm   string            `json:"confirm"`
	WoConfirm string            `json:"woConfirm"`
	Snapshot  map[string]string `json:"snapshot"`
}

func handleApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req applyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}

	// 幂等键先看：上一次同样的请求已经成功了，就直接把结果原样还回去，
	// 绝不再删一遍。这是「网络抖动导致浏览器重发」的唯一兜底。
	if code, body, ok := barcode.IdemGet(req.IdemKey); ok {
		logx.LogWarn("执行请求重复提交（幂等键 %s），直接返回上次结果，未再次改库", req.IdemKey)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Idempotent-Replay", "1")
		w.WriteHeader(code)
		_, _ = w.Write(body)
		return
	}

	creds.FillCreds(&req.Params)
	p := toParams(req.Params)
	startedAt := time.Now()
	if strings.TrimSpace(p.WoNo) == "" {
		util.WriteJSON(w, 400, map[string]string{"error": "主工单号 wo_no 未填写：不能执行清理"})
		return
	}
	if p.NewSerialCount < 0 {
		util.WriteJSON(w, 400, map[string]string{"error": "serial-count 必填"})
		return
	}
	// current_seq 是否必填取决于「有没有选定具体号段记录」：
	// 没选定时 U2 不会生成，填了也不生效 —— 与其收下这个值让人误会，不如直说。
	hasSeg := barcode.HasSegRef(p)
	if v := strings.TrimSpace(p.NewCurrentSeq); v != "" {
		_, seqErr := strconv.ParseInt(v, 10, 64)
		if seqErr != nil {
			util.WriteJSON(w, 400, map[string]any{
				"error": "current-seq 必须是整数（该号段当前的流水号，例如 141）",
				"code":  "bad_seq",
			})
			return
		}
		if !hasSeg {
			util.WriteJSON(w, 400, map[string]any{
				"error": "你填了 current_seq，但还没有在号段列表里选中具体那一条记录，本次执行不会改动 sys_code_seq。" +
					"要么回去选中一条再核对，要么把这个值清空后重试。",
				"code": "seq_no_target",
			})
			return
		}
	} else if hasSeg {
		util.WriteJSON(w, 400, map[string]any{
			"error": "已选定号段，current-seq 必填（删完之后该号段的流水号，填 0 表示整段清零）",
			"code":  "bad_seq",
		})
		return
	}
	// 没有号段前缀时，删除会扩散到该工单下所有号段的条码 —— 直接拒绝执行，必须先选定号段。
	segP := barcode.ResolveSegPrefix(p)
	if segP == "" {
		logx.LogWarn("执行被拒绝：未确定号段前缀，删除会覆盖整个工单下所有号段")
		util.WriteJSON(w, 400, map[string]any{"error": "未确定号段：删除范围会覆盖该工单下所有号段的条码。请先点「从工单抓取号段」并选定一条记录，再执行。", "code": "no_segment"})
		return
	}
	// 必须按 id 精确选中号段：按 seg_merge 前缀匹配可能同时命中多条记录，
	// U2 会把它们一起改掉，而推荐值只按第一条算 —— 两者范围不一致，不能执行。
	if p.SegSeqID <= 0 {
		logx.LogWarn("执行被拒绝：没有按 id 精确选中号段（segSeqId=%d）", p.SegSeqID)
		util.WriteJSON(w, 409, map[string]any{
			"error": "执行前必须在「工单与条码范围」的号段列表里选中具体那一条记录（按 id 精确）。" +
				"只凭号段前缀匹配可能同时命中多条 sys_code_seq 记录，重置会把它们一起改掉。",
			"code": "need_exact_seg",
		})
		return
	}
	// 闸〇：操作计划。没有计划 / 计划过期 / 参数改过，一律不许执行。
	pl, perr := barcode.CheckPlan(req.PlanID, p)
	if perr != nil {
		logx.LogWarn("执行被拒绝：%s（%s）", perr.Msg, perr.Code)
		util.WriteJSON(w, 409, map[string]any{"error": perr.Msg, "code": perr.Code})
		return
	}
	// 闸一：动态确认词。固定单词敲顺手了等于没确认，这里要求打出所选号段的末 4 位。
	// 报错里不回显正确答案：回显了就等于把确认词直接告诉人，失去意义。
	wantToken := barcode.ConfirmToken(segP)
	if !strings.EqualFold(strings.TrimSpace(req.Confirm), wantToken) {
		logx.LogWarn("执行被拒绝：确认词不正确（收到 %q）", req.Confirm)
		util.WriteJSON(w, 400, map[string]any{
			"error": fmt.Sprintf("确认词不正确。请填写号段「%s」的末 4 位后再执行。", segP),
			"code":  "bad_confirm",
		})
		return
	}

	logx.LogInfo("执行请求（计划 %s / 确认词通过）: %s | woNo=%s serialCount=%d currentSeq=%s",
		pl.ID, logx.ConnSummary(req.Params), p.WoNo, p.NewSerialCount, p.NewCurrentSeq)
	conn, ctx, _, cleanup, err := dbx.DialAndConnect(req.Params)
	if err != nil {
		logx.LogError("执行连接失败: %s | 原因: %v", logx.ConnSummary(req.Params), err)
		util.WriteJSON(w, 500, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err), "code": "conn"})
		return
	}
	defer cleanup()
	logx.LogInfo("执行连接成功: %s", logx.ConnSummary(req.Params))

	selects, mutations := barcode.BuildOps(p)

	// 闸二：一致性校验。预览到现在可能过了几分钟，中间谁又打了条码、别的程序动过这几张表，
	// 都会让「你核对过的数字」和「真正要删的东西」对不上。这里重新数一遍，不一致就中止。
	cur, err := refreshSelects(ctx, conn, selects)
	if err != nil {
		logx.LogError("执行前复核失败: %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "执行前复核失败：" + dbx.FriendlyErr(err)})
		return
	}
	if diffs := barcode.DiffSnapshot(pl.Snapshot, cur); len(diffs) > 0 {
		logx.LogWarn("执行被拒绝：预览后数据发生变化，差异 %d 处", len(diffs))
		for _, d := range diffs {
			logx.LogWarn("  差异: %s", d)
		}
		util.WriteJSON(w, 409, map[string]any{
			"error": "预览之后数据发生了变化，已中止（未做任何修改）。请重新点「只读核对」看清楚再执行。",
			"code":  "stale",
			"diffs": diffs,
		})
		return
	}

	counts := map[string]int{}
	for _, sr := range cur {
		counts[sr.Key] = sr.Count
	}
	plan := barcode.BuildPlan(mutations, counts)
	fuse := barcode.EvalFuse(plan)

	// 闸三：删除量熔断。行数超过阈值时，再要一次工单号末四位 —— 选错号段往往一删就是整单。
	if fuse.Triggered {
		wantWo := barcode.WoTailOf(p.WoNo)
		if !strings.EqualFold(strings.TrimSpace(req.WoConfirm), wantWo) {
			logx.LogWarn("执行被拒绝：删除量 %d 行超过阈值 %d，且未提供正确的工单号末四位", fuse.DelRows, fuse.Limit)
			util.WriteJSON(w, 400, map[string]any{
				"error": fmt.Sprintf("本次要删除 %d 行，超过单次阈值 %d 行。请再输入工单号「%s」的末四位确认。",
					fuse.DelRows, fuse.Limit, p.WoNo),
				"code": "fuse",
				"fuse": fuse,
			})
			return
		}
		logx.LogWarn("已通过删除量熔断确认（%d 行 / 阈值 %d）", fuse.DelRows, fuse.Limit)
	}

	opID := barcode.NewOpID()
	backupDir := filepath.Join(appdata.DirBackups, "backup-"+time.Now().Format("20060102-150405"))
	if err := dbx.BackupRows(ctx, conn, selects, backupDir); err != nil {
		logx.LogError("执行中止：备份失败 %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "备份失败，已中止以免数据丢失：" + dbx.FriendlyErr(err)})
		return
	}
	logx.LogInfo("执行前备份完成，操作ID=%s，目录=%s", opID, backupDir)

	// 备份清单：给每个 CSV 记行数与指纹，恢复前会拿它校验，防止文件被改过还拿去恢复。
	// 同时记下操作 ID、计划 ID、表结构指纹和计数器原值 —— 恢复时能判断「库的结构或值变没变」。
	mani, err := backup.BuildManifest(backupDir, p.WoNo, segP, counts)
	if err != nil {
		logx.LogError("执行中止：生成备份清单失败 %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "生成备份清单失败，已中止：" + err.Error()})
		return
	}
	mani.OpID = opID
	mani.PlanID = pl.ID
	mani.Operator = pl.Operator
	mani.DelRows = fuse.DelRows
	mani.KeepRows = pl.KeepRows
	mani.UpdSteps = pl.UpdSteps
	mani.Counters = backup.CounterSnapshots(p, cur)
	if hashes, herr := backup.SchemaFingerprints(ctx, conn, backup.BackupTables()); herr != nil {
		logx.LogWarn("记录表结构指纹失败（不影响本次执行）：%v", herr)
	} else {
		mani.SchemaHash = hashes
	}
	if err := backup.WriteManifest(backupDir, mani); err != nil {
		logx.LogError("执行中止：写入备份清单失败 %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "写入备份清单失败，已中止：" + err.Error()})
		return
	}

	// 执行期两道附加要求：
	//   Expect —— 每步预计影响行数，实际超出即整体回滚（删多了是危险方向）；
	//   Verify —— 提交前在同一事务里回读，确认写进去的值确实是预期值。
	expect := make(map[string]int, len(plan))
	for _, it := range plan {
		expect[it.Key] = it.EstCount
	}
	verifyKeys := map[string]bool{"S2": true, "S3": true, "S4": true, "S6": true, "S7": true}
	var verify []model.Op
	for _, o := range selects {
		if verifyKeys[o.Key] {
			verify = append(verify, o)
		}
	}

	steps, after, err := dbx.ExecuteInTx(ctx, conn, mutations, dbx.TxOptions{Expect: expect, Verify: verify})
	if err != nil {
		if tooMany, ok := dbx.IsTooManyRows(err); ok {
			logx.LogError("执行被拒绝：实际影响行数超出预计（%s）", tooMany.Error())
			util.WriteJSON(w, 409, map[string]any{
				"error": fmt.Sprintf("实际影响的行数超出了核对时的预计（%s），已整体回滚，数据保持原样。"+
					"多半是核对之后又有人补打了条码，请重新点「只读核对」看清楚再执行。", tooMany.Error()),
				"code":       "too_many_rows",
				"step":       tooMany.Step,
				"expected":   tooMany.Expected,
				"steps":      steps,
				"backupDir":  backupDir,
				"opId":       opID,
				"rolledBack": true,
			})
			_ = audit.Append(audit.Entry{
				Op: "clean", OpID: opID, WoNo: p.WoNo, SegPrefix: segP,
				Operator: util.OperatorName(), DelRows: fuse.DelRows, BackupDir: backupDir,
				DurMs: time.Since(startedAt).Milliseconds(), OK: false,
				Error: "too_many_rows: " + tooMany.Error(),
			})
			return
		}
		logx.LogError("执行失败，事务已回滚: %v", err)
		for _, s := range steps {
			logx.LogError("  已执行步骤: %s", s)
		}
		util.WriteJSON(w, 500, map[string]any{
			"error": "执行失败，事务已回滚（数据保持原样）：" + dbx.FriendlyErr(err),
			"steps": steps, "backupDir": backupDir, "opId": opID,
			"rolledBack": true,
		})
		_ = audit.Append(audit.Entry{
			Op: "clean", OpID: opID, WoNo: p.WoNo, SegPrefix: segP,
			Operator: util.OperatorName(), DelRows: fuse.DelRows, BackupDir: backupDir,
			DurMs: time.Since(startedAt).Milliseconds(), OK: false,
			Error: dbx.FriendlyErr(err),
		})
		return
	}
	// 事务提交成功后才把清单标成「已完成」，没标的就是中途失败过的那次。
	mani.Finished = true
	mani.Steps = make([]string, len(steps))
	for i, s := range steps {
		mani.Steps[i] = s.String()
	}
	if err := backup.WriteManifest(backupDir, mani); err != nil {
		logx.LogWarn("执行已成功，但更新备份清单失败：%v", err)
	}
	for _, s := range steps {
		logx.LogInfo("  执行成功步骤: %s", s)
	}
	for _, sr := range after {
		logx.LogInfo("  执行后回读 [%s]: %d 行", sr.Label, sr.Count)
	}
	barcode.MarkPlanUsed(pl.ID)
	_ = audit.Append(audit.Entry{
		Op: "clean", OpID: opID, WoNo: p.WoNo, SegPrefix: segP,
		Operator: pl.Operator, DelRows: fuse.DelRows, KeepRows: pl.KeepRows, Steps: len(steps),
		SerialBefore: counterVal(cur, "S6", "serial_count"),
		SerialAfter:  counterVal(after, "S6", "serial_count"),
		SeqBefore:    counterVal(cur, "S7", "current_seq"),
		SeqAfter:     counterVal(after, "S7", "current_seq"),
		BackupDir:    backupDir,
		DurMs:        time.Since(startedAt).Milliseconds(),
		OK:           true,
	})
	logx.LogInfo("执行成功，操作ID=%s，计划=%s，备份目录=%s，共 %d 步", opID, pl.ID, backupDir, len(steps))

	// after 是「提交前在同一事务里回读」的结果：三张业务表的实际剩余行数 +
	// 两个计数器的最终值。界面直接展示它，用户不用再猜「到底生效没」。
	resp := map[string]any{
		"ok":           true,
		"opId":         opID,
		"planId":       pl.ID,
		"backupDir":    backupDir,
		"steps":        steps,
		"after":        after,
		"successCodes": barcode.RepairCodes(cur, plan, p.SerialCol),
		"delRows":      fuse.DelRows,
		"keepRows":     pl.KeepRows,
		"manifest":     mani,
		"finishedAt":   time.Now().Format("2006-01-02 15:04:05"),
	}
	// 成功结果按幂等键缓存：同一请求再发一次，拿回的是这份结果而不是「又删一遍」。
	barcode.IdemPut(req.IdemKey, 200, resp)
	util.WriteJSON(w, 200, resp)
}
