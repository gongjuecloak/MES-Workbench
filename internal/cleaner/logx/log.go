package logx

// 日志与请求记录。

import (
	"bufio"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/appconfig"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"sort"
	"strings"
	"sync"
	"time"
)

// RetentionDays 是最长保留天数，默认 30 天，可被 _data/config.json 覆盖。
var RetentionDays = 30

// 日志文件句柄与互斥量（同一天的所有请求写同一个文件）。
var (
	logMu   sync.Mutex
	logFile *os.File
	LogPath string
)

// InitLogger 打开按日期滚动的日志文件，后续日志同时写控制台与文件，便于事后排错。
func InitLogger() {
	dir := appdata.DirLogs
	_ = os.MkdirAll(dir, 0o755)
	ts := time.Now().Format("2006-01-02")
	LogPath = filepath.Join(dir, "workbench-"+ts+".log")
	f, err := os.OpenFile(LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "警告：无法创建日志文件 %s: %v（仅输出到控制台）\n", LogPath, err)
		return
	}
	if cfg := appconfig.Load(); cfg.LogRetentionDays > 0 {
		RetentionDays = cfg.LogRetentionDays
	}
	logFile = f
	cleanupOldLogs(dir, RetentionDays)
	LogInfo("=== 启动会话 ===  日志文件: %s", LogPath)
}

// cleanupOldLogs 清掉超过 keepDays 天的日志。
// 判定依据是文件名里的日期（workbench-YYYY-MM-DD.log），不是文件修改时间：
// 现场常有备份、杀毒或手工打开把 ModTime 刷新，按修改时间会让旧日志永久续命。
// 文件名解析不出来的才退回到修改时间。
func cleanupOldLogs(dir string, keepDays int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cut := time.Now().AddDate(0, 0, -keepDays)
	cutDay := time.Date(cut.Year(), cut.Month(), cut.Day(), 0, 0, 0, 0, time.Local)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "workbench-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		full := filepath.Join(dir, name)
		if day, ok := logFileDate(name); ok {
			if day.Before(cutDay) {
				_ = os.Remove(full)
			}
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cut) {
			_ = os.Remove(full)
		}
	}
}

// logFileDate 从 workbench-2026-12-01.log 里取出日期。
func logFileDate(name string) (time.Time, bool) {
	body := strings.TrimSuffix(strings.TrimPrefix(name, "workbench-"), ".log")
	day, err := time.ParseInLocation("2006-01-02", body, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return day, true
}

// writeLog 写一行带时间戳与级别的日志，同时落到控制台与日志文件。
func writeLog(level, format string, args ...any) {
	now := time.Now()
	ts := now.Format("2006-01-02 15:04:05.000")
	msg := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("[%s] %-5s %s\n", ts, level, msg)
	logMu.Lock()
	defer logMu.Unlock()
	if LogPath != "" && filepath.Base(LogPath) != "workbench-"+now.Format("2006-01-02")+".log" {
		path := filepath.Join(filepath.Dir(LogPath), "workbench-"+now.Format("2006-01-02")+".log")
		if next, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			if logFile != nil {
				_ = logFile.Close()
			}
			LogPath, logFile = path, next
			cleanupOldLogs(filepath.Dir(path), RetentionDays)
		}
	}
	fmt.Fprint(os.Stderr, line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

func LogInfo(format string, args ...any) { writeLog("INFO", format, args...) }

func LogWarn(format string, args ...any) { writeLog("WARN", format, args...) }

func LogError(format string, args ...any) { writeLog("ERROR", format, args...) }

type standardWriter struct{}

func (standardWriter) Write(p []byte) (int, error) {
	LogInfo("%s", strings.TrimSpace(string(p)))
	return len(p), nil
}

func StandardLogger() *log.Logger { return log.New(standardWriter{}, "", 0) }

// maskDSN 把连接串里的密码脱敏，便于日志安全记录。
func maskDSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return "<无法解析的 DSN>"
	}
	if u.User != nil {
		clone := *u
		cu := url.User(u.User.Username())
		clone.User = cu
		return clone.String()
	}
	return dsn
}

// ConnSummary 生成不泄露密码的连接描述，用于日志。
func ConnSummary(ap model.APIParams) string {
	if ap.SSHHost != "" {
		return fmt.Sprintf("DB host=%s port=%s db=%s user=%s (经 SSH %s:%s user=%s)",
			ap.Host, util.StringOr(ap.Port, "5432"), ap.Database, ap.User,
			ap.SSHHost, util.StringOr(ap.SSHPort, "22"), ap.SSHUser)
	}
	return fmt.Sprintf("DB host=%s port=%s db=%s user=%s",
		ap.Host, util.StringOr(ap.Port, "5432"), ap.Database, ap.User)
}

