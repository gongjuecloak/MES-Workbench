// Package service 是内容保存服务：唯一允许同时操作 Markdown 正文与 SQLite 元数据的层。
//
// 它集中处理：
//   - 正文与元数据的读取装配（数据库管结构，文件管正文）；
//   - 临时文件写入 → 原子替换；
//   - 数据库事务；
//   - 历史版本快照与版本登记；
//   - 保存日志、失败重试、事务回滚；
//   - 文件与数据库一致性检查、异常恢复。
//
// 任何 HTTP handler / 业务模块都不允许自己拼 SQL 或直接改正文文件，必须走这里。
package service

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"momfaq/internal/logx"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"momfaq/internal/content"
	"momfaq/internal/model"
	"momfaq/internal/store"
)

// Deps 是保存服务的外部依赖。
type Deps struct {
	Store       *store.Store
	Content     *content.Store
	DataDir     string
	HistoryDir  string
	HistoryKeep int
	Version     string
	// AfterSave 在保存成功后执行（生成 dist、推送 SSE 等），不能返回错误。
	AfterSave func(*model.State)
	// Notify 通知前端内容有变化。
	Notify func()
}

// Service 是内容保存服务。
type Service struct {
	store  *store.Store
	cs     *content.Store
	data   string
	hist   string
	keep   int
	after  func(*model.State)
	notify func()

	mu  sync.RWMutex
	rev int64
}

// New 构造保存服务。
func New(d Deps) *Service {
	return &Service{
		store: d.Store, cs: d.Content, data: d.DataDir, hist: d.HistoryDir,
		keep: d.HistoryKeep, after: d.AfterSave, notify: d.Notify,
		rev: 1,
	}
}

// Rev 返回内容版本号（前端乐观并发控制使用）。
func (s *Service) Rev() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rev
}

// BumpRev 外部改动同步后推进版本号。
func (s *Service) bumpRev() { s.rev++ }

// Store 暴露只读的数据库句柄，供查询类接口（活动、讨论、审计等）使用。
// 写结构化数据必须走本服务，不允许 handler 直接写库。
func (s *Service) Store() *store.Store { return s.store }

// ContentDir 返回正文目录。
func (s *Service) ContentDir() string { return s.cs.Dir() }

// DBPath 返回数据库路径。
func (s *Service) DBPath() string { return s.store.Path() }

// Load 装配完整状态：SQLite 提供全部结构化字段，Markdown 提供正文。
func (s *Service) Load() (*model.State, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadLocked()
}

func (s *Service) loadLocked() (*model.State, error) {
	meta, err := s.store.LoadMeta()
	if err != nil {
		return nil, err
	}
	// 首次启动 / 空库但有历史正文：先按文件重建一次元数据骨架。
	if len(meta.Items) == 0 && s.cs.HasFiles() {
		if err := s.ReindexFromFiles(); err != nil {
			return nil, err
		}
		if meta, err = s.store.LoadMeta(); err != nil {
			return nil, err
		}
	}
	return s.assemble(meta), nil
}

// assemble 把元数据与正文拼成前端使用的完整状态。
func (s *Service) assemble(meta *store.Meta) *model.State {
	st := &model.State{
		SchemaVersion: meta.SchemaVer,
		MasterLang:    meta.MasterLang,
		Languages:     meta.Languages,
		Titles:        meta.Titles,
		Subtitles:     meta.Subtitles,
		Categories:    meta.Categories,
		TagLibrary:    meta.Tags,
		Options:       meta.Options,
		Items:         make([]model.Item, 0, len(meta.Items)),
		SavedAt:       meta.SavedAt,
	}
	if st.SchemaVersion == "" {
		st.SchemaVersion = model.SchemaVersion
	}
	if len(st.Languages) == 0 {
		st.Languages = []model.Language{{Code: "zh", Name: "中文"}}
	}
	if st.Titles == nil {
		st.Titles = map[string]string{}
	}
	if st.Subtitles == nil {
		st.Subtitles = map[string]string{}
	}

	transByItem := map[string]map[string]store.TranslationMeta{}
	for _, tr := range meta.Trans {
		m := transByItem[tr.ItemID]
		if m == nil {
			m = map[string]store.TranslationMeta{}
			transByItem[tr.ItemID] = m
		}
		m[tr.Lang] = tr
	}

	for _, im := range meta.Items {
		it := model.Item{
			ID: im.ID, Category: im.Category, Tags: append([]string{}, im.Tags...),
			Collapsed: im.Collapsed, UpdatedAt: im.UpdatedAt, ReviewDays: im.ReviewDays,
			Translations: map[string]model.Translation{},
		}
		if it.Category == "" {
			it.Category = "未分类"
		}
		for _, l := range st.Languages {
			tm := transByItem[im.ID][l.Code]
			body := s.readBody(tm, l.Code, im.ID)
			tr := model.Translation{
				Q: tm.Title, A: "", QImages: []model.Image{},
				Status: defaultStatus(tm.Status), Owner: tm.Owner, Due: tm.Due, Note: tm.Note,
			}
			if body != nil {
				tr.Q = body.Q
				tr.A = body.A
				tr.QImages = nonNilImages(body.QImages)
				if tr.Q == "" {
					tr.Q = tm.Title
				}
			}
			it.Translations[l.Code] = tr
		}
		st.Items = append(st.Items, it)
	}
	st.Categories = st.CategoryList()
	return st
}

