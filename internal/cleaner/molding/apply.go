package molding

// 成型过账的执行：数据库只读复核，写操作全部交给 MES 官方接口。

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"smom-helper-workbench/internal/cleaner/audit"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type mesEnvelope struct {
	Code *int            `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

type mesRejection struct{ message string }

func (e mesRejection) Error() string { return e.message }

func newMoldingUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

func postMoldingAPI(ctx context.Context, client *http.Client, config smomauth.Config, path string, body any) (json.RawMessage, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, config.BaseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+config.Token)
	req.Header.Set("tenant-id", config.TenantID)
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var envelope mesEnvelope
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("MES 返回无法解析（HTTP %d）", response.StatusCode)
	}
	if response.StatusCode != http.StatusOK || envelope.Code == nil || *envelope.Code != 0 {
		if strings.TrimSpace(envelope.Msg) == "" {
			envelope.Msg = response.Status
		}
		if response.StatusCode == http.StatusOK && envelope.Code != nil && *envelope.Code != 0 {
			return nil, mesRejection{envelope.Msg}
		}
		return nil, errors.New(envelope.Msg)
	}
	return envelope.Data, nil
}

func getMoldingAPI(ctx context.Context, client *http.Client, config smomauth.Config, path string) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, config.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+config.Token)
	req.Header.Set("tenant-id", config.TenantID)
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var envelope mesEnvelope
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("MES 返回无法解析（HTTP %d）", response.StatusCode)
	}
	if response.StatusCode != http.StatusOK || envelope.Code == nil || *envelope.Code != 0 {
		if strings.TrimSpace(envelope.Msg) == "" {
			envelope.Msg = response.Status
		}
		return nil, errors.New(envelope.Msg)
	}
	return envelope.Data, nil
}

func stringField(raw json.RawMessage, keys ...string) string {
	var value any
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return ""
	}
	format := func(v any) string {
		switch x := v.(type) {
		case string:
			return strings.TrimSpace(x)
		case float64:
			return strconv.FormatInt(int64(x), 10)
		}
		return ""
	}
	var find func(any, string) string
	find = func(v any, key string) string {
		switch x := v.(type) {
		case map[string]any:
			if found := format(x[key]); found != "" {
				return found
			}
			for _, item := range x {
				switch item.(type) {
				case map[string]any, []any:
					if found := find(item, key); found != "" {
						return found
					}
				}
			}
		case []any:
			for _, item := range x {
				if found := find(item, key); found != "" {
					return found
				}
			}
		}
		return ""
	}
	for _, key := range keys {
		if found := find(value, key); found != "" {
			return found
		}
	}
	return ""
}

func locateMoldingBind(ctx context.Context, conn *pgx.Conn, client *http.Client, config smomauth.Config, row moldingResult) (string, error) {
	sent, err := time.Parse(time.RFC3339Nano, row.RequestedAt)
	if err != nil {
		return "", errors.New("缺少请求时间，无法定位绑定单")
	}
	ids, err := conn.Query(ctx, `SELECT o.id
  FROM smom.mes_molding_bind_order o
  JOIN smom.mes_molding_bind_product p ON p.bind_id=o.id AND p.deleted=0
 WHERE p.serial_no=$1 AND o.task_id=$2 AND o.mold_code=$3 AND o.equipment_code=$4
	   AND o.create_time BETWEEN $5 AND $6 AND o.deleted=0
 ORDER BY o.id DESC LIMIT 20`, row.SerialNo, row.TaskID, row.MoldCode, row.EquipmentCode, sent.Add(-time.Minute), sent.Add(5*time.Minute))
	if err != nil {
		return "", err
	}
	candidates, err := pgx.CollectRows(ids, pgx.RowTo[int64])
	if err != nil {
		return "", err
	}
	for _, candidate := range candidates {
		id := strconv.FormatInt(candidate, 10)
		data, err := getMoldingAPI(ctx, client, config, "/mes/molding-bind-order/get?id="+id)
		if err != nil {
			return "", err
		}
		if row.RequestID != "" && stringField(data, "requestId") == row.RequestID {
			return id, nil
		}
	}
	return "", errors.New("未找到与本次请求编号匹配的绑定单，需人工核实")
}

func locateMoldingBindWithLedger(ctx context.Context, conn *pgx.Conn, params model.APIParams, client *http.Client, config smomauth.Config, row moldingResult) (string, error) {
	if conn == nil {
		var cleanup func()
		var err error
		conn, _, _, cleanup, err = dbx.DialAndConnect(params)
		if err != nil {
			return "", errors.New("缺少绑定单号，且本地台账不可连接。请用请求编号到 MES 人工核实")
		}
		defer cleanup()
	}
	return locateMoldingBind(ctx, conn, client, config, row)
}

func confirmMoldingUnbound(ctx context.Context, client *http.Client, config smomauth.Config, bindID string) error {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		data, err := getMoldingAPI(ctx, client, config, "/mes/molding-bind-order/get?id="+url.QueryEscape(bindID))
		if err == nil && stringField(data, "bindStatus") == "UNBOUND" {
			return nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = errors.New("MES 尚未返回 UNBOUND 状态")
		}
		if attempt < 3 {
			time.Sleep(400 * time.Millisecond)
		}
	}
	return lastErr
}

func recheckMoldingItem(ctx context.Context, conn *pgx.Conn, client *http.Client, config smomauth.Config, item moldingPlanItem, employee moldingResources, cfg platform.MoldingConfig) (moldingResources, int, error) {
	if cfg.Mode == "mes-first" {
		employee = item.Resources
	}
	if employee.EmpID <= 0 || employee.EmpID != item.Resources.EmpID {
		return moldingResources{}, 0, fmt.Errorf("员工信息已变化，请重新预览")
	}
	if cfg.Mode == "mes-first" {
		return mesFirstResolve(ctx, client, config, cfg, item.Check, employee, item.Resources.MoldCode)
	}
	checks, err := queryMoldingChecks(ctx, conn, []string{item.Check.SerialNo}, cfg.TargetProcess)
	if err != nil {
		return moldingResources{}, 0, err
	}
	if len(checks) != 1 {
		return moldingResources{}, 0, errors.New("执行前未能唯一复核到当前条码")
	}
	current := checks[0]
	if current.ErrorCode != "" {
		return moldingResources{}, 0, errors.New("执行前复核未通过：" + current.ErrorMessage)
	}
	_, resources, cavityNo, err := verifyMoldingPreview(ctx, conn, client, config, current, employee, item.Resources, item.CavityNo, cfg)
	if err != nil {
		return resources, 0, err
	}
	return resources, cavityNo, nil
}

func moldingResultFor(item moldingPlanItem) moldingResult {
	return moldingResult{
		SerialNo: item.Check.SerialNo, WoNo: item.Check.WoNo, MaterialCode: item.Check.MaterialCode,
		TaskNo: item.Check.TaskNo, MoldCode: item.Resources.MoldCode, EquipmentCode: item.Resources.EquipmentCode,
		Status: "failed",
	}
}

func finishMoldingResult(result moldingResult, started time.Time, err error) moldingResult {
	result.DurationMs = time.Since(started).Milliseconds()
	result.FinishedAt = time.Now().Format("2006-01-02 15:04:05")
	if err != nil {
		result.Error = err.Error()
		if result.Reported {
			result.Status = "partial"
		}
		return result
	}
	result.Status, result.Reported, result.Unbound = "success", true, true
	return result
}

func executeMoldingItem(ctx context.Context, client *http.Client, config smomauth.Config, item moldingPlanItem, resources moldingResources, cavityNo int, checkpoint func(moldingResult) error, lookup func(moldingResult) (string, error)) moldingResult {
	started := time.Now()
	result := moldingResultFor(item)
	result.MoldCode, result.EquipmentCode = resources.MoldCode, resources.EquipmentCode
	result.TaskID = resources.TaskID
	if resources.TaskNo != "" {
		result.TaskNo = resources.TaskNo
	}
	requestID, err := newMoldingUUID()
	if err != nil {
		return finishMoldingResult(result, started, errors.New("无法创建报工请求编号"))
	}
	result.RequestID = requestID
	moldEvent, err := newMoldingUUID()
	if err != nil {
		return finishMoldingResult(result, started, errors.New("无法创建模具扫码事件编号"))
	}
	productEvent, err := newMoldingUUID()
	if err != nil {
		return finishMoldingResult(result, started, errors.New("无法创建条码扫码事件编号"))
	}
	equipmentEvent, err := newMoldingUUID()
	if err != nil {
		return finishMoldingResult(result, started, errors.New("无法创建设备扫码事件编号"))
	}
	result.Status, result.RequestedAt = "unknown", time.Now().Format(time.RFC3339Nano)
	if err := checkpoint(result); err != nil {
		result.Status = "failed"
		return finishMoldingResult(result, started, fmt.Errorf("报工请求未发送，无法保存作业记录：%w", err))
	}
	completeData, err := postMoldingAPI(ctx, client, config, "/mes/molding-bind-order/complete-once", map[string]any{
		"requestId": requestID, "taskId": resources.TaskID, "clearResponsibility": false,
		"empId": resources.EmpID, "teamId": nil, "workstationId": resources.WorkstationID,
		"moldCode": resources.MoldCode, "moldScanEventId": moldEvent,
		"equipmentCode": resources.EquipmentCode, "equipmentScanEventId": equipmentEvent,
		"products": []map[string]any{{"serialNo": item.Check.SerialNo, "cavityNo": cavityNo, "scanEventId": productEvent}},
	})
	if err != nil {
		var rejection mesRejection
		if errors.As(err, &rejection) {
			result.Status = "failed"
		}
		result.Source = "mes"
		return finishMoldingResult(result, started, err)
	}
	result.Reported, result.Status = true, "partial"
	result.BindID = stringField(completeData, "bindId", "moldingBindId")
	if result.BindID == "" {
		result.BindID = mesFirstString(mesFirstObject(completeData)["id"])
	}
	if err := checkpoint(result); err != nil {
		return finishMoldingResult(result, started, fmt.Errorf("报工已确认，无法保存记录，暂未解绑：%w", err))
	}
	if result.BindID == "" {
		result.BindID, err = lookup(result)
		if err == nil {
			err = checkpoint(result)
		}
	}
	if status := stringField(completeData, "bindStatus"); err == nil && status != "" && status != "BOUND" {
		err = fmt.Errorf("MES 返回绑定状态 %s，不是 BOUND", status)
	}
	if err == nil {
		_, err = postMoldingAPI(ctx, client, config, "/mes/molding-bind-order/unbind", map[string]any{
			"bindId": result.BindID, "reason": "工作台成型报工后自动解绑",
		})
	}
	if err == nil {
		err = confirmMoldingUnbound(ctx, client, config, result.BindID)
	}
	return finishMoldingResult(result, started, err)
}

func countMoldingResults(results []moldingResult) (success, failed, partial int) {
	for _, result := range results {
		switch result.Status {
		case "success":
			success++
		case "partial":
			partial++
		case "failed":
			failed++
		}
	}
	return
}

func executableMoldingItems(items []moldingPlanItem) []moldingPlanItem {
	ready := make([]moldingPlanItem, 0, len(items))
	for _, item := range items {
		if strings.TrimSpace(item.Error) == "" {
			ready = append(ready, item)
		}
	}
	return ready
}

func appendMoldingHistory(planID, operator string, result moldingResult) {
	if err := audit.Append(audit.Entry{
		At: result.FinishedAt, Op: "molding", OpID: planID, WoNo: result.WoNo, Operator: operator,
		SerialNo: result.SerialNo, MaterialCode: result.MaterialCode, TaskNo: result.TaskNo,
		MoldCode: result.MoldCode, EquipmentCode: result.EquipmentCode, BindID: result.BindID,
		Result: result.Status, Reported: result.Reported, Unbound: result.Unbound,
		RequestID: result.RequestID,
		DurMs:     result.DurationMs, OK: result.Status == "success", Error: result.Error,
	}); err != nil {
		logx.LogWarn("无法追加成型审计：计划=%s 条码=%s 错误=%v", planID, result.SerialNo, err)
	}
}

func HandleMoldingApply(auth *smomauth.Store, client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			util.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
			return
		}
		config, loggedIn := auth.Config(r)
		if !loggedIn {
			util.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "请先登录 SMOM，再执行成型报工"})
			return
		}
		var req moldingRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
			util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
			return
		}
		serials, _, err := parseMoldingSerials(req.Serials)
		if err == nil {
			err = validateMoldingLookupInput(req)
		}
		if err != nil {
			util.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if moldingDraining.Load() || !moldingActive.CompareAndSwap(false, true) {
			util.WriteJSON(w, http.StatusConflict, map[string]string{"error": "另一个成型批次正在操作，或工作台正在退出"})
			return
		}
		defer moldingActive.Store(false)
		creds.FillCreds(&req.Params)
		plan, err := claimMoldingPlan(req.PlanID, serials, req, config, platform.MoldingConfigSnapshot())
		if err != nil {
			util.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		persisted := false
		defer func() {
			if !persisted {
				releaseMoldingPlan(plan.ID)
			}
		}()

		// Once the batch starts, closing the browser must not abort an in-flight MES commit.
		ctx := context.WithoutCancel(r.Context())
		var conn *pgx.Conn
		cfg := plan.Config
		var employee moldingResources
		if cfg.Mode == "local-first" {
			var cleanup func()
			var dbErr error
			conn, _, _, cleanup, dbErr = dbx.DialAndConnect(req.Params)
			if dbErr != nil {
				util.WriteJSON(w, 500, map[string]string{"error": "本地台账连接失败：" + dbx.FriendlyErr(dbErr)})
				return
			}
			defer cleanup()
			var blocks []string
			employee, _, blocks = queryMoldingEmployee(ctx, conn, strings.TrimSpace(req.EmpCode))
			if strings.TrimSpace(req.EmpCode) == "" || employee.EmpID <= 0 || len(blocks) > 0 {
				util.WriteJSON(w, http.StatusConflict, map[string]string{"error": strings.Join(blocks, "；")})
				return
			}
		}
		batch, err := createMoldingBatch(plan, req.EmpCode)
		if err != nil {
			logx.LogWarn("无法创建成型批次：%v", err)
			util.WriteJSON(w, 500, map[string]string{"error": "无法保存成型批次，未发送报工请求"})
			return
		}
		persisted = true
		eligible := len(executableMoldingItems(plan.Items))
		startMoldingProgress(plan.ID, eligible, config)
		defer finishMoldingProgress(plan.ID)
		interrupted := ""
		for index, item := range plan.Items {
			if batch.Items[index].Status != "pending" {
				continue
			}
			if moldingDraining.Load() {
				interrupted = "工作台正在退出，剩余条码未开始"
				break
			}

			itemStarted := time.Now()
			itemCtx, cancelItem := context.WithTimeout(ctx, 90*time.Second)
			result := moldingResultFor(item)
			var checkpointErr error
			checkpoint := func(row moldingResult) error {
				checkpointErr = saveMoldingBatchRow(plan.ID, index, row)
				if checkpointErr != nil {
					return checkpointErr
				}
				batch.Items[index] = row
				if row.Status == "unknown" {
					checkpointErr = markMoldingRequest(config, row.SerialNo, plan.ID, index)
				}
				return checkpointErr
			}
			err := unresolvedMoldingRequest(config, result.SerialNo)
			if err != nil {
				result.Source = "history"
			} else {
				resources, cavityNo, recheckErr := recheckMoldingItem(itemCtx, conn, client, config, item, employee, cfg)
				err = recheckErr
				if err == nil {
					if moldingDraining.Load() {
						cancelItem()
						interrupted = "工作台正在退出，剩余条码未开始"
						break
					}
					result = executeMoldingItem(itemCtx, client, config, item, resources, cavityNo, checkpoint, func(row moldingResult) (string, error) {
						return locateMoldingBindWithLedger(itemCtx, conn, req.Params, client, config, row)
					})
				} else {
					result.Source = "mes"
					if cfg.Mode == "local-first" {
						result.Source = "resource"
					}
				}
			}
			cancelItem()
			if err != nil {
				result = finishMoldingResult(result, itemStarted, err)
			}
			storeErr := saveMoldingBatchRow(plan.ID, index, result)
			if storeErr == nil {
				batch.Items[index] = result
				if result.RequestedAt != "" && (result.Status == "success" || result.Status == "failed") {
					if err := clearMoldingRequest(config, result.SerialNo); err != nil {
						logx.LogWarn("无法清除成型待核实索引：批次=%s 条码=%s 错误=%v", plan.ID, result.SerialNo, err)
					}
				}
				appendMoldingHistory(plan.ID, req.EmpCode, result)
				updateMoldingProgress(plan.ID, result)
			}
			if err := errors.Join(checkpointErr, storeErr); err != nil {
				logx.LogWarn("成型批次 %s 条码 %s 记录未能保存：%v", plan.ID, result.SerialNo, err)
				interrupted = "本地记录保存异常，已停止后续条码，请打开批次核对"
				break
			}
		}
		if interrupted == "" {
			if err := finishMoldingBatch(plan.ID); err != nil {
				logx.LogWarn("无法保存成型批次完成状态：%v", err)
				interrupted = "无法保存批次完成状态，请打开批次核对"
			} else {
				batch.FinishedAt = time.Now()
			}
		}
		success, failed, partial := countMoldingResults(batch.Items)
		logx.LogInfo("成型批次 %s：共 %d 条，成功 %d，失败 %d，待解绑 %d", plan.ID, len(batch.Items), success, failed, partial)
		util.WriteJSON(w, http.StatusOK, map[string]any{"batch": batch, "interrupted": interrupted})
	}
}
