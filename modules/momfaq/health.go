package momfaq

// 健康体检：一键检查服务与数据目录状态，输出人话结论。
// 汇总进配置中心的「健康体检」卡，把日常巡检从"多条命令"变成"一个按钮"。

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"
)

func (a *App) handleHealthCheck(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	type check struct {
		Name   string `json:"name"`
		Status string `json:"status"` // ok | warn | bad
		Detail string `json:"detail"`
	}
	checks := []check{}
	add := func(name, status, detail string) { checks = append(checks, check{name, status, detail}) }

	// 1. 内容规模与索引
	items, translations, images, err := a.st.Stats()
	if err != nil {
		add("索引库", "bad", "读取失败："+err.Error())
	} else {
		add("索引库", "ok", "条目 "+itoa(items)+" · 译文 "+itoa(translations)+" · 图片引用 "+itoa(images))
	}

	// 2. 内容目录 MD 数与条目数大致对应
	mdCount := 0
	filepath.WalkDir(a.cs.Dir(), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(p) == ".md" {
			mdCount++
		}
		return nil
	})
	if items > 0 && mdCount == 0 {
		add("内容目录", "bad", "MD 文件数为 0，但索引里有条目——请立即重新扫描内容目录或检查磁盘")
	} else {
		add("内容目录", "ok", "MD 文件 "+itoa(mdCount)+" 个（"+a.cs.Dir()+"）")
	}

	// 3. 磁盘剩余空间
	if free, ok := freeDiskBytes(a.dataDir); ok && free < 1<<30 {
		add("磁盘空间", "bad", "数据目录所在盘只剩 "+humanBytes(int64(free))+"，请尽快清理")
	} else if ok {
		add("磁盘空间", "ok", "数据目录所在盘剩余 "+humanBytes(int64(free)))
	}

	// 4. 自动备份新旧
	latest, n := latestBackup(a.dataDir)
	switch {
	case n == 0:
		add("自动备份", "warn", "还没有任何备份（data/backups 为空）")
	case time.Since(latest) > 7*24*time.Hour:
		add("自动备份", "warn", "最近一次备份在 "+latest.Format("2006-01-02 15:04")+"（超过 7 天），共 "+itoa(n)+" 份")
	default:
		add("自动备份", "ok", "最近备份 "+latest.Format("2006-01-02 15:04")+"，共 "+itoa(n)+" 份")
	}

	// 5. 审计日志大小
	if fi, err := os.Stat(filepath.Join(a.dataDir, "audit.log")); err == nil && fi.Size() > 20<<20 {
		add("审计日志", "warn", "audit.log 已 "+humanBytes(fi.Size())+"，可在配置中心考虑归档")
	} else if err == nil {
		add("审计日志", "ok", "audit.log "+humanBytes(fi.Size()))
	}

	// 6. 图片目录
	if entries, err := os.ReadDir(a.imgDir); err == nil {
		add("图片目录", "ok", itoa(len(entries))+" 个文件（"+a.imgDir+"）")
	} else {
		add("图片目录", "warn", "读取失败："+err.Error())
	}

	// 7. 运行时长
	add("服务状态", "ok", "v"+a.version+" 已运行 "+time.Since(a.bootTime).Round(time.Second).String())

	writeJSON(w, http.StatusOK, map[string]any{"checks": checks})
}

// latestBackup 返回 data/backups 里最新的自动备份时间与总份数。
func latestBackup(dataDir string) (time.Time, int) {
	dir := filepath.Join(dataDir, "backups")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}, 0
	}
	var times []time.Time
	for _, e := range entries {
		if e.IsDir() || !strings_HasSuffixFold(e.Name(), ".zip") {
			continue
		}
		if fi, err := e.Info(); err == nil {
			times = append(times, fi.ModTime())
		}
	}
	if len(times) == 0 {
		return time.Time{}, 0
	}
	sort.Slice(times, func(i, j int) bool { return times[i].After(times[j]) })
	return times[0], len(times)
}

func strings_HasSuffixFold(s, suf string) bool {
	if len(s) < len(suf) {
		return false
	}
	s = s[len(s)-len(suf):]
	for i := 0; i < len(suf); i++ {
		c, w := s[i], suf[i]
		if 'A' <= c && c <= 'Z' {
			c += 32
		}
		if 'A' <= w && w <= 'Z' {
			w += 32
		}
		if c != w {
			return false
		}
	}
	return true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func humanBytes(n int64) string {
	const kb, mb, gb = 1 << 10, 1 << 20, 1 << 30
	switch {
	case n >= gb:
		return itoa(int(n/gb)) + "." + itoa(int(n%gb/(gb/10))) + " GB"
	case n >= mb:
		return itoa(int(n/mb)) + "." + itoa(int(n%mb/(mb/10))) + " MB"
	case n >= kb:
		return itoa(int(n/kb)) + " KB"
	default:
		return itoa(int(n)) + " B"
	}
}
