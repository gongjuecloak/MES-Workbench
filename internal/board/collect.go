package board

// 采集逻辑：把 SMOM 的只读查询结果整理成 Payload。
//
// 两条硬约束：
//  1. 时区。库内是 UTC，越南本地 00:00–07:00 的数据在 UTC 里属于前一天。
//     所有按日聚合一律先 AT TIME ZONE 'Asia/Ho_Chi_Minh' 再取日期，
//     范围过滤则反过来用「本地零点转 timestamptz」保证能走索引。
//  2. 租户。索引都以 tenant_id 为前缀，任何查询漏掉它都会退化成全表扫。

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// VN 是看板统一的展示时区。
var VN = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Ho_Chi_Minh")
	if err != nil {
		return time.FixedZone("ICT", 7*3600)
	}
	return loc
}()

// Tenant 返回租户键，默认 1。
func Tenant() string {
	v := strings.TrimSpace(os.Getenv("MES_TENANT"))
	if v == "" {
		return "1"
	}
	if _, err := strconv.ParseInt(v, 10, 64); err != nil {
		return "1"
	}
	return v
}

// Querier 是 *pgx.Conn 的只读子集，测试里可以替换。
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// 本地某天的零点（返回 timestamptz），用于范围过滤。
const dayStart = `(($1::date - ($3::int - 1))::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh')`

// 本地某天的次日零点。
const dayEnd = `(($1::date + 1)::timestamp AT TIME ZONE 'Asia/Ho_Chi_Minh')`

// 把 timestamptz 折算成越南日期，用于 GROUP BY。
func localDate(col string) string {
	return `(` + col + ` AT TIME ZONE 'Asia/Ho_Chi_Minh')::date`
}

// sqlWIP 是工序在制 + 待接收的时点快照。
const sqlWIP = `
WITH lf AS (
  SELECT DISTINCT ON (f.serial_no) f.serial_no, f.process_id, f.process_name
  FROM smom.mes_serial_no_flow f
  WHERE f.tenant_id = {{T}} AND f.deleted = 0 AND f.is_last = 1
  ORDER BY f.serial_no, f.operation_time DESC
),
wip AS (
  SELECT COALESCE(NULLIF(p.process_code, ''), 'ID-' || COALESCE(lf.process_id::text, '?')) AS code,
         COALESCE(NULLIF(p.process_name, ''), NULLIF(lf.process_name, ''), '未登记工序') AS name,
         count(*)::bigint AS qty,
         (lf.process_id IS NULL OR p.id IS NULL) AS unknown
  FROM lf
  LEFT JOIN smom.edm_process p ON p.id = lf.process_id AND p.deleted = 0
  GROUP BY 1, 2, 4
),
pend AS (
  SELECT COALESCE(NULLIF(p.process_code, ''), 'ID-' || COALESCE(t.to_process_id::text, '?')) AS code,
         count(*)::bigint AS qty
  FROM smom.mes_process_transfer t
  LEFT JOIN smom.edm_process p ON p.id = t.to_process_id AND p.deleted = 0
  WHERE t.tenant_id = {{T}} AND t.deleted = 0 AND t.receive_time IS NULL
  GROUP BY 1
)
SELECT w.code, w.name, w.qty, COALESCE(pd.qty, 0) AS pending, w.unknown
FROM wip w
LEFT JOIN pend pd ON pd.code = w.code
ORDER BY w.qty DESC
`

// sqlWIPTotal 单独算总数：和工序分布同源，但不受工序名分组影响。
const sqlWIPTotal = `
SELECT count(*)::bigint FROM (
  SELECT DISTINCT ON (serial_no) serial_no
  FROM smom.mes_serial_no_flow
  WHERE tenant_id = {{T}} AND deleted = 0 AND is_last = 1
  ORDER BY serial_no, operation_time DESC
) t
`

// sqlMaterials 是在制型号分布（当前在制快照）。
const sqlMaterials = `
WITH lf AS (
  SELECT DISTINCT ON (serial_no) serial_no
  FROM smom.mes_serial_no_flow
  WHERE tenant_id = {{T}} AND deleted = 0 AND is_last = 1
  ORDER BY serial_no, operation_time DESC
)
SELECT COALESCE(NULLIF(s.material_code, ''), NULLIF(s.product_code, ''), '(未登记型号)') AS code,
       COALESCE(NULLIF(s.product_name, ''), '') AS name,
       count(*)::bigint AS qty
FROM lf
JOIN smom.mes_serial_no s ON s.serial_no = lf.serial_no AND s.deleted = 0
GROUP BY 1, 2
ORDER BY qty DESC
LIMIT $1
`

