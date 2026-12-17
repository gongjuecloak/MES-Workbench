package momfaq

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"momfaq/internal/content"
	"momfaq/internal/docs"
	"momfaq/internal/service"
	"momfaq/internal/store"
)

type backupManifest struct {
	Version   string            `json:"version"`
	CreatedAt string            `json:"createdAt"`
	Files     map[string]string `json:"files"`
	Items     int               `json:"items"`
	Languages int               `json:"languages"`
}

func runBackupCmd(args []string) {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	data := fs.String("data", "./data", "数据目录")
	out := fs.String("out", "", "输出 ZIP（默认 <data>/backups/momfaq-<时间戳>.zip）")
	fs.Parse(args)

	abs, err := filepath.Abs(*data)
	if err != nil {
		log.Fatalf("[backup] bad -data: %v", err)
	}
	if *out == "" {
		dir := filepath.Join(abs, "backups")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("[backup] mkdir: %v", err)
		}
		*out = filepath.Join(dir, "momfaq-"+time.Now().Format("20060102_150405")+".zip")
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		log.Fatalf("[backup] mkdir out: %v", err)
	}
	n, size, err := backupTo(abs, *out)
	if err != nil {
		log.Fatalf("[backup] failed: %v", err)
	}
	fmt.Printf("backup ok: %s\n  files=%d size=%.1fMB\n", *out, n, float64(size)/(1<<20))
}

func backupTo(dataDir, out string) (int, int64, error) {
	f, err := os.Create(out)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	zw := zip.NewWriter(f)

	cs, err := content.New(filepath.Join(dataDir, "content"))
	if err != nil {
		return 0, 0, err
	}
	state, err := cs.Load()
	if err != nil {
		return 0, 0, err
	}

	man := backupManifest{
		Version: version, CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Files: map[string]string{}, Items: len(state.Items), Languages: len(state.Languages),
	}
	count := 0
	roots := []struct {
		dir  string
		base string
	}{
		{filepath.Join(dataDir, "content"), "content"},
		{filepath.Join(dataDir, "images"), "images"},
		{filepath.Join(dataDir, "html"), "html"}, // 交互附件：漏了会让恢复后的答案全部断链
	}
	for _, root := range roots {
		err = filepath.WalkDir(root.dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "_trash" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(dataDir, p)
			rel = filepath.ToSlash(rel)
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha1.Sum(raw)
			man.Files[rel] = hex.EncodeToString(sum[:])
			w, err := zw.Create(rel)
			if err != nil {
				return err
			}
			if _, err := w.Write(raw); err != nil {
				return err
			}
			count++
			return nil
		})
		if err != nil {
			return count, 0, err
		}
	}
	rawMan, _ := json.MarshalIndent(man, "", "  ")
	w, err := zw.Create("manifest.json")
	if err != nil {
		return count, 0, err
	}
	if _, err := w.Write(rawMan); err != nil {
		return count, 0, err
	}
	if err := zw.Close(); err != nil {
		return count, 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		return count, 0, err
	}
	return count, fi.Size(), nil
}

func runVerifyCmd(args []string) {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	data := fs.String("data", "./data", "数据目录")
	fs.Parse(args)

	issues, err := verifyAll(*data)
	if err != nil {
		log.Fatalf("[verify] failed: %v", err)
	}
	hard := 0
	for _, s := range issues {
		if !strings.HasPrefix(s, "warn:") {
			hard++
		}
	}
	if len(issues) == 0 {
		fmt.Println("verify ok: content / dist / index / images all consistent")
		return
	}
	fmt.Printf("verify: %d error(s), %d warning(s)\n", hard, len(issues)-hard)
	for _, s := range issues {
		if strings.HasPrefix(s, "warn:") {
			fmt.Println("  ! " + strings.TrimPrefix(s, "warn:"))
		} else {
			fmt.Println("  - " + s)
		}
	}
	if hard > 0 {
		os.Exit(1)
	}
}