func (s *Service) readBody(tm store.TranslationMeta, lang, id string) *content.Body {
	path := tm.FilePath
	if path == "" {
		path = s.cs.BodyPath(lang, id)
	}
	if !s.cs.Exists(path) {
		return nil
	}
	b, err := s.cs.ReadBody(lang, id)
	if err != nil {
		logx.Logger.Printf("[storage] 读取正文失败 %s/%s: %v", lang, id, err)
		return nil
	}
	return b
}

// SaveOptions 描述一次保存的来源与语义。
type SaveOptions struct {
	Actor   string
	Role    string
	Summary string
	Minor   bool
	Kind    string // save | restore | import | external | manual
	Force   bool   // 跳过外部改动检测（恢复 / 迁移时使用）
}

// SaveResult 返回保存结果。
type SaveResult struct {
	FilesWritten int
	Bytes        int64
	Items        int
	Versions     []store.Revision
	Snapshot     string
	Rev          int64
	LogID        int64
	DiffAdded    []string
	DiffRemoved  []string
	DiffChanged  []string
}

func (r *SaveResult) versionIDs() []string {
	out := make([]string, 0, len(r.Versions))
	for _, v := range r.Versions {
		out = append(out, fmt.Sprintf("%s/%s@%d", v.ItemID, v.Lang, v.VersionNo))
	}
	return out
}

type plannedFile struct {
	rel     string
	body    content.Body
	raw     []byte
	hash    string
	exists  bool
	before  []byte
	dirty   bool
	oldMeta store.TranslationMeta
	meta    store.TranslationMeta
}

type savePlan struct {
	files    []*plannedFile
	removed  []store.TranslationMeta
	removedI []store.ItemMeta
	items    []store.ItemMeta
	trans    []store.TranslationMeta
	ftsDirty map[string]bool // 分类 / 标签变化会影响检索文本
}

// Save 保存完整状态：正文进 Markdown，结构化字段进 SQLite，历史版本进快照。
func (s *Service) Save(st *model.State, opt SaveOptions) (*SaveResult, error) {
	if st == nil {
		return nil, fmt.Errorf("状态为空")
	}
	if opt.Kind == "" {
		opt.Kind = "save"
	}
	st.Normalize()
	s.mu.Lock()
	defer s.mu.Unlock()

	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		res, err := s.saveOnce(st, opt, attempt)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retryable(err) {
			break
		}
		time.Sleep(time.Duration(attempt) * 150 * time.Millisecond)
	}
	return nil, lastErr
}

type retriableErr struct{ error }

func retryable(err error) bool {
	_, ok := err.(retriableErr)
	return ok
}

