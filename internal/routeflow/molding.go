package routeflow

// 入模成型(PROC-199) 的 MES 报工不是普通完工报工：必须先做「成型绑定」，
// 即先扫模具、再扫产品条码，把模具/设备/条码绑到一起，MES 才允许报工。
// 直接调 /mes/serial-no/resolve-operation-scan 会返回「条码不能在当前工序操作」。
//
// 这里走 MES 官方两步：
//  1. POST /mes/molding-bind-order/scan-code      —— 扫模具 + 产品，拿到成型任务
//  2. POST /mes/molding-bind-order/complete-once  —— 一次性完成绑定并报工
//
// 模具必须和「模具关联产品」里该料号的登记一致，否则 MES 会以
// MOLDING_BIND_MOLD_NOT_MATCH_TASK / MOLD_NOT_IDLE 拒绝，所以要按料号推候选模具逐个试。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"smom-helper-workbench/internal/smomauth"
)

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	dst := make([]byte, 36)
	hex.Encode(dst[0:8], b[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], b[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], b[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], b[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], b[10:16])
	return string(dst)
}

// apiError 取 MES 响应里的 code/msg，便于把拒绝原因原样带回去。
func apiError(raw json.RawMessage) error {
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if json.Unmarshal(raw, &envelope) == nil && envelope.Code != 0 && envelope.Code != 200 {
		if envelope.Msg == "" {
			envelope.Msg = fmt.Sprintf("MES 返回 code=%d", envelope.Code)
		}
		return fmt.Errorf("%s", envelope.Msg)
	}
	return nil
}

func leadingDigits(text string) string {
	start := strings.IndexFunc(text, func(r rune) bool { return r >= '0' && r <= '9' })
	if start < 0 {
		return ""
	}
	end := start
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	return text[start:end]
}

// moldCodesFor 按料号推候选模具。车架 63FC226DPNB545AC → FCM-226-545-1/2/3，
// 前叉等非车架件用补报用模具兜底。
func moldCodesFor(materialCode string) []string {
	code := strings.ToUpper(strings.TrimSpace(materialCode))
	list := make([]string, 0, 6)
	if idx := strings.Index(code, "FC"); idx >= 0 {
		rest := code[idx+2:]
		first := leadingDigits(rest)
		size := ""
		for _, marker := range []string{"DPNB", "DNB", "PNB", "SB"} {
			if i := strings.Index(rest, marker); i >= 0 {
				if v := leadingDigits(rest[i+len(marker):]); v != "" {
					size = v
					break
				}
			}
		}
		if first != "" && size != "" {
			for _, suffix := range []string{"-1", "-2", "-3"} {
				list = append(list, "FCM-"+first+"-"+size+suffix)
			}
		}
		list = append(list, "FCM-XXX-XXX-X")
	}
	list = append(list, "FK-XXX-XXX-X")
	// 成型前叉（FK）系列：模具按「FK-型号-序号」命名，例如 63FK226DPNB43H 用 FK-226-1~4，
	// 62FK2466SBB55A 用 FK-2466-1~12。型号直接取 FK 后面的数字；部分老料号是 977 对 FK-9977，
	// 多补一组「9+数字」的候选。多试几个无副作用：不匹配的只会回「未找到模具/不一致」。
	base := ""
	if idx := strings.Index(code, "FK"); idx >= 0 {
		base = leadingDigits(code[idx+2:])
	}
	if base != "" {
		for _, prefix := range []string{"FK-" + base, "FK-9" + base} {
			list = append(list, prefix)
			for i := 1; i <= 12; i++ {
				list = append(list, fmt.Sprintf("%s-%d", prefix, i))
			}
		}
	}
	return list
}

type moldingScanResult struct {
	TaskID      int64  `json:"taskId"`
	TaskNo      string `json:"taskNo"`
	ProductInfo struct {
		SerialNo     string `json:"serialNo"`
		ProductCode  string `json:"productCode"`
		MaterialCode string `json:"materialCode"`
	} `json:"productInfo"`
}

