package service

import (
	"encoding/json"
	"fmt"
	"momfaq/internal/logx"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"momfaq/internal/content"
	"momfaq/internal/store"
)

// Issue 一条存储一致性问题。
type Issue struct {
	Kind   string `json:"kind"` // missing_file | hash_mismatch | orphan_file | path_mismatch | missing_revision | stale_present
	ItemID string `json:"itemId,omitempty"`
	Lang   string `json:"lang,omitempty"`
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail"`
}

// Report 一致性检查结果。
type Report struct {
	OK        bool    `json:"ok"`
	CheckedAt string  `json:"checkedAt"`
	Items     int     `json:"items"`
	Files     int     `json:"files"`
	Revisions int     `json:"revisions"`
	Issues    []Issue `json:"issues"`
	Errors    int     `json:"errors"`
	Warnings  int     `json:"warnings"`
}

// Verify 检查 SQLite 登记与 Markdown 正文是否一一对应。
func (s *Service) Verify() (*Report, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.verifyLocked()
}

func (s *Service) verifyLocked() (*Report, error) {
	meta, err := s.store.LoadMeta()
	if err != nil {
		return nil, err
	}
	bodies, err := s.cs.ListBodies()
	if err != nil {
		return nil, err
	}
	rep := &Report{CheckedAt: nowStamp(), Items: len(meta.Items), Files: len(bodies), OK: true}
	byPath := map[string]content.Body{}
	byKey := map[string]content.Body{}
	for _, b := range bodies {
		byPath[b.Path] = b
		byKey[b.ID+"/"+b.Lang] = b
	}
	known := map[string]bool{}
	{
		for _, tr := range meta.Trans {
			key := tr.ItemID + "/" + tr.Lang
			known[key] = true
			rel := tr.FilePath
			if rel == "" {
				rel = s.cs.BodyPath(tr.Lang, tr.ItemID)
			}
			b, ok := byPath[rel]
			if !ok {
				if b2, ok2 := byKey[key]; ok2 {
					b, ok, rel = b2, true, b2.Path
				}
			}
			if !ok {
				if tr.Present {
					rep.Issues = append(rep.Issues, Issue{Kind: "missing_file", ItemID: tr.ItemID, Lang: tr.Lang,
						Path: rel, Detail: "数据库登记存在，但正文文件缺失"})
					rep.Errors++
				}
				continue
			}
			if !tr.Present {
				rep.Issues = append(rep.Issues, Issue{Kind: "stale_present", ItemID: tr.ItemID, Lang: tr.Lang,
					Path: rel, Detail: "文件存在，但数据库标记为缺失（可执行同步修复）"})
				rep.Warnings++
			}
			if tr.ContentHash != "" && tr.ContentHash != b.Hash {
				rep.Issues = append(rep.Issues, Issue{Kind: "hash_mismatch", ItemID: tr.ItemID, Lang: tr.Lang,
					Path: rel, Detail: "正文内容与数据库登记哈希不一致"})
				rep.Errors++
			}
			if tr.FilePath != "" && tr.FilePath != b.Path {
				rep.Issues = append(rep.Issues, Issue{Kind: "path_mismatch", ItemID: tr.ItemID, Lang: tr.Lang,
					Path: rel, Detail: "数据库登记的路径是 " + tr.FilePath})
				rep.Warnings++
			}
		}
	}
	for _, b := range bodies {
		if !known[b.ID+"/"+b.Lang] {
			rep.Issues = append(rep.Issues, Issue{Kind: "orphan_file", ItemID: b.ID, Lang: b.Lang,
				Path: b.Path, Detail: "正文文件没有对应的数据库登记（可执行同步收录）"})
			rep.Warnings++
		}
	}
	revs, total, err := s.store.ListRevisions(store.RevisionFilter{Limit: 500})
	if err == nil {
		rep.Revisions = total
		withRev := map[string]bool{}
		for _, r := range revs {
			withRev[r.ItemID+"/"+r.Lang] = true
		}
		{
			for _, tr := range meta.Trans {
				if tr.Present && tr.VersionNo > 0 && !withRev[tr.ItemID+"/"+tr.Lang] {
					rep.Issues = append(rep.Issues, Issue{Kind: "missing_revision", ItemID: tr.ItemID, Lang: tr.Lang,
						Detail: fmt.Sprintf("登记版本号 v%d，但没有对应的历史版本记录", tr.VersionNo)})
					rep.Warnings++
				}
			}
		}
	}
	if rep.Errors > 0 {
		rep.OK = false
	}
	return rep, nil
}

// Repair 按模式修复一致性问题。
//
// 支持的模式：
//   - sync    ：正文为事实来源，把磁盘上的改动 / 孤立文件同步进数据库（推荐）；
//   - mark    ：数据库为事实来源，把缺失文件标记为 present=0（保留元数据）；
//   - version ：为「有正文但没有任何版本记录」的语种补一份当前快照版本。
func (s *Service) Repair(mode string) (map[string]any, error) {
	switch mode {
	case "", "sync":
		res, err := s.SyncFromDisk()
		if err != nil {
			return nil, err
		}
		return map[string]any{"mode": "sync", "result": res}, nil
	case "mark":
		s.mu.Lock()
		defer s.mu.Unlock()
		rep, err := s.verifyLocked()
		if err != nil {
			return nil, err
		}
		marked := 0
		for _, is := range rep.Issues {
			if is.Kind == "missing_file" {
				if err := s.markMissing(is.ItemID, is.Lang); err == nil {
					marked++
				}
			}
		}
		return map[string]any{"mode": "mark", "marked": marked}, nil
	case "version":
		n, err := s.registerCurrentVersions()
		if err != nil {
			return nil, err
		}
		return map[string]any{"mode": "version", "registered": n}, nil
	default:
		return nil, fmt.Errorf("未知修复模式: %s", mode)
	}
}

