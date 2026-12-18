package molding

// MES 优先模式：对齐 OneClickMolding.cs 的作业模型。
//
// 与 local-first 的根本差别：不拿本地库结果决定"能不能报"，只把 MES 官方
// scan-code 当最终判定。本地库在预检阶段仍取条码/工单展示信息，但任务号、
// 员工由输入编码解析，工位及设备沿用配置。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"sort"
	"strconv"
	"strings"
)

var (
	mesFirstTaskPattern      = regexp.MustCompile(`【(TSK[A-Za-z0-9-]+)】.*模具.*不一致`)
	mesFirstRetryablePattern = regexp.MustCompile(`模具.*(不一致|占用|使用中|闲置|状态)`)
)

type mesFirstScanResult struct {
	TaskID    int64
	TaskNo    string
	ProcessID string
}

func mesFirstString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return ""
	}
	return ""
}

func mesFirstInt(v any) int64 {
	n, _ := strconv.ParseInt(mesFirstString(v), 10, 64)
	return n
}

func mesFirstObject(raw json.RawMessage) map[string]any {
	var out map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&out) != nil {
		return nil
	}
	return out
}

func mesFirstList(raw json.RawMessage) []any {
	obj := mesFirstObject(raw)
	if obj == nil {
		return nil
	}
	list, _ := obj["list"].([]any)
	return list
}

// mesFirstScan 只做 MES 官方扫码。taskId 始终传 null，由 MES 自主匹配任务，
// 与 C# Args/Scan 保持一致；返回的 taskId 仅在本地比对。
func mesFirstScan(ctx context.Context, client *http.Client, config smomauth.Config, cfg platform.MoldingConfig, serial, moldCode string, cavity int) (mesFirstScanResult, error) {
	raw, err := postMoldingAPI(ctx, client, config, "/mes/molding-bind-order/scan-code", map[string]any{
		"empId": cfg.EmpID, "teamId": nil, "workstationId": cfg.WorkstationID,
		"moldCode": moldCode, "scanCode": serial, "taskId": nil, "cavityNo": cavity,
	})
	if err != nil {
		return mesFirstScanResult{}, err
	}
	data := mesFirstObject(raw)
	if data == nil {
		return mesFirstScanResult{}, errors.New("MES 未返回扫码结果")
	}
	result := mesFirstScanResult{
		TaskID:    mesFirstInt(data["taskId"]),
		TaskNo:    mesFirstString(data["taskNo"]),
		ProcessID: mesFirstString(data["processId"]),
	}
	product, _ := data["productInfo"].(map[string]any)
	if result.TaskID <= 0 || mesFirstString(product["serialNo"]) != serial {
		return result, errors.New("MES 返回的条码扫码结果不完整")
	}
	if result.ProcessID != "" && result.ProcessID != cfg.FormingProcess {
		return result, fmt.Errorf("MES 判定工序 %s，不是入模成型工序 %s", result.ProcessID, cfg.FormingProcess)
	}
	return result, nil
}

// mesFirstLoadTask 从 MES 查任务详情：优先按任务号分页查，其次按任务 ID 直查。
func mesFirstLoadTask(ctx context.Context, client *http.Client, config smomauth.Config, taskID int64, taskNo string) (map[string]any, error) {
	if taskID > 0 {
		raw, err := getMoldingAPI(ctx, client, config, "/mes/process-task/get?id="+url.QueryEscape(strconv.FormatInt(taskID, 10)))
		if err == nil {
			if task := mesFirstObject(raw); task != nil && mesFirstInt(task["id"]) > 0 {
				return task, nil
			}
		}
	}
	if strings.TrimSpace(taskNo) == "" {
		return nil, errors.New("MES 未返回可定位的成型任务号")
	}
	path := "/mes/process-task/page?pageNo=1&pageSize=10&taskNo=" + url.QueryEscape(taskNo)
	raw, err := getMoldingAPI(ctx, client, config, path)
	if err != nil {
		return nil, err
	}
	for _, row := range mesFirstList(raw) {
		task, ok := row.(map[string]any)
		if !ok || mesFirstString(task["taskNo"]) != taskNo {
			continue
		}
		return task, nil
	}
	return nil, fmt.Errorf("MES 未找到成型任务 %s", taskNo)
}

type mesFirstMold struct {
	ID     int64
	Code   string
	Name   string
	Cavity int
}

