package content

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"momfaq/internal/model"
)

// Body 是一个「知识 × 语种」的正文（Markdown 文件的事实内容）。
type Body struct {
	ID      string        `json:"id"`
	Lang    string        `json:"lang"`
	Q       string        `json:"q"`
	A       string        `json:"a"`
	QImages []model.Image `json:"qImages,omitempty"`
	Hash    string        `json:"hash"`
	Bytes   int64         `json:"bytes"`
	Path    string        `json:"path"` // 相对内容目录
}

// BodyPath 返回正文文件的相对路径：<lang>/<id>.md。
func (s *Store) BodyPath(lang, id string) string { return docPath(lang, id) }

// ReadBody 读取一个语种的正文；文件不存在返回 os.ErrNotExist。
func (s *Store) ReadBody(lang, id string) (*Body, error) {
	rel := docPath(lang, id)
	raw, err := os.ReadFile(filepath.Join(s.dir, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	d, err := parseDoc(rel, raw)
	if err != nil {
		return nil, err
	}
	if d.ID == "" {
		d.ID = id
	}
	if d.Lang == "" || d.Lang == "und" {
		d.Lang = lang
	}
	return &Body{
		ID: d.ID, Lang: d.Lang, Q: d.Q, A: d.A, QImages: d.QImages,
		Hash: contentHash(d), Bytes: int64(len(raw)), Path: rel,
	}, nil
}

// HashBytes 计算一段正文的规范哈希（与保存服务登记到 SQLite 的值一致）。
func HashBytes(raw []byte, lang, id string) string {
	d, err := parseDoc(docPath(lang, id), raw)
	if err != nil {
		return hashBytes(raw)
	}
	if d.ID == "" {
		d.ID = id
	}
	if d.Lang == "" || d.Lang == "und" {
		d.Lang = lang
	}
	return contentHash(d)
}

// EncodeBody 把正文编码成带最小 frontmatter 的 Markdown。
func EncodeBody(b Body) []byte {
	return []byte(formatDoc(Doc{
		ID: b.ID, Lang: b.Lang, Q: b.Q, A: b.A, QImages: b.QImages,
	}))
}

// DecodeBody 解析一段历史正文（快照里的 Markdown）。
func DecodeBody(raw []byte, lang, id string) (Body, error) {
	rel := docPath(lang, id)
	d, err := parseDoc(rel, raw)
	if err != nil {
		return Body{}, err
	}
	if d.ID == "" {
		d.ID = id
	}
	if d.Lang == "" || d.Lang == "und" {
		d.Lang = lang
	}
	return Body{
		ID: d.ID, Lang: d.Lang, Q: d.Q, A: d.A, QImages: d.QImages,
		Hash: contentHash(d), Bytes: int64(len(raw)), Path: rel,
	}, nil
}

// WriteAtomic 原子写入一个正文文件（临时文件 + rename），供保存服务调用。
// 只接受形如 <lang>/<id>.md 的相对路径，防止路径穿越。
func (s *Store) WriteAtomic(rel string, raw []byte) error {
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	if rel == "" || strings.Contains(rel, "..") || !strings.HasSuffix(rel, ".md") {
		return fmt.Errorf("非法的正文路径: %s", rel)
	}
	p := filepath.Join(s.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return atomicWrite(p, raw)
}

// Remove 删除一个正文文件（不存在不报错）。
func (s *Store) Remove(rel string) error {
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	if rel == "" || strings.Contains(rel, "..") {
		return nil
	}
	err := os.Remove(filepath.Join(s.dir, filepath.FromSlash(rel)))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Exists 判断正文文件是否存在。
func (s *Store) Exists(rel string) bool {
	_, err := os.Stat(filepath.Join(s.dir, filepath.FromSlash(rel)))
	return err == nil
}

// ListBodies 遍历内容目录里的全部正文（用于一致性检查与迁移）。
func (s *Store) ListBodies() ([]Body, error) {
	out := []Body{}
	err := filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Name() == TaxonomyFile || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		rel, _ := filepath.Rel(s.dir, p)
		rel = filepath.ToSlash(rel)
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		doc, err := parseDoc(rel, raw)
		if err != nil {
			return nil
		}
		lang := strings.ToLower(filepath.ToSlash(filepath.Dir(rel)))
		if doc.Lang == "" || doc.Lang == "und" {
			doc.Lang = lang
		}
		id := doc.ID
		if id == "" {
			id = strings.TrimSuffix(filepath.Base(rel), ".md")
			doc.ID = id
		}
		out = append(out, Body{
			ID: id, Lang: doc.Lang, Q: doc.Q, A: doc.A, QImages: doc.QImages,
			Hash: contentHash(doc), Bytes: int64(len(raw)), Path: rel,
		})
		return nil
	})
	return out, err
}

// UpdateCache 让 watcher 的文件缓存跟上服务自己的写入，避免下次 Scan 误判为外部改动。
func (s *Store) UpdateCache(rel string, raw []byte) {
	rel = filepath.ToSlash(rel)
	d, err := parseDoc(rel, raw)
	if err != nil {
		s.DropCache(rel)
		return
	}
	fi, statErr := os.Stat(filepath.Join(s.dir, filepath.FromSlash(rel)))
	meta := fileMeta{hash: contentHash(d), updated: d.Updated}
	if statErr == nil {
		meta.size, meta.mod = fi.Size(), fi.ModTime().Unix()
	}
	s.mu.Lock()
	s.cache[rel] = meta
	s.mu.Unlock()
}

// DropCache 移除已删除文件的缓存。
func (s *Store) DropCache(rel string) {
	rel = filepath.ToSlash(rel)
	s.mu.Lock()
	delete(s.cache, rel)
	s.mu.Unlock()
}

// RefreshCache 重新扫描一遍正文缓存（外部同步完成后调用）。
func (s *Store) RefreshCache() {
	cache := map[string]fileMeta{}
	_ = filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") || d.Name() == TaxonomyFile {
			return nil
		}
		rel, _ := filepath.Rel(s.dir, p)
		rel = filepath.ToSlash(rel)
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		doc, err := parseDoc(rel, raw)
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		cache[rel] = fileMeta{size: info.Size(), mod: info.ModTime().Unix(), hash: contentHash(doc), updated: doc.Updated}
		return nil
	})
	s.mu.Lock()
	s.cache = cache
	if fi, err := os.Stat(filepath.Join(s.dir, TaxonomyFile)); err == nil {
		s.taxonomy = fileMeta{size: fi.Size(), mod: fi.ModTime().Unix()}
	}
	s.mu.Unlock()
}

// StripLegacyMetadata 把升级前带 category/tags/status/... 的旧 frontmatter
// 重写成最小正文格式。内容哈希只覆盖正文，因此不会制造新版本。
func (s *Store) StripLegacyMetadata() (int, error) {
	legacyKeys := []string{"category:", "order:", "status:", "tags:", "updated:", "owner:", "due:", "note:", "review_days:"}
	stripped := 0
	bodies, err := s.ListBodies()
	if err != nil {
		return 0, err
	}
	for _, b := range bodies {
		p := filepath.Join(s.dir, filepath.FromSlash(b.Path))
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		hasLegacy := false
		head := string(raw)
		if i := strings.Index(head, "\n---\n"); i > 0 {
			head = head[:i]
		}
		for _, k := range legacyKeys {
			if strings.Contains(head, k) {
				hasLegacy = true
				break
			}
		}
		if !hasLegacy {
			continue
		}
		out := EncodeBody(b)
		if err := s.WriteAtomic(b.Path, out); err != nil {
			return stripped, err
		}
		s.UpdateCache(b.Path, out)
		stripped++
	}
	return stripped, nil
}
