package ipqc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"unicode"

	"smom-helper-workbench/internal/smomauth"
)

// AutoParams 是无人值守检验过站的入参。责任人由调用方固定传入，
// 页面不再参与，所以这里不查检验员名单。
type AutoParams struct {
	Barcode       string
	ProcessID     int64
	ProcessName   string
	WorkstationID int64
	EmpID         int64
	EmpName       string
	PieceID       int64
	PieceName     string
}

// AutoResult 汇总一次自动过站的结果，供上层流水展示。
type AutoResult struct {
	SerialNo     string
	TaskNo       string
	Result       string
	InspectionID any
	// AutoItems 记录有多少项是按默认值/历史均值自动完成的。
	AutoItems int
	Total     int
}

// AutoInspect 直接完成一条条码的 IPQC 过站：自动取检验任务、按方案生成项目，
// 布尔项默认 OK、重量项用历史均值、其余留空，然后提交。
// 与页面路径的区别只有两点：责任人是外部传入的固定人；项目值不再由前端回传。
func AutoInspect(ctx context.Context, client *http.Client, appLog *log.Logger, config smomauth.Config, p AutoParams) (AutoResult, error) {
	s := &server{client: client, log: appLog, grades: make(map[string]string)}
	return s.autoInspect(ctx, config, p, 0)
}

// autoInspect 是 AutoInspect 的实现，forcedTask 非 0 时按指定任务锁定升阶方向。
// MES 在「工单完成后存在多个升阶方向」时只在 create 阶段报错，且要求报文里的
// selectedProcessTaskId 与任务数据一致——所以重试必须带选中任务重新 lookup，
// 再按新任务重建检验项目，而不是只改提交报文。
func (s *server) autoInspect(ctx context.Context, config smomauth.Config, p AutoParams, forcedTask int64) (AutoResult, error) {
	if p.ProcessID <= 0 || p.WorkstationID <= 0 {
		return AutoResult{}, errors.New("工序或工位无效")
	}
	if p.EmpID <= 0 || p.PieceID <= 0 {
		return AutoResult{}, errors.New("未指定固定的检验员与工种")
	}
	input := preflightInput{Barcode: p.Barcode, ProcessID: p.ProcessID, ProcessName: p.ProcessName, WorkstationID: p.WorkstationID, SelectedTaskID: forcedTask}
	res, err := s.lookup(ctx, config, input)
	if err != nil {
		return AutoResult{}, err
	}
	// 同一料号的多条升阶任务直接替现场选：无人值守场景下没有人工挑任务的余地。
	if len(res.Candidates) > 0 {
		if forcedTask > 0 {
			return AutoResult{}, errors.New("所选升阶方向已变化，请重新加载条码")
		}
		pick, ok := autoPickUpgrade(res.Candidates)
		if !ok {
			return AutoResult{}, errors.New("该条码有多个不同料号的升阶方向，需人工确认后再过站")
		}
		input.SelectedTaskID = pick.TaskID
		if res, err = s.lookup(ctx, config, input); err != nil {
			return AutoResult{}, err
		}
	}
	if input.SelectedTaskID > 0 && (res.Task.ID != input.SelectedTaskID || res.SelectedProcessTaskID != input.SelectedTaskID || len(res.Candidates) > 0) {
		return AutoResult{}, errors.New("所选升阶方向已变化，请重新加载条码")
	}
	if res.Task.ID <= 0 || res.Task.InspectionPlanResp.ID <= 0 || len(res.Task.InspectionPlanResp.ItemListByItemID) == 0 {
		return AutoResult{}, errors.New("该条码没有可用的 IPQC 检验任务或检验项目")
	}
	// 阶段接收生成的工单可能没带产品档案，MES 会以「产品不存在」拒绝提交。
	if err := s.fillTaskProduct(ctx, config, &res.Task, ""); err != nil {
		return AutoResult{}, err
	}
	serialNo := firstNonEmpty(res.Task.SerialNo, res.Serial.SerialNo, p.Barcode)
	d := draft{
		Config:         config,
		Barcode:        p.Barcode,
		SerialNo:       serialNo,
		SelectedTaskID: firstNonZero(input.SelectedTaskID, res.SelectedProcessTaskID),
		ProcessName:    p.ProcessName,
		WorkstationID:  p.WorkstationID,
		Task:           res.Task,
		Items:          res.Task.InspectionPlanResp.ItemListByItemID,
		Responsibility: responsibility{EmpID: &p.EmpID, EmpName: p.EmpName, PieceID: &p.PieceID, PieceName: p.PieceName},
	}
	// 自动过站同样要先让 MES 有这份责任记录，否则 create 报「未找到责任记录」。
	d.Responsibility = s.responsibilityWithCode(ctx, config, d.Responsibility)
	items := publicItems(d.Items)
	s.fillWeightSuggestions(ctx, serialNo, p.ProcessID, firstNonEmpty(res.Serial.MaterialCode, res.Task.MaterialCode), items, d.Items)
	markAutoItems(items)
	d.Suggestions = suggestionsOf(items)
	actuals, err := s.resolveActuals(ctx, config, d, nil)
	if err != nil {
		return AutoResult{}, err
	}
	payload, inspectionResult, err := s.buildInspection(ctx, d, actuals)
	if err != nil {
		return AutoResult{}, err
	}
	if err := s.ensureResponsibility(ctx, config, d.Task.ProcessID, d.Task.ID, d.Responsibility); err != nil {
		s.log.Printf("WARN ipqc_responsibility_scan_failed barcode=%s processId=%d emp=%q error=%q", p.Barcode, d.Task.ProcessID, d.Responsibility.EmpCode, err)
	}
	if err := s.scanBarcodeIntoTask(ctx, config, p.Barcode, d.Task.ProcessID, d.Task.ID); err != nil {
		s.log.Printf("WARN ipqc_barcode_scan_failed barcode=%s processId=%d taskId=%d error=%q", p.Barcode, d.Task.ProcessID, d.Task.ID, err)
		return AutoResult{}, err
	}
	raw, err := s.mesRetry(ctx, config, http.MethodPost, "/qms/process-inspection-task/create", payload)
	if err != nil {
		s.log.Printf("WARN ipqc_auto_create_failed barcode=%s ambiguity=%v error=%q", p.Barcode, isUpgradeAmbiguity(err.Error()), err)
	}
	if err != nil && input.SelectedTaskID == 0 && isUpgradeAmbiguity(err.Error()) {
		// 与页面提交路径同一口径：升阶候选先按「同料号视为同一目标」自动挑；
		// 料号不同（如 A走線 / B走線 变体）时用条码生成规则与产品名做文本匹配，
		// 仍定不下来才停下来报错，绝不瞎选。
		options := s.resolveUpgradeOptions(ctx, config, parseUpgradeRefs(err.Error()))
		s.log.Printf("INFO ipqc_upgrade_ambiguity barcode=%s options=%d", p.Barcode, len(options))
		ruleText := strings.TrimSpace(res.Serial.GenerationRule + " " + res.Task.ProductName)
		if pick, ok := pickUpgradeByRule(options, ruleText); ok {
			s.log.Printf("INFO ipqc_upgrade_auto_pick barcode=%s taskId=%d material=%q routeName=%q woNo=%q candidates=%d rule=%q",
				p.Barcode, pick.TaskID, pick.MaterialCode, pick.RouteName, pick.WoNo, len(options), ruleText)
			return s.autoInspect(ctx, config, p, pick.TaskID)
		}
		s.log.Printf("WARN ipqc_upgrade_pick_rejected barcode=%s options=%d materials=%d rule=%q details=%s",
			p.Barcode, len(options), distinctMaterialCount(options), ruleText, s.candidateDigest(options))
	}
	if err != nil {
		return AutoResult{}, err
	}
	var inspectionID any
	_ = json.Unmarshal(raw, &inspectionID)
	result := AutoResult{SerialNo: serialNo, TaskNo: d.Task.TaskNo, Result: inspectionResult, InspectionID: inspectionID, AutoItems: countAuto(items), Total: len(items)}
	s.log.Printf("INFO ipqc_auto_completed processId=%d barcode=%s taskNo=%q items=%d auto=%d result=%s", p.ProcessID, p.Barcode, d.Task.TaskNo, result.Total, result.AutoItems, inspectionResult)
	return result, nil
}