func verifyAll(dataDir string) ([]string, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	issues := []string{}
	cs, err := content.New(filepath.Join(abs, "content"))
	if err != nil {
		return nil, err
	}
	docIssues, err := cs.VerifyDocs()
	if err != nil {
		return nil, err
	}
	issues = append(issues, docIssues...)

	st, err := cs.Load()
	if err != nil {
		return nil, err
	}
	if len(st.Items) == 0 {
		issues = append(issues, "内容目录里没有条目")
	}
	for _, it := range st.Items {
		if _, ok := it.Translations[st.MasterLang]; !ok {
			issues = append(issues, "缺主语言译文: "+it.ID)
		}
	}

	// 图片断链与孤儿
	stDB, err := store.Open(filepath.Join(abs, "momfaq.db"))
	if err != nil {
		return nil, err
	}
	defer stDB.Close()
	app := &App{st: stDB, cs: cs, dataDir: abs, imgDir: filepath.Join(abs, "images"),
		htmlDir: filepath.Join(abs, "html"), distDir: filepath.Join(abs, "dist")}
	app.svc = service.New(service.Deps{Store: stDB, Content: cs, DataDir: abs,
		HistoryDir: filepath.Join(abs, "history"), HistoryKeep: 50})
	rep := app.assetReport()
	for _, b := range rep.Broken {
		issues = append(issues, fmt.Sprintf("图片断链: %s/%s -> %s", b.ItemID, b.Lang, b.Src))
	}
	for _, o := range rep.Orphans {
		issues = append(issues, "warn:孤儿图片: "+o)
	}
	for _, b := range rep.BrokenHTML {
		issues = append(issues, fmt.Sprintf("附件断链: %s/%s -> html/%s", b.ItemID, b.Lang, b.Src))
	}

	// dist 是否与内容一致
	for _, l := range st.Languages {
		title := strings.TrimSpace(st.Titles[l.Code])
		if title == "" {
			title = strings.TrimSpace(st.Titles[st.MasterLang])
		}
		name := docs.Filename(title, l.Code)
		want := []byte(docs.Build(st, l.Code, nil))
		got, err := os.ReadFile(filepath.Join(app.distDir, name))
		if err != nil {
			issues = append(issues, "dist 缺文件: "+name)
			continue
		}
		if string(want) != string(got) {
			issues = append(issues, "dist 与内容不一致: "+name)
		}
	}

	// SQLite 元数据登记与 Markdown 正文是否一一对应（哈希 / 缺文件 / 孤立文件）。
	if report, err := app.svc.Verify(); err != nil {
		issues = append(issues, "存储一致性检查失败: "+err.Error())
	} else {
		for _, is := range report.Issues {
			prefix := ""
			if is.Kind == "orphan_file" || is.Kind == "stale_present" || is.Kind == "path_mismatch" || is.Kind == "missing_revision" {
				prefix = "warn:"
			}
			issues = append(issues, fmt.Sprintf("%s存储[%s] %s/%s %s", prefix, is.Kind, is.ItemID, is.Lang, is.Detail))
		}
	}

	sort.Strings(issues)
	return issues, nil
}

func runHistoryCmd(args []string) {
	flags := flag.NewFlagSet("history", flag.ExitOnError)
	data := flags.String("data", "./data", "数据目录")
	flags.Parse(args)
	abs, _ := filepath.Abs(*data)
	dir := filepath.Join(abs, "history")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		fmt.Println("尚无历史快照（内容发生变化时才生成）")
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() > entries[j].Name() })
	fmt.Println("历史快照：")
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n := 0
		_ = filepath.WalkDir(filepath.Join(dir, e.Name()), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				n++
			}
			return nil
		})
		fmt.Printf("  %s  (%d files)\n", filepath.Join(dir, e.Name()), n)
	}
}

