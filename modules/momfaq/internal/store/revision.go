package store

import (
	"database/sql"
	"time"
)

// Revision 一条历史版本元数据。正文快照在 file_path 指向的 Markdown 里。
type Revision struct {
	ID          int64  `json:"id"`
	VersionNo   int    `json:"versionNo"`
	ItemID      string `json:"itemId"`
	Lang        string `json:"lang"`
	Actor       string `json:"actor,omitempty"`
	Role        string `json:"role,omitempty"`
	CreatedAt   string `json:"createdAt"`
	Summary     string `json:"summary,omitempty"`
	ContentHash string `json:"contentHash"`
	FilePath    string `json:"filePath"`
	Bytes       int64  `json:"bytes"`
	Kind        string `json:"kind"`
	Snapshot    string `json:"snapshot,omitempty"`
}

// RevisionFilter 历史列表筛选条件。
type RevisionFilter struct {
	ItemID string
	Lang   string
	Kind   string
	Limit  int
	Offset int
}

// ListRevisions 按版本号倒序列出历史版本。
func (s *Store) ListRevisions(f RevisionFilter) ([]Revision, int, error) {
	where := ` WHERE 1=1`
	args := []any{}
	if f.ItemID != "" {
		where += ` AND item_id = ?`
		args = append(args, f.ItemID)
	}
	if f.Lang != "" {
		where += ` AND lang = ?`
		args = append(args, f.Lang)
	}
	if f.Kind != "" {
		where += ` AND kind = ?`
		args = append(args, f.Kind)
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM revisions`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	q := `SELECT id, version_no, item_id, lang, actor, role, created_at, summary, content_hash, file_path, bytes, kind, snapshot
		FROM revisions` + where + ` ORDER BY created_at DESC, version_no DESC LIMIT ? OFFSET ?`
	rows, err := s.db.Query(q, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Revision{}
	for rows.Next() {
		var r Revision
		if err := rows.Scan(&r.ID, &r.VersionNo, &r.ItemID, &r.Lang, &r.Actor, &r.Role,
			&r.CreatedAt, &r.Summary, &r.ContentHash, &r.FilePath, &r.Bytes, &r.Kind, &r.Snapshot); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// GetRevision 按 ID 读取单条版本。
func (s *Store) GetRevision(id int64) (*Revision, error) {
	var r Revision
	err := s.db.QueryRow(`SELECT id, version_no, item_id, lang, actor, role, created_at, summary,
		content_hash, file_path, bytes, kind, snapshot FROM revisions WHERE id=?`, id).
		Scan(&r.ID, &r.VersionNo, &r.ItemID, &r.Lang, &r.Actor, &r.Role,
			&r.CreatedAt, &r.Summary, &r.ContentHash, &r.FilePath, &r.Bytes, &r.Kind, &r.Snapshot)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &r, err
}

// LegacySnapshot 从磁盘快照回填历史时使用的中间结构。
type LegacySnapshot struct {
	Name     string
	At       string
	Actor    string
	Role     string
	FilePath string // 相对 history 根
	ItemID   string
	Lang     string
	Bytes    int64
	Hash     string
	Version  int
}

// AppendLegacyRevision 回填一条历史快照记录（幂等：同 file_path 已存在则跳过）。
func (s *Store) AppendLegacyRevision(m Revision) (bool, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM revisions WHERE item_id=? AND lang=? AND file_path=?`,
		m.ItemID, m.Lang, m.FilePath).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	_, err := s.db.Exec(`INSERT INTO revisions
		(version_no, item_id, lang, actor, role, created_at, summary, content_hash, file_path, bytes, kind, snapshot)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.VersionNo, m.ItemID, m.Lang, m.Actor, m.Role, m.CreatedAt, m.Summary,
		m.ContentHash, m.FilePath, m.Bytes, m.Kind, m.Snapshot)
	return err == nil, err
}

// RevisionVersionOf 读取某条知识某语种的当前已登记版本号。
func (s *Store) RevisionVersionOf(itemID, lang string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COALESCE(MAX(version_no),0) FROM revisions WHERE item_id=? AND lang=?`, itemID, lang).Scan(&n)
	return n, err
}

