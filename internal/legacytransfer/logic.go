package legacytransfer

import (
	"errors"
	"fmt"
	"strings"
)

var processOrder = []string{"F001", "F002", "F003", "F004", "F005", "F006", "F007"}

var processNames = map[string]string{
	"F001": "裁切",
	"F002": "预型",
	"F003": "成型",
	"F004": "胶合",
	"F005": "补土",
	"F006": "涂装",
	"F007": "成品",
}

type operation struct {
	Step         int    `json:"step"`
	Name         string `json:"name"`
	OutProcessID string `json:"outProcessId"`
	InProcessID  string `json:"inProcessId"`
	TypeClass    string `json:"typeClass"`
}

func fullSequence() []operation {
	seq := make([]operation, 0, 13)
	for i, station := range processOrder {
		if i == 0 {
			seq = append(seq, operation{Name: processNames[station] + "接收（同站）", OutProcessID: station, InProcessID: station, TypeClass: "R"})
		} else {
			previous := processOrder[i-1]
			seq = append(seq, operation{Name: processNames[station] + "接收", OutProcessID: previous, InProcessID: station, TypeClass: "R"})
		}
		if i < len(processOrder)-1 {
			next := processOrder[i+1]
			seq = append(seq, operation{Name: processNames[station] + "拨交至" + processNames[next], OutProcessID: station, InProcessID: next, TypeClass: "T"})
		}
	}
	return seq
}

func buildChain(start, end, startDir, endDir string) ([]operation, error) {
	start, end = strings.TrimSpace(start), strings.TrimSpace(end)
	startDir, endDir = strings.ToUpper(strings.TrimSpace(startDir)), strings.ToUpper(strings.TrimSpace(endDir))
	if stationIndex(start) < 0 || stationIndex(end) < 0 {
		return nil, errors.New("起始或结束工序无效")
	}
	if stationIndex(end) < stationIndex(start) {
		return nil, errors.New("结束工序不能早于起始工序")
	}
	if !validDirection(startDir) || !validDirection(endDir) {
		return nil, errors.New("方向只能是拨交 T 或接收 R")
	}
	seq := fullSequence()
	find := func(station, direction string) int {
		for i, op := range seq {
			if direction == "R" && op.TypeClass == "R" && op.InProcessID == station || direction == "T" && op.TypeClass == "T" && op.OutProcessID == station {
				return i
			}
		}
		return -1
	}
	first, last := find(start, startDir), find(end, endDir)
	if first < 0 || last < 0 {
		if (start == "F007" && startDir == "T") || (end == "F007" && endDir == "T") {
			return nil, errors.New("成品工序 F007 没有拨交动作，请改为接收 R")
		}
		return nil, errors.New("找不到对应的拨交或接收动作")
	}
	if last < first {
		return nil, errors.New("结束动作必须位于起始动作之后；同一工序只能先接收再拨交")
	}
	result := append([]operation(nil), seq[first:last+1]...)
	for i := range result {
		result[i].Step = i + 1
	}
	return result, nil
}

func buildSingleOp(out, in, kind string) (operation, error) {
	out, in, kind = strings.TrimSpace(out), strings.TrimSpace(in), strings.ToUpper(strings.TrimSpace(kind))
	if stationIndex(out) < 0 || stationIndex(in) < 0 || !validDirection(kind) {
		return operation{}, errors.New("单步工序或类型无效")
	}
	for _, op := range fullSequence() {
		if op.OutProcessID == out && op.InProcessID == in && op.TypeClass == kind {
			op.Step = 1
			return op, nil
		}
	}
	return operation{}, fmt.Errorf("旧系统未定义 %s→%s %s 这项操作", out, in, kind)
}

func stationIndex(value string) int {
	for i, station := range processOrder {
		if station == value {
			return i
		}
	}
	return -1
}

func validDirection(value string) bool { return value == "T" || value == "R" }
