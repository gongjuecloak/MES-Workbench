package molding

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"smom-helper-workbench/internal/cleaner/audit"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"smom-helper-workbench/internal/smomauth"
	"strconv"
	"time"
)

func HandleMoldingHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		util.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 GET"})
		return
	}
	limit := 50
	if value, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && value > 0 && value <= 200 {
		limit = value
	}
	items, err := audit.RecentMatching(limit, func(entry audit.Entry) bool {
		return entry.Op == "molding" && !moldingBatchID.MatchString(entry.OpID)
	})
	if err != nil {
		util.WriteJSON(w, 500, map[string]string{"error": "读取成型历史失败：" + err.Error()})
		return
	}
	util.WriteJSON(w, 200, map[string]any{"items": items, "count": len(items)})
}

func HandleMoldingBatches(auth *smomauth.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		config, _ := auth.Config(r)
		if id := r.URL.Query().Get("id"); id != "" {
			batch, err := loadMoldingBatch(id, config)
			if err != nil {
				writeBatchReadError(w, err)
				return
			}
			util.WriteJSON(w, http.StatusOK, map[string]any{"batch": batch, "running": moldingBatchRunning(id)})
			return
		}
		items, err := listMoldingBatches(config)
		if err != nil {
			writeBatchReadError(w, err)
			return
		}
		util.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func writeBatchReadError(w http.ResponseWriter, err error) {
	if errors.Is(err, os.ErrNotExist) {
		util.WriteJSON(w, 404, map[string]string{"error": "当前 MES 环境下找不到该成型批次"})
		return
	}
	util.WriteJSON(w, 500, map[string]string{"error": "无法读取成型批次记录"})
}

func HandleMoldingReconcile(auth *smomauth.Store, client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		config, _ := auth.Config(r)
		var req struct {
			ID       string          `json:"id"`
			SerialNo string          `json:"serialNo"`
			Params   model.APIParams `json:"params"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
			util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败"})
			return
		}
		if moldingDraining.Load() || !moldingActive.CompareAndSwap(false, true) {
			util.WriteJSON(w, 409, map[string]string{"error": "另一个成型批次正在操作，或工作台正在退出"})
			return
		}
		defer moldingActive.Store(false)
		batch, err := loadMoldingBatch(req.ID, config)
		if err != nil {
			writeBatchReadError(w, err)
			return
		}
		for i, row := range batch.Items {
			if row.SerialNo != req.SerialNo {
				continue
			}
			if row.Status != "unknown" && row.Status != "partial" {
				break
			}
			ctx := r.Context()
			if row.BindID == "" {
				creds.FillCreds(&req.Params)
				row.BindID, err = locateMoldingBindWithLedger(ctx, nil, req.Params, client, config, row)
				if err != nil {
					util.WriteJSON(w, 409, map[string]string{"error": err.Error()})
					return
				}
			}
			data, err := getMoldingAPI(ctx, client, config, "/mes/molding-bind-order/get?id="+url.QueryEscape(row.BindID))
			if err != nil {
				util.WriteJSON(w, 502, map[string]string{"error": "MES 读取失败：" + err.Error()})
				return
			}
			switch stringField(data, "bindStatus") {
			case "UNBOUND":
				row.Status, row.Reported, row.Unbound, row.Error = "success", true, true, ""
			case "BOUND":
				row.Status, row.Reported, row.Unbound, row.Error = "partial", true, false, "MES 已确认报工，绑定仍有效，请按现场流程处理解绑"
			default:
				util.WriteJSON(w, 409, map[string]string{"error": "MES 未返回明确的绑定状态，请人工核实"})
				return
			}
			row.Source = "mes"
			if row.FinishedAt == "" {
				row.FinishedAt = time.Now().Format(time.DateTime)
			}
			if err := saveMoldingBatchRow(batch.ID, i, row); err != nil {
				util.WriteJSON(w, 500, map[string]string{"error": "无法保存核实结果"})
				return
			}
			if row.Status == "success" {
				_ = clearMoldingRequest(config, row.SerialNo)
			}
			util.WriteJSON(w, 200, map[string]any{"item": row})
			return
		}
		util.WriteJSON(w, 409, map[string]string{"error": "该条码不在当前批次的待核实结果中"})
	}
}
