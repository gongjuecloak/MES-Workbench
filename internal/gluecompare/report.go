package gluecompare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
)

const reportAPI = "/report/go-view/data/get-by-sql"

func validStage(stage string) bool {
	switch stage {
	case "裁切", "预型", "成型", "胶合", "补磨", "涂装":
		return true
	}
	return false
}

// Only allowlisted stage names and a parsed date enter the fixed SELECT.
func reportQuery(day, stage string) (string, error) {
	if !validStage(stage) {
		return "", errors.New("工段无效")
	}
	d, err := time.Parse("2006-01-02", day)
	if err != nil || d.Year() < 1 || d.Year() > 9998 {
		return "", errors.New("业务日无效")
	}
	return fmt.Sprintf(dayQuery, d.Format("2006-01-02"), stage), nil
}

func readStageReport(ctx context.Context, client *http.Client, cfg smomauth.Config, day, stage string) (json.RawMessage, error) {
	if cfg.TenantID != "1" {
		return nil, errors.New("请使用工作台内网正式库")
	}
	sql, err := reportQuery(day, stage)
	if err != nil {
		return nil, err
	}
	raw, status, err := smomclient.Request(ctx, client, cfg, http.MethodPost, reportAPI, map[string]string{"sql": sql})
	if err != nil {
		code := status
		if cause := smomclient.AsBusinessError(err); cause != nil {
			code = cause.Code
		}
		switch code {
		case 401:
			return nil, errors.New("工作台内网登录已失效，请重新登录工作台")
		case 403:
			return nil, errors.New("当前工作台账号没有报表查询权限（403）")
		}
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("新 MES 报表查询超时，请单独重查")
		}
		if code == 0 {
			return nil, errors.New("新 MES 报表服务连接失败，请检查内网")
		}
		return nil, fmt.Errorf("新 MES 报表查询失败（%d），请核对服务和报表配置", code)
	}
	return decodeStageReport(raw, day, stage)
}

// PostgreSQL sum(numeric) preserves the scale of transfer quantities. Accept
// exact whole units (including 1.000), without rounding fractional units.
func units(raw json.RawMessage) (int64, bool) {
	var n json.Number
	if len(raw) == 0 || len(raw) > 48 || json.Unmarshal(raw, &n) != nil || n == "" || strings.ContainsAny(n.String(), "eE") {
		return 0, false
	}
	r, ok := new(big.Rat).SetString(n.String())
	if !ok || !r.IsInt() || r.Sign() < 0 || !r.Num().IsInt64() {
		return 0, false
	}
	return r.Num().Int64(), true
}

func decodeStageReport(raw []byte, day, stage string) (json.RawMessage, error) {
	var ds struct {
		Source []struct {
			Records json.RawMessage `json:"records"`
		} `json:"source"`
	}
	if json.Unmarshal(raw, &ds) != nil || len(ds.Source) != 1 {
		return nil, errors.New("新 MES 报表返回的汇总行数异常")
	}
	payload := bytes.TrimSpace(ds.Source[0].Records)
	if len(payload) > 0 && payload[0] == '"' {
		var s string
		if json.Unmarshal(payload, &s) != nil {
			return nil, errors.New("新 MES 报表内容无法解码")
		}
		payload = bytes.TrimSpace([]byte(s))
	}
	if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
		return nil, errors.New("新 MES 报表缺少 records 数据")
	}
	var data struct {
		Day        string                     `json:"day"`
		Stage      string                     `json:"stage"`
		Unfiltered *int                       `json:"raw_count"`
		Scope      string                     `json:"scope"`
		Rows       []json.RawMessage          `json:"rows"`
		Summary    []json.RawMessage          `json:"summary"`
		Total      map[string]json.RawMessage `json:"total"`
		Count      *int                       `json:"count"`
		Complete   bool                       `json:"complete"`
	}
	if err := json.Unmarshal(payload, &data); err != nil {
		var field *json.UnmarshalTypeError
		if errors.As(err, &field) {
			return nil, fmt.Errorf("新 MES 报表字段 %s 的类型不符（%s）", field.Field, field.Value)
		}
		return nil, fmt.Errorf("新 MES 报表内容不完整（%d 字节）", len(payload))
	}
	if data.Stage != stage {
		return nil, errors.New("新 MES 返回的工段与查询工段不符")
	}
	if data.Day != day {
		return nil, errors.New("新 MES 返回的业务日与查询日期不符")
	}
	if data.Count == nil || data.Rows == nil || data.Summary == nil {
		return nil, errors.New("新 MES 缺少行数、型号汇总或明细")
	}
	if *data.Count != len(data.Rows) {
		return nil, fmt.Errorf("新 MES 应有 %d 行，收到 %d 行", *data.Count, len(data.Rows))
	}
	if data.Unfiltered != nil && *data.Unfiltered < *data.Count {
		return nil, errors.New("明细数量超出有效流水")
	}
	if !data.Complete {
		return nil, fmt.Errorf("%s收拨工序或明细未通过校验 · %s", stage, data.Scope)
	}
	for _, dir := range []string{"IN", "OUT"} {
		q, ok := units(data.Total[dir])
		if !ok {
			return nil, fmt.Errorf("新 MES %s 汇总缺失或不是非负整件数", dir)
		}
		data.Total[dir] = json.RawMessage(strconv.FormatInt(q, 10))
	}
	return json.Marshal(data)
}