// buildInspection 组装 /qms/process-inspection-task/create 的完整报文。
// 与页面提交共用同一套判定逻辑（judge + 合格等级），差别只在取值来源。
func (s *server) buildInspection(ctx context.Context, d draft, actuals map[int64]any) (map[string]any, string, error) {
	list := make([]map[string]any, 0, len(d.Items))
	failed := false
	grade, maxSeverity := "", -1.0
	for index, group := range d.Items {
		if len(group) == 0 {
			continue
		}
		item := group[0]
		actual, exists := actuals[item.ItemID]
		judged := judgedItem{}
		if exists {
			var err error
			judged, err = s.judge(ctx, d.Config, group, actual)
			if err != nil {
				return nil, "", fmt.Errorf("%s：%w", firstNonEmpty(item.ItemName, item.ItemCode), err)
			}
			if qualified, ok := judged.IsQualified.(int); ok && qualified == 0 {
				failed = true
				if judged.Severity > maxSeverity {
					grade, maxSeverity = judged.LevelName, judged.Severity
				}
			}
		}
		list = append(list, map[string]any{
			"id": nil, "taskId": nil, "lineNo": index, "inspectionItemId": item.ItemID,
			"itemCode": item.ItemCode, "itemName": item.ItemName, "stdValue": item.StdValue,
			"upperLimit": item.MaxVal, "lowerLimit": item.MinVal, "actualValue": judged.ActualValue,
			"unit": item.Unit, "isQualified": judged.IsQualified, "defectId": judged.DefectID,
			"defectType": judged.DefectType, "defectName": judged.DefectName, "levelName": judged.LevelName,
			"defectQty": nil, "isKeyItem": item.IsKeyItem, "isRequired": item.IsRequired,
			"formulaId": nilIfZero(item.FormulaID), "remark": "",
		})
	}
	if grade == "" {
		var err error
		grade, err = s.passGrade(ctx, d.Config)
		if err != nil {
			return nil, "", err
		}
	}
	payload := taskPayload(d)
	payload["inspectionGrade"] = grade
	payload["inspectionResult"] = map[bool]string{true: "NG", false: "OK"}[failed]
	payload["isPassed"] = map[bool]int{true: 0, false: 1}[failed]
	payload["inspectionQty"] = 1
	payload["qualedQty"] = map[bool]int{true: 0, false: 1}[failed]
	payload["unqualedQty"] = map[bool]int{true: 1, false: 0}[failed]
	payload["workstationId"] = d.WorkstationID
	payload["list"] = list
	return payload, payload["inspectionResult"].(string), nil
}

