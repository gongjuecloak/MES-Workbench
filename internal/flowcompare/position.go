package flowcompare

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"smom-helper-workbench/internal/smomauth"
)

// SerialPosition summarizes the read-only trace data used by the batch barcode view.
type SerialPosition struct {
	Process                           string
	NextProcess                       string
	WorkOrder                         string
	MaterialCode                      string
	ProductStatus                     string
	LastOperation                     int64
	NextProcessID                     int64
	CurrentReceived                   bool
	RouteCode, RequiredMold, PlanDate string
	CurrentReported                   bool
}

var routeCodePattern = regexp.MustCompile(`PROC-[0-9]+`)

func ReadSerialPosition(ctx context.Context, client *http.Client, config smomauth.Config, serialNo, processName, workOrder string) (SerialPosition, error) {
	s := &server{client: client}
	var result SerialPosition
	var detail smomDetail
	detailErr := s.mes(ctx, config, "/trc/serial-trace/detail?"+url.Values{"serialNo": {serialNo}}.Encode(), &detail)
	if detailErr == nil && detail.SerialNo != "" && detail.SerialNo != serialNo {
		return result, errors.New("流程卡条码不一致")
	}
	if detailErr == nil {
		result.RouteCode = routeCodePattern.FindString(first(detail.BusinessPosition.RouteCode, detail.BusinessPosition.RouteName))
		result.RequiredMold = detail.BusinessPosition.RequiredMold
		if p := detail.BusinessPosition.WorkOrder.PlanStartTime; p != nil {
			switch v := p.(type) {
			case string:
				result.PlanDate = v
			case float64:
				result.PlanDate = fmt.Sprintf("%.0f", v)
			}
		}
		result.Process = first(detail.BusinessPosition.ProcessName, detail.Product.CurrentProcessName)
		result.NextProcess = detail.Product.NextProcessName
		result.NextProcessID = detail.Product.NextProcessID
		result.WorkOrder = detail.BusinessPosition.WorkOrder.WoNo
		result.MaterialCode = first(detail.BusinessPosition.MaterialCode, detail.Product.ProductCode)
		result.ProductStatus = detail.Product.ProductStatusName
		result.LastOperation = detail.BusinessPosition.LastChangeTime
		for _, record := range detail.ProductionHistory {
			result.LastOperation = max(result.LastOperation, record.ReportTime)
			if record.ReportTime > 0 && record.ProcessName != "" && traceProcessName(record.ProcessName) == traceProcessName(first(processName, result.Process)) && record.WoNo != "" && record.WoNo == first(workOrder, result.WorkOrder) && record.ReportTime >= detail.BusinessPosition.LastChangeTime && (record.StatusName == "已完成" || record.StatusName == "完工") {
				result.CurrentReported = true
			}
		}
	}
	processName = traceProcessName(first(processName, result.Process))
	workOrder = first(workOrder, result.WorkOrder)
	var latestTransfer int64
	flows, _, flowErr := s.queryFlows(ctx, config, serialNo)
	for _, row := range flows {
		result.LastOperation = max(result.LastOperation, row.OperationTime, row.TransferInTime, row.TransferOutTime)
		if processName == "" || traceProcessName(row.Process) != processName ||
			(workOrder != "" && row.WorkOrder != "" && strings.TrimSpace(row.WorkOrder) != workOrder) {
			continue
		}
		if row.TransferInTime == 0 && row.TransferOutTime == 0 {
			continue
		}
		at := max(row.OperationTime, row.TransferInTime, row.TransferOutTime)
		received := row.TransferInTime > 0
		if at > latestTransfer || at == latestTransfer && received {
			latestTransfer = at
			result.CurrentReceived = received
		}
	}
	return result, errors.Join(detailErr, flowErr)
}

func traceProcessName(name string) string {
	name, _, _ = strings.Cut(name, "(")
	name, _, _ = strings.Cut(name, "（")
	return strings.TrimSpace(strings.NewReplacer("補", "补", "轉", "转").Replace(name))
}
