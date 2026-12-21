package upgrade

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type finding struct{ Item, State, Detail string }

func (s *server) Diagnose(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.auth.Config(r)
	if !ok {
		writeError(w, 401, errors.New("请登录"))
		return
	}
	var in struct{ Kind, Value string }
	if decodeJSON(r, &in) != nil || strings.TrimSpace(in.Value) == "" || len(in.Value) > 160 || (in.Kind != "serial" && in.Kind != "order") {
		writeError(w, 400, errors.New("请输入单个条码或工单号"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	writeJSON(w, 200, s.inspect(ctx, cfg, in.Kind, strings.TrimSpace(in.Value)))
}
func (s *server) inspect(ctx context.Context, c connectionConfig, kind, value string) []finding {
	var rows []finding
	add := func(k, v, d string) { rows = append(rows, finding{k, v, d}) }
	wo, material := value, ""
	if kind == "serial" {
		raw, e := s.get(ctx, c, "/mes/serial-no/getDataByScanCode?scanCode="+url.QueryEscape(value), nil)
		m, parse := asObject(raw)
		if e != nil || parse != nil {
			add("条码", "未确认", "扫码查询未返回可用记录，请检查条码和访问权限")
			return rows
		}
		if serial := stringValue(m, "serialNo"); serial != "" && serial != value {
			add("条码", "异常", "返回条码与输入不一致，请核对标签")
			return rows
		}
		wo = stringValue(m, "woNo", "workOrderNo")
		material = stringValue(m, "materialCode")
		if wo == "" {
			add("工单关联", "待核查", "未返回关联工单，请核对条码归属")
			return rows
		}
		add("条码归属", "已查到", wo+"  "+material)
		if st := stringValue(m, "currentStatus", "serialStatus"); st != "" {
			add("条码状态", "已查到", st)
		}
		if proc := stringValue(m, "processName", "currentProcessName"); proc != "" {
			add("当前工序", "已查到", proc)
		}
	}
	raw, e := s.get(ctx, c, "/pmc/work-order/page?pageNo=1&pageSize=50&workOrderNo="+url.QueryEscape(wo), nil)
	list, err := objectList(raw)
	if e != nil || err != nil {
		add("工单", "未确认", "工单查询失败，请检查服务与权限")
		return rows
	}
	var order map[string]any
	for _, m := range list {
		if traceField(m, "workOrderNo", "woNo") == wo {
			if order != nil {
				add("工单", "异常", "存在多个同号工单，请核实主档")
				return rows
			}
			order = m
		}
	}
	if order == nil {
		add("工单", "待核查", "前 50 条未精确匹配 "+wo+"，请核对工单号和租户")
		return rows
	}
	code := traceField(order, "materialCode", "productCode")
	if code == "" {
		add("料号", "未确认", "工单未返回料号")
	} else if material != "" && material != code {
		add("料号", "异常", "条码 "+material+" 与工单 "+code+" 不一致，请核对迁移记录")
	} else {
		add("工单料号", "已查到", code)
	}
	status := traceField(order, "workOrderStatus", "woStatus", "status")
	switch status {
	case "RL", "IP":
		add("下达状态", "正常", status+" 已下达")
	case "CF", "AP":
		add("下达状态", "待核查", status+" 未下达，请核对审批及下达进度")
	default:
		add("下达状态", "未确认", "请在工单中核对状态 "+status)
	}
	raw, e = s.get(ctx, c, "/mes/process-task/page?pageNo=1&pageSize=50&woNo="+url.QueryEscape(wo), nil)
	tasks, err := objectList(raw)
	page, _ := asObject(raw)
	count := 0
	for _, t := range tasks {
		if traceField(t, "woNo", "workOrderNo") == wo {
			count++
		}
	}
	switch {
	case e != nil || err != nil:
		add("工序任务", "未确认", "工序任务接口查询失败")
	case count > 0:
		add("工序任务", "已查到", fmt.Sprintf("前 50 条中精确匹配 %d 条任务", count))
	case len(tasks) > 0 || intValue(page, "total") > 0:
		add("工序任务", "未确认", "任务返回结果未能匹配工单号")
	case status == "RL" || status == "IP":
		add("工序任务", "异常", "已下达但未查到任务，请检查路线和任务生成记录")
	default:
		add("工序任务", "待核查", "未查到任务，请先核对下达状态")
	}
	return rows
}
