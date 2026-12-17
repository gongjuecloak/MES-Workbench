package specialtransfer

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
)

//go:embed index.html
var page []byte

const query = `SELECT coalesce(json_agg(g ORDER BY g.wo_no, g.task_id), '[]'::json)::text AS records
FROM (
    SELECT t.id AS task_id, t.task_no, t.wo_no,
           array_agg(DISTINCT s.serial_no ORDER BY s.serial_no) AS barcodes
    FROM smom.mes_serial_no s
    JOIN smom.mes_process_task t ON t.tenant_id=s.tenant_id AND t.id=s.task_id
      AND t.wo_id=s.wo_id AND t.deleted=0 AND t.process_id=221
      AND t.route_process_id=1821 AND t.transfer_mode='AUTO'
    WHERE s.tenant_id=%d AND s.deleted=0 AND s.current_process_id=221
      AND s.current_status='TC' AND s.pass_status='OK'
      AND EXISTS (
          SELECT 1 FROM smom.qms_ncr_disposal_detail x
          JOIN smom.qms_ncr_disposal d ON d.id=x.disposal_id AND d.tenant_id=x.tenant_id
          WHERE x.tenant_id=s.tenant_id AND x.deleted=0 AND x.serial_no=s.serial_no
            AND d.deleted=0 AND d.disposal_type='SPECIAL_ACCEPT'
            AND d.disposal_status='3' AND d.complete_date IS NOT NULL
      )
      AND NOT EXISTS (
          SELECT 1 FROM smom.mes_process_transfer m
          WHERE m.tenant_id=s.tenant_id AND m.deleted=0 AND m.revoke_time IS NULL
            AND m.serial_no=s.serial_no AND m.from_process_id=221
            AND (m.transfer_type='TRANSFER_OUT' OR m.to_process_id=256)
      )
    GROUP BY t.id,t.task_no,t.wo_no
) g`

func Handler(auth *smomauth.Store, client *http.Client) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("GET /api/check", func(w http.ResponseWriter, r *http.Request) {
		cfg, ok := auth.Config(r)
		if !ok {
			http.Error(w, "请先登录 SMOM", http.StatusUnauthorized)
			return
		}
		tenant, err := strconv.ParseInt(cfg.TenantID, 10, 64)
		if err != nil || tenant < 1 {
			http.Error(w, "租户无效", http.StatusBadRequest)
			return
		}
		raw, _, err := smomclient.Request(r.Context(), client, cfg, http.MethodPost,
			"/report/go-view/data/get-by-sql", map[string]string{"sql": fmt.Sprintf(query, tenant)})
		if err != nil {
			http.Error(w, "查询失败："+smomclient.SafeError(err, cfg.Token), http.StatusBadGateway)
			return
		}
		var data struct {
			Source []struct {
				Records string `json:"records"`
			} `json:"source"`
		}
		if json.Unmarshal(raw, &data) != nil || len(data.Source) != 1 || !json.Valid([]byte(data.Source[0].Records)) {
			http.Error(w, "SMOM 返回的查询结果格式不符", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tenant": tenant,
			"tasks":  json.RawMessage(data.Source[0].Records),
		})
	})
	return mux
}
