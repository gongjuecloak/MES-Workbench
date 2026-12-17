package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"momfaq/internal/content"
	"momfaq/internal/model"
	"momfaq/internal/store"
)

// RestoreRevision 把某条历史版本恢复成当前正文。
//
// 关键约束：恢复不是「覆盖历史」，而是以旧正文为输入再保存一次，
// 因此会生成新的版本号与新的 Markdown 快照，旧版本永远保留。
func (s *Service) RestoreRevision(revID int64, actor, role string) (*model.State, *store.Revision, error) {
	rev, err := s.store.GetRevision(revID)
	if err != nil {
		return nil, nil, err
	}
	if rev == nil {
		return nil, nil, fmt.Errorf("版本不存在")
	}
	raw, err := s.readRevisionFile(rev.FilePath)
	if err != nil {
		return nil, nil, fmt.Errorf("读取历史正文失败: %w", err)
	}
	st, err := s.Load()
	if err != nil {
		return nil, nil, err
	}
	body := content.Body{ID: rev.ItemID, Lang: rev.Lang}
	if parsed, perr := content.DecodeBody(raw, rev.Lang, rev.ItemID); perr == nil {
		body = parsed
	} else {
		body.A = string(raw)
	}
	idx := -1
	for i := range st.Items {
		if st.Items[i].ID == rev.ItemID {
			idx = i
			break
		}
	}
	if idx < 0 {
		// 条目已被删除：恢复历史正文时一并把条目按最小元数据重建。
		st.Items = append(st.Items, model.Item{
			ID: rev.ItemID, Category: "未分类", Tags: []string{},
			Translations: map[string]model.Translation{},
		})
		idx = len(st.Items) - 1
	}
	it := &st.Items[idx]
	tr := it.Translations[rev.Lang]
	tr.Q = body.Q
	tr.A = body.A
	tr.QImages = body.QImages
	if tr.Status == "" {
		tr.Status = "draft"
	}
	it.Translations[rev.Lang] = tr
	summary := fmt.Sprintf("恢复「%s」至版本 v%d（%s）", trimTitle(body.Q), rev.VersionNo, rev.CreatedAt)
	if _, err := s.Save(st, SaveOptions{
		Actor: actor, Role: role, Summary: summary, Kind: "restore", Force: true,
	}); err != nil {
		return nil, nil, err
	}
	fresh, err := s.Load()
	return fresh, rev, err
}

func trimTitle(q string) string {
	q = strings.TrimSpace(q)
	r := []rune(q)
	if len(r) > 30 {
		return string(r[:30]) + "…"
	}
	if q == "" {
		return "（无标题）"
	}
	return q
}

// readRevisionFile 读取历史快照正文；file_path 相对 history 根，禁止路径穿越。
func (s *Service) readRevisionFile(rel string) ([]byte, error) {
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	if rel == "" || strings.Contains(rel, "..") {
		return nil, fmt.Errorf("非法的历史正文路径")
	}
	return os.ReadFile(filepath.Join(s.hist, filepath.FromSlash(rel)))
}

// RevisionContent 返回某版本的正文（用于差异对比）。
func (s *Service) RevisionContent(revID int64) (*store.Revision, []byte, error) {
	rev, err := s.store.GetRevision(revID)
	if err != nil || rev == nil {
		return rev, nil, err
	}
	raw, err := s.readRevisionFile(rev.FilePath)
	return rev, raw, err
}

// CurrentBody 返回某条知识某语种的当前正文（不存在返回空）。
func (s *Service) CurrentBody(itemID, lang string) (content.Body, bool) {
	b, err := s.cs.ReadBody(lang, itemID)
	if err != nil {
		return content.Body{ID: itemID, Lang: lang}, false
	}
	return *b, true
}

// RevisionContentByNo 取某条知识某语种指定版本号的正文。
func (s *Service) RevisionContentByNo(itemID, lang string, version int) (*store.Revision, []byte, error) {
	list, _, err := s.store.ListRevisions(store.RevisionFilter{ItemID: itemID, Lang: lang, Limit: 500})
	if err != nil {
		return nil, nil, err
	}
	for _, r := range list {
		if r.VersionNo == version {
			raw, err := s.readRevisionFile(r.FilePath)
			return &r, raw, err
		}
	}
	return nil, nil, fmt.Errorf("版本 v%d 不存在", version)
}

// Revisions 列出历史版本（业务层不直接查库）。
func (s *Service) Revisions(f store.RevisionFilter) ([]store.Revision, int, error) {
	return s.store.ListRevisions(f)
}

// PublishRecords 列出审核 / 发布记录。
func (s *Service) PublishRecords(itemID string, limit int) ([]store.PublishRecord, error) {
	return s.store.ListPublishRecords(itemID, limit)
}

// SaveLogs 列出保存日志。
func (s *Service) SaveLogs(limit int) ([]store.SaveLog, error) {
	return s.store.ListSaveLogs(limit)
}

// nowStamp 供历史摘要使用。
func nowStamp() string { return time.Now().Format("2006-01-02 15:04:05") }
