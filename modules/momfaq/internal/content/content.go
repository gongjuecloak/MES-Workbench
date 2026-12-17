// Package content 是「MD 为主」的那一层：磁盘上的 Markdown 文件是唯一事实来源。
//
// 每个条目每种语言一个文件：
//
//	content/<lang>/<item-id>.md
//	---
//	id: qa_xxx
//	lang: zh
//	category: 故障与异常类
//	order: 1
//	status: synced
//	tags: PDA, 防错
//	updated: 2026-12-07T08:33:00Z
//	q: 扫码提示未匹配到生产任务，怎么处理？
//	q_images:
//	  - ./images/q_1.webp | 问题截图
//	---
//
//	（正文 = 回答的 Markdown）
//
// content/_taxonomy.json 存「目录类」信息：语种、分类顺序、标签库、标题/副标题、生成选项。
// 这些都是人定的清单，用 JSON 比硬塞进正文更合适。
//
// 这里不做任何数据库操作；上层的 SQLite 只是本目录的一份投影（索引）。
package content

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"momfaq/internal/model"
)

// TaxonomyFile 是目录类配置的文件名。
const TaxonomyFile = "_taxonomy.json"

// Doc 是磁盘上的一个「条目 × 语种」文件。
type Doc struct {
	ID         string
	Lang       string
	Category   string
	Order      int
	Status     string
	Tags       []string
	Q          string
	A          string
	QImages    []model.Image
	Owner      string
	Due        string
	Note       string
	ReviewDays int // 复核周期（天），0 = 不启用
	Updated    string
}

type fileMeta struct {
	size    int64
	mod     int64
	hash    string // 内容哈希，不含 updated 时间戳
	updated string // 上一次真正改动时写入 frontmatter 的时间
}

// Store 管理内容目录，并缓存每个文件的尺寸/时间/内容哈希用于增量写盘。
type Store struct {
	dir string

	mu       sync.Mutex
	cache    map[string]fileMeta // 相对路径 -> 元信息
	taxonomy fileMeta            // _taxonomy.json 的元信息（语种/分类/标签库）
	rev      int64

	// OnChange 在覆盖某个文件前回调，旧字节 / 新字节交给上层做历史快照
	//（before 存到快照根，after 存到 _after/，凑成一次保存的完整变更集）。
	OnChange func(rel string, before, after []byte)
}

// New 绑定内容目录（不存在则创建）。
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建内容目录失败: %w", err)
	}
	s := &Store{dir: dir, cache: map[string]fileMeta{}, rev: 1}
	if fi, err := os.Stat(filepath.Join(dir, TaxonomyFile)); err == nil {
		s.taxonomy = fileMeta{size: fi.Size(), mod: fi.ModTime().Unix()}
	}
	return s, nil
}

// Dir 返回内容目录。
func (s *Store) Dir() string { return s.dir }

// Rev 返回内容版本号，每次外部改动递增，用于前端做乐观并发控制。
func (s *Store) Rev() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rev
}

func (s *Store) bump() { s.rev++ }

// Publish 在「索引重建成功之后」推进版本号。
//
// 之前 Scan() 一发现磁盘变化就 bump，前端可能在 reindex 还没完成时拿到新 rev，
// 于是停止拉取，看到的是旧索引。现在 Scan 只报告变化，由上层在 reindex 成功后调用这里。
func (s *Store) Publish() { s.bump() }

// VerifyDocs 逐个解析内容文件，返回格式问题、缺 ID、同语种重复条目等结构性问题。
func (s *Store) VerifyDocs() ([]string, error) {
	issues := []string{}
	seen := map[string]bool{}
	err := filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			issues = append(issues, fmt.Sprintf("无法访问 %s: %v", p, err))
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		rel, _ := filepath.Rel(s.dir, p)
		rel = filepath.ToSlash(rel)
		raw, err := os.ReadFile(p)
		if err != nil {
			issues = append(issues, fmt.Sprintf("读取失败 %s: %v", rel, err))
			return nil
		}
		doc, err := parseDoc(rel, raw)
		if err != nil {
			issues = append(issues, fmt.Sprintf("解析失败 %s: %v", rel, err))
			return nil
		}
		if doc.ID == "" {
			issues = append(issues, fmt.Sprintf("缺 id: %s", rel))
		}
		if doc.Lang == "" || doc.Lang == "und" {
			issues = append(issues, fmt.Sprintf("语种不明: %s", rel))
		}
		// 分类等结构化字段的事实来源是 SQLite，不再要求出现在 Markdown 里。
		key := doc.ID + "/" + doc.Lang
		if seen[key] {
			issues = append(issues, fmt.Sprintf("重复条目: %s", key))
		}
		seen[key] = true
		return nil
	})
	return issues, err
}

