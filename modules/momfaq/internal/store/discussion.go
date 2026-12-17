package store

import (
	"database/sql"
	"time"
)

// Discussion 知识页面下的一条讨论主题。
type Discussion struct {
	ID        int64   `json:"id"`
	ItemID    string  `json:"itemId"`
	Lang      string  `json:"lang"`
	Title     string  `json:"title"`
	Content   string  `json:"content"`
	Status    string  `json:"status"` // open | resolved
	CreatedBy string  `json:"createdBy"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
	Replies   []Reply `json:"replies,omitempty"`
}

// Reply 讨论回复。
type Reply struct {
	ID        int64  `json:"id"`
	Content   string `json:"content"`
	CreatedBy string `json:"createdBy"`
	CreatedAt string `json:"createdAt"`
}

// ListDiscussions 按条目（可选状态）列出讨论，附带回复。
func (s *Store) ListDiscussions(itemID, status string, limit int) ([]Discussion, error) {
	q := `SELECT id, item_id, lang, title, content, status, created_by, created_at, updated_at
	      FROM discussions WHERE 1=1`
	args := []any{}
	if itemID != "" {
		q += ` AND item_id = ?`
		args = append(args, itemID)
	}
	if status != "" {
		q += ` AND status = ?`
		args = append(args, status)
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q += ` ORDER BY updated_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Discussion{}
	ids := []int64{}
	for rows.Next() {
		var d Discussion
		if err := rows.Scan(&d.ID, &d.ItemID, &d.Lang, &d.Title, &d.Content, &d.Status,
			&d.CreatedBy, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		d.Replies = []Reply{}
		out = append(out, d)
		ids = append(ids, d.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return out, nil
	}
	// 一次性取回所有回复，避免 N+1
	rows2, err := s.db.Query(`SELECT id, discussion_id, content, created_by, created_at
		FROM discussion_replies ORDER BY id ASC`)
	if err != nil {
		return out, nil
	}
	defer rows2.Close()
	byTopic := map[int64][]Reply{}
	for rows2.Next() {
		var r Reply
		var topic int64
		if err := rows2.Scan(&r.ID, &topic, &r.Content, &r.CreatedBy, &r.CreatedAt); err != nil {
			return out, nil
		}
		byTopic[topic] = append(byTopic[topic], r)
	}
	for i := range out {
		if rs, ok := byTopic[out[i].ID]; ok {
			out[i].Replies = rs
		}
	}
	return out, nil
}

// CreateDiscussion 新建讨论主题。
func (s *Store) CreateDiscussion(d Discussion) (int64, error) {
	now := time.Now().Format(time.RFC3339)
	if d.CreatedAt == "" {
		d.CreatedAt = now
	}
	d.UpdatedAt = d.CreatedAt
	if d.Status == "" {
		d.Status = "open"
	}
	res, err := s.db.Exec(`INSERT INTO discussions (item_id, lang, title, content, status, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ItemID, d.Lang, d.Title, d.Content, d.Status, d.CreatedBy, d.CreatedAt, d.UpdatedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// AddReply 追加回复，并把主题的 updated_at 顶上来（列表按活跃排序）。
func (s *Store) AddReply(topicID int64, content, by string) (Reply, error) {
	now := time.Now().Format(time.RFC3339)
	res, err := s.db.Exec(`INSERT INTO discussion_replies (discussion_id, content, created_by, created_at)
		VALUES (?, ?, ?, ?)`, topicID, content, by, now)
	if err != nil {
		return Reply{}, err
	}
	id, _ := res.LastInsertId()
	_, _ = s.db.Exec(`UPDATE discussions SET updated_at = ? WHERE id = ?`, now, topicID)
	return Reply{ID: id, Content: content, CreatedBy: by, CreatedAt: now}, nil
}

// SetDiscussionStatus 标记已解决 / 重新打开。
func (s *Store) SetDiscussionStatus(id int64, status string) error {
	_, err := s.db.Exec(`UPDATE discussions SET status = ?, updated_at = ? WHERE id = ?`,
		status, time.Now().Format(time.RFC3339), id)
	return err
}

// DeleteDiscussion 删除主题（回复由外键级联删除）。
func (s *Store) DeleteDiscussion(id int64) error {
	_, err := s.db.Exec(`DELETE FROM discussions WHERE id = ?`, id)
	return err
}

// DiscussionStats 某条知识的讨论数量（详情页 tab 上显示）。
func (s *Store) DiscussionStats(itemID string) (open, resolved int, err error) {
	q := `SELECT status, COUNT(*) FROM discussions`
	args := []any{}
	if itemID != "" {
		q += ` WHERE item_id = ?`
		args = append(args, itemID)
	}
	q += ` GROUP BY status`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		if err == sql.ErrNoRows {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return 0, 0, err
		}
		if st == "resolved" {
			resolved = n
		} else {
			open = n
		}
	}
	return open, resolved, rows.Err()
}

// GetDiscussion 取单条主题（校验归属用）。
func (s *Store) GetDiscussion(id int64) (*Discussion, error) {
	var d Discussion
	err := s.db.QueryRow(`SELECT id, item_id, lang, title, content, status, created_by, created_at, updated_at
		FROM discussions WHERE id = ?`, id).Scan(&d.ID, &d.ItemID, &d.Lang, &d.Title, &d.Content,
		&d.Status, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &d, nil
}
