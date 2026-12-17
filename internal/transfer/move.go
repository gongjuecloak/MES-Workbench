package transfer

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"smom-helper-workbench/internal/smomauth"
)

// MoveParams 是无人值守移转/接收的入参。
type MoveParams struct {
	Barcode      string
	ProcessID    int64
	ProcessName  string
	TransferType string
	EmpID        *int64
	EmpName      string
	TeamID       *int64
	TeamName     string
}

// MoveResult 汇总一次移转/接收的结果。
type MoveResult struct {
	DocNo string
	Lines int
}

// Move 走完一次完整移转：扫码 → 带出待提交明细 → 提交。
// 与页面路径共用同一批接口，差别只在任务匹配：唯一候选自动选中，多候选直接报错。
func Move(ctx context.Context, client *http.Client, appLog *log.Logger, config smomauth.Config, p MoveParams) (MoveResult, error) {
	s := &server{client: client, log: appLog}
	if p.ProcessID <= 0 || !validTransferType(p.TransferType) {
		return MoveResult{}, errors.New("移转工序或类型无效")
	}
	if (p.EmpID == nil) == (p.TeamID == nil) {
		return MoveResult{}, errors.New("请指定唯一的责任人或班组")
	}
	input := executeRequest{
		TransferType: p.TransferType, ProcessID: p.ProcessID, ProcessName: p.ProcessName,
		ScanCode: strings.TrimSpace(p.Barcode), EmpID: p.EmpID, EmpName: p.EmpName, TeamID: p.TeamID, TeamName: p.TeamName,
	}
	result, err := s.scan(ctx, config, input)
	if err != nil && strings.Contains(err.Error(), "尚未提交") {
		// 上一次无人值守任务被打断，扫码行留在 MES 里但没有提交，此时再扫会被拒。
		// 先撤销该条码的残留行，再重扫一次，避免这条永远卡死。
		if dropErr := s.dropPendingLines(ctx, config, p.Barcode, p.TransferType, p.ProcessID); dropErr != nil {
			return MoveResult{}, errors.New("撤销残留扫码行失败：" + dropErr.Error())
		}
		result, err = s.scan(ctx, config, input)
	}
	if err != nil {
		return MoveResult{}, err
	}
	if len(result.ReceiveTaskCandidates) > 1 {
		return MoveResult{}, errors.New("该条码匹配到多个接收任务，无人值守无法自动选择")
	}
	if len(result.ReceiveTaskCandidates) == 1 {
		taskID := result.ReceiveTaskCandidates[0].ID
		input.SelectedTaskID = &taskID
		if result, err = s.scan(ctx, config, input); err != nil {
			return MoveResult{}, err
		}
		if len(result.ReceiveTaskCandidates) > 1 {
			return MoveResult{}, errors.New("该条码匹配到多个接收任务，无人值守无法自动选择")
		}
	}
	if result.SN == nil {
		return MoveResult{}, errors.New("SMOM 没有返回产品扫码明细")
	}
	lines, _, err := s.details(ctx, config, input)
	if err != nil {
		return MoveResult{}, err
	}
	// 只提交当前条码那一行。同一工序下常残留别的条码的历史扫码行（被打断的任务留下的），
	// 整批提交会被 SMOM 判为「应在别的工序操作」直接失败，导致本可推进的条码一起卡住。
	lines = onlyLines(lines, p.Barcode)
	if len(lines) == 0 {
		return MoveResult{}, errors.New("没有读取到该条码的待提交移转明细")
	}
	submit := map[string]any{"transferType": input.TransferType, "processId": input.ProcessID, "processName": input.ProcessName, "lines": lines}
	if input.EmpID != nil {
		submit["empId"], submit["empName"] = *input.EmpID, input.EmpName
	} else {
		submit["teamId"], submit["teamName"] = *input.TeamID, input.TeamName
	}
	if _, err := s.mes(ctx, config, http.MethodPost, "/mes/process-transfer-order/submit", submit); err != nil {
		return MoveResult{}, err
	}
	out := MoveResult{Lines: len(lines)}
	if result.Doc != nil {
		out.DocNo = strings.TrimSpace(result.Doc.DocNo)
	}
	s.log.Printf("INFO transfer_auto_completed type=%s processId=%d barcode=%s docNo=%q lines=%d", p.TransferType, p.ProcessID, p.Barcode, out.DocNo, out.Lines)
	return out, nil
}

// onlyLines 过滤出属于指定条码的移转明细行，避免把同工序下其它条码的残留行一起提交。
func onlyLines(lines []map[string]any, barcode string) []map[string]any {
	out := make([]map[string]any, 0, 1)
	for _, line := range lines {
		if sn, ok := line["serialNo"].(string); ok && sn == barcode {
			out = append(out, line)
		}
	}
	if len(out) > 0 {
		return out
	}
	// 条码字段缺失时退回整批，保持原有行为。
	for _, line := range lines {
		if _, ok := line["serialNo"]; !ok {
			out = append(out, line)
		}
	}
	return out
}

// dropPendingLines 撤销指定条码在该工序下未提交的扫码明细。
func (s *server) dropPendingLines(ctx context.Context, config smomauth.Config, barcode, transferType string, processID int64) error {
	_, rows, err := s.details(ctx, config, executeRequest{TransferType: transferType, ProcessID: processID})
	if err != nil {
		return err
	}
	removed := 0
	for _, row := range rows {
		if strings.TrimSpace(row.SerialNo) != barcode {
			continue
		}
		lineID := row.ID
		if lineID <= 0 {
			lineID = row.LineID
		}
		if lineID <= 0 {
			continue
		}
		if _, err := s.mes(ctx, config, http.MethodDelete, "/mes/process-transfer/delete?id="+strconv.FormatInt(lineID, 10), nil); err != nil {
			return err
		}
		removed++
	}
	if removed == 0 {
		return errors.New("没有找到需要撤销的扫码明细")
	}
	return nil
}
