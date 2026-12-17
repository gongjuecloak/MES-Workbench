package ncr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"smom-helper-workbench/internal/fast25"
	"smom-helper-workbench/internal/flowcompare"
	"smom-helper-workbench/internal/smomclient"
)

type barcodeStatus struct {
	reportProcessCode                                                       string
	stationCode, stationID, moldCode, targetOrder, targetMaterial, source25 string
	measureID                                                               string
	Barcode                                                                 string `json:"barcode"`
	MaterialCode                                                            string `json:"materialCode,omitempty"`
	WorkOrder                                                               string `json:"workOrder,omitempty"`
	Process                                                                 string `json:"process,omitempty"`
	NextProcess                                                             string `json:"nextProcess,omitempty"`
	Completion                                                              string `json:"completion,omitempty"`
	LastOperation                                                           int64  `json:"lastOperation,omitempty"`
	NextOperation                                                           string `json:"nextOperation,omitempty"`
	NextAvailability                                                        string `json:"nextAvailability,omitempty"`
	NextReason                                                              string `json:"nextReason,omitempty"`
	Status                                                                  string `json:"status,omitempty"`
	NCRNo                                                                   string `json:"ncrNo,omitempty"`
	NCRStatus                                                               string `json:"ncrStatus,omitempty"`
	HasNCR                                                                  bool   `json:"hasNcr"`
	Error                                                                   string `json:"error,omitempty"`
	RouteCode, PlanDate, Mold                                               string `json:"-"`
}