// SaveLog 一次保存操作日志。
type SaveLog struct {
	ID           int64  `json:"id"`
	Op           string `json:"op"`
	Actor        string `json:"actor,omitempty"`
	Role         string `json:"role,omitempty"`
	StartedAt    string `json:"startedAt"`
	FinishedAt   string `json:"finishedAt,omitempty"`
	Status       string `json:"status"`
	Attempt      int    `json:"attempt"`
	FilesWritten int    `json:"filesWritten"`
	Items        int    `json:"items"`
	Bytes        int64  `json:"bytes"`
	Error        string `json:"error,omitempty"`
	Summary      string `json:"summary,omitempty"`
	Journal      string `json:"journal,omitempty"`
}

// AddSaveLogOutsideTx 在事务之外记录失败日志（失败也要留痕）。
func (s *Store) AddSaveLogOutsideTx(m SaveLog) (int64, error) {
	if m.StartedAt == "" {
		m.StartedAt = time.Now().Format(time.RFC3339)
	}
	res, err := s.db.Exec(`INSERT INTO save_logs
		(op, actor, role, started_at, finished_at, status, attempt, files_written, items, bytes, error, summary, journal)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.Op, m.Actor, m.Role, m.StartedAt, m.FinishedAt, m.Status, m.Attempt,
		m.FilesWritten, m.Items, m.Bytes, m.Error, m.Summary, m.Journal)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListSaveLogs 读取最近的保存日志。
func (s *Store) ListSaveLogs(limit int) ([]SaveLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, op, actor, role, started_at, finished_at, status, attempt,
		files_written, items, bytes, error, summary, journal FROM save_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SaveLog{}
	for rows.Next() {
		var m SaveLog
		if err := rows.Scan(&m.ID, &m.Op, &m.Actor, &m.Role, &m.StartedAt, &m.FinishedAt, &m.Status,
			&m.Attempt, &m.FilesWritten, &m.Items, &m.Bytes, &m.Error, &m.Summary, &m.Journal); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PendingSaves 返回上次异常退出时没有收尾的保存（用于启动恢复）。
func (s *Store) PendingSaves() ([]SaveLog, error) {
	rows, err := s.db.Query(`SELECT id, op, actor, role, started_at, finished_at, status, attempt,
		files_written, items, bytes, error, summary, journal FROM save_logs WHERE status='pending' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SaveLog{}
	for rows.Next() {
		var m SaveLog
		if err := rows.Scan(&m.ID, &m.Op, &m.Actor, &m.Role, &m.StartedAt, &m.FinishedAt, &m.Status,
			&m.Attempt, &m.FilesWritten, &m.Items, &m.Bytes, &m.Error, &m.Summary, &m.Journal); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// FinishSaveLog 更新保存日志的收尾状态。
func (s *Store) FinishSaveLog(id int64, status, errMsg string, files int, bytes int64, attempt int) error {
	// 成功收尾后清掉 journal 路径：目录已被删除，留着会误导排障。
	_, err := s.db.Exec(`UPDATE save_logs SET status=?, error=?, files_written=?, bytes=?, attempt=?,
		finished_at=?, journal=CASE WHEN ?='ok' THEN '' ELSE journal END WHERE id=?`,
		status, errMsg, files, bytes, attempt, time.Now().Format(time.RFC3339), status, id)
	return err
}

// IsSnapshotReferenced 判断某个历史快照目录是否仍被版本记录引用。
// 被引用的快照永远不能清理——历史只追加，不删除。
func (s *Store) IsSnapshotReferenced(snapshot string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM revisions WHERE snapshot=?`, snapshot).Scan(&n)
	return n > 0, err
}

// RevisionVersionMap 返回每条知识每个语种已登记的最大版本号。
func (s *Store) RevisionVersionMap() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT item_id, lang, MAX(version_no) FROM revisions GROUP BY item_id, lang`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id, lang string
		var n int
		if err := rows.Scan(&id, &lang, &n); err != nil {
			return nil, err
		}
		out[id+"/"+lang] = n
	}
	return out, rows.Err()
}