func (s *Service) saveOnce(st *model.State, opt SaveOptions, attempt int) (res *SaveResult, err error) {
	started := time.Now()
	meta, err := s.store.LoadMeta()
	if err != nil {
		return nil, err
	}
	plan, err := s.buildPlan(st, meta, opt)
	if err != nil {
		return nil, err
	}
	res = &SaveResult{Items: len(st.Items), Rev: s.rev}
	for _, f := range plan.files {
		if f.dirty {
			res.FilesWritten++
			res.Bytes += int64(len(f.raw))
			res.Versions = append(res.Versions, store.Revision{
				VersionNo: f.meta.VersionNo, ItemID: f.body.ID, Lang: f.body.Lang,
				ContentHash: f.hash, Bytes: int64(len(f.raw)),
			})
		}
	}

	// 没有正文变化时只写元数据（状态 / 标签 / 负责人等），不制造历史版本。
	dirty := res.FilesWritten
	snapName := ""
	journalDir := ""
	if dirty > 0 {
		var snapErr error
		journalDir, snapName, snapErr = s.prepareJournal(plan, opt)
		if snapErr != nil {
			return nil, snapErr
		}
	}
	cleanup := func() {
		if journalDir != "" {
			_ = os.RemoveAll(journalDir)
		}
	}
	defer func() {
		if err != nil {
			if journalDir != "" {
				s.rollbackFiles(plan, journalDir)
			}
			if snapName != "" {
				_ = os.RemoveAll(filepath.Join(s.hist, snapName))
			}
			cleanup()
		}
	}()

	if dirty > 0 {
		if snapName == "" {
			snapName, err = s.writeSnapshot(plan, opt)
			if err != nil {
				return nil, err
			}
		}
		for _, f := range plan.files {
			if !f.dirty {
				continue
			}
			if err := s.cs.WriteAtomic(f.rel, f.raw); err != nil {
				return nil, retriableErr{fmt.Errorf("写入正文失败 %s: %w", f.rel, err)}
			}
			s.cs.UpdateCache(f.rel, f.raw)
		}
		for _, rm := range plan.removed {
			rel := rm.FilePath
			if rel == "" {
				rel = s.cs.BodyPath(rm.Lang, rm.ItemID)
			}
			if err := s.cs.Remove(rel); err != nil {
				return nil, retriableErr{fmt.Errorf("删除旧正文失败 %s: %w", rel, err)}
			}
			s.cs.DropCache(rel)
		}
	}

	// 数据库事务：元数据 + 版本登记 + 审核发布记录 + 保存日志。
	var logID int64
	dbtxErr := s.store.WithTx(func(tx *store.Tx) error {
		if err := tx.ReplaceTaxonomy(st.Languages, st.Categories, st.TagLibrary,
			st.Titles, st.Subtitles, st.Options, st.MasterLang, st.SchemaVersion); err != nil {
			return err
		}
		for _, it := range plan.items {
			if err := tx.UpsertItem(it); err != nil {
				return err
			}
		}
		for _, rm := range plan.removedI {
			if err := tx.DeleteItem(rm.ID); err != nil {
				return err
			}
		}
		for _, rm := range plan.removed {
			if err := tx.DeleteTranslation(rm.ItemID, rm.Lang); err != nil {
				return err
			}
		}
		for _, f := range plan.files {
			if err := tx.UpsertTranslation(f.meta); err != nil {
				return err
			}
			if f.dirty {
				if err := tx.ReplaceImages(f.body.ID, f.body.Lang, f.body.QImages); err != nil {
					return err
				}
			}
		}
		// FTS：只重建正文或检索相关字段发生变化的条目。
		if err := s.reindexChangedFTS(tx, st, plan); err != nil {
			return err
		}
		// 历史版本登记：指向不可变快照。
		for _, f := range plan.files {
			if !f.dirty {
				continue
			}
			rel := snapName + "/_after/" + f.rel
			if err := tx.AddRevision(store.Revision{
				VersionNo: f.meta.VersionNo, ItemID: f.body.ID, Lang: f.body.Lang,
				Actor: opt.Actor, Role: opt.Role, CreatedAt: started.Format(time.RFC3339),
				Summary: opt.Summary, ContentHash: f.hash, FilePath: rel,
				Bytes: int64(len(f.raw)), Kind: opt.Kind, Snapshot: snapName,
			}); err != nil {
				return err
			}
			pr := statusTransition(f, opt)
			if pr.ItemID != "" {
				if err := tx.AddPublishRecord(pr); err != nil {
					return err
				}
			}
		}
		var err error
		logID, err = tx.AddSaveLog(store.SaveLog{
			Op: opt.Kind, Actor: opt.Actor, Role: opt.Role, StartedAt: started.Format(time.RFC3339),
			Status: "pending", Attempt: attempt, FilesWritten: res.FilesWritten,
			Items: len(st.Items), Bytes: res.Bytes, Summary: opt.Summary, Journal: journalDir,
		})
		return err
	})
	if dbtxErr != nil {
		err = retriableErr{fmt.Errorf("数据库事务失败: %w", dbtxErr)}
		_, _ = s.store.AddSaveLogOutsideTx(store.SaveLog{
			Op: opt.Kind, Actor: opt.Actor, Role: opt.Role, StartedAt: started.Format(time.RFC3339),
			FinishedAt: time.Now().Format(time.RFC3339), Status: "failed", Attempt: attempt,
			FilesWritten: 0, Items: len(st.Items), Error: err.Error(), Summary: opt.Summary,
		})
		return nil, err
	}

	// 提交成功后收尾：日志、版本号、快照保留、dist、通知。
	_ = s.store.FinishSaveLog(logID, "ok", "", res.FilesWritten, res.Bytes, attempt)
	res.LogID = logID
	res.Snapshot = snapName
	s.rev++
	res.Rev = s.rev
	cleanup()
	if snapName != "" {
		s.PruneHistory(s.keep)
	}
	if s.after != nil {
		s.after(st)
	}
	if s.notify != nil {
		s.notify()
	}
	logx.Logger.Printf("[save] op=%s items=%d files=%d bytes=%d attempt=%d snapshot=%s total=%s",
		opt.Kind, len(st.Items), res.FilesWritten, res.Bytes, attempt, snapName, time.Since(started))
	return res, nil
}

