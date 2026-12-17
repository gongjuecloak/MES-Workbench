package store

import "time"

// Relation 一条知识关联（有向；界面同时展示反向关系）。
type Relation struct {
	FromID    string `json:"fromId"`
	ToID      string `json:"toId"`
	Kind      string `json:"kind"`
	CreatedBy string `json:"createdBy,omitempty"`
	CreatedAt string `json:"createdAt"`
}

// ListRelations 返回与某条知识相关的全部关系（出边 + 入边）。
func (s *Store) ListRelations(itemID string) ([]Relation, error) {
	rows, err := s.db.Query(`SELECT from_id, to_id, kind, created_by, created_at
		FROM item_relations WHERE from_id=? OR to_id=? ORDER BY created_at DESC`, itemID, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Relation{}
	for rows.Next() {
		var r Relation
		if err := rows.Scan(&r.FromID, &r.ToID, &r.Kind, &r.CreatedBy, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddRelation 新增一条关联（幂等）。
func (s *Store) AddRelation(from, to, kind, actor string) error {
	if kind == "" {
		kind = "related"
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO item_relations(from_id, to_id, kind, created_by, created_at)
		VALUES(?,?,?,?,?)`, from, to, kind, actor, time.Now().Format(time.RFC3339))
	return err
}

// RemoveRelation 删除一条关联。
func (s *Store) RemoveRelation(from, to, kind string) error {
	if kind == "" {
		kind = "related"
	}
	_, err := s.db.Exec(`DELETE FROM item_relations WHERE from_id=? AND to_id=? AND kind=?`, from, to, kind)
	return err
}

// ItemExists 判断知识 ID 是否存在（关联写入前校验）。
func (s *Store) ItemExists(id string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM items WHERE id=?`, id).Scan(&n)
	return n > 0, err
}