// sqlDaily 是近 N 天的事件聚合，一天一行，缺数据的日子补零。
var sqlDaily = `
WITH d AS (
  SELECT generate_series($1::date - ($3::int - 1), $1::date, '1 day')::date AS day
),
t AS (
  SELECT ` + localDate("transfer_time") + ` AS day,
         COALESCE(sum(transfer_qty), 0)::bigint     AS out_qty,
         count(*)::bigint                            AS out_rows
  FROM smom.mes_process_transfer
  WHERE tenant_id = {{T}} AND deleted = 0
    AND transfer_time >= ` + dayStart + `
    AND transfer_time <  ` + dayEnd + `
  GROUP BY 1
),
r AS (
  SELECT ` + localDate("receive_time") + ` AS day,
         COALESCE(sum(actual_receive_qty), 0)::bigint AS in_qty,
         count(*)::bigint                              AS in_rows
  FROM smom.mes_process_transfer
  WHERE tenant_id = {{T}} AND deleted = 0 AND receive_time IS NOT NULL
    AND receive_time >= ` + dayStart + `
    AND receive_time <  ` + dayEnd + `
  GROUP BY 1
),
i AS (
  SELECT ` + localDate("create_time") + ` AS day,
         COALESCE(sum(inspection_qty), 0)::bigint AS insp_qty,
         COALESCE(sum(qualed_qty), 0)::bigint      AS ok_qty,
         COALESCE(sum(unqualed_qty), 0)::bigint    AS ng_qty,
         count(*)::bigint                           AS tasks,
         count(*) FILTER (WHERE is_passed = 0)::bigint AS ng_tasks
  FROM smom.qms_process_inspection_task
  WHERE tenant_id = {{T}} AND deleted = 0
    AND create_time >= ` + dayStart + `
    AND create_time <  ` + dayEnd + `
  GROUP BY 1
)
SELECT to_char(d.day, 'YYYY-MM-DD') AS day,
       COALESCE(t.out_qty, 0), COALESCE(t.out_rows, 0),
       COALESCE(r.in_qty, 0),  COALESCE(r.in_rows, 0),
       COALESCE(i.insp_qty, 0), COALESCE(i.ok_qty, 0), COALESCE(i.ng_qty, 0),
       COALESCE(i.tasks, 0), COALESCE(i.ng_tasks, 0)
FROM d
LEFT JOIN t ON t.day = d.day
LEFT JOIN r ON r.day = d.day
LEFT JOIN i ON i.day = d.day
ORDER BY d.day
`

// sqlDailyStages 是近 N 天按工序的事件量。
var sqlDailyStages = `
WITH o AS (
  SELECT ` + localDate("t.transfer_time") + ` AS day,
         COALESCE(NULLIF(p.process_code, ''), 'ID-' || COALESCE(t.from_process_id::text, '?')) AS code,
         COALESCE(sum(t.transfer_qty), 0)::bigint AS qty
  FROM smom.mes_process_transfer t
  LEFT JOIN smom.edm_process p ON p.id = t.from_process_id AND p.deleted = 0
  WHERE t.tenant_id = {{T}} AND t.deleted = 0
    AND t.transfer_time >= ` + dayStart + `
    AND t.transfer_time <  ` + dayEnd + `
  GROUP BY 1, 2
),
i AS (
  SELECT ` + localDate("t.receive_time") + ` AS day,
         COALESCE(NULLIF(p.process_code, ''), 'ID-' || COALESCE(t.to_process_id::text, '?')) AS code,
         COALESCE(sum(t.actual_receive_qty), 0)::bigint AS qty
  FROM smom.mes_process_transfer t
  LEFT JOIN smom.edm_process p ON p.id = t.to_process_id AND p.deleted = 0
  WHERE t.tenant_id = {{T}} AND t.deleted = 0 AND t.receive_time IS NOT NULL
    AND t.receive_time >= ` + dayStart + `
    AND t.receive_time <  ` + dayEnd + `
  GROUP BY 1, 2
),
q AS (
  SELECT ` + localDate("t.create_time") + ` AS day,
         COALESCE(NULLIF(p.process_code, ''), 'ID-' || COALESCE(t.process_id::text, '?')) AS code,
         COALESCE(sum(t.inspection_qty), 0)::bigint AS qty
  FROM smom.qms_process_inspection_task t
  LEFT JOIN smom.edm_process p ON p.id = t.process_id AND p.deleted = 0
  WHERE t.tenant_id = {{T}} AND t.deleted = 0
    AND t.create_time >= ` + dayStart + `
    AND t.create_time <  ` + dayEnd + `
  GROUP BY 1, 2
),
k AS (
  SELECT day, code FROM o
  UNION SELECT day, code FROM i
  UNION SELECT day, code FROM q
)
SELECT to_char(k.day, 'YYYY-MM-DD'), k.code,
       COALESCE(o.qty, 0), COALESCE(i.qty, 0), COALESCE(q.qty, 0)
FROM k
LEFT JOIN o ON o.day = k.day AND o.code = k.code
LEFT JOIN i ON i.day = k.day AND i.code = k.code
LEFT JOIN q ON q.day = k.day AND q.code = k.code
ORDER BY k.day, k.code
`