// buildPlan 对比数据库登记与目标状态，得出需要写哪些文件、登记哪些元数据。
func (s *Service) buildPlan(st *model.State, meta *store.Meta, opt SaveOptions) (*savePlan, error) {
	plan := &savePlan{ftsDirty: map[string]bool{}}
	now := time.Now().UTC().Format(time.RFC3339)
	oldItems := map[string]store.ItemMeta{}
	for _, it := range meta.Items {
		oldItems[it.ID] = it
	}
	oldTrans := map[string]store.TranslationMeta{}
	for _, tr := range meta.Trans {
		oldTrans[tr.ItemID+"/"+tr.Lang] = tr
	}
	revMax, _ := s.store.RevisionVersionMap()
	nextItems := map[string]bool{}
	nextTrans := map[string]bool{}

	for i := range st.Items {
		it := &st.Items[i]
		nextItems[it.ID] = true
		im := store.ItemMeta{
			ID: it.ID, Category: it.Category, Position: i, Collapsed: it.Collapsed,
			ReviewDays: it.ReviewDays, Tags: append([]string{}, it.Tags...),
			UpdatedAt: it.UpdatedAt,
		}
		if im.UpdatedAt == "" {
			if old, ok := oldItems[it.ID]; ok {
				im.UpdatedAt = old.UpdatedAt
			}
		}
		plan.items = append(plan.items, im)
		if old, ok := oldItems[it.ID]; !ok || old.Category != im.Category || !sameStrings(old.Tags, im.Tags) {
			plan.ftsDirty[it.ID] = true
		}

		for _, l := range st.Languages {
			tr := it.TranslationOf(l.Code)
			body := content.Body{
				ID: it.ID, Lang: l.Code, Q: tr.Q, A: tr.A,
				QImages: nonNilImages(tr.QImages),
			}
			raw := content.EncodeBody(body)
			hash := content.HashBytes(raw, l.Code, it.ID)
			rel := s.cs.BodyPath(l.Code, it.ID)
			nextTrans[it.ID+"/"+l.Code] = true

			old := oldTrans[it.ID+"/"+l.Code]
			pf := &plannedFile{rel: rel, body: body, raw: raw, hash: hash, exists: s.cs.Exists(rel), oldMeta: old}
			if pf.exists {
				pf.before, _ = os.ReadFile(filepath.Join(s.cs.Dir(), filepath.FromSlash(rel)))
			}
			// 外部改动检测：磁盘正文与库登记不一致，说明有人绕过工作台改了文件。
			if !opt.Force && old.Present && old.ContentHash != "" && pf.exists {
				if diskHash := content.HashBytes(pf.before, l.Code, it.ID); diskHash != old.ContentHash {
					return nil, fmt.Errorf("正文 %s 已被外部修改且尚未同步，请刷新页面后重试", rel)
				}
			}
			version := old.VersionNo
			if m := revMax[it.ID+"/"+l.Code]; m > version {
				version = m
			}
			dirty := !old.Present || old.ContentHash != hash || old.FilePath != rel || !pf.exists
			if dirty {
				version++
				if version < 1 {
					version = 1
				}
			}
			pf.dirty = dirty
			pf.meta = store.TranslationMeta{
				ItemID: it.ID, Lang: l.Code, Title: tr.Q, Status: defaultStatus(tr.Status),
				Owner: tr.Owner, Due: tr.Due, Note: tr.Note, FilePath: rel,
				ContentHash: hash, Bytes: int64(len(raw)), Present: true,
				UpdatedAt: chooseTime(tr, im.UpdatedAt, now), VersionNo: version,
			}
			plan.files = append(plan.files, pf)
			plan.trans = append(plan.trans, pf.meta)
		}
	}
	for key, tr := range oldTrans {
		if !nextTrans[key] {
			plan.removed = append(plan.removed, tr)
		}
	}
	for _, it := range meta.Items {
		if !nextItems[it.ID] {
			plan.removedI = append(plan.removedI, it)
		}
	}
	return plan, nil
}