// HasFiles 判断内容目录里是否已经有条目文件。
func (s *Store) HasFiles() bool {
	found := false
	_ = filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".md") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// ---------------- 读取 ----------------

// Load 把整个内容目录读成一个状态快照。
func (s *Store) Load() (*model.State, error) {
	tax, err := s.readTaxonomy()
	if err != nil {
		return nil, err
	}
	if tax.SchemaVersion == "" {
		tax.SchemaVersion = model.SchemaVersion
	}
	st := &model.State{
		SchemaVersion: tax.SchemaVersion,
		MasterLang:    tax.MasterLang,
		Languages:     tax.Languages,
		Titles:        tax.Titles,
		Subtitles:     tax.Subtitles,
		Categories:    tax.Categories,
		TagLibrary:    tax.TagLibrary,
		Options:       tax.Options,
		Items:         []model.Item{},
	}

	type agg struct {
		item      *model.Item
		order     int
		catByLang map[string]string
	}
	byID := map[string]*agg{}
	orderOf := []string{}
	cache := map[string]fileMeta{}
	langSeen := map[string]bool{}

	err = filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if name == TaxonomyFile || !strings.HasSuffix(name, ".md") {
			return nil
		}
		rel, _ := filepath.Rel(s.dir, p)
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		doc, err := parseDoc(rel, raw)
		if err != nil {
			// 单个坏文件不该拖垮整个工作台，跳过并继续
			return nil
		}
		cache[rel] = fileMeta{
			size: info.Size(), mod: info.ModTime().Unix(),
			hash: contentHash(doc), updated: doc.Updated,
		}
		if doc.ID == "" {
			doc.ID = strings.TrimSuffix(filepath.Base(rel), ".md")
		}
		langSeen[doc.Lang] = true

		a := byID[doc.ID]
		if a == nil {
			a = &agg{
				item: &model.Item{
					ID:           doc.ID,
					Category:     doc.Category,
					Tags:         []string{},
					Translations: map[string]model.Translation{},
				},
				order:     doc.Order,
				catByLang: map[string]string{},
			}
			byID[doc.ID] = a
			orderOf = append(orderOf, doc.ID)
		}
		if doc.Category != "" {
			a.catByLang[doc.Lang] = doc.Category
		}
		if doc.Order != 0 {
			a.order = doc.Order
		}
		if doc.ReviewDays > 0 {
			a.item.ReviewDays = doc.ReviewDays
		}
		// updated 取各语种里最新的一个，重启后「最近编辑」时间不丢
		if doc.Updated > a.item.UpdatedAt {
			a.item.UpdatedAt = doc.Updated
		}
		for _, t := range doc.Tags {
			exists := false
			for _, x := range a.item.Tags {
				if x == t {
					exists = true
					break
				}
			}
			if !exists {
				a.item.Tags = append(a.item.Tags, t)
			}
		}
		a.item.Translations[doc.Lang] = model.Translation{
			Q:       doc.Q,
			A:       doc.A,
			QImages: doc.QImages,
			Status:  defaultStatus(doc.Status),
			Owner:   doc.Owner,
			Due:     doc.Due,
			Note:    doc.Note,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// 分类以主语言为准，缺了就用其它语种的
	for _, id := range orderOf {
		a := byID[id]
		if c, ok := a.catByLang[st.MasterLang]; ok && c != "" {
			a.item.Category = c
		} else if a.item.Category == "" {
			for _, c := range a.catByLang {
				a.item.Category = c
				break
			}
		}
		if a.item.Category == "" {
			a.item.Category = "未分类"
		}
	}

	ids := append([]string{}, orderOf...)
	sort.SliceStable(ids, func(i, j int) bool {
		oi, oj := byID[ids[i]].order, byID[ids[j]].order
		if oi != oj {
			return oi < oj
		}
		return ids[i] < ids[j]
	})
	for _, id := range ids {
		st.Items = append(st.Items, *byID[id].item)
	}

	// 目录里出现的新语种也注册进来（有人在 content/ja/ 里放了文件）
	for _, lang := range sortedKeys(langSeen) {
		if !st.HasLang(lang) {
			st.Languages = append(st.Languages, model.Language{Code: lang, Name: lang})
		}
	}
	if len(st.Languages) == 0 {
		st.Languages = []model.Language{{Code: "zh", Name: "中文"}}
		st.MasterLang = "zh"
	}
	st.Normalize()

	taxMeta := fileMeta{}
	if fi, err := os.Stat(filepath.Join(s.dir, TaxonomyFile)); err == nil {
		taxMeta = fileMeta{size: fi.Size(), mod: fi.ModTime().Unix()}
	}
	s.mu.Lock()
	s.cache = cache
	s.taxonomy = taxMeta
	s.mu.Unlock()
	return st, nil
}

// ---------------- 写入 ----------------

// Save 把状态写回内容目录：只重写内容变了的文件，并清理已删除条目的文件。
// 返回实际写盘的文件数。
func (s *Store) Save(st *model.State) (int, error) {
	st.Normalize()
	written := 0
	expected := map[string]bool{}

	if err := s.writeTaxonomy(st); err != nil {
		return written, err
	}

	s.mu.Lock()
	cache := s.cache
	s.mu.Unlock()

	newCache := map[string]fileMeta{}
	now := time.Now().UTC().Format(time.RFC3339)
	// 语种目录只建一次，别在每条每语言上都去 MkdirAll 一遍
	for _, l := range st.Languages {
		if err := os.MkdirAll(filepath.Join(s.dir, strings.ToLower(l.Code)), 0o755); err != nil {
			return written, err
		}
	}
	for i := range st.Items {
		it := st.Items[i]
		for _, l := range st.Languages {
			tr, ok := it.Translations[l.Code]
			if !ok {
				continue
			}
			doc := Doc{
				ID:         it.ID,
				Lang:       l.Code,
				Category:   it.Category,
				Order:      i + 1,
				Status:     defaultStatus(tr.Status),
				Tags:       it.Tags,
				Q:          tr.Q,
				A:          tr.A,
				QImages:    tr.QImages,
				Owner:      tr.Owner,
				Due:        tr.Due,
				Note:       tr.Note,
				ReviewDays: it.ReviewDays,
			}
			rel := docPath(doc.Lang, doc.ID)
			expected[rel] = true
			h := contentHash(doc) // 不含 updated，避免"每次保存都算改动"
			if prev, ok := cache[rel]; ok && prev.hash == h {
				doc.Updated = prev.updated
				newCache[rel] = prev
				continue
			}
			// 前端带来的条目时间优先（与「最近编辑」一致），否则用当前时间
			if it.UpdatedAt != "" {
				doc.Updated = it.UpdatedAt
			} else {
				doc.Updated = now
			}
			raw := []byte(formatDoc(doc))
			p := filepath.Join(s.dir, rel)
			// 只有外部确实动过文件（mtime 变了）才备份，正常编辑不制造 .bak 垃圾
			if prev, ok := cache[rel]; ok && prev.hash != h && prev.mod != 0 {
				if fi, err := os.Stat(p); err == nil && fi.ModTime().Unix() != prev.mod {
					if old, err := os.ReadFile(p); err == nil {
						_ = os.WriteFile(p+".bak", old, 0o644)
					}
				}
			}
			if s.OnChange != nil {
				old, _ := os.ReadFile(p)
				if len(old) > 0 {
					s.OnChange(rel, old, raw)
				}
			}
			if err := atomicWrite(p, raw); err != nil {
				return written, err
			}
			written++
			if fi, err := os.Stat(p); err == nil {
				newCache[rel] = fileMeta{size: fi.Size(), mod: fi.ModTime().Unix(), hash: h, updated: now}
			} else {
				newCache[rel] = fileMeta{hash: h, updated: now}
			}
		}
	}

	// 删除条目后，磁盘上对应的文件也要消失（只删我们认识的 .md）
	for rel := range cache {
		if expected[rel] || strings.HasSuffix(rel, ".bak") {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, rel))
	}

	taxMeta := fileMeta{}
	if fi, err := os.Stat(filepath.Join(s.dir, TaxonomyFile)); err == nil {
		taxMeta = fileMeta{size: fi.Size(), mod: fi.ModTime().Unix()}
	}
	s.mu.Lock()
	s.cache = newCache
	s.taxonomy = taxMeta
	s.rev++
	s.mu.Unlock()
	return written, nil
}