// sqlTransfers 取近 N 天的拨出接收明细。
var sqlTransfers = `
SELECT COALESCE(t.transfer_no, ''),
       COALESCE(t.serial_no, ''),
       COALESCE(NULLIF(pf.process_name, ''), '—'),
       COALESCE(NULLIF(pt.process_name, ''), '—'),
       COALESCE(t.transfer_qty, 0)::bigint,
       COALESCE(t.actual_receive_qty, 0)::bigint,
       to_char(` + localDate("t.transfer_time") + `, 'YYYY-MM-DD'),
       to_char(t.transfer_time AT TIME ZONE 'Asia/Ho_Chi_Minh', 'HH24:MI:SS'),
       COALESCE(to_char(t.receive_time AT TIME ZONE 'Asia/Ho_Chi_Minh', 'HH24:MI:SS'), ''),
       COALESCE(t.transfer_status, ''),
       COALESCE(NULLIF(t.receiver_name, ''), NULLIF(t.emp_name, ''), ''),
       COALESCE(t.is_qualified, 0)::int
FROM smom.mes_process_transfer t
LEFT JOIN smom.edm_process pf ON pf.id = t.from_process_id AND pf.deleted = 0
LEFT JOIN smom.edm_process pt ON pt.id = t.to_process_id   AND pt.deleted = 0
WHERE t.tenant_id = {{T}} AND t.deleted = 0
  AND t.transfer_time >= ` + dayStart + `
  AND t.transfer_time <  ` + dayEnd + `
ORDER BY t.transfer_time DESC
LIMIT $2
`

// sqlInspections 取近 N 天的检验明细。
var sqlInspections = `
SELECT COALESCE(t.task_no, ''),
       COALESCE(t.serial_no, ''),
       COALESCE(NULLIF(t.process_name, ''), NULLIF(p.process_name, ''), '—'),
       COALESCE(t.inspection_qty, 0)::bigint,
       COALESCE(t.qualed_qty, 0)::bigint,
       COALESCE(t.unqualed_qty, 0)::bigint,
       to_char(` + localDate("t.create_time") + `, 'YYYY-MM-DD'),
       to_char(t.create_time AT TIME ZONE 'Asia/Ho_Chi_Minh', 'HH24:MI:SS'),
       COALESCE(NULLIF(t.inspection_result, ''), CASE WHEN t.is_passed = 1 THEN 'OK' ELSE 'NG' END),
       COALESCE(NULLIF(t.inspector_name, ''), '')
FROM smom.qms_process_inspection_task t
LEFT JOIN smom.edm_process p ON p.id = t.process_id AND p.deleted = 0
WHERE t.tenant_id = {{T}} AND t.deleted = 0
  AND t.create_time >= ` + dayStart + `
  AND t.create_time <  ` + dayEnd + `
ORDER BY t.create_time DESC
LIMIT $2
`

// Options 控制采集范围。
type Options struct {
	Days          int // 日聚合覆盖天数（含今天）
	DetailDays    int // 明细覆盖天数（含今天）
	TransferLimit int
	InspectLimit  int
	MaterialLimit int
	Host          string // 仅用于写入 payload 供展示
}

// DefaultOptions 是看板默认口径。
func DefaultOptions() Options {
	return Options{Days: 7, DetailDays: 3, TransferLimit: 300, InspectLimit: 200, MaterialLimit: 24}
}

