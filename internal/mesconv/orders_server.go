package mesconv

// 订单 / 工单模块的 HTTP 接口。
//
// 与物料档案模块共用同一套基础设施（托盘、日志、进度、报告、多语言），
// 但配置、历史、输出命名各自独立，互不干扰：
//   物料档案  mapping.json  →  materials_<时间戳>.xlsx
//   订单工单  orders.json   →  orders_<时间戳>.xlsx

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ---------- 配置 ----------

func handlerOrdersGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]interface{}{"ok": true, "config": ensureOrdersConfig()})
}

func handlerOrdersSaveConfig(w http.ResponseWriter, r *http.Request) {
	var c OrdersConfig
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": "配置格式错误：" + err.Error()})
		return
	}
	if len(c.FieldMapping) == 0 {
		writeJSON(w, map[string]interface{}{"ok": false, "error": "配置里没有字段映射，拒绝保存"})
		return
	}
	// 界面上保存的配置就是「当前代」的配置，标上 schema 免得下次启动再迁一遍
	c.Schema = schemaOrders
	c.fillDefaults()
	// 打标前缀是逐元素自动补全的：把「这次删掉的内置前缀」记进停用表，
	// 否则下次启动又会补回来（用户视角：删了没用）。
	mergePrefixesOff(&c)
	backupName := ""
	if fileExists(ordersConfigPath()) {
		var err error
		if backupName, err = backupFile(ordersConfigPath(), backupRoot()); err != nil {
			writeJSON(w, map[string]interface{}{"ok": false, "error": "备份当前配置失败，已取消保存：" + err.Error()})
			return
		}
	}
	if err := saveOrdersConfig(&c); err != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": err.Error()})
		return
	}
	appLog("订单模块配置已保存：%s", ordersConfigPath())
	writeJSON(w, map[string]interface{}{"ok": true, "backup": backupName})
}

// ---------- 转换 ----------

