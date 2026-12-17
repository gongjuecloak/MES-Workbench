package httpapi

// 条码追溯：给一个条码，看它在哪几张表里出现过、属于哪个工单和号段。
// 纯只读，用来回答「这条码到底还有没有残留」「为什么删了还有」。

import (
	"encoding/json"
	"net/http"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"sort"
	"strconv"
	"strings"
)

type traceHit struct {
	Key      string     `json:"key"`
	Table    string     `json:"table"`
	Category string     `json:"category"`
	Cols     []string   `json:"cols"`
	Rows     [][]string `json:"rows"`
	Count    int        `json:"count"`
}

type traceResp struct {
	Serial    string     `json:"serial"`
	SegPrefix string     `json:"segPrefix"`
	WoNos     []string   `json:"woNos"`
	Hits      []traceHit `json:"hits"`
	Total     int        `json:"total"`
	Warnings  []string   `json:"warnings"`
}

func handleTrace(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 POST"})
		return
	}
	var req struct {
		Params model.APIParams `json:"params"`
		Serial string          `json:"serial"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
		return
	}
	serial := strings.TrimSpace(req.Serial)
	if serial == "" {
		util.WriteJSON(w, 400, map[string]string{"error": "请输入要追溯的条码 / 流水号"})
		return
	}
	serialCol := strings.TrimSpace(req.Params.SerialCol)
	if serialCol == "" {
		serialCol = "serial_no"
	}
	creds.FillCreds(&req.Params)
	logx.LogInfo("条码追溯请求: %s", serial)

	conn, ctx, _, cleanup, err := dbx.DialAndConnect(req.Params)
	if err != nil {
		logx.LogError("条码追溯连接失败: %v", err)
		util.WriteJSON(w, 500, map[string]string{"error": "连接失败：" + dbx.FriendlyErr(err)})
		return
	}
	defer cleanup()

	ops := []model.Op{
		{Key: "T1", Label: "sys_label_print_record", Kind: "select",
			SQL:  `SELECT * FROM "smom"."sys_label_print_record" WHERE serial_number = $1`,
			Args: []any{serial}},
		{Key: "T2", Label: "mes_serial_no_flow", Kind: "select",
			SQL:  `SELECT * FROM "smom"."mes_serial_no_flow" WHERE serial_no = $1`,
			Args: []any{serial}},
		{Key: "T3", Label: "mes_serial_no", Kind: "select",
			SQL:  `SELECT * FROM "smom"."mes_serial_no" WHERE ` + util.QuoteIdent(serialCol) + ` = $1`,
			Args: []any{serial}},
		// 打印批次按「起止流水号」记录，没有逐条条码：用区间包含判断。
		{Key: "T4", Label: "mes_label_print_log（批次区间）", Kind: "select",
			SQL:  `SELECT * FROM "smom"."mes_label_print_log" WHERE start_serial_no <= $1 AND end_serial_no >= $1`,
			Args: []any{serial}},
	}

	resp := traceResp{Serial: serial, SegPrefix: barcode.ParseSegmentPrefix(serial)}
	woSet := map[string]bool{}
	for _, o := range ops {
		sr, err := dbx.CollectSelect(ctx, conn, o, 50)
		if err != nil {
			// 某张表不存在（不同版本库）不该阻断整次追溯。
			logx.LogWarn("条码追溯：%s 查询失败: %v（已跳过）", o.Label, err)
			resp.Warnings = append(resp.Warnings, o.Label+" 查询失败，已跳过："+dbx.FriendlyErr(err))
			continue
		}
		cat := "business"
		if o.Key == "T4" {
			cat = "printlog"
		}
		resp.Hits = append(resp.Hits, traceHit{
			Key: o.Key, Table: o.Label, Category: cat,
			Cols: sr.Cols, Rows: sr.Rows, Count: sr.Count,
		})
		resp.Total += sr.Count
		ci := model.ColIndex(sr.Cols)
		for _, row := range sr.Rows {
			for _, c := range []string{"wo_no", "business_no", "wo_no_serial"} {
				if v := model.Cell(row, ci, c); v != "" && v != "<NULL>" {
					woSet[v] = true
				}
			}
		}
	}
	for k := range woSet {
		resp.WoNos = append(resp.WoNos, k)
	}
	sort.Strings(resp.WoNos)
	logx.LogInfo("条码追溯完成：%s 共命中 %d 行，涉及 %d 个工单", serial, resp.Total, len(resp.WoNos))
	util.WriteJSON(w, 200, resp)
}

// humanInt 只用于把数字写进日志/文案，避免前端再算一遍。
func humanInt(n int) string { return strconv.Itoa(n) }