// Collect 执行全部只读查询，任何单表失败都降级为 warning，不让整份数据作废。
func Collect(ctx context.Context, q Querier, opt Options) (*Payload, error) {
	if opt.Days < 1 {
		opt.Days = 7
	}
	if opt.DetailDays < 1 {
		opt.DetailDays = 3
	}
	start := time.Now()
	tid := Tenant()
	prepare := func(sql string) string { return strings.ReplaceAll(sql, "{{T}}", tid) }

	// 以越南时区的今天为锚点
	now := time.Now().In(VN)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, VN)
	todayStr := today.Format("2006-01-02")

	p := &Payload{
		Host:   opt.Host,
		Tenant: tid,
		Days:   opt.Days,
		Daily:  map[string]*Day{},
	}

	warn := func(what string, err error) {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s: %v", what, err))
	}

	// ---- 时点快照 ----
	if err := q.QueryRow(ctx, prepare(sqlWIPTotal)).Scan(&p.Snapshot.WIPTotal); err != nil {
		warn("在制总数", err)
	}

	if rows, err := q.Query(ctx, prepare(sqlWIP)); err != nil {
		warn("工序在制", err)
	} else {
		for rows.Next() {
			var s Stage
			if err := rows.Scan(&s.Code, &s.Name, &s.WIP, &s.Pending, &s.Unknown); err != nil {
				warn("工序在制读取", err)
				break
			}
			p.Snapshot.Stages = append(p.Snapshot.Stages, s)
		}
		rows.Close()
	}

	if rows, err := q.Query(ctx, prepare(sqlMaterials), opt.MaterialLimit); err != nil {
		warn("型号分布", err)
	} else {
		for rows.Next() {
			var m Material
			if err := rows.Scan(&m.Code, &m.Name, &m.Qty); err != nil {
				warn("型号分布读取", err)
				break
			}
			p.Snapshot.Materials = append(p.Snapshot.Materials, m)
		}
		rows.Close()
	}

	// ---- 日聚合（近 opt.Days 天）----
	days, detailFrom := window(today, opt)

	// 补齐所有日期，保证前端切片时不会遇到空洞
	for _, d := range days {
		p.Daily[d] = &Day{Date: d}
	}
	p.Dates = days

	if rows, err := q.Query(ctx, prepare(sqlDaily), todayStr, 0, opt.Days); err != nil {
		warn("日汇总", err)
	} else {
		for rows.Next() {
			var d Day
			if err := rows.Scan(&d.Date, &d.OutQty, &d.OutRows, &d.InQty, &d.InRows,
				&d.InspectQty, &d.OkQty, &d.NgQty, &d.InspectTasks, &d.NgTasks); err != nil {
				warn("日汇总读取", err)
				break
			}
			if cur, ok := p.Daily[d.Date]; ok {
				d.Stages = cur.Stages
				p.Daily[d.Date] = &d
			}
		}
		rows.Close()
	}

	if rows, err := q.Query(ctx, prepare(sqlDailyStages), todayStr, 0, opt.Days); err != nil {
		warn("工序日聚合", err)
	} else {
		for rows.Next() {
			var day string
			var ds DayStage
			if err := rows.Scan(&day, &ds.Code, &ds.Out, &ds.In, &ds.Inspect); err != nil {
				warn("工序日聚合读取", err)
				break
			}
			if cur, ok := p.Daily[day]; ok {
				cur.Stages = append(cur.Stages, ds)
			}
		}
		rows.Close()
	}

	// ---- 明细（近 opt.DetailDays 天）----
	if rows, err := q.Query(ctx, prepare(sqlTransfers), detailFrom, opt.TransferLimit); err != nil {
		warn("拨出接收明细", err)
	} else {
		for rows.Next() {
			var t Transfer
			if err := rows.Scan(&t.TransferNo, &t.SerialNo, &t.FromName, &t.ToName,
				&t.Qty, &t.RecvQty, &t.Date, &t.Time, &t.RecvTime,
				&t.Status, &t.EmpName, &t.Qualified); err != nil {
				warn("拨出接收明细读取", err)
				break
			}
			p.Transfers = append(p.Transfers, t)
		}
		rows.Close()
	}

	if rows, err := q.Query(ctx, prepare(sqlInspections), detailFrom, opt.InspectLimit); err != nil {
		warn("检验明细", err)
	} else {
		for rows.Next() {
			var i Inspection
			if err := rows.Scan(&i.TaskNo, &i.SerialNo, &i.ProcessName,
				&i.InspectQty, &i.QualedQty, &i.UnqualedQty,
				&i.Date, &i.Time, &i.Result, &i.EmpName); err != nil {
				warn("检验明细读取", err)
				break
			}
			p.Inspections = append(p.Inspections, i)
		}
		rows.Close()
	}

	sort.SliceStable(p.Snapshot.Stages, func(i, j int) bool {
		a, b := p.Snapshot.Stages[i], p.Snapshot.Stages[j]
		if a.Unknown != b.Unknown {
			return !a.Unknown
		}
		return a.WIP > b.WIP
	})

	p.GeneratedAt = time.Now().In(VN).Format("2006-01-02 15:04:05")
	p.CollectedMS = time.Since(start).Milliseconds()
	return p, nil
}

// window 返回日聚合的日期列表（升序）与明细查询的起始日。
func window(today time.Time, opt Options) (days []string, detailFrom string) {
	for i := opt.Days - 1; i >= 0; i-- {
		days = append(days, today.AddDate(0, 0, -i).Format("2006-01-02"))
	}
	return days, today.AddDate(0, 0, -(opt.DetailDays - 1)).Format("2006-01-02")
}