func countAuto(items []publicItem) int {
	n := 0
	for _, item := range items {
		if item.Auto {
			n++
		}
	}
	return n
}

// Person 是检验员/班组与工种的组合，供无人值守过站固定责任人使用。
type Person struct {
	EmpID     int64
	EmpName   string
	TeamID    int64
	TeamName  string
	PieceID   int64
	PieceName string
}

// Inspectors 返回某工序可用的责任人：SMOM 有配置就用 SMOM 的，
// 没有配置时沿用页面同一条兜底（在册品檢員名单）。
func Inspectors(ctx context.Context, client *http.Client, appLog *log.Logger, config smomauth.Config, processID int64) ([]Person, error) {
	s := &server{client: client, log: appLog}
	items, err := s.responsibilityList(ctx, config, processID, false)
	if err != nil {
		return nil, err
	}
	people := make([]Person, 0, len(items))
	for _, item := range items {
		if item.EmpID == nil && item.TeamID == nil {
			continue
		}
		people = append(people, Person{
			EmpID: pointerID(item.EmpID), EmpName: item.EmpName,
			TeamID: pointerID(item.TeamID), TeamName: item.TeamName,
			PieceID: pointerID(item.PieceID), PieceName: item.PieceName,
		})
	}
	return people, nil
}

// candidateDigest 把候选摘要成一行日志，便于无人值守排查升阶选择失败的原因。
func (s *server) candidateDigest(options []candidate) string {
	parts := make([]string, 0, len(options))
	for _, item := range options {
		parts = append(parts, fmt.Sprintf("%d/%s/%s/r%d/qty%.0f", item.TaskID, item.MaterialCode, item.WoNo, item.RouteID, item.RemainingQty))
	}
	return strings.Join(parts, ", ")
}

// pickUpgradeByRule 在候选里替现场挑升阶目标：
//  1. 候选同料号 → 按 autoPickUpgrade 的口径（余量最大）直接选；
//  2. 料号不同时，用条码的生成规则/产品名（如「A走線」）与物料名称做分词匹配，
//     只有胜出料号唯一时才选它；匹配不出唯一结果就放弃，把决定权交回给人。
func pickUpgradeByRule(options []candidate, ruleText string) (candidate, bool) {
	if pick, ok := autoPickUpgrade(options); ok {
		return pick, true
	}
	rule := ruleTokens(ruleText)
	if len(rule) == 0 {
		return candidate{}, false
	}
	ruleSet := make(map[string]bool, len(rule))
	for _, token := range rule {
		ruleSet[token] = true
	}
	best := make(map[string]int, len(options)) // 料号 → 与规则文本的最大词重叠数
	for _, item := range options {
		n := 0
		for _, token := range ruleTokens(item.MaterialName) {
			if ruleSet[token] {
				n++
			}
		}
		if n > best[item.MaterialCode] {
			best[item.MaterialCode] = n
		}
	}
	winners := make([]string, 0, 2)
	top := 0
	for code, n := range best {
		switch {
		case n > top:
			top, winners = n, []string{code}
		case n == top && n > 0:
			winners = append(winners, code)
		}
	}
	if top <= 0 || len(winners) != 1 {
		return candidate{}, false
	}
	// 胜出料号组内挑余量最大的任务，口径与 autoPickUpgrade 一致。
	usable := make([]candidate, 0, len(options))
	for _, item := range options {
		if item.MaterialCode == winners[0] && item.TaskID > 0 && item.RemainingQty >= 0 {
			usable = append(usable, item)
		}
	}
	if len(usable) == 0 {
		return candidate{}, false
	}
	pick := usable[0]
	for _, item := range usable[1:] {
		if item.RemainingQty > pick.RemainingQty {
			pick = item
		}
	}
	return pick, true
}

// ruleTokens 把规则/名称文本切成匹配词：字母、数字、汉字连续段算一个词，
// 长度不足 2 的丢弃（单字母噪音太多）。全转小写，英文不区分大小写。
func ruleTokens(text string) []string {
	out := make([]string, 0, 8)
	start := -1
	flush := func(end int) {
		if start >= 0 && end-start >= 2 {
			out = append(out, strings.ToLower(text[start:end]))
		}
		start = -1
	}
	for i, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		flush(i)
	}
	flush(len(text))
	return out
}
