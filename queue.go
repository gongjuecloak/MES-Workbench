package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"sync"
	"time"
)

func queueStore(auth interface {
	Config(*http.Request) (smomauth.Config, bool)
}) http.HandlerFunc {
	// Independent queues must not wait for unrelated network files.
	var locks [64]sync.Mutex
	valid := regexp.MustCompile(`^[a-zA-Z]{1,32}$`)
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := auth.Config(r)
		if !ok || c.Account == "" {
			http.Error(w, "请使用实名账号登录", 401)
			return
		}
		owner := url.QueryEscape(c.BaseURL + "|" + c.TenantID + "|" + c.Account)
		dir := filepath.Join(appdata.RuntimeDir(), "queue", "pending")
		if key := r.URL.Query().Get("module"); key != "" {
			if !valid.MatchString(key) {
				http.Error(w, "invalid module", 400)
				return
			}
			dir = filepath.Join(dir, key)
		}
		if r.URL.Query().Get("archive") == "1" && r.Method == "POST" {
			if r.Header.Get("X-Queue-Owner") != owner {
				http.Error(w, "会话变更", 409)
				return
			}
			b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
			if e != nil || !json.Valid(b) {
				http.Error(w, "归档失败", 400)
				return
			}
			history := filepath.Join(appdata.RuntimeDir(), "queue", "history", fmt.Sprintf("%x", sha256.Sum256([]byte(owner))))
			if os.MkdirAll(history, 0700) != nil || os.WriteFile(filepath.Join(history, fmt.Sprintf("%s-%d.json", r.URL.Query().Get("module"), time.Now().UnixNano())), b, 0600) != nil {
				http.Error(w, "归档失败", 500)
				return
			}
			w.WriteHeader(204)
			return
		}
		if r.Method == "HEAD" {
			if r.Header.Get("X-Queue-Owner") != owner {
				w.WriteHeader(409)
				return
			}
			w.WriteHeader(204)
			return
		}
		path := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(owner))))
		bucket := sha256.Sum256([]byte(strings.ToLower(path)))
		mu := &locks[bucket[0]%64]
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		previous, readErr := os.ReadFile(path)
		if readErr != nil && !os.IsNotExist(readErr) {
			http.Error(w, "读取队列失败", 500)
			return
		}
		tag := fmt.Sprintf(`"%x"`, sha256.Sum256(previous))
		w.Header().Set("ETag", tag)
		if r.Method == "GET" {
			b, e := previous, readErr
			if os.IsNotExist(e) {
				b = []byte("null")
			} else if e != nil || !json.Valid(b) {
				http.Error(w, "读取队列失败", 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"owner": owner, "account": c.Account, "state": json.RawMessage(b)})
			return
		}
		if r.Header.Get("If-Match") != tag {
			http.Error(w, "队列已在另一窗口变更，请刷新", 409)
			return
		}
		if r.Method != "POST" || r.Header.Get("X-Queue-Owner") != owner {
			http.Error(w, "会话变更", 409)
			return
		}
		b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
		if e != nil || !json.Valid(b) {
			http.Error(w, "队列数据异常或超过16MB", 400)
			return
		}
		if os.MkdirAll(dir, 0700) != nil || os.WriteFile(path+".tmp", b, 0600) != nil || os.Rename(path+".tmp", path) != nil {
			http.Error(w, "队列保存失败", 500)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(b)))
		w.WriteHeader(204)
	}
}
