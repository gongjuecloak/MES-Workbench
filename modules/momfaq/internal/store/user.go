package store

import (
	"database/sql"
	"time"
)

// User 账号（用户 / 角色 / 权限的事实来源在 SQLite）。
type User struct {
	Name      string `json:"name"`
	Token     string `json:"token,omitempty"`     // 旧版明文口令：仅迁移期短暂出现，入库存哈希
	TokenHash string `json:"tokenHash,omitempty"` // hex(salt):hex(sha256(salt+token))
	Role      string `json:"role"`                // admin | editor | viewer
}

// ListUsers 列出全部账号。
func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT name, token_hash, role FROM users ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.Name, &u.TokenHash, &u.Role); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UserCount 返回账号数量（判断是否启用登录）。
func (s *Store) UserCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// UpsertUser 新增或更新账号。
func (s *Store) UpsertUser(u User) error {
	now := time.Now().Format(time.RFC3339)
	_, err := s.db.Exec(`INSERT INTO users(name, token_hash, role, created_at, updated_at)
		VALUES(?,?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET token_hash=excluded.token_hash, role=excluded.role, updated_at=excluded.updated_at`,
		u.Name, u.TokenHash, u.Role, now, now)
	return err
}

// DeleteUser 删除账号；返回是否确实删掉。
func (s *Store) DeleteUser(name string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM users WHERE name=?`, name)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RenameUser 修改账号名（保留哈希与角色）。
func (s *Store) RenameUser(oldName, newName string) error {
	_, err := s.db.Exec(`UPDATE users SET name=?, updated_at=? WHERE name=?`, newName, time.Now().Format(time.RFC3339), oldName)
	return err
}

// GetUser 按账号名读取。
func (s *Store) GetUser(name string) (*User, error) {
	var u User
	err := s.db.QueryRow(`SELECT name, token_hash, role FROM users WHERE name=?`, name).Scan(&u.Name, &u.TokenHash, &u.Role)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &u, err
}