// Glue keeps the original workshop 49 rule. The single aggregate row avoids dataset row limits.
// Prefer the SN's own rule. If absent, match the complete issued sequence,
// requiring independent material evidence and rejecting conflicts.
const dayQuery = `SELECT snapshot AS records FROM (
 WITH bounds AS (
  SELECT timestamp '%[1]s 08:00:00' AT TIME ZONE 'Asia/Ho_Chi_Minh' AS lo,
         (timestamp '%[1]s 08:00:00'+interval '1 day') AT TIME ZONE 'Asia/Ho_Chi_Minh' AS hi
 ), stages(stage,ws,recv,send,recv_kind,send_kind) AS (
    VALUES ('裁切',NULL,204,204,'DISPATCH','DISPATCH'),
           ('预型',47,207,207,'INSPECTION','INSPECTION'),
           ('成型',48,252,254,'RECEIVE_ONLY','TRANSFER_ONLY'),
           ('胶合',49,269,256,'RECEIVE_ONLY','TRANSFER_ONLY'),
           ('补磨',50,274,258,'RECEIVE_ONLY','TRANSFER_ONLY'),
           ('涂装',52,275,262,'RECEIVE_ONLY','TRANSFER_ONLY')
 ), stations AS (
    SELECT src.id AS recv,dst.id AS send,
       CASE WHEN src.id=dst.id THEN split_part(split_part(src.process_name,'(',1),'（',1)||' · 收拨流水'
          ELSE '接收 '||src.id::text||' · 拨交 '||dst.id::text END AS scope
    FROM stages s
    JOIN smom.edm_process src ON src.id=s.recv AND src.tenant_id=1 AND src.deleted=0
      AND src.process_type::text=s.recv_kind AND (s.ws IS NULL OR s.ws=src.workshop_id)
    JOIN smom.edm_process dst ON dst.id=s.send AND dst.tenant_id=1 AND dst.deleted=0
      AND dst.process_type::text=s.send_kind AND (s.ws IS NULL OR s.ws=dst.workshop_id)
    WHERE s.stage='%[2]s'
 ), moves AS (
  SELECT 0 AS io,t.id,t.serial_no,t.wo_no,t.transfer_qty AS qty,
         t.receive_time,t.transfer_time,t.transfer_status,t.from_process_id,t.to_process_id,
         to_jsonb(t) AS fields
  FROM smom.mes_process_transfer t CROSS JOIN bounds b
  WHERE t.tenant_id=1 AND t.deleted=0 AND t.revoke_time IS NULL
   AND t.transfer_type='TRANSFER_IN' AND t.to_process_id=(SELECT recv FROM stations) AND t.transfer_status='1'
   AND t.receive_time>=b.lo AND t.receive_time<b.hi
  UNION ALL
  SELECT 1,t.id,t.serial_no,t.wo_no,t.transfer_qty,t.receive_time,t.transfer_time,
         t.transfer_status,t.from_process_id,t.to_process_id,to_jsonb(t)
  FROM smom.mes_process_transfer t CROSS JOIN bounds b
  WHERE t.tenant_id=1 AND t.deleted=0 AND t.revoke_time IS NULL
   AND t.transfer_type='TRANSFER_OUT' AND t.from_process_id=(SELECT send FROM stations) AND t.transfer_status IN ('0','1')
   AND t.transfer_time>=b.lo AND t.transfer_time<b.hi
 ), eligible AS (
  SELECT m.* FROM moves m
  WHERE CASE WHEN io=0 THEN NOT EXISTS (
   SELECT 1 FROM unnest(ARRAY['receiver_name','operator_name','emp_name','emp_ename','receiver_username','operator_username','username','user_name','account','creator_name']) AS keys(k)
   WHERE btrim(fields->>k) ~ '(^|[[:space:],，、\x3b；/])(王[赐賜锡錫]平|曾鑫)($|[[:space:],，、\x3b；/（(])'
      OR btrim(fields->>k) ~* '(^|[[:space:],，、\x3b；/（(])(zengxin|wangciping)($|[[:space:],，、\x3b；/）)])'
  ) ELSE btrim(COALESCE(NULLIF(fields->>'operator_name',''),fields->>'emp_name',''))
       !~ '(^|[[:space:],，、\x3b；/])(王[赐賜锡錫]平|曾鑫)($|[[:space:],，、\x3b；/（(])' END
 ), details AS (
  SELECT e.io,e.id::text AS id,e.serial_no::text AS sn,e.wo_no AS wo,
    e.qty,e.transfer_status AS st,
    floor(extract(epoch FROM e.receive_time)*1000)::bigint AS r,
    floor(extract(epoch FROM e.transfer_time)*1000)::bigint AS tr,
    f.process_name AS "from",p.process_name AS "to",
    coalesce(nullif(btrim(cr.rule_code),''),fallback.model,'编码规则未维护') AS model,
    CASE WHEN nullif(btrim(cr.rule_code),'') IS NULL THEN
      CASE WHEN fallback.model IS NOT NULL THEN '按系统流水号段匹配，已核对物料'
           WHEN fallback.conflict THEN '条码号段与物料等级或型号不一致，待核实'
           ELSE '缺少可唯一确认的编码规则' END
    END AS rule_note
  FROM eligible e
  LEFT JOIN smom.edm_process f ON f.tenant_id=1 AND f.id=e.from_process_id AND f.deleted=0
  LEFT JOIN smom.edm_process p ON p.tenant_id=1 AND p.id=e.to_process_id AND p.deleted=0
  LEFT JOIN LATERAL (
   SELECT s.generation_rule_id AS rid,s.material_id
   FROM smom.mes_serial_no s WHERE s.tenant_id=1 AND s.deleted=0 AND s.serial_no=e.serial_no
   ORDER BY (s.wo_no=e.wo_no) DESC NULLS LAST, s.id DESC LIMIT 1
  ) sn ON true
  LEFT JOIN smom.sys_code_rule cr ON cr.tenant_id=1 AND cr.deleted=0 AND cr.id=sn.rid
  LEFT JOIN LATERAL (
    SELECT CASE WHEN count(DISTINCT candidate.code)=1 AND bool_and(candidate.confirmed)
                     AND NOT bool_or(candidate.conflict) THEN min(candidate.code) END AS model,
           bool_or(candidate.conflict) AS conflict
    FROM (
      SELECT code,
       (proof.model_count>0 AND (proof.model_count<>1 OR proof.model<>code))
          OR coalesce(grade<>rule_grade,false) AS conflict,
       (proof.model_count=1 AND proof.model=code)
          OR coalesce((grade=rule_grade AND starts_with(code,material_model||'-')),false) AS confirmed
      FROM (
        SELECT btrim(r.rule_code) AS code, btrim(mat.material_model) AS material_model,
          substring(upper(btrim(r.rule_code)) FROM '^[^-]+-[^-]+-([A-Z])-') AS rule_grade,
          substring(upper(coalesce(to_jsonb(mat)->>'material_spec',to_jsonb(mat)->>'material_specification',
                                   to_jsonb(mat)->>'specification','')) FROM 'GRADE[[:space:]]*([A-Z])([,[:space:]]|$)') AS grade
        FROM smom.sys_code_seq u
        JOIN smom.sys_code_rule r ON r.id::text=coalesce(to_jsonb(u)->>'rule_id',to_jsonb(u)->>'code_rule_id',to_jsonb(u)->>'generation_rule_id')
          AND r.tenant_id=1 AND r.deleted=0 AND r.status::text='1' AND nullif(btrim(r.rule_code),'') IS NOT NULL
        JOIN smom.mdm_material mat ON mat.tenant_id=1 AND mat.id=sn.material_id AND mat.deleted=0
        CROSS JOIN LATERAL (
          SELECT regexp_replace(u.seg_merge,'_0+_?$','') AS prefix,
                 length(substring(u.seg_merge FROM '_(0+)_?$')) AS digits
        ) fmt
        WHERE sn.rid IS NULL AND coalesce(to_jsonb(u)->>'tenant_id','1')='1'
          AND coalesce(to_jsonb(u)->>'deleted','0')='0'
          AND u.seg_merge ~ '_0+_?$' AND length(fmt.prefix)>0
          AND starts_with(e.serial_no,fmt.prefix) AND length(e.serial_no)=length(fmt.prefix)+fmt.digits
          AND CASE WHEN right(e.serial_no,fmt.digits) ~ '^[0-9]+$'
                   THEN right(e.serial_no,fmt.digits)::numeric BETWEEN 1 AND u.current_seq END
      ) pool
      CROSS JOIN LATERAL (
        SELECT count(DISTINCT btrim(mr.rule_code)) AS model_count,min(btrim(mr.rule_code)) AS model
        FROM smom.mes_serial_no t JOIN smom.sys_code_rule mr
          ON mr.id=t.generation_rule_id AND mr.tenant_id=1 AND mr.deleted=0
        WHERE t.tenant_id=1 AND t.deleted=0 AND t.material_id=sn.material_id AND nullif(btrim(mr.rule_code),'') IS NOT NULL
      ) proof
    ) candidate
  ) fallback ON sn.rid IS NULL
 ), summary AS (
  SELECT model, sum(CASE WHEN io=0 THEN qty ELSE 0 END) AS "IN",
         sum(CASE WHEN io=1 THEN qty ELSE 0 END) AS "OUT" FROM details GROUP BY model
 ), checks AS (
 SELECT (SELECT count(*) FROM stations)=1
   AND NOT EXISTS (SELECT 1 FROM eligible WHERE serial_no IS NULL OR btrim(serial_no)='' OR qty IS NULL OR qty<=0 OR qty<>trunc(qty))
   AND (SELECT count(*) FROM eligible)=(SELECT count(*) FROM details) AS ready
)
 SELECT json_build_object(
 'day', '%[1]s', 'stage','%[2]s', 'complete', checks.ready,
 'scope', COALESCE((SELECT scope FROM stations),'请核对工段配置'),
 'raw_count', (SELECT count(*) FROM moves),
 'count', (SELECT count(*) FROM details),
 'rows', COALESCE((SELECT json_agg(d ORDER BY d.io,d.id) FROM details d),'[]'::json),
 'summary', COALESCE((SELECT json_agg(m ORDER BY m.model) FROM summary m),'[]'::json),
 'total', json_build_object('IN', COALESCE((SELECT sum(qty) FROM eligible WHERE io=0),0),
                            'OUT',COALESCE((SELECT sum(qty) FROM eligible WHERE io=1),0))
)::text AS snapshot FROM checks
) daily`
