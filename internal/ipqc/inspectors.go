package ipqc

// 检验员兜底名单。
//
// SMOM 的 /mes/serial-no/emp-piece/list 是按「工序 → 计件工种 → 人员」算出来的，
// 现场很多工序没有配这份关系（例如 PROC-210 膠合品檢），接口直接返回空数组，
// 页面上就变成「没有可选检验员」，过站无法继续。
// 而 SMOM 后台又没有方便的维护入口，因此这里直接读库：把在册的品檢員全部列出来，
// 让操作员自己选人。查库失败仍按原样返回空，不阻断页面。

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/smomauth"
)

const (
	inspectorQueryTimeout = 3 * time.Second
	inspectorCacheTTL     = 10 * time.Minute
	inspectorPieceCode    = "QC000" // 品檢員
)

const inspectorSQL = `
SELECT e.id, COALESCE(e.emp_code, ''), COALESCE(e.emp_name, ''),
       pc.id, COALESCE(pc.piece_code, ''), COALESCE(pc.piece_name, '')
FROM smom.mdm_emp_piece ep
JOIN smom.mdm_emp e ON e.id = ep.emp_id AND e.deleted = 0 AND e.status = 1
JOIN smom.mdm_piece pc ON pc.id = ep.piece_id AND pc.deleted = 0
WHERE ep.tenant_id = $1 AND ep.deleted = 0 AND ep.status = 1
  AND pc.piece_code = $2
ORDER BY e.id`

type inspectorCacheEntry struct {
	items []responsibility
	at    time.Time
}

var inspectorCache sync.Map // tenant -> inspectorCacheEntry

// fallbackInspectors 返回在册品檢員，供工序没配「计件工种」时兜底。
func (s *server) fallbackInspectors(ctx context.Context, config smomauth.Config) []responsibility {
	tenant := int64(1)
	if value, err := strconv.ParseInt(strings.TrimSpace(config.TenantID), 10, 64); err == nil && value > 0 {
		tenant = value
	}
	if cached, ok := inspectorCache.Load(tenant); ok {
		entry := cached.(inspectorCacheEntry)
		if time.Since(entry.at) < inspectorCacheTTL {
			return entry.items
		}
	}
	if ctx.Err() != nil || weightDBBlocked() {
		return nil
	}
	ap := model.APIParams{UseSaved: true}
	creds.FillCreds(&ap)
	if strings.TrimSpace(ap.DSN) == "" && strings.TrimSpace(ap.Host) == "" {
		return nil
	}
	conn, _, _, release, err := dbx.DialAndConnect(ap)
	if err != nil {
		markWeightDBBlocked()
		s.logWeightIssue("检验员兜底名单取不到：数据库连接不可用")
		return nil
	}
	defer release()
	queryCtx, cancel := context.WithTimeout(ctx, inspectorQueryTimeout)
	defer cancel()

	rows, err := conn.Query(queryCtx, inspectorSQL, tenant, inspectorPieceCode)
	if err != nil {
		s.logWeightIssue("检验员兜底名单查询失败：" + dbx.FriendlyErr(err))
		return nil
	}
	defer rows.Close()

	items := make([]responsibility, 0, 16)
	for rows.Next() {
		var empID, pieceID int64
		var empCode, empName, pieceCode, pieceName string
		if err := rows.Scan(&empID, &empCode, &empName, &pieceID, &pieceCode, &pieceName); err != nil {
			s.logWeightIssue("检验员兜底名单读取失败：" + dbx.FriendlyErr(err))
			return nil
		}
		id, piece := empID, pieceID
		items = append(items, responsibility{
			EmpID:     &id,
			EmpCode:   empCode,
			EmpName:   empName,
			PieceID:   &piece,
			PieceCode: pieceCode,
			PieceName: pieceName,
		})
	}
	if err := rows.Err(); err != nil {
		s.logWeightIssue("检验员兜底名单遍历失败：" + dbx.FriendlyErr(err))
		return nil
	}
	inspectorCache.Store(tenant, inspectorCacheEntry{items: items, at: time.Now()})
	return items
}