func (e *engine) moldingReport(ctx context.Context, config smomauth.Config, barcode, materialCode string, processID, workstationID, empID int64) (string, error) {
	if workstationID <= 0 {
		return "", fmt.Errorf("入模成型没有配置工位，无法做成型绑定")
	}
	if empID <= 0 {
		return "", fmt.Errorf("入模成型需要指定操作员")
	}
	if strings.TrimSpace(materialCode) == "" {
		materialCode = e.serialMaterial(ctx, config, barcode)
	}
	var scanned moldingScanResult
	var mold string
	var lastErr error
	// 同一套模具在同一时刻只能绑一条，批量跑会撞「不是闲置状态」，
	// 隔一会儿重试几轮，等上一条报完解绑。
	for attempt := 0; attempt < 4 && mold == ""; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(2 * time.Second):
			}
		}
		for _, candidate := range moldCodesFor(materialCode) {
			body := map[string]any{
				"empId": empID, "teamId": nil, "workstationId": workstationID,
				"moldCode": candidate, "scanCode": barcode, "taskId": nil, "cavityNo": 1,
			}
			raw, err := e.api.do(ctx, config, "POST", "/mes/molding-bind-order/scan-code", body)
			if err != nil {
				lastErr = err
				continue
			}
			if err := apiError(raw); err != nil {
				lastErr = err
				continue
			}
			var one moldingScanResult
			if json.Unmarshal(raw, &one) != nil || one.TaskID <= 0 || one.ProductInfo.SerialNo != barcode {
				lastErr = fmt.Errorf("MES 未返回可绑定的成型任务")
				continue
			}
			scanned, mold = one, candidate
			break
		}
	}
	if mold == "" {
		if lastErr == nil {
			lastErr = fmt.Errorf("没有可用模具")
		}
		return "", fmt.Errorf("成型绑定扫码失败：%w", lastErr)
	}
	equipmentList := e.moldingEquipments(ctx, config, processID)
	if len(equipmentList) == 0 {
		return "", fmt.Errorf("MES 没有可用的成型设备，无法完成成型绑定")
	}
	var completeErr error
	for _, equipment := range equipmentList {
		complete := map[string]any{
			"requestId": newUUID(), "taskId": scanned.TaskID, "clearResponsibility": false,
			"empId": empID, "teamId": nil, "workstationId": workstationID,
			"moldCode": mold, "moldScanEventId": newUUID(),
			"equipmentCode": equipment, "equipmentScanEventId": newUUID(),
			"products": []map[string]any{{"serialNo": barcode, "cavityNo": 1, "scanEventId": newUUID()}},
		}
		raw, err := e.api.do(ctx, config, "POST", "/mes/molding-bind-order/complete-once", complete)
		if err != nil {
			completeErr = err
			continue
		}
		// 报完工立刻解绑，否则这套模具一直挂在 BOUND 状态，后面同型号的条码
		// 会因为「模具不是闲置状态」扫不上。
		var done struct {
			ID int64 `json:"id"`
		}
		if json.Unmarshal(raw, &done) == nil && done.ID > 0 {
			_, _ = e.api.do(ctx, config, "POST", "/mes/molding-bind-order/unbind", map[string]any{
				"bindId": done.ID, "reason": "工作台成型报工后自动解绑",
			})
		}
		return fmt.Sprintf("成型绑定+报工完成（模具 %s / 设备 %s）", mold, equipment), nil
	}
	return "", fmt.Errorf("成型绑定报工失败：%w", completeErr)
}

// serialMaterial 取条码对应的料号，用来推候选模具。
func (e *engine) serialMaterial(ctx context.Context, config smomauth.Config, barcode string) string {
	raw, err := e.api.do(ctx, config, "GET", "/mes/serial-no/getDataByScanCode?scanCode="+urlEncode(barcode), nil)
	if err != nil {
		return ""
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	var walk func(node any, depth int) string
	walk = func(node any, depth int) string {
		if depth > 4 {
			return ""
		}
		switch value := node.(type) {
		case map[string]any:
			for _, key := range []string{"materialCode", "productCode"} {
				if text, ok := value[key].(string); ok && strings.TrimSpace(text) != "" {
					return text
				}
			}
			for _, child := range value {
				if found := walk(child, depth+1); found != "" {
					return found
				}
			}
		}
		return ""
	}
	return walk(payload, 0)
}

// moldingEquipments 收集最近的成型设备编码，供 complete-once 逐个尝试
// （成型台同一时刻只能挂一张单，撞占用就换一台）。
func (e *engine) moldingEquipments(ctx context.Context, config smomauth.Config, processID int64) []string {
	paths := []string{
		fmt.Sprintf("/mes/molding-bind-order/page?pageNo=1&pageSize=100&processId=%d", processID),
		"/mes/molding-bind-order/page?pageNo=1&pageSize=100",
	}
	seen := make(map[string]bool)
	list := make([]string, 0, 8)
	for _, path := range paths {
		raw, err := e.api.do(ctx, config, "GET", path, nil)
		if err != nil {
			continue
		}
		// do() 已经把外层 code/msg/data 拆掉，这里拿到的就是 {total, list}。
		var page struct {
			List []struct {
				EquipmentCode string `json:"equipmentCode"`
				BindStatus    string `json:"bindStatus"`
			} `json:"list"`
		}
		if json.Unmarshal(raw, &page) != nil {
			continue
		}
		for _, row := range page.List {
			code := strings.TrimSpace(row.EquipmentCode)
			if code == "" || seen[code] {
				continue
			}
			seen[code] = true
			list = append(list, code)
			if len(list) >= 10 {
				return list
			}
		}
	}
	return list
}