func nonNilImages(imgs []model.Image) []model.Image {
	if imgs == nil {
		return []model.Image{}
	}
	return imgs
}

func chooseTime(tr model.Translation, fallback, now string) string {
	if fallback != "" {
		return fallback
	}
	if now == "" {
		return time.Now().UTC().Format(time.RFC3339)
	}
	return now
}

// prepareJournal 把「保存前正文」落到 journal 目录，作为失败回滚与崩溃恢复的依据。
func (s *Service) prepareJournal(plan *savePlan, opt SaveOptions) (string, string, error) {
	dir := filepath.Join(s.data, "journal", fmt.Sprintf("save_%s_%d", time.Now().Format("20060102_150405"), time.Now().UnixNano()%100000))
	if err := os.MkdirAll(filepath.Join(dir, "before"), 0o755); err != nil {
		return "", "", err
	}
	for _, f := range plan.files {
		if !f.exists || !f.dirty {
			continue
		}
		p := filepath.Join(dir, "before", filepath.FromSlash(f.rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", "", err
		}
		// 0 字节文件也要备份，否则回滚时无法区分「原本存在但为空」与「本次新建」。
		if err := os.WriteFile(p, f.before, 0o644); err != nil {
			return "", "", err
		}
	}
	for _, rm := range plan.removed {
		rel := rm.FilePath
		if rel == "" {
			rel = s.cs.BodyPath(rm.Lang, rm.ItemID)
		}
		if raw, err := os.ReadFile(filepath.Join(s.cs.Dir(), filepath.FromSlash(rel))); err == nil {
			p := filepath.Join(dir, "before", filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, raw, 0o644)
		}
	}
	meta := map[string]any{
		"op": opt.Kind, "actor": opt.Actor, "role": opt.Role,
		"summary": opt.Summary, "startedAt": time.Now().Format(time.RFC3339),
	}
	raw, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "journal.json"), raw, 0o644); err != nil {
		return "", "", err
	}
	return dir, "", nil
}

// writeSnapshot 把本次变更的「保存前 / 保存后」写进历史目录，返回快照名。
func (s *Service) writeSnapshot(plan *savePlan, opt SaveOptions) (string, error) {
	name, err := s.uniqueSnapshotName()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.hist, name)
	for _, f := range plan.files {
		if !f.dirty {
			continue
		}
		if len(f.before) > 0 {
			p := filepath.Join(dir, filepath.FromSlash(f.rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return "", err
			}
			if err := os.WriteFile(p, f.before, 0o644); err != nil {
				return "", err
			}
		}
		p := filepath.Join(dir, "_after", filepath.FromSlash(f.rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, f.raw, 0o644); err != nil {
			return "", err
		}
	}
	meta := map[string]any{
		"user": opt.Actor, "role": opt.Role, "at": time.Now().Format("2006-01-02 15:04:05"),
		"summary": opt.Summary,
	}
	raw, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "_meta.json"), raw, 0o644); err != nil {
		return "", err
	}
	return name, nil
}

func (s *Service) uniqueSnapshotName() (string, error) {
	base := time.Now().Format("20060102_150405")
	// 同一秒内多次保存：直接用 _2/_3 后缀避让，不阻塞写入。
	for i := 0; i < 100; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s_%d", base, i+1)
		}
		if _, err := os.Stat(filepath.Join(s.hist, name)); os.IsNotExist(err) {
			return name, nil
		}
	}
	return "", fmt.Errorf("无法分配历史快照目录名")
}

