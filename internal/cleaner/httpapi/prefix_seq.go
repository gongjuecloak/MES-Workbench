package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/audit"
	"smom-helper-workbench/internal/cleaner/backup"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"smom-helper-workbench/internal/smomauth"
)

type prefixSeqRequest struct {
	Prefix  string `json:"prefix"`
	ID      int64  `json:"id"`
	Segment string `json:"segment"`
	Before  *int64 `json:"before"`
	After   *int64 `json:"after"`
	Confirm bool   `json:"confirm"`
	GapEnd  int64  `json:"gapEnd"`
}

type prefixSeqRow struct {
	ID       int64        `json:"id"`
	Segment  string       `json:"segment"`
	Current  int64        `json:"current"`
	RuleCode string       `json:"ruleCode"`
	RuleName string       `json:"ruleName"`
	HasCodes bool         `json:"hasCodes"`
	Usage    *prefixUsage `json:"usage,omitempty"`
}

// Some deployments expose the rule reference under different column names.
// Prefer the actual rule reference where available and never infer a tenant from a matching prefix.
const prefixSeqRuleID = `COALESCE(to_jsonb(s)->>'rule_id', to_jsonb(s)->>'code_rule_id', to_jsonb(s)->>'generation_rule_id')`
const prefixSeqScope = `COALESCE(to_jsonb(s)->>'tenant_id', r.tenant_id::text) = $2`
const prefixSeqHasCodes = `EXISTS (
	SELECT 1 FROM smom.mes_serial_no n
	WHERE n.tenant_id::text = $2 AND (
		starts_with(n.serial_no, $1) OR
		starts_with(n.serial_no, regexp_replace(s.seg_merge, '_[0-9]+_?$', '')) OR
		n.generation_rule_id = r.id
	)
)`