func (s *Store) writeTaxonomy(st *model.State) error {
	tax := taxonomy{
		SchemaVersion: st.SchemaVersion,
		MasterLang:    st.MasterLang,
		Languages:     st.Languages,
		Titles:        st.Titles,
		Subtitles:     st.Subtitles,
		Categories:    st.Categories,
		TagLibrary:    st.TagLibrary,
		Options:       st.Options,
	}
	raw, err := json.MarshalIndent(tax, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(s.dir, TaxonomyFile)
	if old, err := os.ReadFile(p); err == nil && string(old) == string(raw) {
		return nil
	}
	return atomicWrite(p, raw)
}

// ---------------- 变更扫描 ----------------

// Scan 比较磁盘与缓存，返回是否有外部改动（新增 / 删除 / 修改 / taxonomy 变化）。
// 注意：这里刻意不推进 rev —— 版本号由上层在 reindex 成功后用 Publish() 推进。
func (s *Store) Scan() (bool, error) {
	s.mu.Lock()
	old := make(map[string]fileMeta, len(s.cache))
	for k, v := range s.cache {
		old[k] = v
	}
	oldTax := s.taxonomy
	s.mu.Unlock()

	seen := map[string]fileMeta{}
	changed := false
	err := filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if d.Name() != TaxonomyFile && !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		rel, _ := filepath.Rel(s.dir, p)
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return nil
		}
		seen[rel] = fileMeta{size: info.Size(), mod: info.ModTime().Unix()}
		if rel == TaxonomyFile {
			// 单独与 taxonomy 基线比较，避免它不在 old 缓存里而被误判为新增。
			return nil
		}
		if prev, ok := old[rel]; !ok || prev.size != info.Size() || prev.mod != info.ModTime().Unix() {
			changed = true
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	for rel := range old {
		if _, ok := seen[rel]; !ok {
			changed = true
		}
	}
	taxNow := fileMeta{}
	// taxonomy 可能不存在（首次启动），这时以 0 值作为基线。
	if fi, err := os.Stat(filepath.Join(s.dir, TaxonomyFile)); err == nil {
		taxNow = fileMeta{size: fi.Size(), mod: fi.ModTime().Unix()}
	}
	if taxNow.size != oldTax.size || taxNow.mod != oldTax.mod {
		changed = true
	}
	return changed, nil
}

// ---------------- 文件格式 ----------------

type taxonomy struct {
	SchemaVersion string            `json:"schemaVersion"`
	MasterLang    string            `json:"masterLang"`
	Languages     []model.Language  `json:"languages"`
	Titles        map[string]string `json:"titles"`
	Subtitles     map[string]string `json:"subtitles"`
	Categories    []string          `json:"categories"`
	TagLibrary    []string          `json:"tagLibrary"`
	Options       model.Options     `json:"options"`
}

func (s *Store) readTaxonomy() (taxonomy, error) {
	tax := taxonomy{
		SchemaVersion: model.SchemaVersion,
		MasterLang:    "zh",
		Languages: []model.Language{
			{Code: "zh", Name: "中文"},
			{Code: "en", Name: "English"},
			{Code: "vi", Name: "Tiếng Việt"},
		},
		Titles:     map[string]string{},
		Subtitles:  map[string]string{},
		Categories: []string{},
		TagLibrary: []string{},
		Options:    model.Options{IncludeToc: true, AutoSave: true},
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, TaxonomyFile))
	if err != nil {
		return tax, nil
	}
	if err := json.Unmarshal(raw, &tax); err != nil {
		return tax, fmt.Errorf("%s 解析失败: %w", TaxonomyFile, err)
	}
	if tax.Titles == nil {
		tax.Titles = map[string]string{}
	}
	if tax.Subtitles == nil {
		tax.Subtitles = map[string]string{}
	}
	return tax, nil
}

