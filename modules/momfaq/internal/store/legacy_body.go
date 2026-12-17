package store

import "database/sql"

// LegacyBody 升级前遗留在 SQLite 里的正文副本（仅用于救援，不再作为事实来源）。
type LegacyBody struct {
	ItemID string
	Lang   string
	Q      string
	A      string
}

// LegacyBodyCount 判断是否还有可救援的旧正文。
func (s *Store) LegacyBodyCount() int {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM legacy_translation_bodies WHERE q<>'' OR a<>''`).Scan(&n)
	if err == sql.ErrNoRows {
		return 0
	}
	return n
}

// LegacyBodies 读出旧正文副本。
func (s *Store) LegacyBodies() ([]LegacyBody, error) {
	rows, err := s.db.Query(`SELECT item_id, lang, q, a FROM legacy_translation_bodies WHERE q<>'' OR a<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LegacyBody{}
	for rows.Next() {
		var b LegacyBody
		if err := rows.Scan(&b.ItemID, &b.Lang, &b.Q, &b.A); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ImagesOf 读出某条知识某语种的问答截图索引（救援导出用）。
func (s *Store) ImagesOf(itemID, lang string) ([]struct{ Src, Alt string }, error) {
	rows, err := s.db.Query(`SELECT src, alt FROM item_images WHERE item_id=? AND lang=? ORDER BY position`, itemID, lang)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []struct{ Src, Alt string }{}
	for rows.Next() {
		var x struct{ Src, Alt string }
		if err := rows.Scan(&x.Src, &x.Alt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// DropLegacyBodies 正文成功导出到 Markdown 后清理救援副本。
func (s *Store) DropLegacyBodies() error {
	_, err := s.db.Exec(`DROP TABLE IF EXISTS legacy_translation_bodies`)
	return err
}