func prefixSeqHandler(auth *smomauth.Store, apply bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input prefixSeqRequest
		decoder := json.NewDecoder(io.LimitReader(r.Body, 4096))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
			return
		}
		input.Prefix = strings.TrimSpace(input.Prefix)
		if input.Prefix == "" || len(input.Prefix) > 120 || strings.IndexFunc(input.Prefix, unicode.IsControl) >= 0 {
			util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请输入有效的条码前缀"})
			return
		}
		if apply && !validSeqChange(input) {
			util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请选定号段、输入不同的非负整数，并确认修改"})
			return
		}
		cfg, ok := auth.Config(r)
		if !ok {
			util.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "请先登录 SMOM"})
			return
		}
		params := model.APIParams{UseSaved: true}
		creds.FillCreds(&params)
		conn, ctx, _, release, err := dbx.DialAndConnect(params)
		if err != nil {
			util.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err)})
			return
		}
		defer release()
		if apply {
			gapBase := ""
			gapWidth := 0
			if input.GapEnd != 0 {
				match := counterSegment.FindStringSubmatch(input.Segment)
				if match == nil || *input.After >= input.GapEnd || input.GapEnd > *input.Before ||
					len(strconv.FormatInt(input.GapEnd, 10)) > len(match[2]) {
					util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "缺号区间无效，请重新查询并选择推荐值"})
					return
				}
				gapBase, gapWidth = match[1], len(match[2])
			}
			opID := barcode.NewOpID()
			backupDir, err := os.MkdirTemp(appdata.DirBackups, "backup-"+time.Now().Format("20060102-150405")+"-seq-")
			if err != nil {
				util.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法创建备份，修改已停止"})
				return
			}
			selects := []model.Op{{Key: "S7", Label: "流水号修改前快照", Kind: "select",
				SQL:  `SELECT id, seg_merge, current_seq FROM smom.sys_code_seq WHERE id=$1 AND seg_merge=$2 AND current_seq=$3`,
				Args: []any{input.ID, input.Segment, *input.Before}}}
			if err := dbx.BackupRows(ctx, conn, selects, backupDir); err != nil {
				util.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "备份失败，修改已停止"})
				return
			}
			manifest, err := backup.BuildManifest(backupDir, "", input.Segment, map[string]int{"S7": 1})
			if err != nil || len(manifest.Files) != 1 || manifest.Files[0].Rows != 1 {
				util.WriteJSON(w, http.StatusConflict, map[string]string{"error": "无法备份选中的原值，请重新查询"})
				return
			}
			var database string
			if err := conn.QueryRow(ctx, backup.CounterDatabaseSQL).Scan(&database); err != nil {
				util.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "无法识别备份数据库，修改已停止"})
				return
			}
			manifest.OpID, manifest.Operator, manifest.UpdSteps = opID, util.OperatorName(), 1
			manifest.Extra = map[string]string{"operation": "prefix_seq", "database": database, "tenant": cfg.TenantID,
				"prefix": input.Prefix, "expectedSeq": strconv.FormatInt(*input.After, 10)}
			if err := backup.WriteManifest(backupDir, manifest); err != nil {
				util.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "备份清单保存失败，修改已停止"})
				return
			}
			tag, err := conn.Exec(ctx, `UPDATE smom.sys_code_seq target SET current_seq = $6
				FROM smom.sys_code_seq s LEFT JOIN smom.sys_code_rule r ON r.id::text = `+prefixSeqRuleID+` AND r.tenant_id::text = $2
				WHERE target.id = s.id AND s.id = $3 AND s.seg_merge = $4
				AND (`+prefixSeqScope+`) AND starts_with(s.seg_merge, $1)
				AND s.current_seq = $5 AND target.current_seq = $5
				AND ($6 >= $5 OR NOT `+prefixSeqHasCodes+` OR ($7::bigint > $6 AND NOT EXISTS (
					SELECT 1 FROM smom.mes_serial_no n
					WHERE n.tenant_id::text=$2 AND starts_with(n.serial_no,$8)
					AND char_length(n.serial_no)=char_length($8)+$9
					AND CASE WHEN substring(n.serial_no FROM char_length($8)+1) ~ '^[0-9]+$'
						THEN substring(n.serial_no FROM char_length($8)+1)::numeric END BETWEEN $6+1::numeric AND $7::numeric
				)))`,
				input.Prefix, cfg.TenantID, input.ID, input.Segment, *input.Before, *input.After, input.GapEnd, gapBase, gapWidth)
			if err != nil {
				logx.LogError("按前缀修改流水号失败：id=%d error=%v", input.ID, err)
				util.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "修改流水号失败，请重新查询并核对数据库环境"})
				return
			}
			if tag.RowsAffected() != 1 {
				util.WriteJSON(w, http.StatusConflict, map[string]string{"error": "号段、现值或缺号范围已变化，请重新查询。"})
				return
			}
			manifest.Finished = true
			manifest.Steps = []string{fmt.Sprintf("调整流水号 %d → %d", *input.Before, *input.After)}
			if err := backup.WriteManifest(backupDir, manifest); err != nil {
				logx.LogWarn("更新流水号备份完成状态失败：dir=%q error=%v", backupDir, err)
				util.WriteJSON(w, http.StatusOK, map[string]any{"current": *input.After, "backupDir": filepath.Base(backupDir), "warning": "流水号已修改，备份完成状态保存失败"})
				return
			}
			logx.LogInfo("按前缀修改流水号：tenant=%s id=%d 号段=%q current_seq %d → %d", cfg.TenantID, input.ID, input.Segment, *input.Before, *input.After)
			if err := audit.Append(audit.Entry{Op: "prefix_seq", OpID: opID, SegPrefix: input.Segment, BackupDir: backupDir,
				SeqBefore: strconv.FormatInt(*input.Before, 10), SeqAfter: strconv.FormatInt(*input.After, 10), OK: true}); err != nil {
				logx.LogWarn("记录流水号调整审计失败：id=%d error=%v", input.ID, err)
			}
			util.WriteJSON(w, http.StatusOK, map[string]any{"current": *input.After, "backupDir": filepath.Base(backupDir)})
			return
		}
		counters := make([]prefixSeqRow, 0)
		rows, err := conn.Query(ctx, `SELECT s.id, s.seg_merge, s.current_seq, COALESCE(r.rule_code,''), COALESCE(r.rule_name,''), `+prefixSeqHasCodes+`
			FROM smom.sys_code_seq s LEFT JOIN smom.sys_code_rule r ON r.id::text = `+prefixSeqRuleID+` AND r.tenant_id::text = $2
			WHERE (`+prefixSeqScope+`) AND starts_with(s.seg_merge,$1)
			ORDER BY s.seg_merge,s.id LIMIT 101`, input.Prefix, cfg.TenantID)
		if err == nil {
			for rows.Next() {
				var item prefixSeqRow
				err = rows.Scan(&item.ID, &item.Segment, &item.Current, &item.RuleCode, &item.RuleName, &item.HasCodes)
				if err != nil {
					break
				}
				counters = append(counters, item)
			}
			rows.Close()
			err = errors.Join(err, rows.Err())
		}
		if err != nil {
			logx.LogError("按前缀查询流水号失败：error=%v", err)
			util.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "查询计数器失败，请核对数据库环境"})
			return
		}
		type rule struct {
			Code    string `json:"code"`
			Name    string `json:"name"`
			Example string `json:"example"`
		}
		rules := make([]rule, 0)
		rows, err = conn.Query(ctx, `SELECT COALESCE(rule_code,''), COALESCE(rule_name,''), COALESCE(rule_example,'') FROM smom.sys_code_rule
			WHERE tenant_id::text = $2 AND COALESCE(deleted,0)=0
			AND (starts_with(btrim(rule_code),$1) OR starts_with(btrim(rule_name),$1) OR starts_with(btrim(rule_example),$1))
			ORDER BY rule_code,id LIMIT 101`, input.Prefix, cfg.TenantID)
		if err == nil {
			for rows.Next() {
				var item rule
				if err = rows.Scan(&item.Code, &item.Name, &item.Example); err != nil {
					break
				}
				rules = append(rules, item)
			}
			rows.Close()
			err = errors.Join(err, rows.Err())
		}
		if err != nil {
			logx.LogError("按前缀查询条码规则失败：error=%v", err)
			util.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "查询条码规则失败，请核对数据库环境"})
			return
		}
		if len(counters) > 100 || len(rules) > 100 {
			util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("前缀 %q 匹配过多，请提供更完整的前缀", input.Prefix)})
			return
		}
		materials, err := readPrefixUsage(ctx, conn, input.Prefix, cfg.TenantID, counters)
		if err != nil {
			logx.LogError("查询前缀条码使用情况失败：%v", err)
			util.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "条码使用情况查询失败"})
			return
		}
		util.WriteJSON(w, http.StatusOK, map[string]any{"counters": counters, "rules": rules, "materials": materials})
	}
}

func validSeqChange(input prefixSeqRequest) bool {
	return input.Confirm && input.ID > 0 && input.Segment != "" && input.Before != nil && input.After != nil &&
		*input.Before >= 0 && *input.After >= 0 && *input.Before != *input.After
}
