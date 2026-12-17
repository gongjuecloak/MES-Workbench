package reporting

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"

	"smom-helper-workbench/internal/smomauth"
)

// QuickParams 是无人值守报工的入参：只按条码 + 工序 + 工位完成一次完工报工。
type QuickParams struct {
	Barcode         string
	ProcessID       int64
	WorkstationCode string
}

// QuickResult 汇总一次报工的结果。
type QuickResult struct {
	TaskNo string
	WoNo   string
	Status string
}

// QuickReport 直接执行一次 /mes/serial-no/resolve-operation-scan。
// 匹配到唯一任务时自动选中（原因在于无人值守没人点选），匹配到多个任务则报错交给上层记错。
func QuickReport(ctx context.Context, client *http.Client, appLog *log.Logger, config smomauth.Config, p QuickParams) (QuickResult, error) {
	s := &server{client: client, log: appLog}
	if p.ProcessID <= 0 {
		return QuickResult{}, errors.New("报工工序无效")
	}
	requestID, err := newRequestID()
	if err != nil {
		return QuickResult{}, err
	}
	barcode := strings.TrimSpace(p.Barcode)
	input := scanInput{RequestID: requestID, ScanCode: barcode, ProcessID: p.ProcessID, WorkstationCode: p.WorkstationCode}
	result, err := s.scan(ctx, config, input)
	if err != nil {
		return QuickResult{}, err
	}
	if result.Status == "NEEDS_SELECTION" {
		options := optionsFor(result, barcode)
		if len(options) != 1 {
			return QuickResult{}, errors.New("该条码匹配到多个可报工任务，无人值守无法自动选择")
		}
		input.SelectedTaskNo = options[0].TaskNo
		if input.RequestID, err = newRequestID(); err != nil {
			return QuickResult{}, err
		}
		if result, err = s.scan(ctx, config, input); err != nil {
			return QuickResult{}, err
		}
	}
	switch result.Status {
	case "COMPLETED":
		if responseFor(result, barcode).Status != "success" {
			return QuickResult{}, errors.New(firstNonEmpty(result.Message, "报工未返回成功明细"))
		}
	case "NEEDS_SELECTION":
		return QuickResult{}, errors.New("该条码匹配到多个可报工任务，无人值守无法自动选择")
	case "INPUT_REQUIRED":
		return QuickResult{}, errors.New("该条码需要补录采集项，无法自动报工")
	case "RESPONSIBILITY_UPDATED":
		return QuickResult{}, errors.New("该编码被识别为责任人或班组，不是产品条码")
	default:
		if len(result.FailedSerials) > 0 && result.FailedSerials[0].ErrorMessage != "" {
			return QuickResult{}, errors.New(result.FailedSerials[0].ErrorMessage)
		}
		return QuickResult{}, errors.New(firstNonEmpty(result.Message, "完工报工未完成"))
	}
	out := QuickResult{Status: result.Status}
	for _, item := range result.SuccessfulSerials {
		if item.SerialNo == barcode && item.ReportID > 0 {
			out.TaskNo, out.WoNo = item.TaskNo, item.WoNo
		}
	}
	return out, nil
}
