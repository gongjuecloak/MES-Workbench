package store

// PublishRecord 一次审核 / 发布状态流转记录。
type PublishRecord struct {
	ID         int64  `json:"id"`
	ItemID     string `json:"itemId"`
	Lang       string `json:"lang,omitempty"`
	Action     string `json:"action"`
	FromStatus string `json:"fromStatus,omitempty"`
	ToStatus   string `json:"toStatus,omitempty"`
	Actor      string `json:"actor,omitempty"`
	Role       string `json:"role,omitempty"`
	Note       string `json:"note,omitempty"`
	CreatedAt  string `json:"createdAt"`
}

// ListPublishRecords 列出发布记录（可按条目过滤）。
func (s *Store) ListPublishRecords(itemID string, limit int) ([]PublishRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := `SELECT id, item_id, lang, action, from_status, to_status, actor, role, note, created_at
		FROM publish_records`
	args := []any{}
	if itemID != "" {
		q += ` WHERE item_id=?`
		args = append(args, itemID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublishRecord{}
	for rows.Next() {
		var r PublishRecord
		if err := rows.Scan(&r.ID, &r.ItemID, &r.Lang, &r.Action, &r.FromStatus, &r.ToStatus,
			&r.Actor, &r.Role, &r.Note, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