// rollbackFiles 用 journal 里的备份把正文恢复到保存前，并删掉本次新建的文件。
func (s *Service) rollbackFiles(plan *savePlan, journalDir string) {
	for _, f := range plan.files {
		if !f.dirty {
			continue
		}
		target := filepath.Join(s.cs.Dir(), filepath.FromSlash(f.rel))
		if f.exists {
			p := filepath.Join(journalDir, "before", filepath.FromSlash(f.rel))
			if raw, err := os.ReadFile(p); err == nil {
				_ = os.MkdirAll(filepath.Dir(target), 0o755)
				_ = os.WriteFile(target, raw, 0o644)
				continue
			}
		} else {
			_ = os.Remove(target)
		}
	}
	for _, rm := range plan.removed {
		rel := rm.FilePath
		if rel == "" {
			rel = s.cs.BodyPath(rm.Lang, rm.ItemID)
		}
		if raw, err := os.ReadFile(filepath.Join(journalDir, "before", filepath.FromSlash(rel))); err == nil {
			target := filepath.Join(s.cs.Dir(), filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(target), 0o755)
			_ = os.WriteFile(target, raw, 0o644)
		}
	}
}

// reindexChangedFTS 重建正文 / 分类 / 标签 / 标题有变化的条目的全文索引。
func (s *Service) reindexChangedFTS(tx *store.Tx, st *model.State, plan *savePlan) error {
	changed := map[string]bool{}
	for _, f := range plan.files {
		if f.dirty {
			changed[f.body.ID] = true
		}
	}
	for id := range plan.ftsDirty {
		changed[id] = true
	}
	for id := range changed {
		texts := map[string]string{}
		for i := range st.Items {
			it := &st.Items[i]
			if it.ID != id {
				continue
			}
			for _, l := range st.Languages {
				tr := it.TranslationOf(l.Code)
				text := strings.Join([]string{tr.Q, tr.A, it.Category, strings.Join(it.Tags, " ")}, " ")
				if strings.TrimSpace(text) != "" {
					texts[l.Code] = text
				}
			}
			break
		}
		if err := tx.ReindexFTS(id, texts); err != nil {
			return err
		}
	}
	return nil
}

// statusTransition 把状态流转映射成审核 / 发布记录；没有变化返回零值记录（不写库）。
func statusTransition(f *plannedFile, opt SaveOptions) store.PublishRecord {
	from, to := defaultStatus(f.oldMeta.Status), defaultStatus(f.meta.Status)
	if f.oldMeta.Status == "" {
		from = ""
	}
	if from == to {
		return store.PublishRecord{}
	}
	action := "status_change"
	switch {
	case to == "review":
		action = "submit_review"
	case from == "review" && to == "synced":
		action = "publish"
	case from == "synced" && to != "synced":
		action = "unpublish"
	case to == "draft":
		action = "return_draft"
	}
	return store.PublishRecord{
		ItemID: f.body.ID, Lang: f.body.Lang, Action: action,
		FromStatus: from, ToStatus: to, Actor: opt.Actor, Role: opt.Role,
		Note: opt.Summary, CreatedAt: time.Now().Format(time.RFC3339),
	}
}

func defaultStatus(s string) string {
	switch s {
	case "synced", "review", "draft":
		return s
	}
	return "draft"
}

// fingerprint 计算一段正文的短哈希（与 content.contentHash 口径一致）。
func fingerprint(raw []byte) string {
	sum := sha1.Sum(raw)
	return hex.EncodeToString(sum[:])
}