var (
	reSafeID   = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	reSafeLang = regexp.MustCompile(`[^a-z0-9-]+`)
)

func docPath(lang, id string) string {
	l := reSafeLang.ReplaceAllString(strings.ToLower(lang), "")
	if l == "" {
		l = "und"
	}
	safe := reSafeID.ReplaceAllString(id, "-")
	return l + "/" + safe + ".md"
}

const fm = "---"

// formatDoc 只写正文相关字段。
//
// 分类 / 标签 / 状态 / 顺序 / 负责人 / 截止日期 / 复核周期都是 SQLite 的结构化
// 数据，不再复制进 Markdown：文件里只保留「这条正文属于谁」与问题、回答、图片引用。
// 旧版 frontmatter 里的额外字段仍可被 parseDoc 读取，用于一次性迁移。
func formatDoc(d Doc) string {
	q := strings.ReplaceAll(strings.ReplaceAll(d.Q, "\r", ""), "\n", " ")
	var b strings.Builder
	b.WriteString(fm + "\n")
	fmt.Fprintf(&b, "id: %s\n", d.ID)
	fmt.Fprintf(&b, "lang: %s\n", d.Lang)
	fmt.Fprintf(&b, "q: %s\n", q)
	if len(d.QImages) > 0 {
		b.WriteString("q_images:\n")
		for _, im := range d.QImages {
			fmt.Fprintf(&b, "  - %s | %s\n", im.Src, strings.ReplaceAll(im.Alt, "|", "/"))
		}
	}
	b.WriteString(fm + "\n\n")
	b.WriteString(strings.TrimRight(d.A, "\n"))
	b.WriteString("\n")
	return b.String()
}