func handlerOrdersConvert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	if err := r.ParseMultipartForm(multipartMemory); err != nil {
		writeUploadParseError(w, err)
		return
	}

	lang := r.FormValue("lang")
	if _, ok := ordersI18n[lang]; !ok {
		lang = "zh"
	}
	L := ordersMsgs(lang)

	// 日志与计时提前准备好：文件识别结果要在转换前就写进日志
	logs := []string{}
	add := func(s string) { logs = append(logs, time.Now().Format("2006-01-02 15:04:05")+"  "+s) }
	start := time.Now()

	// 订单文件与工单文件至少给一个
	dir, err := os.MkdirTemp("", "mesorders-*")
	if err != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": err.Error()})
		return
	}
	defer os.RemoveAll(dir)

	// 配置要先读：源档合并时的工作表索引取自它
	var cfg *OrdersConfig
	if cs := r.FormValue("config"); cs != "" {
		var c OrdersConfig
		if err := json.Unmarshal([]byte(cs), &c); err == nil && len(c.FieldMapping) > 0 {
			c.fillDefaults()
			cfg = &c
		}
	}
	if cfg == nil {
		cfg = ensureOrdersConfig()
	}

	// 兼容「显式」订单 / 工单字段（老接口与脚本调用仍可用）
	var orderPaths, orderNames, workPaths, workNames []string
	var orderNotes, workNotes []string
	if op, on, ons, e1 := collectSources(r, dir, "order", cfg.Settings.TemplateSheetIndex, L); e1 != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": e1.Error()})
		return
	} else if op != "" {
		orderPaths = append(orderPaths, op)
		orderNames = append(orderNames, on)
		orderNotes = append(orderNotes, ons...)
	}
	if wp, wn, wns, e2 := collectSources(r, dir, "work", cfg.Settings.TemplateSheetIndex, L); e2 != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": e2.Error()})
		return
	} else if wp != "" {
		workPaths = append(workPaths, wp)
		workNames = append(workNames, wn)
		workNotes = append(workNotes, wns...)
	}

	// 统一上传入口：自动识别每个文件是订单还是工单，再分别归位
	detected := []map[string]string{}
	if err := classifySourceField(r, dir, cfg, &orderPaths, &workPaths, &orderNames, &workNames, &detected); err != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": err.Error()})
		return
	}
	for _, d := range detected {
		switch d["type"] {
		case "work":
			add(fmt.Sprintf(L["o_detect"], d["file"], L["kind_work"]))
		case "order":
			add(fmt.Sprintf(L["o_detect"], d["file"], L["kind_order"]))
		default:
			add(fmt.Sprintf(L["o_detect_unknown"], d["file"]))
		}
	}

	orderPath, orderName, on2, e1 := mergeTempFiles(orderPaths, orderNames, "order", dir, cfg.Settings.TemplateSheetIndex, L)
	if e1 != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": e1.Error()})
		return
	}
	orderNotes = append(orderNotes, on2...)
	workPath, workName, wn2, e2 := mergeTempFiles(workPaths, workNames, "work", dir, cfg.Settings.TemplateSheetIndex, L)
	if e2 != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": e2.Error()})
		return
	}
	workNotes = append(workNotes, wn2...)

	if orderPath == "" && workPath == "" {
		writeJSON(w, map[string]interface{}{"ok": false, "error": L["e_no_file"]})
		return
	}

	// 输出：out/orders_<时间戳>.xlsx，同秒冲突则加序号
	outDir := outputDir()
	if err := os.MkdirAll(outDir, 0755); err != nil {
		writeJSON(w, map[string]interface{}{"ok": false, "error": "创建输出目录失败: " + err.Error()})
		return
	}
	ts := time.Now().Format("20060102_150405")
	base := "orders_" + ts + ".xlsx"
	outPath := filepath.Join(outDir, base)
	for n := 2; fileExists(outPath); n++ {
		base = fmt.Sprintf("orders_%s_%d.xlsx", ts, n)
		outPath = filepath.Join(outDir, base)
	}
	logPath := filepath.Join(logDir(), strings.TrimSuffix(base, ".xlsx")+".log")

	// 批量说明（几个文件、各多少行）放在最前面，方便对照
	for _, n := range append(append([]string{}, orderNotes...), workNotes...) {
		add(n)
	}

	// 引擎自己的日志回调：既进界面日志，也进进度条的文件名提示
	logName := orderName
	if logName == "" {
		logName = workName
	}
	progressStart(logName)
	rep, err := ConvertOrders(cfg, orderPath, workPath, outPath, lang, func(s string) { add(s) })
	progressEnd()

	if err != nil {
		add("✗ " + err.Error())
		_ = os.WriteFile(logPath, []byte(strings.Join(logs, "\n")), 0644)
		writeJSON(w, map[string]interface{}{"ok": false, "error": err.Error(), "log": logs})
		return
	}
	add(fmt.Sprintf(L["o_wrote"], base))
	add(fmt.Sprintf(L["o_sum"], rep.OrderMaster, rep.OrderDetail, rep.WorkOrders))
	add(fmt.Sprintf(L["o_elapsed"], time.Since(start).Milliseconds()))
	_ = os.WriteFile(logPath, []byte(strings.Join(logs, "\n")), 0644)

	elapsed := time.Since(start).Milliseconds()
	nowStr := time.Now().Format("2006-01-02 15:04:05")
	reportName := strings.TrimSuffix(base, ".xlsx") + ".json"
	srcLabel := orderName
	if workName != "" {
		if srcLabel != "" {
			srcLabel += " + " + workName
		} else {
			srcLabel = workName
		}
	}
	reportID := saveReport(&ConvertReport{
		ID:         reportName,
		Time:       nowStr,
		Source:     srcLabel,
		Template:   L["label_work"],
		Output:     base,
		Rows:       rep.OrderMaster + rep.OrderDetail + rep.WorkOrders,
		ElapsedMS:  elapsed,
		IssueTotal: rep.IssueTotal,
		Errors:     rep.Errors,
		Warnings:   rep.Warnings,
		Issues:     rep.Issues,
		Types: map[string]int{
			L["sheet_master"]: rep.OrderMaster,
			L["sheet_detail"]: rep.OrderDetail,
			L["sheet_work"]:   rep.WorkOrders,
		},
		Module: "orders",
	})
	persistenceWarnings := []string{}
	if reportID == "" {
		persistenceWarnings = append(persistenceWarnings, L["warn_report_save"])
		add("* " + L["warn_report_save"])
	}

	if err := appendOrdersHistory(HistoryItem{
		Time:     nowStr,
		File:     base,
		Rows:     rep.OrderMaster + rep.OrderDetail + rep.WorkOrders,
		Source:   srcLabel,
		Template: L["label_work"],
		Issues:   rep.IssueTotal,
		Warnings: len(rep.Warnings),
		Report:   reportID,
		Module:   "orders",
	}); err != nil {
		msg := fmt.Sprintf(L["warn_history_save"], err)
		persistenceWarnings = append(persistenceWarnings, msg)
		add("* " + msg)
		appLog("订单转换历史保存失败：%v", err)
	}
	if len(persistenceWarnings) > 0 {
		_ = os.WriteFile(logPath, []byte(strings.Join(logs, "\n")), 0644)
	}

	issues, errs, warns := rep.Issues, rep.Errors, rep.Warnings
	if issues == nil {
		issues = []Issue{}
	}
	if errs == nil {
		errs = []string{}
	}
	if warns == nil {
		warns = []string{}
	}
	warns = append(warns, persistenceWarnings...)
	notes := append(append([]string{}, orderNotes...), workNotes...)
	notes = append(notes, rep.Notes...)
	if notes == nil {
		notes = []string{}
	}
	writeJSON(w, map[string]interface{}{
		"ok":          true,
		"rows":        rep.OrderMaster + rep.OrderDetail + rep.WorkOrders,
		"file":        base,
		"report_id":   reportID,
		"log":         logs,
		"types":       map[string]int{L["sheet_master"]: rep.OrderMaster, L["sheet_detail"]: rep.OrderDetail, L["sheet_work"]: rep.WorkOrders},
		"sources":     rep.Filtered,
		"line_match":  rep.LineMatch,
		"issues":      issues,
		"issue_total": rep.IssueTotal,
		"errors":      errs,
		"warnings":    warns,
		"notes":       notes,
		"elapsed":     elapsed,
		"outDir":      "out",
		"detected":    detected,
	})
}

// ---------- 订单模块专属历史 ----------

// orders historyPath 与物料档案分开存，两个模块的「最近转换」互不污染
func ordersHistoryPath() string { return filepath.Join(logDir(), "orders_history.json") }

func appendOrdersHistory(it HistoryItem) error { return appendHistoryFile(ordersHistoryPath(), it) }

func handlerOrdersHistory(w http.ResponseWriter, r *http.Request) {
	h := loadHistoryFile(ordersHistoryPath())
	if h == nil {
		h = []HistoryItem{}
	}
	if len(h) > 50 {
		h = h[:50]
	}
	writeJSON(w, map[string]interface{}{"ok": true, "items": h})
}
