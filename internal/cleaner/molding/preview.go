package molding

// 成型过账的只读预检：按条码匹配成型任务、关联模具和空闲设备，不改数据库。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/util"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type moldingQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func queryMoldingEmployee(ctx context.Context, q moldingQuerier, code string) (moldingResources, []string, []string) {
	var res moldingResources
	var warnings, blocks []string
	var matches int
	var userID, pieceID pgtype.Int8
	err := q.QueryRow(ctx, `SELECT e.id,e.user_id,e.emp_code,e.emp_name,count(*) OVER()::int,
       ep.piece_id,COALESCE(p.piece_name,'')
  FROM smom.mdm_emp e
  LEFT JOIN LATERAL (
    SELECT x.piece_id FROM smom.mdm_emp_piece x
     WHERE x.emp_id=e.id AND x.deleted=0 AND x.status=1
       AND (x.effective_date IS NULL OR x.effective_date<=now())
       AND (x.expire_date IS NULL OR x.expire_date>=now())
     ORDER BY x.is_primary DESC,x.id LIMIT 1
  ) ep ON true
  LEFT JOIN smom.mdm_piece p ON p.id=ep.piece_id AND p.deleted=0 AND p.status=1
 WHERE e.deleted=0 AND e.status=1 AND e.is_operator=1
   AND (e.emp_code=$1 OR e.rfid_card=$1)
 ORDER BY CASE WHEN e.emp_code=$1 THEN 0 ELSE 1 END,e.id LIMIT 1`, strings.TrimSpace(code)).
		Scan(&res.EmpID, &userID, &res.EmpCode, &res.EmpName, &matches, &pieceID, &res.PieceName)
	if err == pgx.ErrNoRows {
		return res, warnings, []string{"员工编码/RFID 未匹配到有效作业人员"}
	}
	if err != nil {
		return res, warnings, []string{"查询员工失败：" + dbx.FriendlyErr(err)}
	}
	if matches != 1 {
		blocks = append(blocks, fmt.Sprintf("员工匹配到 %d 条有效台账，必须唯一", matches))
	}
	if userID.Valid {
		res.EmpUserID = &userID.Int64
	} else {
		warnings = append(warnings, "员工没有关联系统 user_id")
	}
	if pieceID.Valid {
		res.PieceID = &pieceID.Int64
	}
	return res, warnings, blocks
}