// sortedKeys 返回有序 map 键。
func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RegisterBaselineHashes 在版本升级后给「有正文但还没有内容哈希」的登记补基线。
//
// 这不是版本，也不产生历史记录：只是把当前文件指纹登记进数据库，
// 避免首次升级时 watcher 把每个历史文件都误当成「外部修改」。
func (s *Service) RegisterBaselineHashes() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta, err := s.store.LoadMeta()
	if err != nil {
		return 0, err
	}
	bodies, err := s.cs.ListBodies()
	if err != nil {
		return 0, err
	}
	byKey := map[string]content.Body{}
	for _, b := range bodies {
		byKey[b.ID+"/"+b.Lang] = b
	}
	need := []store.TranslationMeta{}
	for _, tr := range meta.Trans {
		if tr.ContentHash != "" || !tr.Present {
			continue
		}
		b, ok := byKey[tr.ItemID+"/"+tr.Lang]
		if !ok {
			continue
		}
		if tr.Title == "" {
			tr.Title = b.Q
		}
		tr.FilePath = b.Path
		tr.ContentHash = b.Hash
		tr.Bytes = b.Bytes
		need = append(need, tr)
	}
	if len(need) == 0 {
		// 顺手清理旧版 frontmatter 里的结构化字段副本，避免两边漂移。
		if n, err := s.cs.StripLegacyMetadata(); err == nil && n > 0 {
			logx.Logger.Printf("[storage] 已把 %d 个旧正文文件收敛为最小 frontmatter", n)
		}
		s.cs.RefreshCache()
		return 0, nil
	}
	if err := s.store.WithTx(func(tx *store.Tx) error {
		for _, tr := range need {
			if err := tx.UpsertTranslation(tr); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	if n, err := s.cs.StripLegacyMetadata(); err == nil && n > 0 {
		logx.Logger.Printf("[storage] 已把 %d 个旧正文文件收敛为最小 frontmatter", n)
	}
	s.cs.RefreshCache()
	logx.Logger.Printf("[storage] 已为 %d 个正文登记基线哈希（升级迁移，不产生版本）", len(need))
	return len(need), nil
}

// RestoreBodiesFromLegacy 把旧版 SQLite 里残留的正文导出成 Markdown 文件。
//
// 只在升级后发现「库里有知识、content/ 却缺正文」时使用，属于一次性救援，
// 不创建版本记录；导出后由 RegisterBaselineHashes 登记基线。
func (s *Service) RestoreBodiesFromLegacy() (int, error) {
	if s.store.LegacyBodyCount() == 0 {
		return 0, nil
	}
	bodies, err := s.store.LegacyBodies()
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	written := 0
	for _, b := range bodies {
		rel := s.cs.BodyPath(b.Lang, b.ItemID)
		if s.cs.Exists(rel) {
			continue
		}
		imgs := []model.Image{}
		if raw, err := s.store.ImagesOf(b.ItemID, b.Lang); err == nil {
			for _, im := range raw {
				imgs = append(imgs, model.Image{Src: im.Src, Alt: im.Alt})
			}
		}
		raw := content.EncodeBody(content.Body{
			ID: b.ItemID, Lang: b.Lang, Q: b.Q, A: b.A, QImages: imgs,
		})
		if err := s.cs.WriteAtomic(rel, raw); err != nil {
			logx.Logger.Printf("[recover] 导出旧正文失败 %s: %v", rel, err)
			continue
		}
		s.cs.UpdateCache(rel, raw)
		written++
	}
	if written > 0 {
		logx.Logger.Printf("[recover] 已把 %d 个旧版正文从 SQLite 救援回 Markdown", written)
	}
	return written, nil
}

// DropLegacyBodies 在正文确认落盘后清理救援副本。
func (s *Service) DropLegacyBodies() error { return s.store.DropLegacyBodies() }

// FinalizeLegacyBodies 确认旧正文副本都已落到 Markdown 后，删掉 SQLite 里的救援副本，
// 避免同一份正文在库与文件里长期并存（架构要求：正文只有 Markdown 一份事实来源）。
func (s *Service) FinalizeLegacyBodies() {
	if s.store.LegacyBodyCount() == 0 {
		_ = s.store.DropLegacyBodies()
		return
	}
	bodies, err := s.store.LegacyBodies()
	if err != nil {
		return
	}
	for _, b := range bodies {
		if !s.cs.Exists(s.cs.BodyPath(b.Lang, b.ItemID)) {
			logx.Logger.Printf("[recover] 仍有正文未落盘，保留救援副本：%s/%s", b.Lang, b.ItemID)
			return
		}
	}
	if err := s.store.DropLegacyBodies(); err == nil {
		logx.Logger.Printf("[storage] 旧版正文已全部落到 Markdown，SQLite 救援副本已清理")
	}
}

// PruneHistory 只清理「没有任何版本记录引用」的遗留快照目录。
//
// 被 revisions 引用的快照永远保留：历史只追加，不覆盖、不删除。
// keep 仅作为扫描上限的提示（保留最近的若干份），真正决定去留的是引用关系。
func (s *Service) PruneHistory(keep int) {
	entries, err := os.ReadDir(s.hist)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for i, name := range names {
		if keep > 0 && i < keep {
			continue
		}
		ref, err := s.store.IsSnapshotReferenced(name)
		if err != nil || ref {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.hist, name)); err == nil {
			logx.Logger.Printf("[history] 清理未被引用的遗留快照 %s", name)
		}
	}
}
