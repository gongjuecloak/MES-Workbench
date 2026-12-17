package reporting

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"smom-helper-workbench/internal/smomauth"
	"strconv"
	"strings"
)

type resolvedTask struct {
	TaskID      int64  `json:"taskId"`
	TaskNo      string `json:"taskNo"`
	Candidate   string `json:"candidateTaskNo"`
	SerialNo    string `json:"serialNo"`
	ProcessCode string `json:"processCode"`
	Workstation string `json:"workstationCode"`
	Carrier     string `json:"carrierToken"`
}

func (s *server) commitResolved(ctx context.Context, cfg smomauth.Config, in scanInput, code string, raw json.RawMessage, result scanResult) (scanResult, error) {
	fail := func(msg string) (scanResult, error) { return scanResult{}, errors.New(msg) }
	var v struct {
		resolvedTask
		Serial     *resolvedTask  `json:"serial"`
		Serials    []resolvedTask `json:"serialNos"`
		Candidates []resolvedTask `json:"candidateTasks"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Carrier != "" || len(v.Serials) > 1 {
		return fail("扫码结果含载具、多条码或格式未知，未提交")
	}
	t := v.resolvedTask
	if v.Serial != nil {
		t = *v.Serial
	} else if len(v.Serials) == 1 {
		t = v.Serials[0]
	}
	matches := func(x resolvedTask) bool {
		return (x.SerialNo == "" || x.SerialNo == in.ScanCode) && (x.ProcessCode == "" || x.ProcessCode == code) && (x.Workstation == "" || x.Workstation == in.WorkstationCode) && x.Carrier == ""
	}
	if !matches(t) || !matches(v.resolvedTask) {
		return fail("扫码返回的条码或工序不匹配，未提交")
	}
	if len(result.Matches) > 0 {
		if len(result.Matches) != 1 || result.Matches[0].SerialNo != in.ScanCode {
			return fail("扫码任务与条码不匹配，未提交")
		}
		match := result.Matches[0]
		if len(match.Candidates) > 1 && in.SelectedTaskNo == "" {
			result.Status = "NEEDS_SELECTION"
			return result, nil
		}
		var candidates []reportTask
		for _, opt := range match.Candidates {
			if in.SelectedTaskNo == "" || opt.TaskNo == in.SelectedTaskNo {
				candidates = append(candidates, opt)
			}
		}
		if len(candidates) == 0 && match.SelectedTask != nil && (in.SelectedTaskNo == "" || match.SelectedTask.TaskNo == in.SelectedTaskNo) {
			candidates = append(candidates, *match.SelectedTask)
		}
		if len(candidates) != 1 {
			return fail("无法确定候选任务，未提交")
		}
		t = resolvedTask{SerialNo: in.ScanCode, TaskID: candidates[0].ID, TaskNo: candidates[0].TaskNo}
		result.Status = "RESOLVED"
	}
	if t.SerialNo == "" && v.SerialNo == "" {
		if result.Status == "NEEDS_SELECTION" {
			return result, nil
		}
		return fail("扫码结果缺少条码，请核对解析响应，未提交")
	}
	if len(v.Candidates) > 0 {
		var found []resolvedTask
		for _, c := range v.Candidates {
			if matches(c) && (in.SelectedTaskNo == "" || c.TaskNo == in.SelectedTaskNo) {
				found = append(found, c)
			}
		}
		if len(found) != 1 {
			return fail("候选任务不唯一，请在 MES 选择任务")
		}
		t = found[0]
	} else if result.Status == "NEEDS_SELECTION" {
		return result, nil
	}
	if t.TaskNo == "" {
		t.TaskNo = t.Candidate
	}
	if strings.TrimSpace(in.RequestID) == "" {
		return fail("工作台请求编号为空，未提交")
	}
	id, no, err := resolveTaskRef(raw, in.ScanCode, in.SelectedTaskNo)
	if err != nil {
		return fail(err.Error())
	}
	if t.TaskID > 0 && t.TaskID != id || t.TaskNo != "" && no != "" && t.TaskNo != no {
		return fail("扫码任务编号不一致，未提交")
	}
	t.TaskID = id
	if t.TaskNo == "" {
		t.TaskNo = no
	}
	detail, e := s.mes(ctx, cfg, http.MethodGet, "/mes/process-task/getTaskDataById?taskId="+strconv.FormatInt(t.TaskID, 10), nil)
	if e != nil {
		return scanResult{}, e
	}
	var task struct {
		resolvedTask
		ID        int64 `json:"id"`
		ProcessID int64 `json:"processId"`
	}
	if json.Unmarshal(detail, &task) != nil || !matches(task.resolvedTask) || task.ID != 0 && task.ID != t.TaskID || task.TaskID != 0 && task.TaskID != t.TaskID || task.ProcessID != 0 && task.ProcessID != in.ProcessID || strings.TrimSpace(task.TaskNo) == "" || t.TaskNo != "" && task.TaskNo != t.TaskNo || in.SelectedTaskNo != "" && in.SelectedTaskNo != task.TaskNo {
		return fail("任务详情与扫码结果不一致，未提交")
	}
	collect, e := s.mes(ctx, cfg, http.MethodGet, "/mes/report-collect-config/getReportConfigDataByTaskNo?taskNos="+url.QueryEscape(task.TaskNo), nil)
	if e != nil {
		return scanResult{}, e
	}
	var items []json.RawMessage
	if json.Unmarshal(collect, &items) != nil || items == nil || len(items) > 0 {
		return fail("采集配置非空或无法识别，请在 MES 核对采集项，未提交")
	}
	body := map[string]any{"requestId": in.RequestID, "processCode": code, "workstationCode": in.WorkstationCode, "carrierToken": nil, "serialNos": []any{map[string]any{"serialNo": in.ScanCode, "candidateTaskNo": task.TaskNo, "collectData": []any{}}}}
	reply, e := s.mes(ctx, cfg, http.MethodPost, "/mes/production-report-detail/commit-auto", body)
	if e != nil {
		return fail("报工提交结果待核对，请先查询 MES 记录，勿重复提交")
	}
	var out scanResult
	if json.Unmarshal(reply, &out) != nil || responseFor(out, in.ScanCode).Status != "success" {
		return fail("已发送报工，未确认当前条码的报工编号，请核对 MES，勿重复提交")
	}
	out.Status = "COMPLETED"
	return out, nil
}

// Only accept task identifiers within the selected serial or a named task object.
func resolveTaskRef(raw json.RawMessage, barcode, selected string) (int64, string, error) {
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &root) != nil {
		return 0, "", errors.New("扫码结果格式异常，未提交")
	}
	ids := map[int64]string{}
	conflict := false
	var walk func(map[string]json.RawMessage, bool, int)
	walk = func(m map[string]json.RawMessage, task bool, depth int) {
		if depth > 4 {
			return
		}
		str := func(k string) string { var v string; json.Unmarshal(m[k], &v); return strings.TrimSpace(v) }
		if sn := str("serialNo"); sn != "" && sn != barcode {
			return
		}
		no := str("taskNo")
		if no == "" {
			no = str("candidateTaskNo")
		}
		if selected != "" && no != "" && selected != no {
			return
		}
		keys := []string{"taskId", "processTaskId", "candidateTaskId", "selectedTaskId"}
		if task && no != "" {
			keys = append(keys, "id")
		}
		for _, k := range keys {
			id, e := strconv.ParseInt(strings.Trim(string(m[k]), "\""), 10, 64)
			if e != nil || id <= 0 {
				continue
			}
			if prior := ids[id]; prior != "" && no != "" && prior != no {
				conflict = true
			}
			if ids[id] == "" {
				ids[id] = no
			}
		}
		for _, key := range []string{"serial", "serialNos", "serials", "serialMatches", "matches", "task", "selectedTask", "processTask", "processTaskRespVO", "candidateTask", "candidates", "candidateTasks", "taskCandidates"} {
			v := m[key]
			if len(v) == 0 {
				continue
			}
			isTask := strings.Contains(strings.ToLower(key), "task") || key == "candidates"
			var list []map[string]json.RawMessage
			if v[0] == '[' {
				if json.Unmarshal(v, &list) != nil {
					continue
				}
			} else {
				var obj map[string]json.RawMessage
				if json.Unmarshal(v, &obj) != nil {
					continue
				}
				list = append(list, obj)
			}
			for _, child := range list {
				walk(child, isTask, depth+1)
			}
		}
	}
	walk(root, false, 0)
	if conflict || len(ids) > 1 {
		return 0, "", errors.New("扫码返回多个候选任务，请选择任务，未提交")
	}
	for id, no := range ids {
		return id, no, nil
	}
	return 0, "", errors.New("扫码响应未识别到任务 ID，请提供 resolve-operation-scan 的响应 data，未提交")
}
