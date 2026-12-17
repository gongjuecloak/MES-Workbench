package service

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"momfaq/internal/logx"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"momfaq/internal/content"
	"momfaq/internal/model"
	"momfaq/internal/store"
)

// ReindexFromFiles 按内容目录重建结构化骨架。
//
// 只在两种场景使用：
//  1. 首次启动、数据库还没有任何条目，但 content/ 里已有历史正文；
//  2. 显式「从 Markdown 重建索引」的维护操作。
//
// 它会读取旧版 frontmatter 里的分类 / 标签等字段做一次性迁移；新格式正文没有
// 这些字段时按默认值登记（结构数据的事实来源是数据库，重建不应经常发生）。
func (s *Service) ReindexFromFiles() error {
	st, err := s.cs.Load()
	if err != nil {
		return fmt.Errorf("读取内容目录失败: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, _ := s.store.LoadMeta()
	oldTrans := map[string]store.TranslationMeta{}
	if old != nil {
		for _, tr := range old.Trans {
			oldTrans[tr.ItemID+"/"+tr.Lang] = tr
		}
	}
	revMax, _ := s.store.RevisionVersionMap()
	err = s.store.WithTx(func(tx *store.Tx) error {
		if err := tx.ReplaceTaxonomy(st.Languages, st.Categories, st.TagLibrary,
			st.Titles, st.Subtitles, st.Options, st.MasterLang, st.SchemaVersion); err != nil {
			return err
		}
		for i := range st.Items {
			it := &st.Items[i]
			if err := tx.UpsertItem(store.ItemMeta{
				ID: it.ID, Category: it.Category, Position: i, Collapsed: it.Collapsed,
				ReviewDays: it.ReviewDays, Tags: it.Tags, UpdatedAt: it.UpdatedAt,
			}); err != nil {
				return err
			}
			texts := map[string]string{}
			for _, l := range st.Languages {
				tr := it.TranslationOf(l.Code)
				rel := s.cs.BodyPath(l.Code, it.ID)
				body, err := s.cs.ReadBody(l.Code, it.ID)
				if err != nil {
					_ = tx.MarkTranslationMissing(it.ID, l.Code)
					continue
				}
				version := 0
				if o, ok := oldTrans[it.ID+"/"+l.Code]; ok {
					version = o.VersionNo
				}
				if m := revMax[it.ID+"/"+l.Code]; m > version {
					version = m
				}
				m := store.TranslationMeta{
					ItemID: it.ID, Lang: l.Code, Title: tr.Q, Status: defaultStatus(tr.Status),
					Owner: tr.Owner, Due: tr.Due, Note: tr.Note, FilePath: rel,
					ContentHash: body.Hash, Bytes: body.Bytes, UpdatedAt: it.UpdatedAt,
					Present: true, VersionNo: version,
				}
				if err := tx.UpsertTranslation(m); err != nil {
					return err
				}
				if err := tx.ReplaceImages(it.ID, l.Code, body.QImages); err != nil {
					return err
				}
				texts[l.Code] = strings.Join([]string{body.Q, body.A, it.Category, strings.Join(it.Tags, " ")}, " ")
			}
			if err := tx.ReindexFTS(it.ID, texts); err != nil {
				return err
			}
		}
		// 数据库里有、文件里已经没有的条目：删掉结构化登记（历史版本仍保留）。
		for _, im := range oldItemsNotIn(old, st) {
			if err := tx.DeleteItem(im.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.rev++
	if s.notify != nil {
		s.notify()
	}
	logx.Logger.Printf("[storage] 已从内容目录重建 %d 条知识的结构化索引", len(st.Items))
	return nil
}

func oldItemsNotIn(old *store.Meta, st *model.State) []store.ItemMeta {
	if old == nil {
		return nil
	}
	keep := map[string]bool{}
	for _, it := range st.Items {
		keep[it.ID] = true
	}
	out := []store.ItemMeta{}
	for _, im := range old.Items {
		if !keep[im.ID] {
			out = append(out, im)
		}
	}
	return out
}

// SyncResult 是一次外部改动同步的结果摘要。
type SyncResult struct {
	Changed  int      `json:"changed"`
	Added    int      `json:"added"`
	Missing  int      `json:"missing"`
	Snapshot string   `json:"snapshot,omitempty"`
	Files    []string `json:"files,omitempty"`
}

// SyncFromDisk 吸收外部对 Markdown 的修改：正文认文件，元数据保持数据库不动。
//
// 与旧版「一有变化就按文件重建整个索引」不同，这里只更新受影响的语种登记、
// 标题与全文索引，分类 / 标签 / 状态 / 负责人等结构化字段不会被文件覆盖。
func (s *Service) SyncFromDisk() (*SyncResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, err := s.store.LoadMeta()
	if err != nil {
		return nil, err
	}
	bodies, err := s.cs.ListBodies()
	if err != nil {
		return nil, err
	}
	oldItems := map[string]store.ItemMeta{}
	maxPos := 0
	for _, it := range meta.Items {
		oldItems[it.ID] = it
		if it.Position >= maxPos {
			maxPos = it.Position + 1
		}
	}
	oldTrans := map[string]store.TranslationMeta{}
	for _, tr := range meta.Trans {
		oldTrans[tr.ItemID+"/"+tr.Lang] = tr
	}
	langs := map[string]bool{}
	for _, l := range meta.Languages {
		langs[l.Code] = true
	}
	revMax, _ := s.store.RevisionVersionMap()

	res := &SyncResult{}
	changes := []externalChange{}
	seen := map[string]bool{}

	for _, b := range bodies {
		key := b.ID + "/" + b.Lang
		seen[key] = true
		if !langs[b.Lang] {
			langs[b.Lang] = true
			// 新语种：登记进数据库，名称先用代码，管理员可在界面改。
			if err := s.registerLanguage(b.Lang); err != nil {
				logx.Logger.Printf("[sync] 注册语种 %s 失败: %v", b.Lang, err)
			}
		}
		im, hasItem := oldItems[b.ID]
		if !hasItem {
			im = store.ItemMeta{ID: b.ID, Category: "未分类", Position: maxPos, Tags: []string{}}
			maxPos++
			res.Added++
		}
		ot, hasTr := oldTrans[key]
		version := ot.VersionNo
		if m := revMax[key]; m > version {
			version = m
		}
		version++
		kind := "external"
		if !hasItem {
			version = 1
			kind = "create"
		}
		if hasTr && ot.ContentHash == b.Hash && ot.Present && ot.FilePath == b.Path {
			continue
		}
		if hasTr && ot.ContentHash != b.Hash {
			res.Changed++
		}
		changes = append(changes, externalChange{
			body: b,
			item: im,
			tr: store.TranslationMeta{
				ItemID: b.ID, Lang: b.Lang, Title: b.Q, Status: defaultStatus(ot.Status),
				Owner: ot.Owner, Due: ot.Due, Note: ot.Note, FilePath: b.Path,
				ContentHash: b.Hash, Bytes: b.Bytes, UpdatedAt: time.Now().UTC().Format(time.RFC3339),
				Present: true, VersionNo: version,
			},
			version: version,
			kind:    kind,
		})
	}

	// 数据库标记存在、文件却消失的语种：保留元数据，只把 present 置 0。
	for key, tr := range oldTrans {
		if tr.Present && !seen[key] {
			res.Missing++
			if err := s.markMissing(tr.ItemID, tr.Lang); err != nil {
				logx.Logger.Printf("[sync] 标记缺失失败 %s: %v", key, err)
			}
		}
	}
	if len(changes) == 0 {
		// 外部改动可能已被服务自己吸收，刷新缓存避免 watcher 反复误判。
		s.cs.RefreshCache()
		return res, nil
	}

	snap, err := s.snapshotExternal(changes)
	if err != nil {
		return res, err
	}
	res.Snapshot = snap
	err = s.store.WithTx(func(tx *store.Tx) error {
		for _, c := range changes {
			if err := tx.UpsertItem(c.item); err != nil {
				return err
			}
			if err := tx.UpsertTranslation(c.tr); err != nil {
				return err
			}
			if err := tx.ReplaceImages(c.body.ID, c.body.Lang, c.body.QImages); err != nil {
				return err
			}
			texts := map[string]string{}
			texts[c.body.Lang] = strings.Join([]string{c.body.Q, c.body.A, c.item.Category, strings.Join(c.item.Tags, " ")}, " ")
			if err := tx.ReindexFTS(c.body.ID, texts); err != nil {
				return err
			}
			if err := tx.AddRevision(store.Revision{
				VersionNo: c.version, ItemID: c.body.ID, Lang: c.body.Lang, Actor: "外部修改",
				Role: "external", CreatedAt: time.Now().Format(time.RFC3339),
				Summary: "检测到内容文件被直接修改，已自动同步", ContentHash: c.body.Hash,
				FilePath: snap + "/_after/" + c.body.Path, Bytes: c.body.Bytes, Kind: c.kind, Snapshot: snap,
			}); err != nil {
				return err
			}
			res.Files = append(res.Files, c.body.Path)
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	s.cs.RefreshCache()
	s.rev++
	// 外部改动也进「最近更改」：谁（外部修改）改了哪条知识。
	evs := make([]store.Activity, 0, len(changes))
	now := time.Now().Format(time.RFC3339)
	for _, c := range changes {
		kind := "edit"
		text := "检测到正文文件被直接修改，已自动同步"
		if c.kind == "create" {
			kind, text = "create", "从外部文件收录为新知识"
		}
		evs = append(evs, store.Activity{
			Type: kind, ItemID: c.body.ID, Lang: c.body.Lang, Actor: "外部修改", Role: "external",
			Summary: text, Q: c.body.Q, Category: c.item.Category, CreatedAt: now,
		})
	}
	if len(evs) > 0 {
		_ = s.store.AddActivities(evs)
	}
	if st, err := s.loadLocked(); err == nil && s.after != nil {
		s.after(st)
	}
	if s.notify != nil {
		s.notify()
	}
	logx.Logger.Printf("[sync] 外部修改已同步 changed=%d added=%d missing=%d snapshot=%s", res.Changed, res.Added, res.Missing, snap)
	return res, nil
}

func (s *Service) registerLanguage(code string) error {
	meta, err := s.store.LoadMeta()
	if err != nil {
		return err
	}
	return s.store.WithTx(func(tx *store.Tx) error {
		return tx.EnsureLanguage(code, code, len(meta.Languages))
	})
}

func (s *Service) markMissing(itemID, lang string) error {
	return s.store.WithTx(func(tx *store.Tx) error {
		return tx.MarkTranslationMissing(itemID, lang)
	})
}

// snapshotExternal 把外部修改后的正文复制成不可变快照，供历史版本引用。
type externalChange struct {
	body    content.Body
	item    store.ItemMeta
	tr      store.TranslationMeta
	version int
	kind    string
}

func (s *Service) snapshotExternal(changes []externalChange) (string, error) {
	name, err := s.uniqueSnapshotName()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.hist, name)
	for _, c := range changes {
		p := filepath.Join(dir, "_after", filepath.FromSlash(c.body.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		raw, err := os.ReadFile(filepath.Join(s.cs.Dir(), filepath.FromSlash(c.body.Path)))
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			return "", err
		}
	}
	meta := map[string]any{"user": "外部修改", "role": "external",
		"at": time.Now().Format("2006-01-02 15:04:05"), "summary": "外部文件修改自动快照"}
	raw, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "_meta.json"), raw, 0o644); err != nil {
		return "", err
	}
	return name, nil
}

// BackfillRevisions 把历史快照目录登记进 revisions 表（一次性，幂等）。
func (s *Service) BackfillRevisions() {
	if v, _ := s.store.Meta("revisionsBackfilled"); v == "1" {
		return
	}
	entries, err := os.ReadDir(s.hist)
	if err != nil {
		_ = s.store.SetMeta("revisionsBackfilled", "1")
		return
	}
	names := []string{}
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	versions := map[string]int{}
	total := 0
	for _, name := range names {
		dir := filepath.Join(s.hist, name)
		meta := struct {
			User string `json:"user"`
			Role string `json:"role"`
			At   string `json:"at"`
		}{}
		if raw, err := os.ReadFile(filepath.Join(dir, "_meta.json")); err == nil {
			_ = json.Unmarshal(raw, &meta)
		}
		root := dir
		prefix := name + "/"
		if fi, err := os.Stat(filepath.Join(dir, "_after")); err == nil && fi.IsDir() {
			root = filepath.Join(dir, "_after")
			prefix = name + "/_after/"
		}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			parts := strings.SplitN(rel, "/", 2)
			if len(parts) != 2 {
				return nil
			}
			lang := parts[0]
			id := strings.TrimSuffix(parts[1], ".md")
			raw, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			key := id + "/" + lang
			n := versions[key]
			if n == 0 {
				existing, _ := s.store.RevisionVersionOf(id, lang)
				n = existing
			}
			n++
			versions[key] = n
			at := meta.At
			if at == "" {
				at = name
			}
			ok, err := s.store.AppendLegacyRevision(store.Revision{
				VersionNo: n, ItemID: id, Lang: lang, Actor: meta.User, Role: meta.Role,
				CreatedAt: at, Summary: "历史快照导入", ContentHash: content.HashBytes(raw, lang, id),
				FilePath: prefix + rel, Bytes: int64(len(raw)), Kind: "legacy", Snapshot: name,
			})
			if err == nil && ok {
				total++
			}
			return nil
		})
	}
	_ = s.store.SetMeta("revisionsBackfilled", "1")
	if total > 0 {
		logx.Logger.Printf("[storage] 历史版本登记完成：%d 条（来自 %d 个快照目录）", total, len(names))
	}
}