// registerCurrentVersions 给没有任何版本记录的现存正文补登记一个当前版本。
func (s *Service) registerCurrentVersions() (int, error) {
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
	revs, _, err := s.store.ListRevisions(store.RevisionFilter{Limit: 500})
	if err != nil {
		return 0, err
	}
	has := map[string]bool{}
	for _, r := range revs {
		has[r.ItemID+"/"+r.Lang] = true
	}
	missing := []content.Body{}
	for _, b := range bodies {
		if !has[b.ID+"/"+b.Lang] {
			missing = append(missing, b)
		}
	}
	if len(missing) == 0 {
		return 0, nil
	}
	_ = meta
	snap, err := s.snapshotBodies(missing, "版本记录补建")
	if err != nil {
		return 0, err
	}
	count := 0
	err = s.store.WithTx(func(tx *store.Tx) error {
		for _, b := range missing {
			n, err := tx.NextVersionNo(b.ID, b.Lang)
			if err != nil {
				return err
			}
			if err := tx.AddRevision(store.Revision{
				VersionNo: n, ItemID: b.ID, Lang: b.Lang, Actor: "系统", Role: "system",
				CreatedAt: time.Now().Format(time.RFC3339), Summary: "版本记录补建",
				ContentHash: b.Hash, FilePath: snap + "/_after/" + b.Path, Bytes: b.Bytes,
				Kind: "repair", Snapshot: snap,
			}); err != nil {
				return err
			}
			count++
		}
		return nil
	})
	return count, err
}

func (s *Service) snapshotBodies(bodies []content.Body, summary string) (string, error) {
	name, err := s.uniqueSnapshotName()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.hist, name)
	for _, b := range bodies {
		p := filepath.Join(dir, "_after", filepath.FromSlash(b.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		raw, err := os.ReadFile(filepath.Join(s.cs.Dir(), filepath.FromSlash(b.Path)))
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			return "", err
		}
	}
	metaRaw, _ := json.MarshalIndent(map[string]any{
		"user": "系统", "role": "system", "at": nowStamp(), "summary": summary,
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "_meta.json"), metaRaw, 0o644); err != nil {
		return "", err
	}
	return name, nil
}

// Recover 在启动时处理上次异常退出留下的 journal 与未收尾的保存日志。
//
// 策略：正文文件是正文的事实来源，恢复时以磁盘为准把数据库登记拉回一致；
// 恢复动作本身会记入 save_logs（status=recovered），不会静默吞掉。
func (s *Service) Recover() error {
	dirs, err := os.ReadDir(filepath.Join(s.data, "journal"))
	if err == nil {
		names := []string{}
		for _, d := range dirs {
			if d.IsDir() {
				names = append(names, d.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			jd := filepath.Join(s.data, "journal", name)
			raw, err := os.ReadFile(filepath.Join(jd, "journal.json"))
			if err != nil {
				continue
			}
			var meta struct {
				Op        string `json:"op"`
				Actor     string `json:"actor"`
				Summary   string `json:"summary"`
				StartedAt string `json:"startedAt"`
			}
			_ = json.Unmarshal(raw, &meta)
			logx.Logger.Printf("[recover] 发现未完成的保存 journal=%s op=%s", name, meta.Op)
			if _, err := s.SyncFromDisk(); err != nil {
				logx.Logger.Printf("[recover] 同步磁盘失败 %s: %v", name, err)
				continue
			}
			_, _ = s.store.AddSaveLogOutsideTx(store.SaveLog{
				Op: meta.Op, Actor: meta.Actor, StartedAt: meta.StartedAt,
				FinishedAt: time.Now().Format(time.RFC3339), Status: "recovered",
				Summary: strings.TrimSpace(meta.Summary + "（异常退出后自动恢复）"),
				Journal: name,
			})
			_ = os.RemoveAll(jd)
		}
	}
	pending, err := s.store.PendingSaves()
	if err == nil {
		for _, p := range pending {
			_ = s.store.FinishSaveLog(p.ID, "recovered", "进程异常退出，内容已按磁盘恢复", p.FilesWritten, p.Bytes, p.Attempt)
		}
	}
	return nil
}

// QuarantineOrphans 把没有数据库登记的正文文件移到 data/quarantine/<时间>/，
// 不做删除，方便人工确认后处理。
func (s *Service) QuarantineOrphans() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep, err := s.verifyLocked()
	if err != nil {
		return nil, err
	}
	moved := []string{}
	base := filepath.Join(s.data, "quarantine", time.Now().Format("20060102_150405"))
	for _, is := range rep.Issues {
		if is.Kind != "orphan_file" || is.Path == "" {
			continue
		}
		src := filepath.Join(s.cs.Dir(), filepath.FromSlash(is.Path))
		dst := filepath.Join(base, filepath.FromSlash(is.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			continue
		}
		if err := os.Rename(src, dst); err == nil {
			moved = append(moved, is.Path)
		}
	}
	return moved, nil
}