func runRestoreCmd(args []string) {
	flags := flag.NewFlagSet("restore", flag.ExitOnError)
	data := flags.String("data", "./data", "数据目录")
	at := flags.String("at", "", "要恢复的快照目录")
	flags.Parse(args)
	if *at == "" {
		log.Fatal("[restore] 需要 -at <快照目录>")
	}
	abs, _ := filepath.Abs(*data)
	if err := os.MkdirAll(filepath.Join(abs, "backups"), 0o755); err != nil {
		log.Fatalf("[restore] mkdir backups: %v", err)
	}
	backup, size, err := backupTo(abs, filepath.Join(abs, "backups", "before-restore-"+time.Now().Format("20060102_150405")+".zip"))
	if err != nil {
		log.Fatalf("[restore] 备份当前内容失败: %v", err)
	}
	src := *at
	if !filepath.IsAbs(src) {
		src = filepath.Join(abs, src)
	}
	copied := 0
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(abs, "content", rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, raw, 0o644); err != nil {
			return err
		}
		copied++
		return nil
	})
	if err != nil {
		log.Fatalf("[restore] 恢复文件失败: %v", err)
	}
	stDB, err := store.Open(filepath.Join(abs, "momfaq.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer stDB.Close()
	cs, err := content.New(filepath.Join(abs, "content"))
	if err != nil {
		log.Fatal(err)
	}
	app := &App{st: stDB, cs: cs, dataDir: abs, imgDir: filepath.Join(abs, "images"),
		htmlDir: filepath.Join(abs, "html"), distDir: filepath.Join(abs, "dist")}
	app.svc = service.New(service.Deps{Store: stDB, Content: cs, DataDir: abs,
		HistoryDir: filepath.Join(abs, "history"), HistoryKeep: 50})
	// 恢复的文件直接落到内容目录后，用同步服务吸收：元数据不丢，正文变化会生成版本记录。
	if _, err := app.svc.SyncFromDisk(); err != nil {
		log.Fatalf("[restore] 同步正文失败: %v", err)
	}
	state, err := app.svc.Load()
	if err != nil {
		log.Fatalf("[restore] 读取状态失败: %v", err)
	}
	fmt.Printf("restore ok: files=%d items=%d (备份 %d 文件 / %.1fMB)\n", copied, len(state.Items), backup, float64(size)/(1<<20))
}

// autoBackupLoop 定时把整套数据（content + images + html 附件）打包到
// <data>/backups/auto-*.zip，只保留最近 keep 份。失败只记日志。
// extraDir 非空时额外把最新备份复制过去（网盘同步目录 / 第二块盘，异地容灾）。
func autoBackupLoop(ctx context.Context, a *App, every time.Duration, keep int, extraDir string) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		out := filepath.Join(a.dataDir, "backups", "auto-"+time.Now().Format("20060102_150405")+".zip")
		if _, _, err := backupTo(a.dataDir, out); err != nil {
			log.Printf("[autobackup] failed: %v", err)
			continue
		}
		log.Printf("[autobackup] wrote %s", filepath.Base(out))
		pruneAutoBackups(a.dataDir, keep)
		if extraDir != "" {
			copyOffsite(out, extraDir, keep)
		}
	}
}

// copyOffsite 把最新备份复制到异地目录，并按 keep 修剪旧副本。失败只记日志。
func copyOffsite(srcZip, destDir string, keep int) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		log.Printf("[autobackup] offsite mkdir: %v", err)
		return
	}
	raw, err := os.ReadFile(srcZip)
	if err != nil {
		log.Printf("[autobackup] offsite read: %v", err)
		return
	}
	dest := filepath.Join(destDir, filepath.Base(srcZip))
	if err := os.WriteFile(dest, raw, 0o644); err != nil {
		log.Printf("[autobackup] offsite write: %v", err)
		return
	}
	log.Printf("[autobackup] offsite copy -> %s", dest)
	entries, err := os.ReadDir(destDir)
	if err != nil {
		return
	}
	var zips []os.DirEntry
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "auto-") && strings.HasSuffix(e.Name(), ".zip") {
			zips = append(zips, e)
		}
	}
	sort.Slice(zips, func(i, j int) bool { return zips[i].Name() > zips[j].Name() })
	for _, e := range zips[keep:] {
		_ = os.Remove(filepath.Join(destDir, e.Name()))
	}
}

func pruneAutoBackups(dataDir string, keep int) {
	if keep <= 0 {
		return
	}
	dir := filepath.Join(dataDir, "backups")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var autos []os.DirEntry
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "auto-") && strings.HasSuffix(e.Name(), ".zip") {
			autos = append(autos, e)
		}
	}
	sort.Slice(autos, func(i, j int) bool { return autos[i].Name() > autos[j].Name() })
	for _, e := range autos[keep:] {
		if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
			log.Printf("[autobackup] pruned %s", e.Name())
		}
	}
}
