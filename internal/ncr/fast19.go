package ncr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"smom-helper-workbench/internal/fast25"
	"smom-helper-workbench/internal/smomauth"
	"strconv"
	"strings"
)

var routePattern = regexp.MustCompile(`PROC-[0-9]+`)
var fastCode = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._-]{5,60}$`)

func (s *server) fastStatus(auth *smomauth.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Barcodes string
			Probe    bool
			Tickets  map[string]string
		}
		if err := decodeJSON(r, &in); err != nil {
			writeError(w, 400, err)
			return
		}
		codes, err := normalizeBarcodes(strings.ToUpper(in.Barcodes))
		if err != nil {
			writeError(w, 400, err)
			return
		}
		ctx := r.Context()
		cfg := session(ctx)
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-store")
		enc := json.NewEncoder(w)
		flush := http.NewResponseController(w)
		send := func(data any) bool { return enc.Encode(data) == nil && flush.Flush() == nil }
		if !send(map[string]int{"total": len(codes)}) {
			return
		}
		for _, code := range codes {
			if ctx.Err() != nil {
				return
			}
			if current, ok := auth.Config(r); !ok || current != cfg {
				send(map[string]string{"fatal": "SMOM 登录已切换，已停止"})
				return
			}
			if !fastCode.MatchString(code) || strings.HasPrefix(code, "EMP") {
				if !send(map[string]string{"barcode": code, "error": "条码格式不符"}) {
					return
				}
				continue
			}
			var row barcodeStatus
			var ticket string
			if in.Probe {
				snap, ok := takeSnapshot(in.Tickets[code], code, cfg)
				if !ok {
					send(map[string]string{"fatal": "查询已过期、已使用或登录已切换，请重新查询"})
					return
				}
				row = snap.row
				s.measure25(ctx, cfg.Token, &row)
			} else {
				row = s.lookupBarcode(ctx, cfg.Token, code, true, false)
				if row.measureID != "" && row.Error == "" {
					ticket = saveSnapshot(row, cfg)
				}
			}
			fields := row.fastFields()
			fields["ticket"] = ticket
			fields["canMeasure"] = ticket != ""
			if !send(fields) {
				return
			}
		}
		send(map[string]bool{"done": true})
	}
}

func (s *server) fastNext(ctx context.Context, token string, serial map[string]any, traceID int64, row *barcodeStatus, probe bool) {
	row.NextAvailability = "unverified"
	current := stringValue(serial, "routeProcessId")
	route := stringValue(serial, "routeId")
	nextRoute := stringValue(serial, "nextRouteId")
	if nextRoute == "" || nextRoute == "0" {
		nextRoute = route
	}
	if nextRoute != route {
		current = ""
	}
	nextID := stringValue(serial, "nextProcessId")
	if nextID == "0" {
		nextID = ""
	}
	if nextID == "" && traceID > 0 {
		nextID = strconv.FormatInt(traceID, 10)
	}
	name := row.NextProcess
	if name == "—" || strings.HasPrefix(name, "无后续工序") {
		name = ""
	}
	var node, currentNode map[string]any
	var routeNodes []map[string]any
	if nextRoute != "" && nextRoute != "0" {
		raw, err := s.get(ctx, token, "/edm/route-process/list?"+url.Values{"routeId": {nextRoute}}.Encode())
		var nodes []map[string]any
		if err != nil {
			row.NextReason = safeError(err, token)
		} else if decodeRaw(raw, &nodes) == nil {
			routeNodes = nodes
			for _, n := range nodes {
				if current != "" && stringValue(n, "id") == current {
					currentNode = n
				}
				if current != "" && stringValue(n, "id") == current {
					if row.RouteCode == "" {
						row.RouteCode = routePattern.FindString(stringValue(n, "processCode"))
					}
					if row.Process == "" || row.Process == stringValue(serial, "currentProcessId") {
						row.Process = stringValue(n, "processName")
					}
				}
			}
			node = resolveNextNode(nodes, current, nextID, name)
			if node != nil {
				actual := stringValue(node, "processName")
				if name != "" && actual != "" && fast25.Name(name) != fast25.Name(actual) {
					if row.Completion != "未过站" {
						row.NextReason = "MES 后续工序与路线不一致"
						return
					}
				}
				name = firstNonEmptyText(actual, name)
				nextID = stringValue(node, "processId")
			}
		}
	}
	row.NextProcess = fast25.Next(row.Process, row.RouteCode, name)
	if row.Error != "" {
		return
	}
	row.source25 = "当前路线"
	row.targetOrder = row.WorkOrder
	row.targetMaterial = row.MaterialCode
	if row.Completion == "未过站" {
		node = currentNode
		nextID = stringValue(serial, "currentProcessId", "processId")
		row.NextOperation = fast25.Mode(row.Process)
		row.NextReason = ""
	} else if row.Completion == "已过站" {
		if row.NextReason != "" {
			return
		}
		if row.NextProcess == "" && nextID == "" && terminal25(routeNodes, currentNode, serial, row.Process) {
			node = s.parent25(ctx, token, serial, row)
			if node == nil {
				return
			}
			nextID = stringValue(node, "processId")
			row.NextProcess = stringValue(node, "processName")
		}
		row.NextOperation = fast25.Mode(row.NextProcess)
	} else {
		return
	}
	if row.NextOperation == "" {
		row.NextAvailability = "unregistered"
		return
	}
	if id, e := strconv.ParseInt(nextID, 10, 64); e != nil || id <= 0 {
		row.NextReason = "缺少可核对的工序 ID"
		return
	}
	if node != nil && stringValue(node, "processId") != nextID {
		row.NextReason = "路线与目标工序 ID 不一致"
		return
	}
	row.reportProcessCode = stringValue(node, "processCode")
	row.stationCode = stringValue(node, "workstationCode", "workStationCode")
	row.stationID = stringValue(node, "workstationId", "workStationId")
	if row.source25 == "当前路线" {
		row.moldCode = stringValue(serial, "requiredMoldCode")
	}
	if row.NextOperation == "dispatch" {
		row.NextReason = s.taskReason(ctx, token, row.targetOrder, nextID, stringValue(node, "processSeq"), row.NextProcess)
		if row.NextReason == "" {
			row.NextAvailability = "TaskFound"
		}
		return
	}
	if probe && row.NextOperation == "inspect" {
		row.measureID = nextID
		s.measure25(ctx, token, row)
		return
	}
	if probe && row.NextOperation == "report" {
		row.NextReason = s.taskReason(ctx, token, row.targetOrder, nextID, stringValue(node, "processSeq"), row.NextProcess)
		row.NextAvailability = "TaskFound"
		if row.NextReason != "" {
			row.NextAvailability = "unverified"
			if strings.HasPrefix(row.NextReason, "该条码工单在下一工序未找到") {
				row.NextAvailability = "NoTask"
			}
		}
		return
	}
	row.NextAvailability = "readOnly"
	if row.NextOperation == "report" && row.stationCode == "" {
		row.NextReason = "未匹配报工工位编码"
		return
	}
	if row.NextOperation == "mold" && (row.stationID == "" || row.moldCode == "") {
		row.NextReason = "未匹配成型工位或指定模具编码"
		return
	}
	if row.targetOrder == "" && row.NextOperation != "inspect" {
		row.NextReason = "未开单，仅支持检验站"
		return
	}
	row.measureID = nextID
	row.NextAvailability = "readOnly"
}
func (row barcodeStatus) fastFields() map[string]any {
	var done any
	state := row.NextAvailability
	if state == "" {
		state = "unverified"
	}
	switch row.Completion {
	case "已过站":
		done = true
	case "未过站":
		done = false
		if state == "readOnly" {
			state = "notDone"
		}
	default:
		state = "unknown"
	}
	return map[string]any{"canMeasure": (row.Completion == "已过站" || row.Completion == "未过站") && row.NextOperation == "inspect" && row.NextAvailability == "readOnly" && row.NextReason == "" && row.Error == "", "barcode": row.Barcode, "process": row.Process, "completed": done, "nextProcess": row.NextProcess, "status": state, "message": row.NextReason, "error": row.Error, "source": row.source25, "targetOrder": row.targetOrder, "targetMaterial": row.targetMaterial, "evidence": row.source25 + " " + row.targetMaterial + " " + row.targetOrder + " " + row.stationCode + " " + strings.TrimSpace(fmt.Sprintf("%s %s → %s", row.RouteCode, row.Process, row.NextProcess)), "workOrder": row.WorkOrder, "materialCode": row.MaterialCode, "mold": row.Mold, "planDate": row.PlanDate, "lastOperation": row.LastOperation}
}
