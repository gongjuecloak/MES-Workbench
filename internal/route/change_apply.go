package route

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

func applyRouteChange(ctx context.Context, tx pgx.Tx, tenant string, p changePlan) error {
	steps := []struct {
		sql   string
		args  []any
		count int64
	}{
		{`UPDATE smom.pmc_wo SET route_id=$3,routing_version=$4,update_time=CURRENT_TIMESTAMP
    WHERE tenant_id=$1::text::bigint AND id=$2`, []any{tenant, p.OrderID, p.RouteID, p.Version}, 1},
		{`UPDATE smom.mes_process_task t SET route_id=n.route_id,route_process_id=n.id,process_id=n.process_id,
    process_seq=n.process_seq,process_name=n.process_name,workcenter_id=coalesce(n.workcenter_id,0),
    workstation_id=n.workstation_id,is_inspection=n.is_inspection,is_outsource=n.is_outsource,
    is_optional=n.is_optional,is_rework=n.is_rework,is_parallel=n.is_parallel,parallel_group=n.parallel_group,
    prev_process_ids=n.prev_process_ids,next_process_ids=n.next_process_ids,enable_report=n.enable_report,
    enable_qc=n.enable_qc,is_auto_transfer=n.is_auto_transfer,is_auto_receive=n.is_auto_receive,
    start_mode=n.start_mode,transfer_mode=n.transfer_mode,receive_mode=n.receive_mode,
    completion_mode=n.completion_mode,execution_mode=n.execution_mode,update_time=CURRENT_TIMESTAMP
    FROM smom.edm_route_process n WHERE t.tenant_id=$1::text::bigint AND t.id=$2 AND n.tenant_id=t.tenant_id AND n.id=$3`,
			[]any{tenant, p.TaskID, p.NodeID}, 1},
		{`UPDATE smom.mes_serial_no SET route_id=$3,route_process_id=$4,
    next_route_id=CASE WHEN next_route_id IS NULL THEN NULL ELSE $3 END,
    next_process_id=CASE WHEN next_process_id IS NULL THEN NULL ELSE $5 END,update_time=CURRENT_TIMESTAMP
    WHERE tenant_id=$1::text::bigint AND wo_id=$2 AND deleted=0`, []any{tenant, p.OrderID, p.RouteID, p.NodeID, p.ProcessID}, p.Barcodes},
		{`UPDATE smom.pmc_wo_release_log l SET route_id=t.route_id,route_version=$4,update_time=CURRENT_TIMESTAMP,
    request_detail=jsonb_set(l.request_detail::jsonb,'{0}',(l.request_detail::jsonb->0)||jsonb_build_object(
     'routeId',t.route_id,'routeProcessId',t.route_process_id,'processId',t.process_id,
     'processSeq',t.process_seq,'processName',t.process_name,'workcenterId',t.workcenter_id,
     'workstationId',t.workstation_id,'enableReport',t.enable_report,'enableQc',t.enable_qc,
     'isInspection',t.is_inspection,'startMode',t.start_mode,'transferMode',t.transfer_mode,
     'receiveMode',t.receive_mode,'completionMode',t.completion_mode,'executionMode',t.execution_mode),false)::text
    FROM smom.mes_process_task t WHERE l.tenant_id=$1::text::bigint AND l.id=$2 AND t.id=$3 AND t.tenant_id=l.tenant_id`,
			[]any{tenant, p.ReleaseID, p.TaskID, p.Version}, 1},
	}
	for _, step := range steps {
		result, err := tx.Exec(ctx, step.sql, step.args...)
		if err != nil {
			return err
		}
		if result.RowsAffected() != step.count {
			return fmt.Errorf("影响行数不一致：%d / %d", result.RowsAffected(), step.count)
		}
	}
	return nil
}
