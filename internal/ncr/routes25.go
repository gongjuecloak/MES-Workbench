package ncr

import (
	"context"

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
		material, wo, route string
		rank                int
	}
	var best []option
	rank := -1
	seen := map[string]bool{}
	for _, parent := range parents {
		code := stringValue(parent, "materialCode", "parentMaterialCode")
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
		if len(orders) == 0 {
			materials, err := s.list25(ctx, token, "/mdm/material/page?"+url.Values{"pageNo": {"1"}, "pageSize": {"50"}, "materialCode": {code}}.Encode())
			if err != nil || len(materials) != 1 || stringValue(materials[0], "materialCode") != code {
				row.NextReason = "默认路线不唯一"
				return nil
			}
			orders = []obj25{{"routeId": stringValue(materials[0], "defaultRouteId", "routeId"), "materialCode": code, "fallback": true}}
		}
		for _, o := range orders {
			if stringValue(o, "materialCode") != code {
				continue
			}
			op := option{code, stringValue(o, "woNo", "workOrderNo"), stringValue(o, "routeId"), 0}
			if o["fallback"] != true {
				switch strings.ToUpper(stringValue(o, "status", "woStatus")) {
				case "RELEASED", "IN_PROGRESS", "STARTED", "已下达", "生产中", "已开工":
				default:
					continue
				}
				if op.wo == "" {
					continue
				}
				raw, err := s.get(ctx, token, "/pmc/work-order/get?id="+url.QueryEscape(stringValue(o, "id")))
				if err != nil {
					row.NextReason = safeError(err, token)
					return nil
				}
				info, _ := asObject(raw)
				if stringValue(info, "woNo", "workOrderNo") != op.wo {
					row.NextReason = "工单详情不一致"
					return nil
				}
				valid := false
				for _, key := range []string{"bomList", "materialList", "workOrderBomList", "parts", "details"} {
					list, _ := info[key].([]any)
					for _, item := range list {
						m, _ := item.(obj25)
						if stringValue(m, "materialCode", "childMaterialCode") == row.MaterialCode {
							valid = true
						}
					}
				}
				if !valid {
					row.NextReason = "上阶工单子件未核实"
					return nil
				}
				op.rank = 8
				if stringValue(o, "sourceWoNo", "originWoNo") == row.WorkOrder {
					op.rank += 4
				}
				for k, weight := range map[string]int{"saleOrderNo": 2, "specification": 1} {
					if v := stringValue(serial, k); v != "" && v == stringValue(o, k) {
						op.rank += weight
					}
				}
			}
			if op.rank > rank {
				rank = op.rank
				best = nil
			}
			if op.rank == rank {
				best = append(best, op)
			}
		}
	}
	if len(best) != 1 || best[0].route == "" {
		row.NextReason = fmt.Sprintf("上阶路线待核实，候选 %d 项", len(best))
		return nil
	}
	op := best[0]
	nodes, e := s.list25(ctx, token, "/edm/route-process/list?routeId="+url.QueryEscape(op.route))
	if e != nil {
		row.NextReason = safeError(e, token)
		return nil
	}
	var first obj25
	for _, n := range nodes {
		if stringValue(n, "processSeq") == "1" {
			if first != nil {
				row.NextReason = "首道工序不唯一"
				return nil
			}
			first = n
		}
	}
	if first == nil {
		row.NextReason = "未确认首道工序"
		return nil
	}
	row.targetOrder, row.targetMaterial = op.wo, op.material
	row.source25 = "预计下一工序"
	row.NextReason = ""
	return first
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
		if row.reportProcessCode == "" {
			row.NextReason = "缺少工序编码，请重新查询"
			return
		}
		path = "/mes/serial-no/resolve-operation-scan"
		body = obj25{"scanCode": row.Barcode, "operationType": "REPORT", "processCode": row.reportProcessCode, "workstationCode": row.stationCode}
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
