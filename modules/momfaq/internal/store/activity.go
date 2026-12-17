package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Activity 一条知识活动事件：Wiki「最近更改」的事实来源。
//
// 它刻意与 audit.log 分开：
//   - audit 记录「谁调了什么接口」，给管理员排查用；
//   - activity 记录「哪条知识发生了什么变化」，给所有人看最近更改用。
type Activity struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"` // create|edit|delete|restore|translate|review|publish|category|tag
	ItemID    string `json:"itemId"`
	Lang      string `json:"lang"`
	Actor     string `json:"actor"`
	Role      string `json:"role,omitempty"`
	Summary   string `json:"summary,omitempty"`
	Minor     bool   `json:"minor"`
	Q         string `json:"q"`        // 事件发生时的标题快照：条目被删/改名后仍能显示
	Category  string `json:"category"` // 同上，分类快照
	CreatedAt string `json:"createdAt"`
}

// ActivityFilter 最近更改的筛选条件。零值表示不限制。
type ActivityFilter struct {
	ItemID     string
	Actor      string
	Lang       string
	Category   string
	Type       string
	SinceUnix  int64 // 秒；0 = 不限
	UntilUnix  int64
	IncludeMin bool // 是否包含「微小修改」
	Limit      int
}

// AddActivities 批量写入事件（一次保存可能产生多条）。
func (s *Store) AddActivities(evs []Activity) error {
	if len(evs) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`INSERT INTO activity_events
		(type, item_id, lang, actor, role, summary, minor, q, category, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range evs {
		if e.CreatedAt == "" {
			e.CreatedAt = time.Now().Format(time.RFC3339)
		}
		minor := 0
		if e.Minor {
			minor = 1
		}
		if _, err := stmt.Exec(e.Type, e.ItemID, e.Lang, e.Actor, e.Role, e.Summary, minor, e.Q, e.Category, e.CreatedAt); err != nil {
			return fmt.Errorf("写入活动事件失败: %w", err)
		}
	}
	return tx.Commit()
}

// Activities 按筛选条件倒序列出事件。
func (s *Store) Activities(f ActivityFilter) ([]Activity, error) {
	var where []string
	var args []any
	if f.ItemID != "" {
		where = append(where, "item_id = ?")
		args = append(args, f.ItemID)
	}
	if f.Actor != "" {
		where = append(where, "actor = ?")
		args = append(args, f.Actor)
	}
	if f.Lang != "" {
		where = append(where, "lang = ?")
		args = append(args, f.Lang)
	}
	if f.Category != "" {
		where = append(where, "category = ?")
		args = append(args, f.Category)
	}
	if f.Type != "" {
		where = append(where, "type = ?")
		args = append(args, f.Type)
	}
	if !f.IncludeMin {
		where = append(where, "minor = 0")
	}
	if f.SinceUnix > 0 {
		where = append(where, "created_at >= ?")
		args = append(args, time.Unix(f.SinceUnix, 0).Format(time.RFC3339))
	}
	if f.UntilUnix > 0 {
		where = append(where, "created_at <= ?")
		args = append(args, time.Unix(f.UntilUnix, 0).Format(time.RFC3339))
	}
	q := `SELECT id, type, item_id, lang, actor, role, summary, minor, q, category, created_at FROM activity_events`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q += " ORDER BY created_at DESC, id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var e Activity
		var minor int
		if err := rows.Scan(&e.ID, &e.Type, &e.ItemID, &e.Lang, &e.Actor, &e.Role,
			&e.Summary, &minor, &e.Q, &e.Category, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Minor = minor == 1
		out = append(out, e)
	}
	return out, rows.Err()
}

// ActivityCount 统计时间窗内的条数（用于「最近更改」顶部的概览）。
func (s *Store) ActivityCount(sinceUnix int64, includeMinor bool) (int, error) {
	q := `SELECT COUNT(*) FROM activity_events WHERE 1=1`
	var args []any
	if sinceUnix > 0 {
		q += ` AND created_at >= ?`
		args = append(args, time.Unix(sinceUnix, 0).Format(time.RFC3339))
	}
	if !includeMinor {
		q += ` AND minor = 0`
	}
	var n int
	err := s.db.QueryRow(q, args...).Scan(&n)
	return n, err
}

// ActivityActors 返回最近有活动的人（供筛选下拉）。
func (s *Store) ActivityActors(sinceUnix int64) ([]string, error) {
	q := `SELECT actor, COUNT(*) c FROM activity_events WHERE actor <> ''`
	var args []any
	if sinceUnix > 0 {
		q += ` AND created_at >= ?`
		args = append(args, time.Unix(sinceUnix, 0).Format(time.RFC3339))
	}
	q += ` GROUP BY actor ORDER BY c DESC LIMIT 50`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// BackfillActivitiesFromHistory 用历史快照里的 _meta.json 补齐最近更改。
// 老版本保存时没有 activity 表，但快照带了操作人与时间：据此生成「修改」事件，
// 避免升级后「最近更改」一片空白。仅在该条目还没有任何事件时补一条，防止重复。
func (s *Store) BackfillActivities(evs []Activity) (int, error) {
	if len(evs) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`INSERT INTO activity_events
		(type, item_id, lang, actor, role, summary, minor, q, category, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	n := 0
	for _, e := range evs {
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM activity_events WHERE item_id = ? AND created_at = ?`,
			e.ItemID, e.CreatedAt).Scan(&exists); err != nil && err != sql.ErrNoRows {
			return n, err
		}
		if exists > 0 {
			continue
		}
		if _, err := stmt.Exec(e.Type, e.ItemID, e.Lang, e.Actor, e.Role, e.Summary, e.Q, e.Category, e.CreatedAt); err != nil {
			return n, err
		}
		n++
	}
	return n, tx.Commit()
}
