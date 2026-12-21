package logx

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"smom-helper-workbench/internal/cleaner/appdata"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var opMu sync.Mutex

func opDir() string { return filepath.Join(appdata.DirData, "logs", "operations") }
func Operation(w http.ResponseWriter, r *http.Request, next http.Handler, source string, user func() string) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: 200}
	completed := false
	defer func() {
		if !completed {
			rec.status = 500
		}
		path := r.URL.Path
		if r.Method == "GET" && (strings.HasPrefix(path, "/assets/") || path == "/api/health" || path == "/api/fleet" || path == "/api/update" || path == "/api/session" || path == "/api/platform/log" || strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".css")) {
			return
		}
		if len(path) > 300 {
			path = path[:300]
		}
		name := user()
		if name == "" {
			name = "未登录"
		}
		host, _ := os.Hostname()
		now := time.Now()
		line := fmt.Sprintf("%s [INFO] 操作人=%q HTTP %s %q %d %s client=%q account=%q host=%q source=%s\n", now.Format("2006-01-02 15:04:05.000"), name, r.Method, path, rec.status, time.Since(start), r.RemoteAddr, name, host, source)
		if r.Method == http.MethodGet && rec.status == 200 && (path == "/" || strings.HasSuffix(path, "/") || path == "/api/task-queue") && enqueueBrowse(now, line) {
			return
		}
		if err := appendOperation(opDir(), now, line); err != nil {
			LogError("操作日志写入失败 %v %s", err, line)
		}
	}()
	next.ServeHTTP(rec, r)
	completed = true
}
func appendOperation(dir string, now time.Time, line string) error {
	opMu.Lock()
	defer opMu.Unlock()
	id := sha256.Sum256([]byte(appdata.DirLogs))
	file := filepath.Join(dir, fmt.Sprintf("%x", id[:12]), "workbench-"+now.Format("2006-01-02")+".log")
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if os.IsNotExist(err) {
		if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			return err
		}
		f, err = os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(line)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
func operationHistory(w http.ResponseWriter, r *http.Request, local string) bool {
	dir := opDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	day := r.URL.Query().Get("date")
	if day == "" {
		day = time.Now().Format("2006-01-02")
	}
	if _, err = time.Parse("2006-01-02", day); err != nil {
		return false
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	dirs := []string{filepath.Dir(local)}
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(dir, e.Name()))
		}
	}
	seen := map[string]bool{}
	var dates, lines []string
	total := 0
	for _, root := range dirs {
		if r.Context().Err() != nil {
			return true
		}
		files, _ := os.ReadDir(root)
		for _, file := range files {
			if !file.Type().IsRegular() {
				continue
			}
			if t, ok := logFileDate(file.Name()); ok && strings.HasPrefix(file.Name(), "workbench-") {
				d := t.Format("2006-01-02")
				if !seen[d] {
					seen[d] = true
					dates = append(dates, d)
				}
			}
		}
		path := filepath.Join(root, "workbench-"+day+".log")
		var data string
		var count int
		if q != "" {
			data, count, err = searchLogDay(r, path, q, 400)
		} else {
			data, err = readTail(path, 400, 512<<10)
		}
		if err != nil || data == "" {
			continue
		}
		total += count
		lines = append(lines, strings.Split(strings.TrimSuffix(data, "\n"), "\n")...)
		sort.Strings(lines)
		if len(lines) > 400 {
			lines = lines[len(lines)-400:]
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{"log": withOperators(strings.Join(lines, "\n")), "matched": total, "date": day, "dates": dates, "path": dir})
	return true
}

var actorField = regexp.MustCompile(`(?:^|\s)account=("(?:[^"\\]|\\.)*")`)

func withOperators(data string) string {
	lines := strings.Split(data, "\n")
	for i, line := range lines {
		if line == "" || strings.Contains(line, " 操作人=") {
			continue
		}
		actor := "未记录"
		if m := actorField.FindStringSubmatch(line); len(m) > 1 {
			if v, e := strconv.Unquote(m[1]); e == nil && v != "" {
				actor = v
			}
		}
		tag := "操作人=" + strconv.Quote(actor) + " "
		if j := strings.Index(line, "] "); j >= 0 {
			lines[i] = line[:j+2] + tag + line[j+2:]
		} else {
			lines[i] = tag + line
		}
	}
	return strings.Join(lines, "\n")
}
