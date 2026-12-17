package momfaq

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"momfaq/internal/logx"
)

// 只允许读自己写出来的日志文件，杜绝 ../ 之类的路径穿越。
var reLogFile = regexp.MustCompile(`^momfaq-\d{4}-\d{2}-\d{2}\.log(\.\d+)?$`)

type logFileInfo struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	Current  bool   `json:"current"`
}

// handleLogFiles 列出日志目录里按天滚动的文件，供「系统管理 → 系统日志」选择。
func (a *App) handleLogFiles(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	dir := a.dataDir
	current := ""
	if a.logger != nil {
		dir = a.logger.Dir()
		current = filepath.Base(a.logger.Path())
	} else if a.logPath != "" {
		dir = filepath.Dir(a.logPath)
		current = filepath.Base(a.logPath)
	}

	files := []logFileInfo{}
	entries, err := os.ReadDir(dir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !reLogFile.MatchString(e.Name()) {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			files = append(files, logFileInfo{
				Name:     e.Name(),
				Size:     fi.Size(),
				Modified: fi.ModTime().Format("2006-01-02 15:04"),
				Current:  e.Name() == current,
			})
		}
	}
	// 当前日志排最前，其余按文件名倒序（越新越靠前）。
	sort.Slice(files, func(i, j int) bool {
		if files[i].Current != files[j].Current {
			return files[i].Current
		}
		return files[i].Name > files[j].Name
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"dir":     dir,
		"current": current,
		"files":   files,
		"policy":  "按天分文件 · 单文件 20MB 滚动 · 保留最近 5 份",
	})
}

// resolveLogFile 把请求参数解析成日志目录内的真实路径，并做白名单校验。
func (a *App) resolveLogFile(r *http.Request) (string, string, bool) {
	dir := a.dataDir
	if a.logger != nil {
		dir = a.logger.Dir()
	} else if a.logPath != "" {
		dir = filepath.Dir(a.logPath)
	}
	name := strings.TrimSpace(r.URL.Query().Get("file"))
	if name == "" {
		if a.logger != nil {
			name = filepath.Base(a.logger.Path())
		} else if a.logPath != "" {
			name = filepath.Base(a.logPath)
		}
	}
	if !reLogFile.MatchString(name) {
		return "", "", false
	}
	full := filepath.Join(dir, name)
	if st, err := os.Stat(full); err != nil || st.IsDir() {
		return "", "", false
	}
	return full, name, true
}

// handleLogTail 只读文件末尾 N 行，不把整份日志读进内存。
func (a *App) handleLogTail(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	full, name, ok := a.resolveLogFile(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "日志文件不存在")
		return
	}
	lines := 500
	if v := r.URL.Query().Get("lines"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 5000 {
			lines = n
		}
	}
	text := logx.ReadTail(full, lines)
	st, _ := os.Stat(full)
	size := int64(0)
	if st != nil {
		size = st.Size()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"file":  name,
		"lines": strings.Count(text, "\n") + 1,
		"limit": lines,
		"size":  size,
		"text":  text,
		"at":    time.Now().Format("15:04:05"),
	})
}

// handleLogDownload 整份下载，方便把现场日志发给开发排查。
func (a *App) handleLogDownload(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	full, name, ok := a.resolveLogFile(r)
	if !ok {
		http.Error(w, "日志文件不存在", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeFile(w, r, full)
}