// mesFirstBusyMolds 从 MES 当前处于 BOUND 的入模绑定单读取占用中的模具。
// mdm_mold.currentStatus 即使模具正在使用也常驻 idle，占用状态只能看绑定单。
func mesFirstBusyMolds(ctx context.Context, client *http.Client, config smomauth.Config) (map[int64]bool, map[string]bool, error) {
	byID, byCode := make(map[int64]bool), make(map[string]bool)
	for pageNo := 1; ; pageNo++ {
		path := fmt.Sprintf("/mes/molding-bind-order/page?pageNo=%d&pageSize=100&bindStatus=BOUND", pageNo)
		raw, err := getMoldingAPI(ctx, client, config, path)
		if err != nil {
			return nil, nil, fmt.Errorf("查询占用中的模具失败：%w", err)
		}
		rows := mesFirstList(raw)
		for _, row := range rows {
			item, ok := row.(map[string]any)
			if !ok {
				continue
			}
			byID[mesFirstInt(item["moldId"])] = true
			if code := mesFirstString(item["moldCode"]); code != "" {
				byCode[code] = true
			}
		}
		total := mesFirstInt(mesFirstObject(raw)["total"])
		if len(rows) == 0 || (total > 0 && int64(pageNo*100) >= total) {
			break
		}
		if pageNo > 100 {
			return nil, nil, errors.New("占用模具分页异常")
		}
	}
	return byID, byCode, nil
}

// mesFirstMoldRelations 按料号从 MES 的 mold-product 关系取模具，条码料号优先。
func mesFirstMoldRelations(ctx context.Context, client *http.Client, config smomauth.Config, material string) ([]map[string]any, error) {
	if strings.TrimSpace(material) == "" {
		return nil, errors.New("料号为空，无法匹配模具")
	}
	var relations []map[string]any
	for pageNo := 1; ; pageNo++ {
		path := fmt.Sprintf("/mdm/mold-product/page?pageSize=100&pageNo=%d&materialId=%s", pageNo, url.QueryEscape(material))
		raw, err := getMoldingAPI(ctx, client, config, path)
		if err != nil {
			return nil, err
		}
		rows := mesFirstList(raw)
		total := mesFirstInt(mesFirstObject(raw)["total"])
		for _, row := range rows {
			item, ok := row.(map[string]any)
			if !ok {
				continue
			}
			if mesFirstString(item["materialId"]) == material && mesFirstString(item["status"]) == "1" {
				relations = append(relations, item)
			}
		}
		if len(rows) == 0 || (total > 0 && int64(pageNo*100) >= total) {
			break
		}
		if pageNo > 100 {
			return nil, errors.New("MES 模具关系分页异常")
		}
	}
	return relations, nil
}