func (s *server) query(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Barcodes string `json:"barcodes"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	barcodes, err := normalizeBarcodes(input.Barcodes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stream := r.Header.Get("Accept") == "application/x-ndjson"
	if stream {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-store")
	}
	send := make(chan struct{}, len(barcodes))
	token := session(ctx).Token
	rows := make([]barcodeStatus, len(barcodes))
	const workers = 4
	var wg sync.WaitGroup
	for worker := range min(workers, len(barcodes)) {
		wg.Go(func() {
			for index := worker; index < len(barcodes) && ctx.Err() == nil; index += workers {
				rows[index] = s.queryBarcode(ctx, token, barcodes[index])
				if stream {
					send <- struct{}{}
				}
			}
		})
	}
	if !stream {
		wg.Wait()
		if ctx.Err() == nil {
			writeJSON(w, http.StatusOK, rows)
		}
		return
	}
	go func() { wg.Wait(); close(send) }()
	encoder := json.NewEncoder(w)
	flush := http.NewResponseController(w)
	progress := func(completed int) error {
		if err := encoder.Encode(map[string]int{"completed": completed, "total": len(rows)}); err != nil {
			return err
		}
		return flush.Flush()
	}
	if progress(0) != nil {
		return
	}
	completed := 0
	for range send {
		completed++
		if progress(completed) != nil {
			return
		}
	}
	if ctx.Err() == nil {
		_ = encoder.Encode(map[string]any{"rows": rows})
	}
}

func (s *server) queryBarcode(ctx context.Context, token, barcode string) barcodeStatus {
	return s.lookupBarcode(ctx, token, barcode, false, false)
}
func (s *server) lookupBarcode(ctx context.Context, token, barcode string, fast, probe bool) barcodeStatus {
	row := barcodeStatus{Barcode: barcode}
	raw, err := s.get(ctx, token, "/mes/serial-no/getDataByScanCode?"+url.Values{"scanCode": {barcode}}.Encode())
	if err != nil {
		row.Error = safeError(err, token)
		return row
	}
	var data any
	if decodeRaw(raw, &data) != nil || data == nil {
		row.Error = "MES 未返回有效条码资料"
		return row
	}
	serial, ok := data.(map[string]any)
	if !ok {
		row.Error = "MES 未返回有效条码资料"
		return row
	}
	for _, key := range []string{"mesSerialNoRespVO", "sn"} {
		if nested, ok := serial[key].(map[string]any); ok && stringValue(nested, "serialNo") != "" {
			serial = nested
			break
		}
	}
	if strings.TrimSpace(stringValue(serial, "serialNo")) == "" {
		row.Error = "MES 未返回该条码"
		return row
	}
	if fast && stringValue(serial, "serialNo") != barcode {
		row.Error = "MES 返回条码不一致"
		return row
	}
	row.MaterialCode = anyString(findValue(data, []string{"materialCode", "productCode"}, 0))
	row.WorkOrder = stringValue(serial, "woNo", "workOrderNo")
	position, traceErr := flowcompare.ReadSerialPosition(ctx, s.client, session(ctx), stringValue(serial, "serialNo"), stringValue(serial, "currentProcessName"), row.WorkOrder)
	row.Process = firstNonEmptyText(stringValue(serial, "currentProcessName"), position.Process, stringValue(serial, "currentProcessId"))
	row.NextProcess = firstNonEmptyText(stringValue(serial, "nextProcessName"), position.NextProcess)
	row.WorkOrder = firstNonEmptyText(row.WorkOrder, position.WorkOrder)
	row.MaterialCode = firstNonEmptyText(row.MaterialCode, position.MaterialCode)
	row.LastOperation = position.LastOperation
	liveStatus := strings.ToUpper(strings.TrimSpace(stringValue(serial, "currentStatus")))
	row.Status = firstNonEmptyText(position.ProductStatus, liveStatus)
	switch {
	case liveStatus == "WG":
		row.Completion = "已过站"
	case liveStatus == "KG" || liveStatus == "CREATED" || liveStatus == "JY" || liveStatus == "NG":
		row.Completion = "未过站"
	case position.CurrentReceived:
		row.Completion = "已过站"
	case liveStatus == "OK":
		row.Completion = "未过站"
	default:
		row.Completion = "状态未返回"
		if liveStatus != "" {
			row.Completion = "无法识别状态：" + liveStatus
		}
	}
	if fast {
		row.RouteCode = routePattern.FindString(firstNonEmptyText(stringValue(serial, "routeCode"), position.RouteCode))
		row.PlanDate = firstNonEmptyText(stringValue(serial, "planStartTime"), position.PlanDate)
		row.Mold = firstNonEmptyText(stringValue(serial, "requiredMoldName", "requiredMoldCode"), position.RequiredMold)
		if position.CurrentReported || position.CurrentReceived && strings.HasSuffix(fast25.Name(row.Process), "接收") {
			row.Completion = "已过站"
		}
		if traceErr != nil {
			row.Error = "追溯资料未完整加载：" + safeError(traceErr, token)
		}
		if stringValue(serial, "materialId") == "" {
			serial["materialId"] = anyString(findValue(data, []string{"materialId", "productMaterialId"}, 0))
		}
		s.fastNext(ctx, token, serial, position.NextProcessID, &row, probe)
		return row
	}
	s.checkNextProcess(ctx, token, serial, row.NextProcess, position.NextProcessID, &row)
	if traceErr != nil {
		row.Error = "追溯资料未完整加载：" + safeError(traceErr, token)
	}
	ncr, err := s.findNCR(ctx, token, barcode)
	if err != nil {
		message := "不良品记录查询失败：" + safeError(err, token)
		if row.Error != "" {
			row.Error += "；"
		}
		row.Error += message
		return row
	}
	row.HasNCR = ncr != nil
	if row.HasNCR {
		row.NCRNo = stringValue(ncr, "ncrNo", "ncrNumber", "ncrProductNo")
		row.NCRStatus = stringValue(ncr, "handlingStatus")
	}
	return row
}

func (s *server) checkNextProcess(ctx context.Context, token string, serial map[string]any, nextName string, traceNextID int64, row *barcodeStatus) {
	nextID := stringValue(serial, "nextProcessId")
	nextRoute := stringValue(serial, "nextRouteId")
	if nextRoute == "" || nextRoute == "0" {
		nextRoute = stringValue(serial, "routeId")
	}
	if (nextID == "" || nextID == "0") && traceNextID > 0 {
		nextID = strconv.FormatInt(traceNextID, 10)
	}
	row.NextAvailability = "未验证"
	if nextRoute == "" || nextRoute == "0" {
		row.NextReason = "MES 未返回下一工序的路线"
		return
	}
	rawRoute, err := s.get(ctx, token, "/edm/route-process/list?"+url.Values{"routeId": {nextRoute}}.Encode())
	if err != nil {
		row.NextReason = safeError(err, token)
		return
	}
	var route []map[string]any
	if decodeRaw(rawRoute, &route) != nil {
		row.NextReason = "MES 路线数据无法解析"
		return
	}
	node := resolveNextNode(route, stringValue(serial, "routeProcessId"), nextID, nextName)
	if node == nil {
		row.NextReason = "MES 未返回可唯一定位的下一工序"
		return
	}
	nextID = stringValue(node, "processId")
	if id, err := strconv.ParseInt(nextID, 10, 64); err != nil || id <= 0 {
		row.NextReason = "MES 未返回可唯一定位的下一工序"
		return
	}
	row.NextProcess = firstNonEmptyText(row.NextProcess, stringValue(node, "processName"), nextID)
	operation, filter := nextOperation(node)
	row.NextOperation = operation
	if operation == "" {
		row.NextReason = "MES 路线未明确下一工序的作业类型"
		return
	}
	if operation != "IPQC" {
		s.checkWorkstationProcess(ctx, token, nextID, filter, serial, node, row)
		return
	}
	s.inspectNext(ctx, token, serial, nextID, row)
}
func (s *server) inspectNext(ctx context.Context, token string, serial map[string]any, nextID string, row *barcodeStatus) {
	params := url.Values{"code": {stringValue(serial, "serialNo")}, "processId": {nextID}, "allowTaskSelection": {"true"}, "inspectionStage": {"IPQC"}}
	raw, err := s.get(ctx, token, "/mes/serial-no/getMesSerialNoByCode?"+params.Encode())
	if err != nil {
		row.NextAvailability, row.NextReason = "未验证", safeError(err, token)
		if smomclient.AsBusinessError(err) != nil {
			row.NextAvailability = "不可进行"
		}
		return
	}
	probe, err := asObject(raw)
	nextSerial, _ := probe["mesSerialNoRespVO"].(map[string]any)
	if err != nil || stringValue(nextSerial, "serialNo") != stringValue(serial, "serialNo") {
		row.NextAvailability, row.NextReason = "未验证", "MES 未返回有效的下一工序扫码结果"
		return
	}
	switch strings.ToUpper(stringValue(nextSerial, "currentStatus")) {
	case "NG", "BF", "REVOKE":
		row.NextAvailability, row.NextReason = "不可进行", "MES 条码状态："+stringValue(nextSerial, "currentStatus")
	case "JY":
		task, _ := probe["processTaskRespVO"].(map[string]any)
		if id, _ := strconv.ParseInt(stringValue(task, "id"), 10, 64); id <= 0 {
			row.NextAvailability, row.NextReason = "未验证", "MES 未返回可用的下一工序检验任务"
			return
		}
		row.NextAvailability = "扫码校验通过"
	default:
		row.NextAvailability = "扫码校验通过"
	}
}

func resolveNextNode(route []map[string]any, currentNode, nextID, nextName string) map[string]any {
	var linked []string
	for _, node := range route {
		if currentNode != "" && stringValue(node, "id") == currentNode {
			linked = strings.FieldsFunc(stringValue(node, "nextProcessIds"), func(r rune) bool { return r == ',' || r == ' ' })
			break
		}
	}
	var candidate map[string]any
	for _, node := range route {
		if len(linked) > 0 && !slices.Contains(linked, stringValue(node, "id")) {
			continue
		}
		if nextID != "" && nextID != "0" {
			if stringValue(node, "processId") != nextID {
				continue
			}
		} else if nextName != "" {
			if stringValue(node, "processName") != nextName {
				continue
			}
		} else if len(linked) == 0 {
			continue
		}
		if candidate != nil {
			return nil
		}
		candidate = node
	}
	return candidate
}

func nextOperation(node map[string]any) (string, url.Values) {
	switch strings.ToUpper(stringValue(node, "executionMode")) {
	case "RECEIVE_ONLY":
		return "仅接收", url.Values{"transferType": {"TRANSFER_IN"}}
	case "TRANSFER_ONLY":
		return "仅移转", url.Values{"transferType": {"TRANSFER_OUT"}}
	}
	report := url.Values{"processType": {"DISPATCH"}}
	switch strings.ToUpper(stringValue(node, "processType")) {
	case "INSPECTION":
		return "IPQC", nil
	case "DISPATCH":
		return "完工报工", report
	}
	if node["isInspection"] == true || stringValue(node, "isInspection") == "1" {
		return "IPQC", nil
	}
	if node["enableReport"] == true || stringValue(node, "enableReport") == "1" {
		return "完工报工", report
	}
	return "", nil
}

func (s *server) checkWorkstationProcess(ctx context.Context, token, nextID string, filter url.Values, serial, node map[string]any, row *barcodeStatus) {
	if serial["isLocked"] == true || stringValue(serial, "isLocked") == "1" {
		row.NextReason = firstNonEmptyText(stringValue(serial, "lockReason"), "条码已锁定")
		return
	}
	status := strings.ToUpper(strings.TrimSpace(stringValue(serial, "currentStatus")))
	switch status {
	case "WG", "OK", "TC":
	case "KG", "JY":
		// 开工和检验状态都可能出现在可报工的条码上，继续核对路线和任务。
		if row.NextOperation != "完工报工" {
			row.NextReason = "条码当前状态不允许进入下一工序：" + status
			return
		}
	case "NG", "BF", "REVOKE":
		row.NextReason = "条码当前状态不允许进入下一工序：" + status
		return
	case "":
		row.NextReason = "SMOM 未返回条码当前状态"
		return
	default:
		row.NextReason = "无法核实条码状态：" + status
		return
	}
	// resolveNextNode 已按实时工序、追溯资料和路线后继节点唯一定位报工站。
	if row.NextOperation != "完工报工" && stringValue(serial, "nextProcessId") != nextID && (stringValue(node, "processName") == "" || stringValue(serial, "nextProcessName") != stringValue(node, "processName")) {
		row.NextReason = "条码实时资料未确认该下一工序"
		return
	}
	raw, err := s.get(ctx, token, "/mes/process-task/getReportableProcessList?"+filter.Encode())
	if err != nil {
		row.NextReason = safeError(err, token)
		return
	}
	var processes []map[string]any
	if decodeRaw(raw, &processes) != nil || processes == nil {
		row.NextReason = "MES 可用工序数据无法解析"
		return
	}
	for _, process := range processes {
		if stringValue(process, "id") == nextID {
			if row.NextOperation == "完工报工" {
				row.NextReason = s.reportTaskReason(ctx, token, row.WorkOrder, nextID, stringValue(node, "processSeq"))
				if row.NextReason != "" {
					return
				}
			}
			row.NextAvailability = "只读预检通过"
			row.NextReason = ""
			return
		}
	}
	row.NextAvailability = "不可进行"
	row.NextReason = "该工序未列在当前账号对此作业的可用工序中"
}

func (s *server) reportTaskReason(ctx context.Context, token, workOrder, processID, seq string) string {
	return s.taskReason(ctx, token, workOrder, processID, seq, "")
}
func (s *server) taskReason(ctx context.Context, token, workOrder, processID, seq, name string) string {
	if workOrder == "" {
		return "条码缺少工单号，无法核对报工任务"
	}
	const size = 50
	for page := 1; page <= 20; page++ {
		params := url.Values{"pageNo": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(size)}, "woNo": {workOrder}}
		raw, err := s.get(ctx, token, "/mes/process-task/page?"+params.Encode())
		if err != nil {
			return safeError(err, token)
		}
		var result struct {
			List []struct {
				WoNo                            string
				ProcessName                     string
				ProcessID                       json.Number
				ProcessSeq                      json.Number
				TaskStatus                      json.Number
				RemainingQty                    *float64
				PlanQty, CompletedQty, ScrapQty float64
			}
			Total int
		}
		if decodeRaw(raw, &result) != nil || result.List == nil {
			return "SMOM 工单任务数据无法解析"
		}
		for _, task := range result.List {
			if task.WoNo != workOrder || (processID != "" && task.ProcessID.String() != processID) || (processID == "" && (name == "" || fast25.Name(task.ProcessName) != fast25.Name(name))) {
				continue
			}
			if seq != "" && task.ProcessSeq != "" && task.ProcessSeq.String() != seq {
				continue
			}
			if task.TaskStatus != "1" && task.TaskStatus != "3" {
				continue
			}
			remaining := task.PlanQty - task.CompletedQty - task.ScrapQty
			if task.RemainingQty != nil {
				remaining = *task.RemainingQty
			}
			if remaining > 0 {
				return ""
			}
		}
		if len(result.List) == 0 || page*size >= result.Total {
			return "该条码工单在下一工序未找到有剩余数量的待生产或进行中任务"
		}
	}
	return "工单任务查询未完成"
}

func firstNonEmptyText(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