// HandleLog 返回当前日志文件的最近内容，便于网页端排错。
// 只从文件尾部倒着读需要的字节数，不再把整个日志读进内存再切最后 400 行。
func HandleLog(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 GET"})
		return
	}
	logMu.Lock()
	path := LogPath
	logMu.Unlock()
	if path == "" {
		util.WriteJSON(w, 200, map[string]any{"log": "(尚无日志文件)", "path": ""})
		return
	}
	if r.URL.Query().Get("scope") != "local" && operationHistory(w, r, path) {
		return
	}
	dir := filepath.Dir(path)
	day := r.URL.Query().Get("date")
	if day != "" {
		if _, err := time.Parse("2006-01-02", day); err != nil {
			util.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "日志日期格式错误"})
			return
		}
		path = filepath.Join(dir, "workbench-"+day+".log")
	} else if parsed, ok := logFileDate(filepath.Base(path)); ok {
		day = parsed.Format("2006-01-02")
	}
	dates := make([]string, 0)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			if entry.Type().IsRegular() {
				if parsed, ok := logFileDate(entry.Name()); ok && strings.HasPrefix(entry.Name(), "workbench-") && strings.HasSuffix(entry.Name(), ".log") {
					dates = append(dates, parsed.Format("2006-01-02"))
				}
			}
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	const keepLines = 400
	const maxTailBytes = 512 << 10
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query != "" {
		lines, count, err := searchLogDay(r, path, query, keepLines)
		if err != nil && !os.IsNotExist(err) {
			util.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "搜索日志失败"})
			return
		}
		util.WriteJSON(w, http.StatusOK, map[string]any{"log": withOperators(lines), "path": path, "date": day, "dates": dates, "matched": count})
		return
	}
	tail, err := readTail(path, keepLines, maxTailBytes)
	if err != nil && !os.IsNotExist(err) {
		util.WriteJSON(w, 500, map[string]string{"error": "读取日志失败: " + err.Error()})
		return
	}
	util.WriteJSON(w, 200, map[string]any{"log": withOperators(tail), "path": path, "date": day, "dates": dates})
}

func searchLogDay(r *http.Request, path, query string, keep int) (string, int, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	query = strings.ToLower(query)
	lines := make([]string, keep)
	count := 0
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		if err := r.Context().Err(); err != nil {
			return "", 0, err
		}
		line := scanner.Text()
		if strings.Contains(strings.ToLower(line), query) {
			lines[count%keep] = line
			count++
		}
	}
	ordered := make([]string, 0, min(count, keep))
	for i := max(count-keep, 0); i < count; i++ {
		ordered = append(ordered, lines[i%keep])
	}
	return strings.Join(ordered, "\n"), count, scanner.Err()
}

// readTail 从文件尾部按块回读，直到凑够 keepLines 行或达到 maxBytes。
// 日志单文件可能上百 MB，全量读取会让「查看日志」按钮卡住整个进程。
func readTail(path string, keepLines int, maxBytes int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	if size == 0 {
		return "", nil
	}
	read := int64(0)
	buf := make([]byte, 0, 64<<10)
	newlines := 0
	const chunk = 32 << 10
	for size-read > 0 {
		step := int64(chunk)
		if step > size-read {
			step = size - read
		}
		if read+step > maxBytes {
			step = maxBytes - read
		}
		if step <= 0 {
			break
		}
		start := size - read - step
		block := make([]byte, step)
		if _, err := f.ReadAt(block, start); err != nil {
			return "", err
		}
		// 统计新读入块里的换行，判断是否已经覆盖足够行数。
		for _, b := range block {
			if b == '\n' {
				newlines++
			}
		}
		buf = append(block, buf...)
		read += step
		if newlines > keepLines {
			break
		}
	}
	// 日志每行都以 \n 结尾，直接切分会多出一个空元素挤掉最早的一行。
	content := strings.TrimSuffix(string(buf), "\n")
	lines := strings.Split(content, "\n")
	if len(lines) > keepLines {
		lines = lines[len(lines)-keepLines:]
	}
	return strings.Join(lines, "\n"), nil
}

// statusRecorder 包装 ResponseWriter 以捕获 HTTP 状态码。
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(c int) {
	s.status = c
	s.ResponseWriter.WriteHeader(c)
}

// Flush 转发到底层 ResponseWriter。legacytransfer 的实时进度依赖 http.Flusher，
// 如果这里不转发，最外层套上 LogRequests 后内部断言就会失败。
func (s *statusRecorder) Flush() {
	if flusher, ok := s.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap 让 http.NewResponseController 等标准工具能找到底层 writer。
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// LogRequests 记录每个 HTTP 请求的方法、路径、状态码与耗时。
func LogRequests(h http.Handler, accounts ...func(*http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		account := ""
		if len(accounts) > 0 {
			account = accounts[0](r)
		}
		sr := &statusRecorder{ResponseWriter: w, status: 200}
		h.ServeHTTP(sr, r)
		if account == "" && len(accounts) > 0 {
			account = accounts[0](r)
		}
		LogInfo("HTTP %s %s %d %s client=%s account=%q", r.Method, r.URL.Path, sr.status, time.Since(start), r.RemoteAddr, account)
	})
}