// mesFirstMoldCandidates 按条码料号查模具关联产品，只保留闲置（未被 BOUND 绑定单占用）的模具。
func mesFirstMoldCandidates(ctx context.Context, client *http.Client, config smomauth.Config, cfg platform.MoldingConfig, material, requiredMoldID, preferred string, check moldingCheck) ([]mesFirstMold, error) {
	serialMaterial := material
	if check.MaterialID > 0 {
		serialMaterial = strconv.FormatInt(check.MaterialID, 10)
	} else if strings.TrimSpace(check.MaterialCode) != "" {
		serialMaterial = strings.TrimSpace(check.MaterialCode)
	}
	relations, err := mesFirstMoldRelations(ctx, client, config, serialMaterial)
	if err != nil {
		return nil, err
	}
	if len(relations) == 0 && serialMaterial != material {
		relations, err = mesFirstMoldRelations(ctx, client, config, material)
		if err != nil {
			return nil, err
		}
	}
	busyID, busyCode, err := mesFirstBusyMolds(ctx, client, config)
	if err != nil {
		return nil, err
	}

	var candidates []mesFirstMold
	seen := make(map[string]bool)
	add := func(id int64, code, name string, cavity int) {
		code = strings.TrimSpace(code)
		if code == "" || seen[code] || busyID[id] || busyCode[code] {
			return
		}
		seen[code] = true
		candidates = append(candidates, mesFirstMold{ID: id, Code: code, Name: name, Cavity: cavity})
	}
	for _, item := range relations {
		code := mesFirstString(item["moldCode"])
		if code == "" || code == cfg.GenericMold {
			continue
		}
		cavity := int(mesFirstInt(item["cavityNo"]))
		if cavity < 1 {
			cavity = 1
		}
		add(mesFirstInt(item["moldId"]), code, mesFirstString(item["moldName"]), cavity)
	}
	if id := strings.TrimSpace(requiredMoldID); id != "" && id != "0" {
		raw, err := getMoldingAPI(ctx, client, config, "/mdm/mold/get?id="+url.QueryEscape(id))
		if err != nil {
			return nil, fmt.Errorf("读取任务指定模具失败：%w", err)
		}
		mold := mesFirstObject(raw)
		code := mesFirstString(mold["moldCode"])
		if code == "" {
			return nil, errors.New("无法读取任务指定模具编码")
		}
		if busyID[mesFirstInt(id)] || busyCode[code] {
			return nil, fmt.Errorf("任务指定模具 %s 正在占用中", code)
		}
		filtered := make([]mesFirstMold, 0, len(candidates))
		for _, item := range candidates {
			if item.Code == code {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) == 0 {
			cavity := int(mesFirstInt(mold["cavityNo"]))
			if cavity < 1 {
				cavity = 1
			}
			filtered = append(filtered, mesFirstMold{ID: mesFirstInt(id), Code: code, Name: mesFirstString(mold["moldName"]), Cavity: cavity})
		}
		candidates = filtered
	}
	if len(candidates) == 0 && len(relations) == 0 && !busyCode[cfg.GenericMold] {
		add(0, cfg.GenericMold, "", 1)
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("料号 %s 关联的模具都在占用中，请选择闲置模具后重试", serialMaterial)
	}
	preferred = strings.TrimSpace(preferred)
	sort.SliceStable(candidates, func(i, j int) bool {
		return preferred != "" && candidates[i].Code == preferred && candidates[j].Code != preferred
	})
	return candidates, nil
}

// mesFirstResolve 完整复刻 C# Run 的探测顺序：通用码探路 → 取任务 → 取模具关系 →
// 逐个让 MES 判定 → 返回完整的报工资源。
func mesFirstResolve(ctx context.Context, client *http.Client, config smomauth.Config, cfg platform.MoldingConfig, check moldingCheck, employee moldingResources, preferred string) (moldingResources, int, error) {
	if employee.EmpID <= 0 {
		return moldingResources{}, 0, fmt.Errorf("请核对员工编码")
	}
	cfg.EmpID = employee.EmpID

	first, firstErr := mesFirstScan(ctx, client, config, cfg, check.SerialNo, cfg.GenericMold, 1)
	taskID, taskNo := first.TaskID, first.TaskNo
	if firstErr != nil {
		match := mesFirstTaskPattern.FindStringSubmatch(firstErr.Error())
		if len(match) != 2 {
			return moldingResources{}, 0, firstErr
		}
		taskNo = match[1]
	}
	task, err := mesFirstLoadTask(ctx, client, config, taskID, taskNo)
	if err != nil {
		return moldingResources{}, 0, err
	}
	taskID = mesFirstInt(task["id"])
	taskNo = mesFirstString(task["taskNo"])
	material := mesFirstString(task["materialId"])
	if taskID <= 0 || material == "" {
		return moldingResources{}, 0, errors.New("无法确认入模任务的产出料号")
	}
	if pid := mesFirstString(task["processId"]); pid != "" && pid != cfg.FormingProcess {
		return moldingResources{}, 0, fmt.Errorf("MES 任务工序 %s 不是入模成型 %s", pid, cfg.FormingProcess)
	}
	candidates, err := mesFirstMoldCandidates(ctx, client, config, cfg, material, mesFirstString(task["requiredMoldId"]), preferred, check)
	if err != nil {
		return moldingResources{}, 0, err
	}
	var chosen mesFirstMold
	var scan mesFirstScanResult
	for _, mold := range candidates {
		if mold.Code == cfg.GenericMold && mold.Cavity == 1 && firstErr == nil {
			scan = first
		} else {
			scan, err = mesFirstScan(ctx, client, config, cfg, check.SerialNo, mold.Code, mold.Cavity)
		}
		if err == nil {
			if scan.TaskID > 0 && scan.TaskID != taskID {
				return moldingResources{}, 0, fmt.Errorf("MES 自动匹配任务 %d，与任务 %d 不一致", scan.TaskID, taskID)
			}
			chosen, err = mold, nil
			break
		}
		if !mesFirstRetryablePattern.MatchString(err.Error()) {
			return moldingResources{}, 0, fmt.Errorf("%s：%w", mold.Code, err)
		}
		err = fmt.Errorf("%s：%w", mold.Code, err)
	}
	if err != nil {
		return moldingResources{}, 0, err
	}
	resources := moldingResources{
		MaterialID:    mesFirstInt(task["materialId"]),
		MaterialCode:  mesFirstString(task["materialCode"]),
		ProductCode:   check.ProductCode,
		TaskID:        taskID,
		TaskNo:        taskNo,
		MoldCode:      chosen.Code,
		MoldName:      chosen.Name,
		EquipmentCode: cfg.EquipmentCode,
		EmpID:         cfg.EmpID,
		WorkstationID: cfg.WorkstationID,
	}
	if employee.EmpCode != "" {
		resources.EmpCode, resources.EmpName = employee.EmpCode, employee.EmpName
	}
	return resources, chosen.Cavity, nil
}
