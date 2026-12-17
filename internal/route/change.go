package route

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/audit"
	"smom-helper-workbench/internal/platform"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/model"
)

type changePlan struct {
	OrderID     int64  `json:"orderId"`
	OldRoute    int64  `json:"oldRoute"`
	RouteID     int64  `json:"routeId"`
	TaskID      int64  `json:"taskId"`
	ReleaseID   int64  `json:"releaseId"`
	NodeID      int64  `json:"nodeId"`
	ProcessID   int64  `json:"processId"`
	RouteName   string `json:"routeName"`
	ProcessName string `json:"processName"`
	Version     string `json:"version"`
	Barcodes    int64  `json:"barcodes"`
	Fingerprint string `json:"-"`
}

const changePreviewSQL = `SELECT w.id,COALESCE(w.route_id,0),r.id,t.id,l.id,p.id,p.process_id,r.route_name,p.process_name,r.route_ver,
 count(s.id), md5(concat_ws('|',w.update_time,t.update_time,l.update_time,p.update_time,r.update_time,
 coalesce(string_agg(s.id::text || ':' || coalesce(s.update_time::text,''),',' ORDER BY s.id),''),
 l.request_detail))
 FROM smom.pmc_wo w
 JOIN smom.edm_route r ON r.tenant_id=w.tenant_id AND r.id=$3 AND r.deleted=0 AND r.status='1'
 JOIN smom.edm_route_process p ON p.tenant_id=r.tenant_id AND p.route_id=r.id AND p.deleted=0
 JOIN smom.mes_process_task t ON t.tenant_id=w.tenant_id AND t.wo_id=w.id AND t.deleted=0
 JOIN smom.pmc_wo_release_log l ON l.tenant_id=w.tenant_id AND l.id=t.release_log_id AND l.wo_id=w.id AND l.deleted=0
 LEFT JOIN smom.mes_serial_no s ON s.tenant_id=w.tenant_id AND s.wo_id=w.id AND s.deleted=0
 WHERE w.tenant_id=$1::text::bigint AND w.wo_no=$2 AND w.deleted=0 AND w.wo_status='RL'
 AND t.actual_start_time IS NULL AND t.actual_end_time IS NULL AND coalesce(t.started_qty,0)=0
 AND coalesce(t.completed_qty,0)=0 AND coalesce(t.qualed_qty,0)=0 AND coalesce(t.scrap_qty,0)=0
 AND coalesce(t.ncr_disposal_detail_id,0)=0
 AND (SELECT count(*) FROM smom.edm_route_process x WHERE x.tenant_id=r.tenant_id AND x.route_id=r.id AND x.deleted=0)=1
 AND (SELECT count(*) FROM smom.mes_process_task x WHERE x.tenant_id=w.tenant_id AND x.wo_id=w.id AND x.deleted=0)=1
 AND (SELECT count(*) FROM smom.pmc_wo_release_log x WHERE x.tenant_id=w.tenant_id AND x.wo_id=w.id AND x.deleted=0)=1
 AND jsonb_typeof(l.request_detail::jsonb)='array'
 AND jsonb_array_length(l.request_detail::jsonb)=1
 AND l.request_detail::jsonb->0->>'routeProcessId'=t.route_process_id::text
 AND NOT EXISTS (SELECT 1 FROM smom.trc_flow_card x WHERE x.tenant_id=w.tenant_id AND x.deleted=0 AND x.work_order_id=w.id)
 AND NOT EXISTS (SELECT 1 FROM smom.mes_production_report x WHERE x.tenant_id=w.tenant_id AND x.deleted=0 AND (x.wo_id=w.id OR x.task_id=t.id))
 AND NOT EXISTS (SELECT 1 FROM smom.mes_process_transfer x WHERE x.tenant_id=w.tenant_id AND x.deleted=0 AND x.revoke_time IS NULL
 AND (x.wo_id=w.id OR t.id IN (x.task_id,x.from_task_id,x.source_task_id,x.target_task_id)))
 GROUP BY w.id,r.id,t.id,l.id,p.id
 HAVING count(*) FILTER (WHERE s.id IS NOT NULL AND (
   s.current_status IS DISTINCT FROM 'CREATED' OR s.current_process_id IS NOT NULL OR s.task_id IS NOT NULL
   OR NOT coalesce((s.route_id,s.route_process_id) IN ((t.route_id,t.route_process_id),(r.id,p.id)),false)
   OR EXISTS (SELECT 1 FROM smom.mes_process_transfer x WHERE x.tenant_id=s.tenant_id AND x.deleted=0 AND x.revoke_time IS NULL AND x.serial_no=s.serial_no)
   OR EXISTS (SELECT 1 FROM smom.mes_production_report x WHERE x.tenant_id=s.tenant_id AND x.deleted=0 AND x.serial_no=s.serial_no)
   OR EXISTS (SELECT 1 FROM smom.qms_process_inspection_task x WHERE x.tenant_id=s.tenant_id AND x.deleted=0 AND x.serial_no=s.serial_no)
 ))=0`

