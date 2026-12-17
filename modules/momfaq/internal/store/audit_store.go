package store

import "time"

// AuditRow 一条操作审计。审计的事实来源是 SQLite；audit.log 只是可移植副本。
type AuditRow struct {
	ID     int64  `json:"id"`
	Time   string `json:"time"`
	User   string `json:"user"`
	Role   string `json:"role"`
	Act    string `json:"act"`
	Detail string `json:"detail"`
}

// AddAudit 写入一条审计。
func (s *Store) AddAudit(user, role, act, detail string) error {
	_, err := s.db.Exec(`INSERT INTO audit_events(ts, user, role, act, detail) VALUES(?,?,?,?,?)`,
		time.Now().Format("2006-01-02 15:04:05"), user, role, act, detail)
	return err
}

// Audits 读取最近的审计记录（新的在前）。
func (s *Store) Audits(limit int, keyword string) ([]AuditRow, error) {
	if limit <= 0 || limit > 2000 {
		limit = 400
	}
	q := `SELECT id, ts, user, role, act, detail FROM audit_events`
	args := []any{}
	if keyword != "" {
		q += ` WHERE act LIKE ? OR detail LIKE ? OR user LIKE ?`
		kw := "%" + keyword + "%"
		args = append(args, kw, kw, kw)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditRow{}
	for rows.Next() {
		var r AuditRow
		if err := rows.Scan(&r.ID, &r.Time, &r.User, &r.Role, &r.Act, &r.Detail); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AllAudits 读取全部审计（CSV 导出用，按时间正序）。
func (s *Store) AllAudits() ([]AuditRow, error) {
	rows, err := s.db.Query(`SELECT id, ts, user, role, act, detail FROM audit_events ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditRow{}
	for rows.Next() {
		var r AuditRow
		if err := rows.Scan(&r.ID, &r.Time, &r.User, &r.Role, &r.Act, &r.Detail); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AuditCount 审计条数（迁移判断用）。
func (s *Store) AuditCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM audit_events`).Scan(&n)
	return n, err
}

// ImportAuditIfEmpty 首次启动时把旧 audit.log 导入库；已有记录则跳过。
func (s *Store) ImportAuditIfEmpty(rows []AuditRow) (int, error) {
	n, err := s.AuditCount()
	if err != nil || n > 0 || len(rows) == 0 {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`INSERT INTO audit_events(ts, user, role, act, detail) VALUES(?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	count := 0
	for _, r := range rows {
		if _, err := stmt.Exec(r.Time, r.User, r.Role, r.Act, r.Detail); err != nil {
			return count, err
		}
		count++
	}
	return count, tx.Commit()
}