func parseDoc(rel string, raw []byte) (Doc, error) {
	langDir := filepath.ToSlash(filepath.Dir(rel))
	if langDir == "." {
		langDir = ""
	}
	d := Doc{Lang: strings.ToLower(langDir)}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")

	if strings.HasPrefix(text, fm+"\n") {
		rest := text[len(fm)+1:]
		end := strings.Index(rest, "\n"+fm+"\n")
		if end < 0 {
			if strings.HasSuffix(rest, "\n"+fm) {
				end = len(rest) - len(fm) - 1
			} else {
				return d, fmt.Errorf("%s 的 frontmatter 没有结束标记", rel)
			}
		}
		head := rest[:end]
		body := ""
		if end+len(fm)+2 <= len(rest) {
			body = rest[end+len(fm)+3:]
		}
		d.A = strings.TrimRight(body, "\n")

		inImages := false
		for _, line := range strings.Split(head, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			if inImages && strings.HasPrefix(trimmed, "- ") {
				item := strings.TrimPrefix(trimmed, "- ")
				parts := strings.SplitN(item, "|", 2)
				im := model.Image{Src: strings.TrimSpace(parts[0])}
				if len(parts) > 1 {
					im.Alt = strings.TrimSpace(parts[1])
				}
				if im.Src != "" {
					d.QImages = append(d.QImages, im)
				}
				continue
			}
			inImages = false
			kv := strings.SplitN(trimmed, ":", 2)
			if len(kv) != 2 {
				continue
			}
			key := strings.TrimSpace(kv[0])
			val := unquote(strings.TrimSpace(kv[1]))
			switch key {
			case "id":
				d.ID = val
			case "lang":
				d.Lang = strings.ToLower(val)
			case "category":
				d.Category = val
			case "order":
				d.Order, _ = strconv.Atoi(val)
			case "status":
				d.Status = val
			case "updated":
				d.Updated = val
			case "review_days":
				d.ReviewDays, _ = strconv.Atoi(val)
			case "q":
				d.Q = val
			case "owner":
				d.Owner = val
			case "due":
				d.Due = val
			case "note":
				d.Note = val
			case "tags":
				if val != "" {
					for _, t := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == '，' }) {
						if t = strings.TrimSpace(t); t != "" {
							d.Tags = append(d.Tags, t)
						}
					}
				}
			case "q_images":
				inImages = true
			}
		}
		if d.Lang == "" {
			d.Lang = "und"
		}
		return d, nil
	}

	// 没有 frontmatter：按「整篇 = 回答」处理，文件名兜底当 ID
	d.ID = strings.TrimSuffix(filepath.Base(rel), ".md")
	d.A = strings.TrimSpace(text)
	d.Category = "未分类"
	if d.Lang == "" {
		d.Lang = "zh"
	}
	return d, nil
}

func unquote(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

func defaultStatus(s string) string {
	switch s {
	case "synced", "review", "draft":
		return s
	}
	return "draft"
}

// contentHash 只覆盖正文（问题 / 回答 / 图片引用），
// 分类、标签、状态等元数据不进 Markdown，也不应触发文件重写。
func contentHash(d Doc) string {
	var b strings.Builder
	b.WriteString(d.ID + "\x00" + d.Lang + "\x00" + d.Q + "\x00" + d.A + "\x00")
	for _, im := range d.QImages {
		b.WriteString(im.Src + "\x01" + im.Alt + "\x02")
	}
	return hashBytes([]byte(b.String()))
}

func hashBytes(b []byte) string {
	sum := sha1.Sum(b)
	return hex.EncodeToString(sum[:])
}

func atomicWrite(p string, raw []byte) error {
	dir := filepath.Dir(p)
	tmp, err := os.CreateTemp(dir, ".tmp-*.md")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, p); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
