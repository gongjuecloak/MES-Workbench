package routeflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"smom-helper-workbench/internal/ipqc"
	"smom-helper-workbench/internal/reporting"
	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/transfer"
)

// maxSteps 是单条条码的推进上限。工艺路线最多十几道工序，
// 超过这个数说明状态在打转，直接停手比继续写库安全。
const maxSteps = 24

type action string

const (
	actionInspect  action = "检验"
	actionReport   action = "报工"
	actionReceive  action = "接收"
	actionTransfer action = "移转"
	actionIdle     action = ""
)

type person struct {
	EmpID     int64  `json:"empId"`
	EmpName   string `json:"empName"`
	TeamID    int64  `json:"teamId"`
	TeamName  string `json:"teamName"`
	PieceID   int64  `json:"pieceId"`
	PieceName string `json:"pieceName"`
}

type task struct {
	barcode string
	target  int64
	person  person
	dryRun  bool
}

type stepLog struct {
	Process string `json:"process"`
	Action  string `json:"action"`
	Detail  string `json:"detail,omitempty"`
	OK      bool   `json:"ok"`
}

type taskResult struct {
	Barcode    string    `json:"barcode"`
	Bucket     string    `json:"bucket"` // ok / ng / failed
	EndProcess string    `json:"endProcess,omitempty"`
	Steps      int       `json:"steps"`
	Message    string    `json:"message,omitempty"`
	Logs       []stepLog `json:"logs,omitempty"`
	DryRun     bool      `json:"dryRun,omitempty"`
}

type engine struct {
	api             *api
	stations        map[int64]string
	fallbackStation string

	// byProcess/byCode 是全租户所有路线节点建成的索引。
	// 历史数据里 serial 上的 routeId 会错挂（例如预型工单的条码实际已走到成型工序），
	// 只按登记路线找不到节点时用这张表兜底，靠 MES 的「现在应在【X】进行【Y】」导航继续走。
	byProcess map[int64]*node
	byCodeIDx map[string]*node

	// waitedPrereq 记录哪些条码已经为「前置工序自动移转未完成」等待过一次，
	// 避免同一个条码反复睡等把并发拖死。
	waitedPrereq sync.Map
}

// ensureIndex 懒加载一次全局工序索引。路线数量有限，单次任务只付一次成本。
func (e *engine) ensureIndex(ctx context.Context, config smomauth.Config) {
	if e.byProcess != nil {
		return
	}
	e.byProcess = make(map[int64]*node)
	e.byCodeIDx = make(map[string]*node)
	ids, err := loadRouteIDs(ctx, e.api, config)
	if err != nil {
		e.api.log.Printf("WARN routeflow_index_routes_failed error=%q", err)
		return
	}
	for _, id := range ids {
		rt, loadErr := loadRoute(ctx, e.api, config, id)
		if loadErr != nil {
			continue
		}
		for i := range rt.Nodes {
			n := &rt.Nodes[i]
			if n.ProcessID <= 0 {
				continue
			}
			if old, ok := e.byProcess[n.ProcessID]; ok && old.WorkstationID > 0 {
				continue
			}
			e.byProcess[n.ProcessID] = n
			if code := strings.ToUpper(strings.TrimSpace(n.ProcessCode)); code != "" {
				e.byCodeIDx[code] = n
			}
		}
	}
	e.api.log.Printf("INFO routeflow_index_loaded routes=%d processes=%d", len(ids), len(e.byProcess))
}

// resolveNode 先在条码登记路线上找，找不到再用全局索引。
func (e *engine) resolveNode(rt route, processID int64) *node {
	if n := rt.byProcess(processID); n != nil {
		return n
	}
	return e.byProcess[processID]
}

func (e *engine) resolveCode(rt route, code string) *node {
	if n := rt.byCode(code); n != nil {
		return n
	}
	return e.byCodeIDx[strings.ToUpper(strings.TrimSpace(code))]
}

func (e *engine) stationCode(workstationID int64) string {
	if code, ok := e.stations[workstationID]; ok && code != "" {
		return code
	}
	return e.fallbackStation
}

var (
	hintPattern = regexp.MustCompile(`现在应在【([^】]*)】进行【([^】]+)】`)
	codePattern = regexp.MustCompile(`（([^（）]+)）\s*$`)
	// prereqPattern 命中「序列号X在前置工序【成型水检（PROC-202）】尚未完成移转」。
	// 这类拒绝说明条码在上一站检完却没做移转出，补一次移转即可继续。
	prereqPattern = regexp.MustCompile(`在前置工序【([^】]*)】尚未完成移转`)
	// receivedPattern 命中「已在工序【入模成型（PROC-199）】完成接收且尚未完成」。
	// 条码其实已经到了这一站，只是还没报工/检验，动作要落在这一站而不是上游站。
	receivedPattern = regexp.MustCompile(`已在工序【([^】]*)】完成接收`)
)

type hint struct {
	code string
	verb string
}

func parseHint(message string) (hint, bool) {
	m := hintPattern.FindStringSubmatch(message)
	if len(m) != 3 {
		// 「已在工序【X】完成接收且尚未完成」：条码落在 X 站但还没做完，
		// 直接按报工处理，别让它卡在上游站。
		if r := receivedPattern.FindStringSubmatch(message); len(r) == 2 {
			code := ""
			if c := codePattern.FindStringSubmatch(strings.TrimSpace(r[1])); len(c) == 2 {
				code = strings.TrimSpace(c[1])
			}
			if code != "" {
				return hint{code: code, verb: "报工"}, true
			}
		}
		return hint{}, false
	}
	h := hint{verb: m[2]}
	if c := codePattern.FindStringSubmatch(strings.TrimSpace(m[1])); len(c) == 2 {
		h.code = strings.TrimSpace(c[1])
	}
	return h, h.code != ""
}