func queryMoldingMolds(ctx context.Context, q moldingQuerier, check moldingCheck) ([]moldingMoldCandidate, error) {
	rows, err := q.Query(ctx, `WITH rel AS (
  SELECT mp.mold_id,COALESCE(min(mp.cavity_no),1)::int AS cavity_no
    FROM smom.mdm_mold_product mp
   WHERE mp.deleted=0 AND mp.status=1
     AND (mp.material_id=$1 OR mp.material_code=$2 OR mp.material_code=$3)
   GROUP BY mp.mold_id
)
SELECT m.id,m.mold_code,m.mold_name,COALESCE(m.cavity_count,1)::int,COALESCE(rel.cavity_no,1),
       COALESCE(occ.binds,'')='',COALESCE(occ.binds,''),
       (m.mold_code ILIKE '%XXX%' OR m.mold_name ILIKE '%补报%')
  FROM smom.mdm_mold m
  LEFT JOIN rel ON rel.mold_id=m.id
  LEFT JOIN LATERAL (
    SELECT string_agg(o.bind_no,', ' ORDER BY o.id) AS binds
      FROM smom.mes_molding_bind_order o
     WHERE o.deleted=0 AND o.release_time IS NULL
       AND o.bind_status IN ('MOLD_BOUND','BOUND') AND o.mold_id=m.id
  ) occ ON true
 WHERE m.deleted=0 AND m.is_scrap=0 AND m.status<>0
   AND (($4::bigint>0 AND m.id=$4) OR ($4=0 AND rel.mold_id IS NOT NULL))
 ORDER BY (m.id=$4) DESC,(COALESCE(occ.binds,'')='') DESC,
          (m.mold_code ILIKE '%XXX%' OR m.mold_name ILIKE '%补报%') ASC,m.mold_code`,
		check.MaterialID, check.MaterialCode, check.ProductCode, check.RequiredMoldID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []moldingMoldCandidate
	for rows.Next() {
		var item moldingMoldCandidate
		if err := rows.Scan(&item.ID, &item.Code, &item.Name, &item.Cavities, &item.CavityNo,
			&item.Free, &item.OccupiedBy, &item.Fallback); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func queryMoldingEquipment(ctx context.Context, q moldingQuerier, moldCode string) ([]moldingEquipmentCandidate, error) {
	rows, err := q.Query(ctx, `SELECT e.id,e.equipment_code,e.equipment_name,COALESCE(e.run_status,''),
       COALESCE(occ.binds,'')='',COALESCE(occ.binds,''),COALESCE(hist.uses,0)::int,
       (e.equipment_code ILIKE '%XXX%' OR e.equipment_name ILIKE '%补报%')
  FROM smom.eam_equipment e
  LEFT JOIN LATERAL (
    SELECT count(*) AS uses FROM smom.mes_molding_bind_order h
     WHERE h.deleted=0 AND h.mold_code=$1 AND h.equipment_id=e.id
  ) hist ON true
  LEFT JOIN LATERAL (
    SELECT string_agg(o.bind_no,', ' ORDER BY o.id) AS binds
      FROM smom.mes_molding_bind_order o
     WHERE o.deleted=0 AND o.release_time IS NULL
       AND o.bind_status IN ('MOLD_BOUND','BOUND') AND o.equipment_id=e.id
  ) occ ON true
 WHERE e.deleted=0 AND e.equipment_status='ACTIVE' AND e.equipment_type='FORMING'
 ORDER BY (COALESCE(occ.binds,'')='') DESC,
          (e.equipment_code ILIKE '%XXX%' OR e.equipment_name ILIKE '%补报%') ASC,
          (COALESCE(hist.uses,0)>0) DESC,COALESCE(hist.uses,0) DESC,e.equipment_code
 LIMIT 60`, moldCode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []moldingEquipmentCandidate
	for rows.Next() {
		var item moldingEquipmentCandidate
		if err := rows.Scan(&item.ID, &item.Code, &item.Name, &item.RunStatus, &item.Free,
			&item.OccupiedBy, &item.HistoryUses, &item.Fallback); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func selectMold(items []moldingMoldCandidate, requested string) (moldingMoldCandidate, error) {
	requested = strings.TrimSpace(requested)
	if requested != "" {
		for _, item := range items {
			if item.Code == requested {
				if !item.Free {
					return item, fmt.Errorf("模具 %s 正被 %s 占用", item.Code, item.OccupiedBy)
				}
				return item, nil
			}
		}
		return moldingMoldCandidate{}, fmt.Errorf("所选模具未关联当前料号或已停用")
	}
	for _, item := range items {
		if item.Free && !item.Fallback {
			return item, nil
		}
	}
	for _, item := range items {
		if item.Free {
			return item, nil
		}
	}
	return moldingMoldCandidate{}, fmt.Errorf("当前料号关联的模具都在占用中")
}

func selectEquipment(items []moldingEquipmentCandidate, requested string) (moldingEquipmentCandidate, error) {
	requested = strings.TrimSpace(requested)
	if requested != "" {
		for _, item := range items {
			if item.Code == requested {
				if !item.Free {
					return item, fmt.Errorf("设备 %s 正被 %s 占用", item.Code, item.OccupiedBy)
				}
				return item, nil
			}
		}
		return moldingEquipmentCandidate{}, fmt.Errorf("所选设备不是可用的成型设备")
	}
	for _, item := range items {
		if item.Free && !item.Fallback {
			return item, nil
		}
	}
	for _, item := range items {
		if item.Free {
			return item, nil
		}
	}
	return moldingEquipmentCandidate{}, fmt.Errorf("没有空闲的成型设备")
}

func resolveMoldingResources(ctx context.Context, q moldingQuerier, check moldingCheck, employee moldingResources, moldCode, equipmentCode string) (moldingResources, int, error) {
	resources := moldingResourcesForCheck(employee, check)
	if check.WorkstationID == 0 {
		return resources, 0, errors.New("当前成型任务没有工作站，无法调用 MES 报工接口")
	}
	molds, err := queryMoldingMolds(ctx, q, check)
	if err != nil {
		return resources, 0, fmt.Errorf("查询关联模具失败：%s", dbx.FriendlyErr(err))
	}
	if len(molds) == 0 {
		return resources, 0, errors.New("当前料号没有关联有效模具")
	}
	mold, err := selectMold(molds, moldCode)
	if err != nil {
		return resources, 0, err
	}
	resources.MoldID, resources.MoldCode, resources.MoldName = mold.ID, mold.Code, mold.Name
	resources.MoldCavities = mold.Cavities
	equipment, err := queryMoldingEquipment(ctx, q, mold.Code)
	if err != nil {
		return resources, 0, fmt.Errorf("查询成型设备失败：%s", dbx.FriendlyErr(err))
	}
	selected, err := selectEquipment(equipment, equipmentCode)
	if err != nil {
		return resources, 0, err
	}
	resources.EquipmentID, resources.EquipmentCode, resources.EquipmentName = selected.ID, selected.Code, selected.Name
	return resources, mold.CavityNo, nil
}

func moldingResourcesForCheck(resources moldingResources, check moldingCheck) moldingResources {
	resources.MaterialID, resources.MaterialCode, resources.ProductCode = check.MaterialID, check.MaterialCode, check.ProductCode
	resources.TaskID, resources.TaskNo, resources.WorkstationID = check.TaskID, check.TaskNo, check.WorkstationID
	return resources
}

func moldStatusEffective(status int) bool { return status != 0 }

func diagnoseMoldMiss(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, code string) string {
	var moldCode, moldName string
	var deleted, status, isScrap int
	err := q.QueryRow(ctx, `SELECT mold_code,mold_name,deleted,status,is_scrap
  FROM smom.mdm_mold
 WHERE (mold_code=$1 OR qr_code=$1 OR rfid_tag=$1)
 ORDER BY deleted,is_scrap,CASE WHEN status=0 THEN 1 ELSE 0 END,id LIMIT 1`, code).
		Scan(&moldCode, &moldName, &deleted, &status, &isScrap)
	if err == pgx.ErrNoRows {
		return "mdm_mold 里没有这个编码"
	}
	if err != nil {
		return "回查模具台账失败：" + dbx.FriendlyErr(err)
	}
	return fmt.Sprintf("模具 %s（%s）%s", moldCode, moldName, moldMissReason(deleted, status, isScrap))
}

func moldMissReason(deleted, status, isScrap int) string {
	switch {
	case deleted != 0:
		return fmt.Sprintf("已删除（deleted=%d）", deleted)
	case isScrap != 0:
		return fmt.Sprintf("已标记报废（is_scrap=%d）", isScrap)
	case !moldStatusEffective(status):
		return "已停用（status=0）"
	default:
		return fmt.Sprintf("状态异常（status=%d）", status)
	}
}

func queryMoldingChecks(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, serials []string, targetProcess string) ([]moldingCheck, error) {
	rows, err := q.Query(ctx, `WITH input AS (
  SELECT serial_no,ordinality::int AS input_order
    FROM unnest($1::text[]) WITH ORDINALITY AS x(serial_no,ordinality)
)
SELECT i.input_order,i.serial_no,COALESCE(sm.match_count,0)::int,
       COALESCE(sn.id,0),COALESCE(sn.wo_id,0),COALESCE(ft.id,0),COALESCE(ft.task_no,''),
       COALESCE(ft.wo_no,sn.wo_no,''),COALESCE(ft.process_name,''),
       COALESCE(sn.current_status,''),COALESCE(sn.quality_status,''),COALESCE(sn.pass_status,''),
       COALESCE(sn.is_locked,0)<>0,COALESCE(sn.lock_reason,''),
       COALESCE(current_process.process_name,t.process_name,''),
       COALESCE(direct_next_process.process_name,next_route_process.process_name,''),
       COALESCE(ft.material_id,0),COALESCE(ft.material_code,''),COALESCE(sn.product_code,''),
       COALESCE(ft.resolved_workstation_id,0),COALESCE(ft.required_mold_id,0),
       COALESCE(bp.exists_flag,false),COALESCE(rd.exists_flag,false),
       CASE
         WHEN COALESCE(sm.match_count,0)=0 THEN 'SERIAL_NO_NOT_EXISTS'
         WHEN sm.match_count>1 THEN 'SERIAL_NO_DUPLICATE'
         ELSE ''
       END AS error_code
  FROM input i
  LEFT JOIN LATERAL (
    SELECT count(*)::int AS match_count,min(id) AS serial_no_id
      FROM smom.mes_serial_no WHERE serial_no=i.serial_no AND deleted=0
  ) sm ON true
  LEFT JOIN smom.mes_serial_no sn ON sn.id=sm.serial_no_id
  LEFT JOIN smom.mes_process_task t ON t.id=sn.task_id AND t.deleted=0
  LEFT JOIN smom.edm_process current_process ON current_process.id=sn.current_process_id AND current_process.deleted=0
  LEFT JOIN smom.edm_process direct_next_process ON direct_next_process.id=sn.next_process_id AND direct_next_process.deleted=0
  LEFT JOIN LATERAL (
    SELECT next_rp.id,next_rp.process_id,next_rp.process_name
      FROM smom.edm_route_process current_rp
      CROSS JOIN LATERAL regexp_split_to_table(NULLIF(BTRIM(current_rp.next_process_ids),''), '\s*,\s*') next_id
      JOIN smom.edm_route_process next_rp ON next_rp.id::text=BTRIM(next_id)
       AND next_rp.deleted=0 AND next_rp.status=1
     WHERE current_rp.id=sn.route_process_id AND current_rp.deleted=0
     ORDER BY (next_rp.process_name ILIKE '%' || $2 || '%') DESC,next_rp.process_seq,next_rp.id
     LIMIT 1
  ) next_route_process ON true
  -- 数据库只找候选任务；是否能报工最终以 MES scan-code 为准。
  LEFT JOIN LATERAL (
    SELECT form_task.*,
           COALESCE(form_task.workstation_id,form_route_process.workstation_id,form_process.workstation_id,0) AS resolved_workstation_id
      FROM smom.mes_process_task form_task
      JOIN smom.edm_process form_process ON form_process.id=form_task.process_id
       AND form_process.process_type='FORMING' AND form_process.deleted=0
      LEFT JOIN smom.edm_route_process form_route_process ON form_route_process.id=form_task.route_process_id
       AND form_route_process.deleted=0
     WHERE form_task.deleted=0 AND form_task.wo_id=sn.wo_id
       AND form_process.process_name ILIKE '%' || $2 || '%'
     ORDER BY (form_task.id=sn.task_id) DESC,
              (form_task.process_id=sn.next_process_id) DESC NULLS LAST,
              (form_task.route_process_id=next_route_process.id) DESC NULLS LAST,
              (form_task.material_id=t.material_id OR form_task.material_code=t.material_code) DESC NULLS LAST,
              (form_task.route_id=sn.route_id) DESC,form_task.id DESC
     LIMIT 1
  ) ft ON true
  LEFT JOIN LATERAL (
    SELECT true AS exists_flag FROM smom.mes_molding_bind_product p
     WHERE p.serial_no_id=sn.id AND p.bind_status='ACTIVE' AND p.deleted=0 LIMIT 1
  ) bp ON true
  LEFT JOIN LATERAL (
    SELECT true AS exists_flag
      FROM smom.mes_production_report_detail d
      JOIN smom.mes_production_report p ON p.id=d.report_id AND p.deleted=0
      JOIN smom.mes_process_task rt ON rt.id=p.task_id AND rt.deleted=0
      JOIN smom.edm_process rp ON rp.id=rt.process_id AND rp.process_type='FORMING' AND rp.deleted=0
     WHERE d.serial_no=i.serial_no AND d.deleted=0 LIMIT 1
  ) rd ON true
 ORDER BY i.input_order`, serials, strings.TrimSpace(targetProcess))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	checks := make([]moldingCheck, 0, len(serials))
	for rows.Next() {
		var c moldingCheck
		if err := rows.Scan(&c.InputOrder, &c.SerialNo, &c.SerialMatchCount, &c.SerialNoID, &c.WoID,
			&c.TaskID, &c.TaskNo, &c.WoNo, &c.ProcessName,
			&c.CurrentStatus, &c.QualityStatus, &c.PassStatus, &c.Locked, &c.LockReason,
			&c.CurrentProcess, &c.NextProcess, &c.MaterialID, &c.MaterialCode, &c.ProductCode,
			&c.WorkstationID, &c.RequiredMoldID, &c.ExistingBind, &c.ExistingReport, &c.ErrorCode); err != nil {
			return nil, err
		}
		c.ErrorMessage = moldingErrorMessage(c.ErrorCode)
		validateMoldingState(&c, targetProcess)
		if c.ErrorCode == "" && c.TaskID == 0 {
			c.ErrorCode = "FORMING_TASK_NOT_FOUND"
			c.ErrorMessage = fmt.Sprintf("找不到同工单对应的 %s 任务", targetProcess)
		}
		checks = append(checks, c)
	}
	return checks, rows.Err()
}

var moldingRequiredTaskPattern = regexp.MustCompile(`【(TSK[A-Za-z0-9-]+)】.*模具.*不一致`)
var moldingRetryableMoldPattern = regexp.MustCompile(`模具.*(不一致|占用|使用中|闲置|状态)`)

type moldingProductScan struct {
	TaskID   int64  `json:"taskId"`
	TaskNo   string `json:"taskNo"`
	ScanType string `json:"scanType"`
	Product  struct {
		SerialNo string `json:"serialNo"`
	} `json:"productInfo"`
}

func scanMoldingPreview(ctx context.Context, client *http.Client, config smomauth.Config, check moldingCheck, resources moldingResources, cavityNo int) (moldingProductScan, error) {
	raw, err := postMoldingAPI(ctx, client, config, "/mes/molding-bind-order/scan-code", map[string]any{
		"taskId": nil, "moldCode": resources.MoldCode, "scanCode": check.SerialNo, "cavityNo": cavityNo,
		"empId": resources.EmpID, "teamId": nil, "workstationId": resources.WorkstationID,
	})
	if err != nil {
		return moldingProductScan{}, err
	}
	var result moldingProductScan
	if json.Unmarshal(raw, &result) != nil || result.TaskID <= 0 || result.Product.SerialNo != check.SerialNo || (result.ScanType != "" && result.ScanType != "PRODUCT") {
		return result, errors.New("MES 返回的条码扫码结果不完整")
	}
	return result, nil
}

func loadMoldingTask(ctx context.Context, q moldingQuerier, check moldingCheck, taskID int64, taskNo, targetProcess string) (moldingCheck, error) {
	var requiredMold pgtype.Int8
	err := q.QueryRow(ctx, `SELECT t.id,t.task_no,t.wo_no,t.process_name,t.material_id,t.material_code,
       COALESCE(t.workstation_id,rp.workstation_id,p.workstation_id,0),t.required_mold_id
  FROM smom.mes_process_task t
  JOIN smom.edm_process p ON p.id=t.process_id AND p.deleted=0 AND p.process_type='FORMING'
  LEFT JOIN smom.edm_route_process rp ON rp.id=t.route_process_id AND rp.deleted=0
 WHERE t.deleted=0 AND t.wo_id=$1 AND p.process_name ILIKE '%' || $4 || '%'
   AND (($2>0 AND t.id=$2) OR ($2=0 AND t.task_no=$3))
 ORDER BY t.id DESC LIMIT 1`, check.WoID, taskID, strings.TrimSpace(taskNo), strings.TrimSpace(targetProcess)).Scan(
		&check.TaskID, &check.TaskNo, &check.WoNo, &check.ProcessName, &check.MaterialID, &check.MaterialCode,
		&check.WorkstationID, &requiredMold)
	if err != nil {
		return check, errors.New("MES 已识别成型任务，但本地只读数据无法定位该任务")
	}
	check.RequiredMoldID = 0
	if requiredMold.Valid {
		check.RequiredMoldID = requiredMold.Int64
	}
	return check, nil
}

func scanMoldingCandidates(ctx context.Context, q moldingQuerier, client *http.Client, config smomauth.Config, check moldingCheck, employee moldingResources) (moldingResources, int, error) {
	molds, err := queryMoldingMolds(ctx, q, check)
	if err != nil {
		return moldingResources{}, 0, fmt.Errorf("查询关联模具失败：%s", dbx.FriendlyErr(err))
	}
	var lastErr error
	for _, mold := range molds {
		if !mold.Free {
			continue
		}
		resources, cavityNo, err := resolveMoldingResources(ctx, q, check, employee, mold.Code, "")
		if err != nil {
			lastErr = err
			continue
		}
		scan, err := scanMoldingPreview(ctx, client, config, check, resources, cavityNo)
		if err == nil {
			if scan.TaskID != check.TaskID {
				return resources, cavityNo, fmt.Errorf("MES 自动匹配任务 %d，与候选任务 %d 不一致", scan.TaskID, check.TaskID)
			}
			return resources, cavityNo, nil
		}
		lastErr = err
		if !moldingRetryableMoldPattern.MatchString(err.Error()) {
			return resources, cavityNo, err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("当前料号没有空闲的有效模具")
	}
	return moldingResources{}, 0, lastErr
}

func verifyMoldingPreview(ctx context.Context, q moldingQuerier, client *http.Client, config smomauth.Config, check moldingCheck, employee, resources moldingResources, cavityNo int, cfg platform.MoldingConfig) (moldingCheck, moldingResources, int, error) {
	if cfg.Mode == "mes-first" {
		resolved, cavity, err := mesFirstResolve(ctx, client, config, cfg, check, employee, resources.MoldCode)
		if err == nil {
			check.TaskID, check.TaskNo = resolved.TaskID, resolved.TaskNo
			check.MaterialID, check.MaterialCode = resolved.MaterialID, resolved.MaterialCode
		}
		return check, resolved, cavity, err
	}
	var err error
	if resources.MoldCode == "" || resources.EquipmentCode == "" {
		resources, cavityNo, err = resolveMoldingResources(ctx, q, check, employee, "", "")
		if err != nil {
			return check, resources, 0, err
		}
	}
	scan, scanErr := scanMoldingPreview(ctx, client, config, check, resources, cavityNo)
	if scanErr != nil {
		match := moldingRequiredTaskPattern.FindStringSubmatch(scanErr.Error())
		if len(match) != 2 {
			return check, resources, cavityNo, scanErr
		}
		check, err = loadMoldingTask(ctx, q, check, 0, match[1], check.ExpectedProcess)
	} else if scan.TaskID != check.TaskID {
		check, err = loadMoldingTask(ctx, q, check, scan.TaskID, scan.TaskNo, check.ExpectedProcess)
	} else {
		return check, resources, cavityNo, nil
	}
	if err != nil {
		return check, resources, cavityNo, err
	}
	resources, cavityNo, err = scanMoldingCandidates(ctx, q, client, config, check, employee)
	return check, resources, cavityNo, err
}

func HandleMoldingPreview(auth *smomauth.Store, client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			util.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
			return
		}
		var req moldingRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
			util.WriteJSON(w, 400, map[string]string{"error": "参数解析失败: " + err.Error()})
			return
		}
		serials, duplicates, err := parseMoldingSerials(req.Serials)
		if err != nil {
			util.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		cfg := platform.MoldingConfigSnapshot()
		if err := validateMoldingLookupInput(req); err != nil {
			util.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		config, loggedIn := auth.Config(r)
		if !loggedIn {
			util.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "请先登录 SMOM，再核对成型任务"})
			return
		}
		creds.FillCreds(&req.Params)
		ctx := r.Context()
		conn, _, _, cleanup, dbErr := dbx.DialAndConnect(req.Params)
		if cleanup != nil {
			// MES 优先会提前归还连接，退出时不能再次解锁。
			defer func() {
				if cleanup != nil {
					cleanup()
				}
			}()
		}
		var employee moldingResources
		var warnings, employeeBlocks []string
		if dbErr != nil || conn == nil {
			employeeBlocks = []string{"无法连接员工台账，未核实输入的员工编码"}
		} else if strings.TrimSpace(req.EmpCode) == "" {
			employeeBlocks = []string{"请输入员工编码"}
		} else {
			employee, warnings, employeeBlocks = queryMoldingEmployee(ctx, conn, strings.TrimSpace(req.EmpCode))
			if employee.EmpID <= 0 && len(employeeBlocks) == 0 {
				employeeBlocks = []string{"请核对员工编码"}
			}
		}
		targetProcess := cfg.TargetProcess
		var checks []moldingCheck
		if dbErr == nil && conn != nil {
			checks, dbErr = queryMoldingChecks(ctx, conn, serials, targetProcess)
		}
		if cleanup != nil && cfg.Mode == "mes-first" {
			cleanup()
			cleanup = nil
			conn = nil
		}
		if dbErr != nil {
			if cfg.Mode == "local-first" {
				util.WriteJSON(w, 500, map[string]string{"error": "本地台账查询失败：" + dbx.FriendlyErr(dbErr)})
				return
			}
			checks = make([]moldingCheck, len(serials))
			for i, serial := range serials {
				checks[i] = moldingCheck{InputOrder: i + 1, SerialNo: serial, ExpectedProcess: targetProcess, ErrorCode: "LEDGER_UNAVAILABLE", ErrorMessage: "本地台账不可用"}
			}
		}

		if cfg.Mode == "mes-first" && dbErr != nil {
			warnings = append(warnings, "条码台账不可用，继续由 MES 核对")
		}
		if duplicates > 0 {
			warnings = append(warnings, fmt.Sprintf("已自动忽略 %d 个重复条码", duplicates))
		}
		items := make([]moldingPlanItem, 0, len(checks))
		resourceCache := make(map[string]moldingPlanItem)
		ready := 0
		for index := range checks {
			if ctx.Err() != nil {
				return
			}
			check := checks[index]
			item := moldingPlanItem{Check: check}
			unresolved := unresolvedMoldingRequest(config, check.SerialNo)
			switch {
			case unresolved != nil:
				item.Error, item.Source = unresolved.Error(), "history"
			case cfg.Mode == "local-first" && check.ErrorCode != "":
				item.Error, item.Source = check.ErrorMessage, "ledger"
			case len(employeeBlocks) > 0:
				item.Error, item.Source = strings.Join(employeeBlocks, "；"), "ledger"
			default:
				key := fmt.Sprintf("%d|%s|%s|%d", check.MaterialID, check.MaterialCode, check.ProductCode, check.RequiredMoldID)
				if cached, ok := resourceCache[key]; ok {
					item.Resources = moldingResourcesForCheck(cached.Resources, check)
					item.CavityNo = cached.CavityNo
				}
				check, item.Resources, item.CavityNo, err = verifyMoldingPreview(ctx, conn, client, config, check, employee, item.Resources, item.CavityNo, cfg)
				if err != nil {
					item.Error, item.Source = err.Error(), "mes"
					if cfg.Mode == "local-first" {
						item.Source = "resource"
					}
				} else {
					finalKey := fmt.Sprintf("%d|%s|%s|%d", check.MaterialID, check.MaterialCode, check.ProductCode, check.RequiredMoldID)
					resourceCache[finalKey] = item
				}
				item.Check, checks[index] = check, check
				if item.Error == "" {
					ready++
				}
			}
			items = append(items, item)
		}
		canApply := ready > 0
		resp := map[string]any{
			"checks": checks, "items": items, "total": len(checks), "ready": ready,
			"failed": len(checks) - ready, "warnings": warnings, "canApply": canApply,
			"targetProcess": targetProcess, "mode": cfg.Mode,
		}
		if canApply {
			now := time.Now()
			id, err := newMoldingUUID()
			if err != nil {
				util.WriteJSON(w, 500, map[string]string{"error": "无法创建成型计划"})
				return
			}
			plan := &moldingPlan{
				ID:          "MP-" + id,
				Fingerprint: moldingFingerprint(serials, req), Items: items,
				ExpiresAt: now.Add(barcode.PlanTTL()), Config: cfg, BaseURL: config.BaseURL, TenantID: config.TenantID,
				LedgerTarget: moldingLedgerTarget(req.Params),
			}
			putMoldingPlan(plan)
			resp["planId"] = plan.ID
			resp["expiresAt"] = plan.ExpiresAt.Format("2006-01-02 15:04:05")
		}
		logx.LogInfo("成型批量预检：模式=%s 总数=%d，可执行=%d，失败=%d", cfg.Mode, len(checks), ready, len(checks)-ready)
		util.WriteJSON(w, 200, resp)
	}
}