func (s *server) changeRoute(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Order   string `json:"order"`
		RouteID int64  `json:"routeId"`
		Preview string `json:"preview"`
	}
	cfg, ok := s.auth.Config(r)
	if !ok {
		writeJSON(w, 401, map[string]string{"error": "请先登录 SMOM"})
		return
	}
	if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&input) != nil || input.RouteID <= 0 || strings.TrimSpace(input.Order) == "" || len(input.Order) > 80 {
		writeJSON(w, 400, map[string]string{"error": "请输入工单号并选择目标路线"})
		return
	}
	apply := r.URL.Path == "/api/change-apply"
	if apply && input.Preview == "" {
		writeJSON(w, 400, map[string]string{"error": "请先预览再确认"})
		return
	}
	params := model.APIParams{UseSaved: true}
	creds.FillCreds(&params)
	conn, ctx, _, release, err := dbx.DialAndConnect(params)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "无法连接工作台已配置的 MES 数据库"})
		return
	}
	defer release()
	opts := pgx.TxOptions{AccessMode: pgx.ReadOnly}
	if apply {
		opts.AccessMode = pgx.ReadWrite
	}
	tx, err := conn.BeginTx(ctx, opts)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "无法开始数据库事务"})
		return
	}
	defer tx.Rollback(ctx)
	fail := func(message string) { writeJSON(w, 409, map[string]string{"error": message}) }
	if apply {
		platform.ActiveJobs.Add(1)
		defer platform.ActiveJobs.Add(-1)
		_, err = tx.Exec(ctx, `LOCK TABLE smom.pmc_wo,smom.edm_route,smom.edm_route_process,smom.mes_process_task,
  smom.pmc_wo_release_log,smom.mes_serial_no,smom.trc_flow_card,smom.mes_production_report,
  smom.mes_process_transfer,smom.qms_process_inspection_task IN SHARE ROW EXCLUSIVE MODE NOWAIT`)
		if err != nil {
			fail("MES 正在处理相关资料，请稍后重新预览")
			return
		}
	}
	var p changePlan
	err = tx.QueryRow(ctx, changePreviewSQL, cfg.TenantID, strings.TrimSpace(input.Order), input.RouteID).
		Scan(&p.OrderID, &p.OldRoute, &p.RouteID, &p.TaskID, &p.ReleaseID, &p.NodeID, &p.ProcessID, &p.RouteName, &p.ProcessName, &p.Version, &p.Barcodes, &p.Fingerprint)
	if err != nil {
		fail("无法核对工单。请确认已下达、无作业记录、有且仅有一个任务和下达记录，且目标为单工序路线")
		return
	}
	signature := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%+v:%s", p, cfg.TenantID))))
	if !apply {
		writeJSON(w, 200, map[string]any{"plan": p, "preview": signature})
		return
	}
	if input.Preview != signature {
		fail("预览后数据已变化，请重新预览")
		return
	}
	backupDir, backupErr := os.MkdirTemp(appdata.DirBackups, "route-change-")
	if backupErr != nil {
		fail("无法创建执行前备份")
		return
	}
	backupRows := []model.Op{
		{Key: "work-order", Label: "工单主档", Kind: "select", SQL: "SELECT * FROM smom.pmc_wo WHERE tenant_id::text=$1 AND id=$2", Args: []any{cfg.TenantID, p.OrderID}},
		{Key: "process-task", Label: "工序任务", Kind: "select", SQL: "SELECT * FROM smom.mes_process_task WHERE tenant_id::text=$1 AND id=$2", Args: []any{cfg.TenantID, p.TaskID}},
		{Key: "release-log", Label: "下达快照", Kind: "select", SQL: "SELECT * FROM smom.pmc_wo_release_log WHERE tenant_id::text=$1 AND id=$2", Args: []any{cfg.TenantID, p.ReleaseID}},
		{Key: "serials", Label: "条码路线", Kind: "select", SQL: "SELECT * FROM smom.mes_serial_no WHERE tenant_id::text=$1 AND wo_id=$2 AND deleted=0 ORDER BY id", Args: []any{cfg.TenantID, p.OrderID}},
	}
	if backupErr = dbx.BackupRows(ctx, conn, backupRows, backupDir); backupErr != nil {
		fail("执行前备份失败")
		return
	}
	started := time.Now()
	entry := audit.Entry{Op: "route_change", OpID: randomID(), WoNo: strings.TrimSpace(input.Order), Operator: cfg.Account,
		BackupDir: backupDir, KeepRows: int(p.Barcodes), Steps: 4, SerialBefore: fmt.Sprint(p.OldRoute), SerialAfter: fmt.Sprint(p.RouteID)}
	defer func() {
		entry.DurMs = time.Since(started).Milliseconds()
		if err := audit.Append(entry); err != nil {
			s.appLog.Printf("工单路线变更流水保存失败：%v", err)
		}
	}()
	if err = applyRouteChange(ctx, tx, cfg.TenantID, p); err != nil {
		s.appLog.Printf("工单路线变更事务失败 wo=%d: %v", p.OrderID, err)
		entry.Error = "路线变更失败，事务已回滚"
		fail(entry.Error)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		entry.Error = "提交结果待确认，请重新预览核对"
		fail(entry.Error)
		return
	}
	entry.OK = true
	entry.Result = "工单、任务、下达快照和条码路线已同步"
	writeJSON(w, 200, map[string]any{"plan": p, "updated": true, "backupDir": backupDir})
}
