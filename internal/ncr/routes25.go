package ncr

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"smom-helper-workbench/internal/fast25"
	"strconv"
	"strings"
)

type obj25 = map[string]any

func terminal25(nodes []obj25, current, serial obj25, process string) bool {
	if len(nodes) == 0 || current == nil || fast25.Name(stringValue(current, "processName")) != fast25.Name(process) || stringValue(current, "nextProcessIds") != "" {
		return false
	}
	if stringValue(serial, "repairRouteId", "repairNextProcessId", "transferProcessId") != "" {
		return false
	}
	switch strings.ToUpper(stringValue(serial, "currentStatus")) {
	case "NG", "BF", "REVOKE", "CANCEL", "FREEZE", "PAUSE":
		return false
	}
	for i, n := range nodes {
		if stringValue(n, "processSeq") != strconv.Itoa(i+1) {
			return false
		}
	}
	return stringValue(nodes[len(nodes)-1], "id") == stringValue(current, "id")
}
func (s *server) list25(ctx context.Context, token, path string) ([]obj25, error) {
	raw, e := s.get(ctx, token, path)
	if e != nil {
		return nil, e
	}
	var rows []obj25
	if decodeRaw(raw, &rows) == nil {
		return rows, nil
	}
	var page struct {
		List  []obj25
		Total int
	}
	if decodeRaw(raw, &page) != nil || page.List == nil || page.Total > len(page.List) {
		return nil, fmt.Errorf("候选数据不完整")
	}
	return page.List, nil
}
func activeParentOrder(o obj25) bool {
	switch strings.ToUpper(stringValue(o, "workOrderStatus", "woStatus", "status")) {
	case "RL", "RELEASED", "IN_PROGRESS", "STARTED", "已下达", "生产中", "已开工":
		return true
	}
	return false
}
func parentRouteID(detail, summary obj25) string {
	for _, record := range []obj25{detail, summary} {
		for _, field := range []string{"routeId", "routingId"} {
			if record[field] == nil {
				continue
			}
			if id := strings.TrimSpace(fmt.Sprint(record[field])); id != "" && id != "0" && id != "<nil>" {
				return id
			}
		}
	}
	return ""
}
func (s *server) parent25(ctx context.Context, token string, serial obj25, row *barcodeStatus) obj25 {
	row.source25 = "上阶反查"
	row.NextReason = "缺少上阶匹配条件"
	id := stringValue(serial, "materialId")
	if id == "" || row.WorkOrder == "" || row.MaterialCode == "" {
		return nil
	}
	parents, e := s.list25(ctx, token, "/project/bom/parent-list?"+url.Values{"pageNo": {"1"}, "pageSize": {"50"}, "materialId": {id}, "latestOnly": {"true"}}.Encode())
	if e != nil {
		row.NextReason = safeError(e, token)
		return nil
	}
	if len(parents) == 0 {
		row.NextReason = "未匹配到上级 BOM"
		return nil
	}
	type option struct {
		material, wo string
		node         obj25
	}
	var best []option
	var exact, active, matched int
	seen := map[string]bool{}
	for _, parent := range parents {
		code := stringValue(parent, "parentMaterialCode", "materialCode")
		if code == "" {
			raw, err := s.get(ctx, token, "/project/bom/get?id="+url.QueryEscape(stringValue(parent, "id", "bomId")))
			if err != nil {
				row.NextReason = safeError(err, token)
				return nil
			}
			info, _ := asObject(raw)
			code = stringValue(info, "materialCode")
		}
		if code == "" {
			row.NextReason = "上阶物料未确认"
			return nil
		}
		if seen[code] {
			continue
		}
		seen[code] = true
		orders, err := s.list25(ctx, token, "/pmc/work-order/page?"+url.Values{"pageNo": {"1"}, "pageSize": {"50"}, "materialCode": {code}}.Encode())
		if err != nil {
			row.NextReason = safeError(err, token)
			return nil
		}
		for _, o := range orders {
			if stringValue(o, "materialCode") != code {
				continue
			}
			exact++
			wo := stringValue(o, "woNo", "workOrderNo")
			if wo == "" || !activeParentOrder(o) {
				continue
			}
			raw, err := s.get(ctx, token, "/pmc/work-order/get?id="+url.QueryEscape(stringValue(o, "id")))
			if err != nil {
				row.NextReason = safeError(err, token)
				return nil
			}
			info, _ := asObject(raw)
			if material := stringValue(info, "materialCode"); stringValue(info, "woNo", "workOrderNo") != wo || (material != "" && material != code) {
				row.NextReason = "工单详情不一致"
				return nil
			}
			if stringValue(info, "workOrderStatus", "woStatus") != "" && !activeParentOrder(info) {
				continue
			}
			active++
			route := parentRouteID(info, o)
			valid := false
			ids := map[string]bool{}
			for _, key := range []string{"bomList", "materialList", "workOrderBomList", "parts", "details"} {
				list, _ := info[key].([]any)
				for _, item := range list {
					m, _ := item.(obj25)
					if stringValue(m, "childMaterialCode", "materialCode") != row.MaterialCode {
						continue
					}
					valid = true
					if v := stringValue(m, "feedProcessId", "processId"); v != "" && v != "0" {
						ids[v] = true
					}
				}
			}
			if !valid {
				continue
			}
			matched++
			if route == "" {
				row.NextReason = "上阶路线待核实"
				return nil
			}
			nodes, err := s.list25(ctx, token, "/edm/route-process/list?routeId="+url.QueryEscape(route))
			if err != nil {
				row.NextReason = safeError(err, token)
				return nil
			}
			for _, n := range nodes {
				if len(ids) > 0 && !ids[stringValue(n, "processId")] || len(ids) == 0 && stringValue(n, "processSeq") != "1" {
					continue
				}
				if stringValue(n, "processName") == "" || stringValue(n, "enabled") == "false" {
					continue
				}
				best = append(best, option{code, wo, n})
			}
		}
	}
	if len(best) == 0 {
		switch {
		case exact == 0:
			row.NextReason = "已找到上阶 BOM，未查到料号完全匹配的上阶工单"
		case active == 0:
			row.NextReason = fmt.Sprintf("匹配 %d 张上阶工单，未确认有效生产状态", exact)
		case matched == 0:
			row.NextReason = fmt.Sprintf("%d 张有效上阶工单的 BOM 明细未匹配子件 %s", active, row.MaterialCode)
		default:
			row.NextReason = "上阶工单已匹配子件，路线中未找到对应投料工序或入口"
		}
		return nil
	}
	if len(best) != 1 {
		row.NextReason = fmt.Sprintf("上阶工序待核实，候选 %d 项", len(best))
		return nil
	}
	row.targetOrder, row.targetMaterial = best[0].wo, best[0].material
	row.source25 = "预计下一工序"
	row.NextReason = ""
	return best[0].node
}
func (s *server) measure25(ctx context.Context, token string, row *barcodeStatus) {
	row.NextAvailability = "unverified"
	row.NextReason = ""
	if row.NextOperation == "inspect" {
		s.inspectNext(ctx, token, obj25{"serialNo": row.Barcode}, row.measureID, row)
		switch row.NextAvailability {
		case "扫码校验通过":
			row.NextAvailability = "ScanAccepted"
		case "不可进行":
			row.NextAvailability = "Rejected"
		default:
			row.NextAvailability = "unverified"
		}
		if strings.Contains(row.NextReason, "【85087】") {
			row.NextAvailability = "DirectionRequired"
		}
		return
	}
	id, err := strconv.ParseInt(row.measureID, 10, 64)
	if err != nil || id <= 0 {
		row.NextReason = "目标工序无效"
		return
	}
	name := row.NextProcess
	if row.Completion == "未过站" {
		name = row.Process
	}
	if fast25.Mode(name) != row.NextOperation {
		row.NextReason = "目标与站点不匹配"
		return
	}
	path := ""
	var body obj25
	switch row.NextOperation {
	case "report":
		var req [16]byte
		if _, err = rand.Read(req[:]); err != nil {
			return
		}
		path = "/mes/production-report/v2/scan"
		body = obj25{"requestId": fmt.Sprintf("%x", req), "scanCode": row.Barcode, "processId": id, "workstationCode": row.stationCode}
	case "recv", "move", "mold":
		emp, e := s.currentEmployee(ctx, token)
		if e != nil || emp.EmployeeID <= 0 || !emp.Mapped {
			row.NextReason = "当前账号未匹配责任员工"
			return
		}
		if row.NextOperation == "mold" {
			station, e := strconv.ParseInt(row.stationID, 10, 64)
			if e != nil || station <= 0 || row.moldCode == "" {
				row.NextReason = "成型工位或模具未确认"
				return
			}
			path = "/mes/molding-bind-order/scan-code"
			body = obj25{"taskId": nil, "moldCode": row.moldCode, "scanCode": row.Barcode, "cavityNo": nil, "empId": emp.EmployeeID, "teamId": nil, "workstationId": station}
		} else {
			kind := "TRANSFER_IN"
			if row.NextOperation == "move" {
				kind = "TRANSFER_OUT"
			}
			path = "/mes/process-transfer-order/scan"
			body = obj25{"serialNo": row.Barcode, "allowTaskSelection": true, "transferType": kind, "processId": id, "processName": name, "parentTransferId": 0, "empId": emp.EmployeeID}
		}
	default:
		row.NextReason = "站点未配置"
		return
	}
	raw, e := s.post(ctx, token, path, body)
	if e != nil {
		row.NextReason = safeError(e, token)
		return
	}
	info, e := asObject(raw)
	if e != nil || anyString(findValue(info, []string{"serialNo", "scanCode"}, 0)) != row.Barcode || stringValue(info, "success") == "false" || stringValue(info, "needSelectTask") == "true" {
		row.NextReason = "扫码反馈未确认，请核对 MES"
		return
	}
	if v := anyString(findValue(info, []string{"woNo", "workOrderNo"}, 0)); v != "" && v != row.targetOrder {
		row.NextReason = "返回工单不一致"
		return
	}
	if v := anyString(findValue(info, []string{"processId"}, 0)); v != "" && v != row.measureID {
		row.NextReason = "返回工序不一致"
		return
	}
	if anyString(findValue(info, []string{"taskId", "processTaskId", "taskNo"}, 0)) == "" {
		row.NextReason = "任务未确认，请核对 MES"
		return
	}
	row.NextAvailability = "ScanAccepted"
}