func actionFromVerb(verb string) action {
	switch {
	case strings.Contains(verb, "检验"):
		return actionInspect
	case strings.Contains(verb, "报工"):
		return actionReport
	case strings.Contains(verb, "接收"):
		return actionReceive
	case strings.Contains(verb, "移转"):
		return actionTransfer
	}
	return actionIdle
}

// probeSerial 用「条码 + 工序」查 SMOM 的实时状态。查错工序时 SMOM 会直接告诉我们
// 「现在应在【X】进行【Y】」，这是全流程最可靠的导航信号（数据库里的工序字段会滞后）。
func probeSerial(ctx context.Context, a *api, config smomauth.Config, barcode string, processID int64) (string, bool, error) {
	path := fmt.Sprintf("/mes/serial-no/getMesSerialNoByCode?code=%s&processId=%d&inspectionStage=IPQC&allowTaskSelection=true",
		urlEncode(barcode), processID)
	raw, err := a.do(ctx, config, http.MethodGet, path, nil)
	if err != nil {
		return "", false, err
	}
	var result struct {
		Serial struct {
			CurrentStatus string `json:"currentStatus"`
		} `json:"mesSerialNoRespVO"`
		Task struct {
			ID int64 `json:"id"`
		} `json:"processTaskRespVO"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return "", false, errors.New("SMOM 条码状态无法解析")
	}
	return strings.ToUpper(strings.TrimSpace(result.Serial.CurrentStatus)), result.Task.ID > 0, nil
}

func actionFor(n *node, status string) (action, error) {
	switch status {
	case "JY":
		return actionInspect, nil
	case "CREATED", "OK", "":
		switch n.ExecutionMode {
		case "RECEIVE_ONLY":
			return actionReceive, nil
		case "TRANSFER_ONLY":
			return actionTransfer, nil
		}
		if n.EnableReport == 1 {
			return actionReport, nil
		}
		return actionTransfer, nil
	case "KG":
		return actionReport, nil
	case "WG":
		if n.TransferMode == "MANUAL" {
			return actionTransfer, nil
		}
		// 自动移转已经产生，这里不该再写一次移转单，交给下一站判断。
		return actionIdle, nil
	case "NG":
		return actionIdle, errors.New("条码检验结果为 NG，需人工处理")
	case "BF", "REVOKE":
		return actionIdle, fmt.Errorf("条码处于 %s 状态，需人工处理", status)
	}
	return actionIdle, fmt.Errorf("条码状态 %s 不支持自动推进", status)
}

// locate 定位条码当前所在节点、该节点状态与要做的动作。
func (e *engine) locate(ctx context.Context, config smomauth.Config, barcode string, probeID int64, rt route) (*node, action, string, error) {
	status, hasTask, err := probeSerial(ctx, e.api, config, barcode, probeID)
	if err == nil {
		n := e.resolveNode(rt, probeID)
		if n == nil {
			return nil, actionIdle, status, errors.New("条码当前工序不在任何工艺路线上")
		}
		if status == "JY" && !hasTask {
			return n, actionIdle, status, errors.New("该工序没有可用的 IPQC 检验任务")
		}
		act, actErr := actionFor(n, status)
		return n, act, status, actErr
	}
	h, ok := parseHint(err.Error())
	if !ok {
		// 条码常常已经流转到后面的站，旧站只回「不能在当前工序操作」，没有导航信息。
		// 沿路线往后试几站，找 MES 真正认的那一站，避免把条码钉死在上游站。
		if cur := e.resolveNode(rt, probeID); cur != nil {
			if idx := rt.indexOf(cur); idx >= 0 {
				limit := idx + 6
				if limit > len(rt.Nodes) {
					limit = len(rt.Nodes)
				}
				for i := idx + 1; i < limit; i++ {
					cand := rt.Nodes[i]
					if cand.ProcessID == probeID {
						continue
					}
					st, _, e2 := probeSerial(ctx, e.api, config, barcode, cand.ProcessID)
					if e2 == nil {
						n := rt.Nodes[i]
						if act, aerr := actionFor(&n, st); aerr == nil {
							return &rt.Nodes[i], act, st, nil
						}
						continue
					}
					if h2, ok2 := parseHint(e2.Error()); ok2 {
						if n2 := e.resolveCode(rt, h2.code); n2 != nil {
							hs := ""
							if strings.Contains(h2.verb, "检验") {
								hs = "JY"
							}
							return n2, actionFromVerb(h2.verb), hs, nil
						}
					}
				}
			}
		}
		// 只做接收/移转的工序没有 IPQC 绑定，数据库里的 JY 是滞后值，
		// 这类节点只能按配置推断动作，不能当「待检」去检验。
		if strings.Contains(err.Error(), "检验工序产品绑定不存在") {
			if n := e.resolveNode(rt, probeID); n != nil {
				if act, actErr := actionFor(n, ""); actErr == nil {
					return n, act, "", nil
				}
			}
		}
		// 有些工序没有 IPQC 任务绑定，probe 会直接报「检验工序产品绑定不存在」，
		// 这种错误里没有导航信息，改用扫码接口取真实状态再按节点配置推断动作。
		if status, _, ok2 := loadSerialState(ctx, e.api, config, barcode); ok2 {
			if n := e.resolveNode(rt, probeID); n != nil {
				if act, actErr := actionFor(n, status); actErr == nil {
					return n, act, status, nil
				}
			}
		}
		return nil, actionIdle, "", err
	}
	n := e.resolveCode(rt, h.code)
	if n == nil {
		return nil, actionIdle, "", fmt.Errorf("工艺路线上找不到工序 %s", h.code)
	}
	// SMOM 提示"应进行检验"等价于条码处于待检状态，保留 JY 供推演/动作判定。
	hintStatus := ""
	if strings.Contains(h.verb, "检验") {
		hintStatus = "JY"
	}
	return n, actionFromVerb(h.verb), hintStatus, nil
}

// act 执行一步动作。MES 偶发「系统异常」多为瞬时故障，等两秒重试一次再放弃，
// 无人值守批量跑时能少丢一批。
func (e *engine) act(ctx context.Context, config smomauth.Config, t task, n node, act action) (string, bool, error) {
	detail, negative, err := e.actOnce(ctx, config, t, n, act)
	// MES 偶发「系统异常」和网关超时都是瞬时故障，等两秒重试一次再放弃，
	// 无人值守批量跑时能少丢一批。
	if err != nil && (strings.Contains(err.Error(), "系统异常") || transientError(err)) {
		select {
		case <-ctx.Done():
			return detail, negative, err
		case <-time.After(2 * time.Second):
		}
		return e.actOnce(ctx, config, t, n, act)
	}
	return detail, negative, err
}

// transientError 判断是不是网络层/网关的瞬时失败（MES 网关在高并发下会超时）。
func transientError(err error) bool {
	msg := err.Error()
	for _, key := range []string{"Post \"http", "Get \"http", "timeout", "Timeout", "EOF", "connection reset", "连接"} {
		if strings.Contains(msg, key) {
			return true
		}
	}
	return false
}

func (e *engine) actOnce(ctx context.Context, config smomauth.Config, t task, n node, act action) (string, bool, error) {
	// 入模成型只能走「扫模具+产品」的成型绑定报工，MES 不给它做普通检验过站。
	if act == actionInspect && isMoldingNode(n) {
		act = actionReport
	}
	// 刚性测试（PROC-301）的检验方案已在 MES 审批启用，恢复正常检验，
	// 不再做「不过检直接移转」的特例处理。
	switch act {
	case actionInspect:
		if n.WorkstationID <= 0 {
			return "", false, errors.New("该工序没有配置工位，无法执行检验过站")
		}
		if t.person.EmpID <= 0 || t.person.PieceID <= 0 {
			return "", false, errors.New("检验工序需要指定固定的检验员与工种")
		}
		result, err := ipqc.AutoInspect(ctx, e.api.http, e.api.log, config, ipqc.AutoParams{
			Barcode: t.barcode, ProcessID: n.ProcessID, ProcessName: n.ProcessName, WorkstationID: n.WorkstationID,
			EmpID: t.person.EmpID, EmpName: t.person.EmpName, PieceID: t.person.PieceID, PieceName: t.person.PieceName,
		})
		if err != nil && (ipqc.IsProcessMoved(err) || ipqc.IsNoPlan(err)) {
			// 預型自檢这类站点没有绑定检验任务、刚性测试的检验方案没审批，MES 只认报工。
			// 这里退回报工再试一次，不要因为一句通用报错就把整条停住。
			code := e.stationCode(n.WorkstationID)
			if code != "" {
				if rep, repErr := reporting.QuickReport(ctx, e.api.http, e.api.log, config, reporting.QuickParams{
					Barcode: t.barcode, ProcessID: n.ProcessID, WorkstationCode: code,
				}); repErr == nil {
					return "该工序无检验任务，改报工完成" + optionalSuffix(rep.TaskNo), false, nil
				}
			}
		}
		if err != nil {
			return "", false, err
		}
		detail := fmt.Sprintf("检验 %s，自动填空 %d/%d 项", result.Result, result.AutoItems, result.Total)
		return detail, result.Result == "NG", nil
	case actionReport:
		if t.person.EmpID <= 0 {
			return "", false, errors.New("报工需要指定固定的责任人")
		}
		// 入模成型必须先做成型绑定（扫模具+产品）才允许报工，
		// 普通完工扫码在这里一律被 MES 判「条码不能在当前工序操作」。
		if isMoldingNode(n) {
			detail, err := e.moldingReport(ctx, config, t.barcode, "", n.ProcessID, n.WorkstationID, t.person.EmpID)
			if err == nil {
				return detail, false, nil
			}
			// 普通完工报工在入模成型必被拒，直接抛出成型绑定的真实原因，
			// 免得被「条码不能在当前工序操作」这句通用报错盖住。
			return "", false, fmt.Errorf("成型绑定失败：%w", err)
		}
		code := e.stationCode(n.WorkstationID)
		if code == "" {
			return "", false, errors.New("找不到该工序对应的工作站编码，无法报工")
		}
		result, err := reporting.QuickReport(ctx, e.api.http, e.api.log, config, reporting.QuickParams{
			Barcode: t.barcode, ProcessID: n.ProcessID, WorkstationCode: code,
		})
		// MES 里已有上一站流转单但条码没落到本站时，报工会被判「不能在当前工序操作」
		// 或「前置工序尚未完成移转」。两种情况都先补一次接收把条码落到本站，再重报一次；
		// 接收被拒说明是 MES 侧数据不一致，报错交上层。
		if err != nil && (ipqc.IsProcessMoved(err) || strings.Contains(err.Error(), "尚未完成移转")) {
			empID := t.person.EmpID
			_, recvErr := transfer.Move(ctx, e.api.http, e.api.log, config, transfer.MoveParams{
				Barcode: t.barcode, ProcessID: n.ProcessID, ProcessName: n.ProcessName,
				TransferType: "TRANSFER_IN", EmpID: &empID, EmpName: t.person.EmpName,
			})
			if recvErr != nil {
				return "", false, fmt.Errorf("%v（补接收也被拒：%v）", err, recvErr)
			}
			result, err = reporting.QuickReport(ctx, e.api.http, e.api.log, config, reporting.QuickParams{
				Barcode: t.barcode, ProcessID: n.ProcessID, WorkstationCode: code,
			})
		}
		if err != nil {
			return "", false, err
		}
		return "报工完成" + optionalSuffix(result.TaskNo), false, nil
	case actionReceive, actionTransfer:
		kind := "TRANSFER_IN"
		if act == actionTransfer {
			kind = "TRANSFER_OUT"
		}
		params := transfer.MoveParams{Barcode: t.barcode, ProcessID: n.ProcessID, ProcessName: n.ProcessName, TransferType: kind}
		if t.person.EmpID > 0 {
			empID := t.person.EmpID
			params.EmpID, params.EmpName = &empID, t.person.EmpName
		} else if t.person.TeamID > 0 {
			teamID := t.person.TeamID
			params.TeamID, params.TeamName = &teamID, t.person.TeamName
		} else {
			return "", false, errors.New("移转/接收需要指定固定的责任人")
		}
		result, err := transfer.Move(ctx, e.api.http, e.api.log, config, params)
		if err != nil {
			// 条码已经在站内（重复接收 / 在待报工列表中）不是失败：
			// 现场口径就是「到了就行」，继续往下判目标即可。
			msg := err.Error()
			if strings.Contains(msg, "已在待报工列表") || strings.Contains(msg, "无需重复接收") ||
				strings.Contains(msg, "已通过任务") || strings.Contains(msg, "已在工序") && strings.Contains(msg, "完成接收") {
				return string(act) + "完成（已在站内）", false, nil
			}
			return "", false, err
		}
		return string(act) + "完成" + optionalSuffix(result.DocNo), false, nil
	}
	return "", false, errors.New("未知动作")
}

// redirect 从 MES 的拒绝消息里读出它希望先做的事，返回该工序节点。
// 只有指向别的工序才算「可以改道」，否则仍按原动作失败处理。
func (e *engine) redirect(rt route, current node, err error) (*node, bool) {
	h, ok := parseHint(err.Error())
	if !ok {
		return nil, false
	}
	next := e.resolveCode(rt, h.code)
	if next == nil || next.ProcessID == current.ProcessID {
		return nil, false
	}
	return next, true
}

func optionalSuffix(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	return "（" + value + "）"
}

// repairPrereq 处理「在前置工序【X】尚未完成移转」：在 X 站补一次移转出。
// 返回补做日志与是否成功；未命中该错误时返回零值。
func (e *engine) repairPrereq(ctx context.Context, config smomauth.Config, t task, rt route, actErr error) (stepLog, bool) {
	m := prereqPattern.FindStringSubmatch(actErr.Error())
	if len(m) != 2 {
		return stepLog{}, false
	}
	code := ""
	if c := codePattern.FindStringSubmatch(strings.TrimSpace(m[1])); len(c) == 2 {
		code = strings.TrimSpace(c[1])
	}
	if code == "" {
		// 这类拒绝消息里的工序名不带 PROC 编码，只能按名称比对。
		if n := e.resolveByName(rt, strings.TrimSpace(m[1])); n != nil {
			return e.waitedTransfer(ctx, config, t, n)
		}
		return stepLog{}, false
	}
	n := e.resolveCode(rt, code)
	if n == nil {
		if n = e.resolveByName(rt, strings.TrimSpace(m[1])); n == nil {
			return stepLog{}, false
		}
	}
	return e.waitedTransfer(ctx, config, t, n)
}

// autoTransferSibling 自动移转工序 → 可手工扫码的兄弟移转站。
// 现场实测：膠合品檢、刚性测试、成型水检等站配「自动移转」，但 MES 的自动移转从不下发，
// 干等只是白等，直接在兄弟站补一次移转出即可推进。
var autoTransferSibling = map[string]struct {
	ID   int64
	Code string
	Name string
}{
	"PROC-210": {256, "PROC-269", "膠合-移轉"},
	"PROC-301": {256, "PROC-269", "膠合-移轉"},
	"PROC-209": {256, "PROC-269", "膠合-移轉"},
	"PROC-202": {254, "PROC-267", "成型-移轉"},
	"PROC-266": {254, "PROC-267", "成型-移轉"},
	"PROC-262": {254, "PROC-267", "成型-移轉"},
	"PROC-196": {254, "PROC-267", "成型-移轉"},
}

// waitedTransfer 在站上补一次移转出。若该站配置成自动移转，手工补会被拒，
// 这时改到兄弟移转站补；仍不行才退回等 20 秒（每个条码只等一次）。
func (e *engine) waitedTransfer(ctx context.Context, config smomauth.Config, t task, n *node) (stepLog, bool) {
	// 已知配自动移转的站不先白跑一次（那次必然被拒，还白等一轮），直接走兄弟站。
	if sib, found := autoTransferSibling[strings.ToUpper(strings.TrimSpace(n.ProcessCode))]; found {
		sn := node{ProcessID: sib.ID, ProcessCode: sib.Code, ProcessName: sib.Name, WorkstationID: n.WorkstationID}
		if sl, sok := e.transferOut(ctx, config, t, &sn); sok {
			if strings.TrimSpace(sl.Detail) == "" {
				sl.Detail = "在" + sib.Name + "补移转完成"
			}
			return sl, true
		}
	}
	log, ok := e.transferOut(ctx, config, t, n)
	if ok || !strings.Contains(log.Detail, "自动移转") {
		return log, ok
	}
	if sib, found := autoTransferSibling[strings.ToUpper(strings.TrimSpace(n.ProcessCode))]; found {
		sn := node{ProcessID: sib.ID, ProcessCode: sib.Code, ProcessName: sib.Name, WorkstationID: n.WorkstationID}
		sl, sok := e.transferOut(ctx, config, t, &sn)
		if sok {
			if strings.TrimSpace(sl.Detail) == "" {
				sl.Detail = "在" + sib.Name + "补移转完成"
			}
			return sl, true
		}
	}
	if _, seen := e.waitedPrereq.Load(t.barcode); seen {
		return log, false
	}
	e.waitedPrereq.Store(t.barcode, true)
	select {
	case <-ctx.Done():
		return log, false
	case <-time.After(20 * time.Second):
	}
	return stepLog{Process: n.ProcessName, Action: "等待自动移转",
		Detail: "前置工序配置为自动移转，等待 20 秒让移转单落地后重试", OK: true}, true
}

// resolveByName 按工序显示名找节点。前置移转的报错里只有名称，没有编码。
func (e *engine) resolveByName(rt route, name string) *node {
	if name == "" {
		return nil
	}
	if n := rt.byName(name); n != nil {
		return n
	}
	key := normalizeProcessName(name)
	if key == "" {
		return nil
	}
	for _, n := range e.byProcess {
		if n != nil && normalizeProcessName(n.ProcessName) == key {
			return n
		}
	}
	return nil
}

// normalizeProcessName 去掉括号内的译文与空白，只留主名称，便于跨接口比对。
func normalizeProcessName(value string) string {
	var b strings.Builder
	depth := 0
	for _, r := range value {
		switch r {
		case '（', '(':
			depth++
		case '）', ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && !unicode.IsSpace(r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// transferOut 在指定节点补一次移转出。
func (e *engine) transferOut(ctx context.Context, config smomauth.Config, t task, n *node) (stepLog, bool) {
	return e.moveAt(ctx, config, t, n, "TRANSFER_OUT")
}

// transferIn 在指定节点补一次接收。
func (e *engine) transferIn(ctx context.Context, config smomauth.Config, t task, n *node) (stepLog, bool) {
	return e.moveAt(ctx, config, t, n, "TRANSFER_IN")
}

// moveAt 是补移转/补接收的公共实现，kind 决定方向。
func (e *engine) moveAt(ctx context.Context, config smomauth.Config, t task, n *node, kind string) (stepLog, bool) {
	label := "补移转"
	if kind == "TRANSFER_IN" {
		label = "补接收"
	}
	params := transfer.MoveParams{Barcode: t.barcode, ProcessID: n.ProcessID, ProcessName: n.ProcessName, TransferType: kind}
	if t.person.EmpID > 0 {
		id := t.person.EmpID
		params.EmpID, params.EmpName = &id, t.person.EmpName
	} else if t.person.TeamID > 0 {
		id := t.person.TeamID
		params.TeamID, params.TeamName = &id, t.person.TeamName
	} else {
		return stepLog{}, false
	}
	res, mvErr := transfer.Move(ctx, e.api.http, e.api.log, config, params)
	log := stepLog{Process: n.ProcessName, Action: label, Detail: label + "完成" + optionalSuffix(res.DocNo), OK: mvErr == nil}
	if mvErr != nil {
		log.Detail = label + "失败：" + mvErr.Error()
		return log, false
	}
	return log, true
}

// forceManualTransfer 从当前节点往后，逐个尝试路线上的手工移转节点（TRANSFER_ONLY）。
// MES 经常把「拨交实验室」这类可选分支当成下一站，照它走会撞上「前置工序未移转」；
// 实际从头走到尾的是后面的手工移转站，补上那一步就能接进目标工序。
func (e *engine) forceManualTransfer(ctx context.Context, config smomauth.Config, t task, rt route, from *node) (stepLog, bool) {
	fromIdx := rt.indexOf(from)
	if fromIdx < 0 {
		return stepLog{}, false
	}
	for i := fromIdx + 1; i < len(rt.Nodes); i++ {
		n := &rt.Nodes[i]
		if n.ExecutionMode != "TRANSFER_ONLY" {
			continue
		}
		if log, ok := e.transferOut(ctx, config, t, n); ok {
			return log, true
		}
		// 条码还没落到这一站时先接收，接收成功也算推进；下一次调用会接着补移转。
		if log, ok := e.transferIn(ctx, config, t, n); ok {
			return log, true
		}
	}
	return stepLog{}, false
}

// probeTarget 直接对目标工序做一次接收。
// 工艺路线上的「拨交实验室」这类可选分支常被 MES 提前当成下一站，照着走会撞上
// 「前置工序未移转」的死胡同；反过来问目标工序，得到的是真正的最短可达路径。
// 成功即代表已进站；被拒时返回的错误里通常带着「现在应在【X】进行【Y】」。
func (e *engine) probeTarget(ctx context.Context, config smomauth.Config, t task, rt route) (stepLog, error, bool) {
	n := e.resolveNode(rt, t.target)
	if n == nil {
		return stepLog{}, nil, false
	}
	params := transfer.MoveParams{Barcode: t.barcode, ProcessID: n.ProcessID, ProcessName: n.ProcessName, TransferType: "TRANSFER_IN"}
	if t.person.EmpID > 0 {
		id := t.person.EmpID
		params.EmpID, params.EmpName = &id, t.person.EmpName
	} else if t.person.TeamID > 0 {
		id := t.person.TeamID
		params.TeamID, params.TeamName = &id, t.person.TeamName
	} else {
		return stepLog{}, nil, false
	}
	res, mvErr := transfer.Move(ctx, e.api.http, e.api.log, config, params)
	if mvErr != nil {
		return stepLog{Process: n.ProcessName, Action: "探目标", Detail: mvErr.Error(), OK: false}, mvErr, true
	}
	return stepLog{Process: n.ProcessName, Action: "接收", Detail: "接收完成" + optionalSuffix(res.DocNo), OK: true}, nil, true
}

// beyondTarget 判断节点是否位于补磨接收之后。MES 常把条码直接推到下一段工艺，
// 这时候再按提示往下做只会多写无用的报工记录，应当直接判定为「已完成」。
func beyondTarget(n node) bool {
	code := strings.ToUpper(strings.TrimSpace(n.ProcessCode))
	switch code {
	case "PROC-215", "PROC-299", "PROC-300", "PROC-302":
		return true
	}
	name := normalizeProcessName(n.ProcessName)
	return strings.Contains(name, "補磨品檢") || strings.Contains(name, "補土品檢") ||
		strings.Contains(name, "品检接收") || strings.Contains(name, "RTP-補磨")
}

// alreadyArrived 判断 MES 的报错其实是「已经在站内」，不该当失败处理。
func alreadyArrived(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "已在待报工列表") ||
		strings.Contains(msg, "无需重复接收") ||
		strings.Contains(msg, "请勿重复扫描") ||
		strings.Contains(msg, "已通过任务")
}

// isMoldingNode 判断节点是不是入模成型。这一站报工前必须先做成型绑定。
func isMoldingNode(n node) bool {
	if strings.EqualFold(strings.TrimSpace(n.ProcessCode), "PROC-199") {
		return true
	}
	return strings.Contains(n.ProcessName, "入模成型")
}

// isAutoTransferNode 过了该站 MES 会自己生成移转单，现场不需要也不允许手工移转，
// 直接往下一站走即可（膠合品檢 / PROC-210）。
func isAutoTransferNode(n node) bool {
	if strings.EqualFold(strings.TrimSpace(n.ProcessCode), "PROC-210") {
		return true
	}
	return strings.Contains(n.ProcessName, "膠合品檢") || strings.Contains(n.ProcessName, "胶合品检")
}

// isHardnessNode 刚性测试（PROC-301）。MES 里该工序的检验方案未审批，
// 现场口径是「不过检，直接走移转」，所以到站只做移转出。
func isHardnessNode(n node) bool {
	if strings.EqualFold(strings.TrimSpace(n.ProcessCode), "PROC-301") {
		return true
	}
	return strings.Contains(n.ProcessName, "刚性测试") || strings.Contains(n.ProcessName, "刚性測試")
}

// skippableNode 胶合段只过「胶合接收 → 膠合品檢 → 膠合移轉」，
// 配重、总重、拨交实验室这类可选站一律跳过，现场口径不需要它们。
func skippableNode(n node) bool {
	switch strings.ToUpper(strings.TrimSpace(n.ProcessCode)) {
	// PROC-301 = 刚性测试已恢复正常检验，不再列入可跳过站。
	case "PROC-282", "PROC-283", "PROC-293", "PROC-277", "PROC-272", "PROC-273":
		return true
	}
	name := normalizeProcessName(n.ProcessName)
	for _, key := range []string{"配重", "總重", "总重", "撥交給實驗室", "拨交给实验室"} {
		if strings.Contains(name, key) {
			return true
		}
	}
	return false
}

// skipOptional 跳过当前可选站（配重/总重/拨交实验室）。
// 做法是先顺着路线找后面的必做站直接进站；进不去再找全路线的手工移转节点
// 补一次移转（例如膠合-移轉），让条码越过可选站继续往下。
func (e *engine) skipOptional(ctx context.Context, config smomauth.Config, t task, rt route, cur *node) (stepLog, bool) {
	idx := rt.indexOf(cur)
	if idx < 0 || t.person.EmpID <= 0 {
		return stepLog{}, false
	}
	move := func(n *node, kind string) (stepLog, bool) {
		params := transfer.MoveParams{Barcode: t.barcode, ProcessID: n.ProcessID, ProcessName: n.ProcessName, TransferType: kind}
		id := t.person.EmpID
		params.EmpID, params.EmpName = &id, t.person.EmpName
		res, err := transfer.Move(ctx, e.api.http, e.api.log, config, params)
		if err != nil {
			return stepLog{}, false
		}
		verb := "进站"
		if kind == "TRANSFER_OUT" {
			verb = "移转"
		}
		return stepLog{Process: cur.ProcessName, Action: "跳过可选站", Detail: "绕过 " + cur.ProcessName + "，" + verb + "至 " + n.ProcessName + optionalSuffix(res.DocNo), OK: true}, true
	}
	for i := idx + 1; i < len(rt.Nodes); i++ {
		n := &rt.Nodes[i]
		if n.ProcessID == cur.ProcessID || skippableNode(*n) {
			continue
		}
		if n.ExecutionMode == "TRANSFER_ONLY" {
			if log, ok := move(n, "TRANSFER_IN"); ok {
				return log, true
			}
			if log, ok := move(n, "TRANSFER_OUT"); ok {
				return log, true
			}
			continue
		}
		if log, ok := move(n, "TRANSFER_IN"); ok {
			return log, true
		}
	}
	for i := range rt.Nodes {
		n := &rt.Nodes[i]
		if n.ExecutionMode != "TRANSFER_ONLY" || n.ProcessID == cur.ProcessID {
			continue
		}
		if log, ok := move(n, "TRANSFER_OUT"); ok {
			return log, true
		}
		if log, ok := move(n, "TRANSFER_IN"); ok {
			return log, true
		}
	}
	return stepLog{}, false
}

func (e *engine) runOne(ctx context.Context, config smomauth.Config, t task) taskResult {
	result := taskResult{Barcode: t.barcode, Bucket: "failed", DryRun: t.dryRun}
	serial, err := loadSerial(ctx, e.api, config, t.barcode)
	if err != nil {
		result.Message = err.Error()
		return result
	}
	var rt route
	if serial.RouteID > 0 {
		rt, err = loadRoute(ctx, e.api, config, serial.RouteID)
		if err != nil {
			result.Message = err.Error()
			return result
		}
	}
	if len(rt.Nodes) == 0 && serial.CurrentProcessID <= 0 {
		result.Message = "条码没有关联工艺路线，也没有当前工序"
		return result
	}
	probeID := serial.CurrentProcessID
	if probeID <= 0 && len(rt.Nodes) > 0 {
		probeID = rt.Nodes[0].ProcessID
	}
	current, act, status, err := e.locate(ctx, config, t.barcode, probeID, rt)
	if err != nil {
		result.Message = err.Error()
		return result
	}
	result.EndProcess = current.ProcessName
	if t.dryRun {
		// 推演只读：沿链路把每站要做的动作列出来，能不能到目标当场给结论。
		logs, reached := preview(rt, current, status, t.target)
		result.Logs = logs
		if reached {
			result.Bucket, result.Message = "ok", "推演完成：沿当前路线可到达最终工序（未写入）"
		} else {
			result.Bucket, result.Message = "failed", "推演结果：沿当前路线走不到所选最终工序"
		}
		return result
	}
	targetNode := e.resolveNode(rt, t.target)
	lastSignature := ""
	// 同一节点报工成功后，MES 状态的流转可能仍停在「可报工」，
	// 记下来避免重复报工，改为往下走移转。
	reported := make(map[int64]bool)
	for step := 1; step <= maxSteps; step++ {
		if current.ProcessID != t.target && beyondTarget(*current) {
			result.Bucket, result.Message, result.Steps = "ok", "已在目标工序之后（"+current.ProcessName+"）", step-1
			return result
		}
		if current.ProcessID == t.target {
			// MES 常常提前把「应去哪一站」当成提示，实际动作还没做；
			// 目标工序本身还有动作要做时先做完，再判定到达。
			if act == actionIdle {
				result.Bucket, result.Message, result.Steps = "ok", "已到达最终工序", step-1
				return result
			}
			detail, negative, actErr := e.act(ctx, config, t, *current, act)
			result.Logs = append(result.Logs, stepLog{Process: current.ProcessName, Action: string(act), Detail: detail, OK: actErr == nil})
			if actErr != nil && alreadyArrived(actErr) {
				// 已经在目标工序站内（重复接收 / 待报工列表）就是到位了，不是失败。
				result.Bucket, result.Message, result.Steps = "ok", "已到达最终工序（"+current.ProcessName+"）", step
				return result
			}
			if actErr != nil {
				if pre, fixed := e.repairPrereq(ctx, config, t, rt, actErr); fixed {
					result.Logs = append(result.Logs, pre)
					lastSignature = ""
					probeID = current.ProcessID
					var lerr error
					if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
						result.Message = lerr.Error()
						return result
					}
					continue
				} else if pre.Process != "" {
					result.Logs = append(result.Logs, pre)
				}
				// 卡在假分支上时，先把后面的手工移转补掉，再直接接目标工序。
				if log, moved := e.forceManualTransfer(ctx, config, t, rt, current); moved {
					result.Logs = append(result.Logs, log)
					lastSignature = ""
					probeID = t.target
					var lerr error
					if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
						result.Message = lerr.Error()
						return result
					}
					continue
				}
				if log, tErr, tried := e.probeTarget(ctx, config, t, rt); tried {
					result.Logs = append(result.Logs, log)
					if tErr == nil {
						result.Bucket, result.Message, result.Steps = "ok", "已到达最终工序", step
						return result
					}
					if next, ok3 := e.redirect(rt, *current, tErr); ok3 {
						probeID = next.ProcessID
						lastSignature = ""
						var lerr error
						if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
							result.Message = lerr.Error()
							return result
						}
						continue
					}
				}
				if next, ok := e.redirect(rt, *current, actErr); ok {
					probeID = next.ProcessID
					var lerr error
					if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
						result.Message = lerr.Error()
						return result
					}
					continue
				}
				result.Message = fmt.Sprintf("%s：%v", current.ProcessName, actErr)
				return result
			}
			if negative {
				result.Bucket, result.Message = "ng", detail
				return result
			}
			result.Bucket, result.Message, result.Steps = "ok", "已完成目标工序", step
			return result
		}
		if targetNode != nil {
			curIndex, targetIndex := rt.indexOf(current), rt.indexOf(targetNode)
			if curIndex >= 0 && targetIndex >= 0 && curIndex > targetIndex {
				// 已经走到目标工序之后，说明目标早已完成，不该算失败。
				result.Bucket, result.Message, result.Steps = "ok", "已越过目标工序（此前已完成）", 0
				return result
			}
		}
		signature := fmt.Sprintf("%d|%s|%s", current.ID, act, status)
		if signature == lastSignature {
			if act == actionIdle {
				result.Message = "已到工艺路线末道工序，MES 也没有给出下一站"
				return result
			}
			result.Message = "连续两步状态没有推进，已停止（避免重复写入）"
			return result
		}
		lastSignature = signature

		if act == actionReport && reported[current.ID] {
			act = actionTransfer
		}

		if act == actionIdle {
			// 链路只在登记路线内有效；节点来自全局索引时没有下一站，
			// 保持探针不动，由 MES 的导航提示决定下一步该去哪。
			if next := rt.next(*current); next != nil && next.ProcessID != current.ProcessID {
				probeID = next.ProcessID
			} else {
				probeID = current.ProcessID
			}
		} else {
			// 胶合段的配重/总重、拨交实验室属可选站，现场只过接收→品检→移转，
			// 这里直接向后面的必做站进站，把它们绕过去。
			if skippableNode(*current) {
				if log, skipped := e.skipOptional(ctx, config, t, rt, current); skipped {
					result.Logs = append(result.Logs, log)
					lastSignature = ""
					probeID = current.ProcessID
					var lerr error
					if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
						result.Message = lerr.Error()
						return result
					}
					continue
				}
			}
			// 过了膠合品檢 MES 会自动生成移转单，现场不需要手工移转，直接进下一站。
			if act == actionTransfer && isAutoTransferNode(*current) {
				if next := rt.next(*current); next != nil && next.ProcessID != current.ProcessID {
					result.Logs = append(result.Logs, stepLog{Process: current.ProcessName, Action: "自动移转",
						Detail: "该站由 MES 自动移转，直接进入下一站 " + next.ProcessName, OK: true})
					select {
					case <-ctx.Done():
						result.Message = "已手动停止"
						return result
					case <-time.After(6 * time.Second):
					}
					lastSignature = ""
					probeID = next.ProcessID
					var lerr error
					if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
						result.Message = lerr.Error()
						return result
					}
					continue
				}
			}
			detail, negative, actErr := e.act(ctx, config, t, *current, act)
			ok := actErr == nil
			result.Logs = append(result.Logs, stepLog{Process: current.ProcessName, Action: string(act), Detail: detail, OK: ok})
			if actErr != nil {
				// 上一站检完没做移转出时，先补一次移转再重试当前动作。
				if pre, fixed := e.repairPrereq(ctx, config, t, rt, actErr); fixed {
					result.Logs = append(result.Logs, pre)
					lastSignature = ""
					probeID = current.ProcessID
					var lerr error
					if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
						result.Message = lerr.Error()
						return result
					}
					continue
				} else if pre.Process != "" {
					result.Logs = append(result.Logs, pre)
				}
				// 卡在假分支上时，先把后面的手工移转补掉，再直接接目标工序。
				if log, moved := e.forceManualTransfer(ctx, config, t, rt, current); moved {
					result.Logs = append(result.Logs, log)
					lastSignature = ""
					probeID = t.target
					var lerr error
					if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
						result.Message = lerr.Error()
						return result
					}
					continue
				}
				// 撞上可选分支的死胡同时，反过来向目标工序探一次，换回真实路径。
				if log, tErr, tried := e.probeTarget(ctx, config, t, rt); tried {
					result.Logs = append(result.Logs, log)
					if tErr == nil {
						result.Bucket, result.Message, result.Steps = "ok", "已到达最终工序", step
						return result
					}
					if next, ok3 := e.redirect(rt, *current, tErr); ok3 {
						probeID = next.ProcessID
						lastSignature = ""
						var lerr error
						if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
							result.Message = lerr.Error()
							return result
						}
						continue
					}
				}
				// MES 在拒绝时经常直接告诉我们「现在应在【X】进行【Y】」，
				// 顺着这个提示改做上一站，比直接失败更有用（例如接收前必须先移转）。
				if next, ok2 := e.redirect(rt, *current, actErr); ok2 {
					probeID = next.ProcessID
					var lerr error
					if current, act, status, lerr = e.locate(ctx, config, t.barcode, probeID, rt); lerr != nil {
						result.Message = lerr.Error()
						return result
					}
					continue
				}
				result.Message = fmt.Sprintf("%s：%v", current.ProcessName, actErr)
				return result
			}
			if act == actionReport {
				reported[current.ID] = true
			}
			if negative {
				result.Bucket, result.Message, result.Steps = "ng", detail, step
				return result
			}
			// 动作完成后 MES 可能已经把条码推到下一站（自动移转），
			// 用扫码接口重新定位，避免在同一站重复写入。
			if _, latest, ok2 := loadSerialState(ctx, e.api, config, t.barcode); ok2 && latest > 0 && latest != probeID {
				probeID = latest
			} else {
				probeID = current.ProcessID
			}
		}
		current, act, status, err = e.locate(ctx, config, t.barcode, probeID, rt)
		if err != nil {
			result.Message = err.Error()
			return result
		}
		result.Steps, result.EndProcess = step, current.ProcessName
	}
	result.Message = fmt.Sprintf("超过 %d 步仍未到达最终工序，已停止", maxSteps)
	return result
}

// preview 是推演模式：沿 nextProcessIds 链路列出将要执行的动作，不写任何数据。
func preview(rt route, from *node, status string, target int64) ([]stepLog, bool) {
	logs := make([]stepLog, 0, 8)
	current := from
	visited := make(map[int64]bool)
	for step := 0; step < maxSteps && current != nil; step++ {
		if visited[current.ID] {
			logs = append(logs, stepLog{Process: current.ProcessName, Action: "停止", Detail: "路线出现回环，已停止推演"})
			return logs, false
		}
		visited[current.ID] = true
		act := previewAction(*current, status)
		logs = append(logs, stepLog{Process: current.ProcessName, Action: string(act), Detail: "推演，未写入", OK: true})
		if current.ProcessID == target {
			return logs, true
		}
		// 只有首站能拿到真实状态，后续按节点配置推断动作。
		status = ""
		current = rt.next(*current)
	}
	return logs, false
}

func previewAction(n node, status string) action {
	if status == "JY" {
		return actionInspect
	}
	switch n.ExecutionMode {
	case "RECEIVE_ONLY":
		return actionReceive
	case "TRANSFER_ONLY":
		return actionTransfer
	}
	if n.EnableReport == 1 {
		return actionReport
	}
	return actionTransfer
}
