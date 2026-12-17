// Package store 是本项目唯一的数据库访问层（DAL）。
//
// 架构约定（v6.0「SQLite + Markdown 混合存储」）：
//   - SQLite 存放全部结构化业务数据：知识 ID / 标题 / 分类 / 标签 / 关联、
//     多语言版本登记、历史版本元数据、最近更改、讨论、审核发布记录、
//     操作审计、用户角色、系统配置与 FTS5 搜索索引。
//   - Markdown 只存放正文：问题、回答、图片引用，按 content/<lang>/<id>.md 组织。
//   - 本包不读写 Markdown 文件，业务代码也不允许出现 SQL；文件与数据库的
//     协同由 internal/service 的内容保存服务统一编排。
package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // 纯 Go 驱动，无需 CGO / gcc，Windows 上可直接交叉编译

	"momfaq/internal/model"
)

// Store 持有数据库连接。
type Store struct {
	db   *sql.DB
	path string
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS languages (
	code     TEXT PRIMARY KEY,
	name     TEXT NOT NULL,
	position INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS categories (
	name     TEXT PRIMARY KEY,
	position INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS tags (
	name     TEXT PRIMARY KEY,
	position INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS items (
	id         TEXT PRIMARY KEY,
	category   TEXT NOT NULL,
	position   INTEGER NOT NULL,
	collapsed  INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL,
	review_days INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS item_tags (
	item_id  TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	tag      TEXT NOT NULL,
	position INTEGER NOT NULL,
	PRIMARY KEY (item_id, tag)
);

-- 每个「知识 × 语种」一行：只存元数据与正文文件登记，不存正文。
CREATE TABLE IF NOT EXISTS item_translations (
	item_id      TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	lang         TEXT NOT NULL,
	title        TEXT NOT NULL DEFAULT '',
	status       TEXT NOT NULL DEFAULT 'draft',
	owner        TEXT NOT NULL DEFAULT '',
	due          TEXT NOT NULL DEFAULT '',
	note         TEXT NOT NULL DEFAULT '',
	file_path    TEXT NOT NULL DEFAULT '',
	content_hash TEXT NOT NULL DEFAULT '',
	bytes        INTEGER NOT NULL DEFAULT 0,
	updated_at   TEXT NOT NULL DEFAULT '',
	present      INTEGER NOT NULL DEFAULT 1,
	version_no   INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (item_id, lang)
);

-- 知识关联关系（显式维护，不依赖分类/标签推断）。
CREATE TABLE IF NOT EXISTS item_relations (
	from_id    TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	to_id      TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL DEFAULT 'related',
	created_by TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	PRIMARY KEY (from_id, to_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_relations_from ON item_relations(from_id);
CREATE INDEX IF NOT EXISTS idx_relations_to ON item_relations(to_id);

CREATE TABLE IF NOT EXISTS item_images (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	item_id  TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	lang     TEXT NOT NULL,
	position INTEGER NOT NULL,
	src      TEXT NOT NULL,
	alt      TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS activity_events (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	type       TEXT NOT NULL,
	item_id    TEXT NOT NULL,
	lang       TEXT NOT NULL DEFAULT '',
	actor      TEXT NOT NULL DEFAULT '',
	role       TEXT NOT NULL DEFAULT '',
	summary    TEXT NOT NULL DEFAULT '',
	minor      INTEGER NOT NULL DEFAULT 0,
	q          TEXT NOT NULL DEFAULT '',
	category   TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS discussions (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	item_id    TEXT NOT NULL,
	lang       TEXT NOT NULL DEFAULT '',
	title      TEXT NOT NULL,
	content    TEXT NOT NULL,
	status     TEXT NOT NULL DEFAULT 'open',
	created_by TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS discussion_replies (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	discussion_id INTEGER NOT NULL REFERENCES discussions(id) ON DELETE CASCADE,
	content       TEXT NOT NULL,
	created_by    TEXT NOT NULL DEFAULT '',
	created_at    TEXT NOT NULL
);

-- 历史版本元数据。正文快照是 history/<snapshot>/<lang>/<id>.md 独立 Markdown 文件。
CREATE TABLE IF NOT EXISTS revisions (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	version_no   INTEGER NOT NULL,
	item_id      TEXT NOT NULL,
	lang         TEXT NOT NULL,
	actor        TEXT NOT NULL DEFAULT '',
	role         TEXT NOT NULL DEFAULT '',
	created_at   TEXT NOT NULL,
	summary      TEXT NOT NULL DEFAULT '',
	content_hash TEXT NOT NULL DEFAULT '',
	file_path    TEXT NOT NULL,
	bytes        INTEGER NOT NULL DEFAULT 0,
	kind         TEXT NOT NULL DEFAULT 'save',
	snapshot     TEXT NOT NULL DEFAULT '',
	UNIQUE (item_id, lang, version_no)
);
CREATE INDEX IF NOT EXISTS idx_rev_item ON revisions(item_id, lang, version_no DESC);
CREATE INDEX IF NOT EXISTS idx_rev_created ON revisions(created_at DESC);

-- 审核 / 发布记录：状态流转留痕，不改历史。
CREATE TABLE IF NOT EXISTS publish_records (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	item_id    TEXT NOT NULL,
	lang       TEXT NOT NULL DEFAULT '',
	action     TEXT NOT NULL,       -- submit_review | approve | publish | unpublish | restore
	from_status TEXT NOT NULL DEFAULT '',
	to_status   TEXT NOT NULL DEFAULT '',
	actor      TEXT NOT NULL DEFAULT '',
	role       TEXT NOT NULL DEFAULT '',
	note       TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_publish_item ON publish_records(item_id, created_at DESC);

-- 操作审计（SQLite 为事实来源；审计日志文件仅作为可移植副本）。
CREATE TABLE IF NOT EXISTS audit_events (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	ts      TEXT NOT NULL,
	user    TEXT NOT NULL DEFAULT '',
	role    TEXT NOT NULL DEFAULT '',
	act     TEXT NOT NULL DEFAULT '',
	detail  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_events(ts DESC);

-- 用户 / 角色 / 权限。
CREATE TABLE IF NOT EXISTS users (
	name       TEXT PRIMARY KEY,
	token_hash TEXT NOT NULL DEFAULT '',
	role       TEXT NOT NULL,
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT ''
);

-- 内容保存服务日志：每次保存/恢复/导入都留一条，用于失败重试与异常恢复。
CREATE TABLE IF NOT EXISTS save_logs (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	op            TEXT NOT NULL DEFAULT 'save',
	actor         TEXT NOT NULL DEFAULT '',
	role          TEXT NOT NULL DEFAULT '',
	started_at    TEXT NOT NULL,
	finished_at   TEXT NOT NULL DEFAULT '',
	status        TEXT NOT NULL DEFAULT 'pending', -- pending | ok | failed | recovered
	attempt       INTEGER NOT NULL DEFAULT 1,
	files_written INTEGER NOT NULL DEFAULT 0,
	items         INTEGER NOT NULL DEFAULT 0,
	bytes         INTEGER NOT NULL DEFAULT 0,
	error         TEXT NOT NULL DEFAULT '',
	summary       TEXT NOT NULL DEFAULT '',
	journal       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_savelog_started ON save_logs(started_at DESC);

CREATE INDEX IF NOT EXISTS idx_items_category ON items(category, position);
CREATE INDEX IF NOT EXISTS idx_disc_item ON discussions(item_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_disc_reply ON discussion_replies(discussion_id, id);
CREATE INDEX IF NOT EXISTS idx_activity_created ON activity_events(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_activity_item ON activity_events(item_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_activity_actor ON activity_events(actor, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_translations_lang ON item_translations(lang);
CREATE INDEX IF NOT EXISTS idx_images_item ON item_images(item_id, lang);

CREATE VIRTUAL TABLE IF NOT EXISTS fts USING fts5(
  text, item_id UNINDEXED, lang UNINDEXED, tokenize='trigram'
);

-- fts_rows 记录每条 FTS 记录的 rowid，增量保存时可以只删改动的条目。
CREATE TABLE IF NOT EXISTS fts_rows (
  fts_rowid INTEGER PRIMARY KEY,
  item_id   TEXT NOT NULL,
  lang      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_fts_rows_item ON fts_rows(item_id);

-- 分享页埋点：搜索（含零结果）、问答浏览、有帮助反馈。
CREATE TABLE IF NOT EXISTS share_events (
  id      INTEGER PRIMARY KEY AUTOINCREMENT,
  ts      INTEGER NOT NULL,
  kind    TEXT NOT NULL,   -- search | view | feedback
  kw      TEXT NOT NULL DEFAULT '',
  item_id TEXT NOT NULL DEFAULT '',
  lang    TEXT NOT NULL DEFAULT '',
  ok      INTEGER NOT NULL DEFAULT 0  -- search: 有无结果; feedback: 有无帮助
);
CREATE INDEX IF NOT EXISTS idx_share_events_kind ON share_events(kind, ts);
CREATE INDEX IF NOT EXISTS idx_share_events_item ON share_events(item_id);

-- 搜索同义词：同 group 的词互为别名，搜索时扩展成整组一起查。
-- 用 INSERT OR IGNORE 预置制造现场常见叫法；用户可在库里自行增删。
CREATE TABLE IF NOT EXISTS synonyms (
  word  TEXT PRIMARY KEY,
  grp   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_synonyms_grp ON synonyms(grp);
INSERT OR IGNORE INTO synonyms(word, grp) VALUES
  ('条码','barcode'),('条形码','barcode'),('barcode','barcode'),
  ('工单','workorder'),('工令','workorder'),('work order','workorder'),
  ('品检','qc'),('质检','qc'),('qc','qc'),('检验','qc'),
  ('报工','report'),('回报','report'),
  ('物料','material'),('料号','material'),('material','material'),
  ('库存','inventory'),('仓库','inventory'),('inventory','inventory');
`

// Open 打开（必要时创建）数据库、建表并执行兼容迁移。
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	dsn := databaseDSN(path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	db.SetMaxOpenConns(4)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接 SQLite 失败: %w", err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化表结构失败: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, path: path}, nil
}

// migrate 把 v5 的「正文也进库」结构升级为 v6 的「库只存元数据」结构。
// 旧列 q/a 会先重建成 title，再补正文登记字段；整个过程在一个事务里完成。
func migrate(db *sql.DB) error {
	hasQ := columnExists(db, "item_translations", "q")
	if hasQ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for _, q := range []string{
			`DROP INDEX IF EXISTS idx_translations_lang`,
			`ALTER TABLE item_translations RENAME TO item_translations_legacy`,
			`CREATE TABLE item_translations (
				item_id      TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
				lang         TEXT NOT NULL,
				title        TEXT NOT NULL DEFAULT '',
				status       TEXT NOT NULL DEFAULT 'draft',
				owner        TEXT NOT NULL DEFAULT '',
				due          TEXT NOT NULL DEFAULT '',
				note         TEXT NOT NULL DEFAULT '',
				file_path    TEXT NOT NULL DEFAULT '',
				content_hash TEXT NOT NULL DEFAULT '',
				bytes        INTEGER NOT NULL DEFAULT 0,
				updated_at   TEXT NOT NULL DEFAULT '',
				present      INTEGER NOT NULL DEFAULT 1,
				version_no   INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY (item_id, lang)
			)`,
			`INSERT INTO item_translations
				(item_id, lang, title, status, owner, due, note)
			 SELECT item_id, lang, q, status, owner, due, note FROM item_translations_legacy`,
			// 正文列不直接丢弃：先留作一次性救援副本，万一 content/ 缺失还能把正文导回去。
			`DROP TABLE IF EXISTS legacy_translation_bodies`,
			`ALTER TABLE item_translations_legacy RENAME TO legacy_translation_bodies`,
			`CREATE INDEX IF NOT EXISTS idx_translations_lang ON item_translations(lang)`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return fmt.Errorf("迁移 item_translations 失败: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	// 兼容从更早版本升级：逐列补齐。
	for _, col := range []struct{ name, ddl string }{
		{"title", `ALTER TABLE item_translations ADD COLUMN title TEXT NOT NULL DEFAULT ''`},
		{"file_path", `ALTER TABLE item_translations ADD COLUMN file_path TEXT NOT NULL DEFAULT ''`},
		{"content_hash", `ALTER TABLE item_translations ADD COLUMN content_hash TEXT NOT NULL DEFAULT ''`},
		{"bytes", `ALTER TABLE item_translations ADD COLUMN bytes INTEGER NOT NULL DEFAULT 0`},
		{"updated_at", `ALTER TABLE item_translations ADD COLUMN updated_at TEXT NOT NULL DEFAULT ''`},
		{"present", `ALTER TABLE item_translations ADD COLUMN present INTEGER NOT NULL DEFAULT 1`},
		{"version_no", `ALTER TABLE item_translations ADD COLUMN version_no INTEGER NOT NULL DEFAULT 0`},
	} {
		if !columnExists(db, "item_translations", col.name) {
			if _, err := db.Exec(col.ddl); err != nil {
				return fmt.Errorf("迁移字段 %s 失败: %w", col.name, err)
			}
		}
	}
	if !columnExists(db, "items", "review_days") {
		if _, err := db.Exec(`ALTER TABLE items ADD COLUMN review_days INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("迁移字段 review_days 失败: %w", err)
		}
	}
	// 老库没有 fts_rows：从现有 FTS 表补齐映射，避免升级后增量删除失效。
	var mapped int
	if err := db.QueryRow(`SELECT COUNT(*) FROM fts_rows`).Scan(&mapped); err == nil && mapped == 0 {
		if rows, err := db.Query(`SELECT rowid, item_id, lang FROM fts`); err == nil {
			for rows.Next() {
				var rid int64
				var id, lang string
				if err := rows.Scan(&rid, &id, &lang); err != nil {
					continue
				}
				_, _ = db.Exec(`INSERT OR REPLACE INTO fts_rows(fts_rowid, item_id, lang) VALUES(?,?,?)`, rid, id, lang)
			}
			rows.Close()
		}
	}
	return nil
}

func columnExists(db *sql.DB, table, col string) bool {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, col).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// Close 关闭连接。
func (s *Store) Close() error { return s.db.Close() }

// Path 返回数据库文件路径。
func (s *Store) Path() string { return s.path }

// IsEmpty 判断库里是否一条问答都没有。
func (s *Store) IsEmpty() (bool, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&n); err != nil {
		return false, err
	}
	return n == 0, nil
}

// ---------------- 结构化元数据模型 ----------------

// ItemMeta 是知识条目的结构化部分（正文不在这里）。
type ItemMeta struct {
	ID         string
	Category   string
	Position   int
	Collapsed  bool
	UpdatedAt  string
	ReviewDays int
	Tags       []string
}

// TranslationMeta 是一个「知识 × 语种」的登记信息。
type TranslationMeta struct {
	ItemID      string
	Lang        string
	Title       string
	Status      string
	Owner       string
	Due         string
	Note        string
	FilePath    string
	ContentHash string
	Bytes       int64
	UpdatedAt   string
	Present     bool
	VersionNo   int
}

// Meta 是全库结构化数据的快照。
type Meta struct {
	MasterLang string
	SchemaVer  string
	SavedAt    string
	Languages  []model.Language
	Categories []string
	Tags       []string
	Titles     map[string]string
	Subtitles  map[string]string
	Options    model.Options
	Items      []ItemMeta
	Trans      []TranslationMeta // 全部「知识 × 语种」登记
}

// LoadMeta 读出全部结构化元数据（不读正文文件）。
func (s *Store) LoadMeta() (*Meta, error) {
	m := &Meta{
		MasterLang: s.metaDefault("masterLang", "zh"),
		SchemaVer:  s.metaDefault("schemaVersion", model.SchemaVersion),
		SavedAt:    s.metaDefault("savedAt", ""),
		Titles:     map[string]string{},
		Subtitles:  map[string]string{},
		Trans:      []TranslationMeta{},
	}
	rows, err := s.db.Query(`SELECT code, name FROM languages ORDER BY position`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var l model.Language
		if err := rows.Scan(&l.Code, &l.Name); err != nil {
			rows.Close()
			return nil, err
		}
		m.Languages = append(m.Languages, l)
	}
	rows.Close()

	for _, code := range m.Languages {
		var v string
		if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, "title:"+code.Code).Scan(&v); err == nil {
			m.Titles[code.Code] = v
		}
		if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, "subtitle:"+code.Code).Scan(&v); err == nil {
			m.Subtitles[code.Code] = v
		}
	}
	if err := s.scanStrings(`SELECT name FROM categories ORDER BY position`, &m.Categories); err != nil {
		return nil, err
	}
	if err := s.scanStrings(`SELECT name FROM tags ORDER BY position`, &m.Tags); err != nil {
		return nil, err
	}
	m.Options = model.Options{
		UseDetails: s.metaDefault("opt.useDetails", "0") == "1",
		IncludeToc: s.metaDefault("opt.includeToc", "1") == "1",
		AutoSave:   s.metaDefault("opt.autoSave", "1") == "1",
	}

	itemRows, err := s.db.Query(`SELECT id, category, position, collapsed, updated_at, review_days FROM items ORDER BY position`)
	if err != nil {
		return nil, err
	}
	byID := map[string]int{}
	for itemRows.Next() {
		var it ItemMeta
		var collapsed int
		if err := itemRows.Scan(&it.ID, &it.Category, &it.Position, &collapsed, &it.UpdatedAt, &it.ReviewDays); err != nil {
			itemRows.Close()
			return nil, err
		}
		it.Collapsed = collapsed == 1
		it.Tags = []string{}
		byID[it.ID] = len(m.Items)
		m.Items = append(m.Items, it)
	}
	itemRows.Close()

	tagRows, err := s.db.Query(`SELECT item_id, tag FROM item_tags ORDER BY item_id, position`)
	if err != nil {
		return nil, err
	}
	for tagRows.Next() {
		var id, tag string
		if err := tagRows.Scan(&id, &tag); err != nil {
			tagRows.Close()
			return nil, err
		}
		if i, ok := byID[id]; ok {
			m.Items[i].Tags = append(m.Items[i].Tags, tag)
		}
	}
	tagRows.Close()

	trRows, err := s.db.Query(`SELECT item_id, lang, title, status, owner, due, note,
		file_path, content_hash, bytes, updated_at, present, version_no FROM item_translations`)
	if err != nil {
		return nil, err
	}
	for trRows.Next() {
		var t TranslationMeta
		var present int
		if err := trRows.Scan(&t.ItemID, &t.Lang, &t.Title, &t.Status, &t.Owner, &t.Due, &t.Note,
			&t.FilePath, &t.ContentHash, &t.Bytes, &t.UpdatedAt, &present, &t.VersionNo); err != nil {
			trRows.Close()
			return nil, err
		}
		t.Present = present == 1
		m.Trans = append(m.Trans, t)
	}
	trRows.Close()
	return m, nil
}

func (s *Store) scanStrings(q string, dst *[]string) error {
	rows, err := s.db.Query(q)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return err
		}
		*dst = append(*dst, v)
	}
	return rows.Err()
}

// ---------------- 事务与写入原语 ----------------

// Tx 是 store 暴露给内容保存服务的事务句柄。
//
// 所有 SQL 仍留在本包：service 只能调用这些语义化方法，不能拼 SQL。
type Tx struct {
	tx *sql.Tx
}

// WithTx 在一个事务里执行 fn；fn 返回错误即整体回滚。
func (s *Store) WithTx(fn func(*Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(&Tx{tx: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

// ReplaceTaxonomy 写入语种 / 分类 / 标签 / 标题 / 选项（全量覆盖）。
func (t *Tx) ReplaceTaxonomy(langs []model.Language, cats, tags []string, titles, subs map[string]string, opt model.Options, masterLang, schemaVer string) error {
	for _, q := range []string{`DELETE FROM languages`, `DELETE FROM categories`, `DELETE FROM tags`} {
		if _, err := t.tx.Exec(q); err != nil {
			return err
		}
	}
	for i, l := range langs {
		if _, err := t.tx.Exec(`INSERT INTO languages(code, name, position) VALUES(?,?,?)`, l.Code, l.Name, i); err != nil {
			return err
		}
	}
	for i, c := range cats {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if _, err := t.tx.Exec(`INSERT OR IGNORE INTO categories(name, position) VALUES(?,?)`, c, i); err != nil {
			return err
		}
	}
	for i, tg := range tags {
		tg = strings.TrimSpace(tg)
		if tg == "" {
			continue
		}
		if _, err := t.tx.Exec(`INSERT OR IGNORE INTO tags(name, position) VALUES(?,?)`, tg, i); err != nil {
			return err
		}
	}
	meta := map[string]string{
		"schemaVersion":   schemaVer,
		"masterLang":      masterLang,
		"savedAt":         time.Now().UTC().Format(time.RFC3339),
		"opt.useDetails":  boolFlag(opt.UseDetails),
		"opt.includeToc":  boolFlag(opt.IncludeToc),
		"opt.autoSave":    boolFlag(opt.AutoSave),
		"updatedAtUnixMs": fmt.Sprintf("%d", time.Now().UnixMilli()),
	}
	for _, l := range langs {
		meta["title:"+l.Code] = titles[l.Code]
		meta["subtitle:"+l.Code] = subs[l.Code]
	}
	keys := make([]string, 0, len(meta))
	for k := range meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := t.tx.Exec(`INSERT INTO meta(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, meta[k]); err != nil {
			return err
		}
	}
	return nil
}

// UpsertItem 写入条目结构化字段与标签关联。
func (t *Tx) UpsertItem(it ItemMeta) error {
	collapsed := 0
	if it.Collapsed {
		collapsed = 1
	}
	if _, err := t.tx.Exec(`INSERT INTO items(id, category, position, collapsed, updated_at, review_days)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET category=excluded.category, position=excluded.position,
			collapsed=excluded.collapsed, updated_at=excluded.updated_at, review_days=excluded.review_days`,
		it.ID, it.Category, it.Position, collapsed, it.UpdatedAt, it.ReviewDays); err != nil {
		return err
	}
	if _, err := t.tx.Exec(`DELETE FROM item_tags WHERE item_id=?`, it.ID); err != nil {
		return err
	}
	for j, tag := range it.Tags {
		if _, err := t.tx.Exec(`INSERT OR IGNORE INTO item_tags(item_id, tag, position) VALUES(?,?,?)`, it.ID, tag, j); err != nil {
			return err
		}
	}
	return nil
}

// UpsertTranslation 写入单个语种的登记信息（不含正文）。
func (t *Tx) UpsertTranslation(m TranslationMeta) error {
	present := 0
	if m.Present {
		present = 1
	}
	_, err := t.tx.Exec(`INSERT INTO item_translations
		(item_id, lang, title, status, owner, due, note, file_path, content_hash, bytes, updated_at, present, version_no)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(item_id, lang) DO UPDATE SET
			title=excluded.title, status=excluded.status, owner=excluded.owner, due=excluded.due,
			note=excluded.note, file_path=excluded.file_path, content_hash=excluded.content_hash,
			bytes=excluded.bytes, updated_at=excluded.updated_at, present=excluded.present,
			version_no=excluded.version_no`,
		m.ItemID, m.Lang, m.Title, m.Status, m.Owner, m.Due, m.Note,
		m.FilePath, m.ContentHash, m.Bytes, m.UpdatedAt, present, m.VersionNo)
	return err
}

// DeleteItem 删除条目及其关联（正文文件由保存服务在事务外删除）。
func (t *Tx) DeleteItem(id string) error {
	for _, q := range []string{
		`DELETE FROM item_images WHERE item_id=?`,
		`DELETE FROM item_tags WHERE item_id=?`,
		`DELETE FROM item_translations WHERE item_id=?`,
	} {
		if _, err := t.tx.Exec(q, id); err != nil {
			return err
		}
	}
	if err := t.deleteFTS(id); err != nil {
		return err
	}
	_, err := t.tx.Exec(`DELETE FROM items WHERE id=?`, id)
	return err
}

// DeleteTranslation 删除一个语种登记（保留条目与历史版本）。
func (t *Tx) DeleteTranslation(itemID, lang string) error {
	_, err := t.tx.Exec(`DELETE FROM item_translations WHERE item_id=? AND lang=?`, itemID, lang)
	return err
}

// EnsureLanguage 在数据库里注册一个新出现的语种（外部往 content/ja/ 放文件时用）。
func (t *Tx) EnsureLanguage(code, name string, position int) error {
	if strings.TrimSpace(code) == "" {
		return nil
	}
	if strings.TrimSpace(name) == "" {
		name = code
	}
	_, err := t.tx.Exec(`INSERT OR IGNORE INTO languages(code, name, position) VALUES(?,?,?)`, code, name, position)
	return err
}

// ReplaceImages 重写某语种的问答截图索引（正文里的图片引用仍以 Markdown 为准）。
func (t *Tx) ReplaceImages(itemID, lang string, imgs []model.Image) error {
	if _, err := t.tx.Exec(`DELETE FROM item_images WHERE item_id=? AND lang=?`, itemID, lang); err != nil {
		return err
	}
	for k, im := range imgs {
		if strings.TrimSpace(im.Src) == "" {
			continue
		}
		if _, err := t.tx.Exec(`INSERT INTO item_images(item_id, lang, position, src, alt) VALUES(?,?,?,?,?)`,
			itemID, lang, k, im.Src, im.Alt); err != nil {
			return err
		}
	}
	return nil
}

// ReindexFTS 重建某个条目的全文索引行（每语种一行）。
func (t *Tx) ReindexFTS(itemID string, texts map[string]string) error {
	if err := t.deleteFTS(itemID); err != nil {
		return err
	}
	langs := make([]string, 0, len(texts))
	for l := range texts {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	for _, lang := range langs {
		text := texts[lang]
		if strings.TrimSpace(text) == "" {
			continue
		}
		res, err := t.tx.Exec(`INSERT INTO fts(text, item_id, lang) VALUES(?,?,?)`, text, itemID, lang)
		if err != nil {
			return err
		}
		rid, err := res.LastInsertId()
		if err != nil || rid == 0 {
			if err := t.tx.QueryRow(`SELECT max(rowid) FROM fts`).Scan(&rid); err != nil {
				return err
			}
		}
		if _, err := t.tx.Exec(`INSERT INTO fts_rows(fts_rowid, item_id, lang) VALUES(?,?,?)`, rid, itemID, lang); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tx) deleteFTS(itemID string) error {
	rows, err := t.tx.Query(`SELECT fts_rowid FROM fts_rows WHERE item_id=?`, itemID)
	if err != nil {
		return err
	}
	ids := []int64{}
	for rows.Next() {
		var rid int64
		if rows.Scan(&rid) == nil {
			ids = append(ids, rid)
		}
	}
	rows.Close()
	for _, rid := range ids {
		if _, err := t.tx.Exec(`DELETE FROM fts WHERE rowid=?`, rid); err != nil {
			return err
		}
		if _, err := t.tx.Exec(`DELETE FROM fts_rows WHERE fts_rowid=?`, rid); err != nil {
			return err
		}
	}
	return nil
}

// AddRevision 登记一条历史版本（正文快照已由保存服务写好）。
func (t *Tx) AddRevision(m Revision) error {
	_, err := t.tx.Exec(`INSERT INTO revisions
		(version_no, item_id, lang, actor, role, created_at, summary, content_hash, file_path, bytes, kind, snapshot)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.VersionNo, m.ItemID, m.Lang, m.Actor, m.Role, m.CreatedAt, m.Summary,
		m.ContentHash, m.FilePath, m.Bytes, m.Kind, m.Snapshot)
	return err
}

// AddPublishRecord 登记一次审核 / 发布状态流转。
func (t *Tx) AddPublishRecord(m PublishRecord) error {
	_, err := t.tx.Exec(`INSERT INTO publish_records
		(item_id, lang, action, from_status, to_status, actor, role, note, created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		m.ItemID, m.Lang, m.Action, m.FromStatus, m.ToStatus, m.Actor, m.Role, m.Note, m.CreatedAt)
	return err
}

// AddSaveLog 写入一条保存日志，返回日志 ID。
func (t *Tx) AddSaveLog(m SaveLog) (int64, error) {
	res, err := t.tx.Exec(`INSERT INTO save_logs
		(op, actor, role, started_at, finished_at, status, attempt, files_written, items, bytes, error, summary, journal)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.Op, m.Actor, m.Role, m.StartedAt, m.FinishedAt, m.Status, m.Attempt,
		m.FilesWritten, m.Items, m.Bytes, m.Error, m.Summary, m.Journal)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// NextVersionNo 返回某条知识某语种的下一个版本号。
func (t *Tx) NextVersionNo(itemID, lang string) (int, error) {
	var n int
	err := t.tx.QueryRow(`SELECT COALESCE(MAX(version_no),0)+1 FROM revisions WHERE item_id=? AND lang=?`, itemID, lang).Scan(&n)
	return n, err
}

// MarkTranslationMissing 标记某个语种正文文件缺失（不删除登记，避免丢元数据）。
func (t *Tx) MarkTranslationMissing(itemID, lang string) error {
	_, err := t.tx.Exec(`UPDATE item_translations SET present=0, content_hash='' WHERE item_id=? AND lang=?`, itemID, lang)
	return err
}

// ---------------- 查询 ----------------

// Meta 读取单个元信息值。
func (s *Store) Meta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

// SetMeta 写入元信息。
func (s *Store) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO meta(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// Stats 返回几条计数，用于健康检查页与 CLI 输出。
func (s *Store) Stats() (items, translations, images int, err error) {
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&items); err != nil {
		return
	}
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM item_translations WHERE present=1`).Scan(&translations); err != nil {
		return
	}
	err = s.db.QueryRow(`SELECT COUNT(*) FROM item_images`).Scan(&images)
	return
}

func boolFlag(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func (s *Store) metaDefault(key, fallback string) string {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v); err != nil {
		return fallback
	}
	return v
}

// SearchHit 是一条全文检索命中。
type SearchHit struct {
	ItemID  string `json:"itemId"`
	Lang    string `json:"lang"`
	Snippet string `json:"snippet"`
}

// Search 先用 FTS5 trigram 做子串检索（中文可用），短词回退标题 LIKE。
// expandQuery 把查询词扩展成「原词 + 同义词替换后的变体」，原词永远排第一。
// 例：词表里 条码/条形码/barcode 同组，查「条形码异常」会得到「条码异常」「barcode异常」。
func (s *Store) expandQuery(query string) []string {
	terms := []string{query}
	seen := map[string]bool{strings.ToLower(query): true}

	type pair struct{ word, grp string }
	rows, err := s.db.Query(`SELECT word, grp FROM synonyms`)
	if err != nil {
		return terms
	}
	pairs := []pair{}
	groups := map[string][]string{}
	for rows.Next() {
		var w, g string
		if rows.Scan(&w, &g) == nil && w != "" {
			pairs = append(pairs, pair{w, g})
			groups[g] = append(groups[g], w)
		}
	}
	rows.Close()

	lower := strings.ToLower(query)
	hitGroups := map[string]bool{}
	matchedWord := map[string]string{}
	for _, p := range pairs {
		if strings.Contains(lower, strings.ToLower(p.word)) {
			hitGroups[p.grp] = true
			// 记录该组里实际出现在查询中的词（较长的优先，避免「qc」抢在「品检」前）。
			if cur, ok := matchedWord[p.grp]; !ok || len(p.word) > len(cur) {
				matchedWord[p.grp] = p.word
			}
		}
	}
	for g := range hitGroups {
		from := matchedWord[g]
		for _, to := range groups[g] {
			if strings.EqualFold(from, to) {
				continue
			}
			variant := strings.ReplaceAll(query, from, to)
			key := strings.ToLower(variant)
			if variant != "" && !seen[key] {
				seen[key] = true
				terms = append(terms, variant)
			}
		}
	}
	return terms
}

// searchOne 对单个词做 FTS5 子串检索，无结果回退标题 LIKE。
func (s *Store) searchOne(query string, limit int) []SearchHit {
	out := []SearchHit{}
	phrase := `"` + strings.ReplaceAll(query, `"`, `""`) + `"`
	rows, err := s.db.Query(`SELECT item_id, lang, snippet(fts, 0, '<mark>', '</mark>', '…', 14)
		FROM fts WHERE fts MATCH ? LIMIT ?`, phrase, limit)
	if err == nil {
		for rows.Next() {
			var h SearchHit
			if err := rows.Scan(&h.ItemID, &h.Lang, &h.Snippet); err != nil {
				rows.Close()
				break
			}
			out = append(out, h)
		}
		rows.Close()
	}
	if len(out) > 0 {
		return out
	}
	like := "%" + query + "%"
	rows2, err := s.db.Query(`SELECT item_id, lang, title FROM item_translations
		WHERE title LIKE ? LIMIT ?`, like, limit)
	if err != nil {
		return out
	}
	defer rows2.Close()
	for rows2.Next() {
		var h SearchHit
		if err := rows2.Scan(&h.ItemID, &h.Lang, &h.Snippet); err != nil {
			continue
		}
		if len(h.Snippet) > 120 {
			h.Snippet = h.Snippet[:120] + "…"
		}
		out = append(out, h)
	}
	return out
}

func (s *Store) Search(query string, limit int) ([]SearchHit, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return []SearchHit{}, nil
	}

	// 原词命中优先；同义词变体只补充原词没找到的结果，按 item+lang 去重。
	out := []SearchHit{}
	seen := map[string]bool{}
	for _, term := range s.expandQuery(query) {
		for _, h := range s.searchOne(term, limit) {
			key := h.ItemID + "\x00" + h.Lang
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, h)
		}
		if len(out) >= limit {
			break
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ---------------- 分享页埋点 ----------------

// AddShareEvent 记录一条分享页事件（搜索 / 浏览 / 反馈）。
func (s *Store) AddShareEvent(kind, kw, itemID, lang string, ok bool) error {
	okn := 0
	if ok {
		okn = 1
	}
	_, err := s.db.Exec(`INSERT INTO share_events(ts, kind, kw, item_id, lang, ok) VALUES(?,?,?,?,?,?)`,
		time.Now().Unix(), kind, kw, itemID, lang, okn)
	return err
}

type KwCount struct {
	Kw string `json:"kw"`
	N  int    `json:"n"`
}

type ItemStat struct {
	ItemID  string `json:"itemId"`
	Views   int    `json:"views"`
	Helpful int    `json:"helpful"`
	NotHelp int    `json:"notHelp"`
}

type ShareStats struct {
	ZeroKw   []KwCount  `json:"zeroKw"`   // 搜了但没结果 → 内容缺口
	TopKw    []KwCount  `json:"topKw"`    // 搜了且有结果 → 热点词
	Views    []ItemStat `json:"views"`    // 条目浏览排行
	Feedback []ItemStat `json:"feedback"` // 条目反馈
	Total    int        `json:"total"`
}

func (s *Store) ShareStats() (*ShareStats, error) {
	st := &ShareStats{}
	_ = s.db.QueryRow(`SELECT count(*) FROM share_events`).Scan(&st.Total)

	rows, err := s.db.Query(`SELECT kw, count(*) n FROM share_events
		WHERE kind='search' AND ok=0 AND trim(kw)<>'' GROUP BY lower(kw) ORDER BY n DESC, kw LIMIT 60`)
	if err == nil {
		for rows.Next() {
			var k KwCount
			if rows.Scan(&k.Kw, &k.N) == nil {
				st.ZeroKw = append(st.ZeroKw, k)
			}
		}
		rows.Close()
	}
	rows, err = s.db.Query(`SELECT kw, count(*) n FROM share_events
		WHERE kind='search' AND ok=1 AND trim(kw)<>'' GROUP BY lower(kw) ORDER BY n DESC, kw LIMIT 30`)
	if err == nil {
		for rows.Next() {
			var k KwCount
			if rows.Scan(&k.Kw, &k.N) == nil {
				st.TopKw = append(st.TopKw, k)
			}
		}
		rows.Close()
	}
	rows, err = s.db.Query(`SELECT item_id, count(*) FROM share_events WHERE kind='view'
		AND item_id<>'' GROUP BY item_id ORDER BY count(*) DESC LIMIT 30`)
	if err == nil {
		for rows.Next() {
			var it ItemStat
			if rows.Scan(&it.ItemID, &it.Views) == nil {
				st.Views = append(st.Views, it)
			}
		}
		rows.Close()
	}
	rows, err = s.db.Query(`SELECT item_id,
		sum(CASE WHEN ok=1 THEN 1 ELSE 0 END), sum(CASE WHEN ok=0 THEN 1 ELSE 0 END)
		FROM share_events WHERE kind='feedback' AND item_id<>'' GROUP BY item_id`)
	if err == nil {
		for rows.Next() {
			var it ItemStat
			if rows.Scan(&it.ItemID, &it.Helpful, &it.NotHelp) == nil {
				st.Feedback = append(st.Feedback, it)
			}
		}
		rows.Close()
	}
	return st, nil
}

// JSONEqual 比较两个值的 JSON 表达（保留给调用方做差量判断）。
func JSONEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
