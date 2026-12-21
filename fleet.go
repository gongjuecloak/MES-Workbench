package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/buildinfo"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"sort"
	"strings"

	"sync"
	"time"
)

type serviceRecord struct {
	ID, IP              string
	Seen                time.Time
	Jobs                int64
	Heap, Peak, WriteMS uint64
	Activity            []string

	User, Host, Version string
	UpdateState         string
	Started             time.Time
	Accounts            []string
}
type serviceReport struct {
	Admin  bool
	Notice fleetNotice

	Services     []serviceRecord
	New, Warning string
}
type fleetMonitor struct {
	scanUntil time.Time
	activity  map[string]string

	updates *updateManager
	auth    *smomauth.Store
	mu      sync.Mutex
	recent  map[string]time.Time
	report  serviceReport
	done    chan struct{}
}

func (f *fleetMonitor) status(w http.ResponseWriter, r *http.Request) {
	cfg, ok := f.auth.Config(r)
	if !ok {
		http.Error(w, "login", 401)
		return
	}
	remote := smomauth.IsLAN(r)
	label := "本机 "
	if remote {
		label = "局域网 "
	}
	admin := !remote && isFleetAdmin(cfg)
	f.mu.Lock()
	if cfg.Account != "" {
		key := label + cfg.Account
		f.recent[key] = time.Now()
		task := r.URL.Query().Get("task")
		if len(task) <= 160 {
			f.activity[key] = task
		}
	}
	detail := !remote && r.URL.Query().Get("detail") == "1"
	if detail && admin {
		f.scanUntil = time.Now().Add(35 * time.Second)
	}
	report := f.report
	report.Admin = admin
	if !admin && len(report.Services) > 0 {
		own := report.Services[0]
		own.User = ""
		own.Accounts = nil
		own.Activity = nil
		for key, seen := range f.recent {
			if key == label+cfg.Account && time.Since(seen) < 2*time.Minute {
				own.Accounts = append(own.Accounts, key)
				own.Activity = append(own.Activity, f.activity[key])
			}
		}
		report.Services = []serviceRecord{own}
	}
	if !detail {
		report.Services = nil
		report.Warning = ""
	}
	f.mu.Unlock()
	if remote {
		report = serviceReport{Notice: report.Notice}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, report)
}
func startFleet(auth *smomauth.Store, manager ...*updateManager) *fleetMonitor {
	f := &fleetMonitor{activity: map[string]string{}, auth: auth, recent: map[string]time.Time{}, done: make(chan struct{})}
	if len(manager) > 0 {
		f.updates = manager[0]
	}
	go f.run()
	return f
}
func (f *fleetMonitor) run() {
	host, _ := os.Hostname()
	rec := serviceRecord{User: os.Getenv("USERNAME"), Host: host, Version: buildinfo.Version, Started: time.Now()}
	dir := filepath.Join(appdata.DirData, "services")
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return
	}
	file := filepath.Join(dir, fmt.Sprintf("%x.json", id))
	rec.ID = fmt.Sprintf("%x", id)
	defer os.Remove(file)
	ticker := time.NewTicker(time.Duration(12+id[0]%5) * time.Second)
	defer ticker.Stop()
	nextCheck := time.Time{}
	latest := ""
	updateWarning := ""
	for {
		f.mu.Lock()
		scan := time.Now().Before(f.scanUntil)
		rec.Accounts = nil
		rec.Activity = nil
		for key, t := range f.recent {
			if time.Since(t) > 2*time.Minute {
				delete(f.recent, key)
				delete(f.activity, key)
			} else {
				rec.Accounts = append(rec.Accounts, key)
			}
		}
		f.mu.Unlock()
		sort.Strings(rec.Accounts)
		f.mu.Lock()
		for _, key := range rec.Accounts {
			rec.Activity = append(rec.Activity, f.activity[key])
		}
		f.mu.Unlock()
		rec.IP = strings.Join(lanIPs(), ", ")
		rec.Seen = time.Now()
		if f.updates != nil {
			f.updates.mu.Lock()
			rec.UpdateState = f.updates.state
			f.updates.mu.Unlock()
		}
		rec.Jobs = int64(platform.ActiveJobs.Load())
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		rec.Heap = mem.HeapAlloc >> 20
		if rec.Heap > rec.Peak {
			rec.Peak = rec.Heap
		}
		report := serviceReport{Notice: readFleetNotice(), Services: []serviceRecord{rec}}
		if sharedInstance != "" {
			startWrite := time.Now()
			raw, _ := json.Marshal(rec)
			if os.MkdirAll(dir, 0700) != nil || os.WriteFile(file+".tmp", raw, 0600) != nil || os.Rename(file+".tmp", file) != nil {
				report.Warning = "写入共享状态失败。"
			}
			rec.WriteMS = uint64(time.Since(startWrite).Milliseconds())
			if scan {
				entries, err := os.ReadDir(dir)
				if err != nil {
					f.mu.Lock()
					if len(f.report.Services) > 1 {
						report.Services = append(report.Services, f.report.Services[1:]...)
					}
					f.mu.Unlock()
					report.Warning = "读取共享状态失败，显示上次快照。"
				}
				for _, entry := range entries {
					path := filepath.Join(dir, entry.Name())
					if path == file || filepath.Ext(path) != ".json" || !entry.Type().IsRegular() {
						continue
					}
					info, e := entry.Info()
					if e != nil || info.Size() > 65536 || time.Since(info.ModTime()) > 5*time.Minute || time.Until(info.ModTime()) > time.Minute {
						continue
					}
					var other serviceRecord
					if data, e := os.ReadFile(path); e == nil && json.Unmarshal(data, &other) == nil && other.Host != "" {
						other.Seen = info.ModTime()
						report.Services = append(report.Services, other)
					}
				}
			}
			if time.Now().After(nextCheck) {
				latest = ""
				var state string
				latest, state = sharedUpdate(currentUpdateDir(), rec.Version, updateModulus)
				updateWarning = ""
				if state == "offline" {
					updateWarning = "暂时无法访问更新文件夹"
				}
				if state == "stageFailed" {
					updateWarning = "新版文件缺失或签名未通过校验"
				}
				nextCheck = time.Now().Add(time.Minute)
			}
			report.New = latest
			if updateWarning != "" {
				report.Warning += updateWarning
			}
		} else {
			report.Warning = "当前为本地运行，仅显示本机。"
		}
		f.mu.Lock()
		if sharedInstance != "" {
			recordIssue(report.Warning)
		}
		for _, s := range report.Services {
			if time.Since(s.Seen) > time.Minute {
				recordIssue("服务心跳超时")
			}
		}
		f.report = report
		f.mu.Unlock()
		select {
		case <-f.done:
			return
		case <-ticker.C:
		}
	}
}

type fleetNotice struct {
	Text, By, Target string
	Pause, Update    bool
	At, Until        int64
}

func isFleetAdmin(c smomauth.Config) bool {
	if c.Account == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(appdata.DirData, "config", "fleet-admins.json"))
	var admins []string
	if err != nil || json.Unmarshal(raw, &admins) != nil {
		return false
	}
	key := fmt.Sprintf("%s|%v|%s", c.BaseURL, c.TenantID, c.Account)
	for _, v := range admins {
		if v == key {
			return true
		}
	}
	return false
}
func noticePath() string { return filepath.Join(appdata.DirData, "config", "fleet-notice.json") }
func readFleetNotice() fleetNotice {
	var n fleetNotice
	raw, err := os.ReadFile(noticePath())
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &n) != nil || n.Until <= time.Now().Unix() {
		return fleetNotice{}
	}
	return n
}
func (f *fleetMonitor) publish(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	c, ok := f.auth.Config(r)
	if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || !ok || !net.ParseIP(ip).IsLoopback() || smomauth.IsLAN(r) || !isFleetAdmin(c) {
		http.Error(w, "仅管理员可发布", 403)
		return
	}
	var n fleetNotice
	now := time.Now().Unix()
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&n) != nil || len(n.Text) > 900 || n.Until != 0 && (n.Until <= now || n.Until > now+86400 || n.At >= n.Until) {
		http.Error(w, "invalid", 400)
		return
	}
	if n.Until == 0 {
		n = fleetNotice{}
	}
	n.By = c.Account
	b, _ := json.Marshal(n)
	file := noticePath()
	if os.MkdirAll(filepath.Dir(file), 0700) != nil {
		http.Error(w, "config", 500)
		return
	}
	tmp, e := os.CreateTemp(filepath.Dir(file), "notice-*")
	if e == nil {
		defer os.Remove(tmp.Name())
		_, e = tmp.Write(b)
		closeErr := tmp.Close()
		if e == nil {
			e = closeErr
		}
		if e == nil {
			e = os.Rename(tmp.Name(), file)
		}
	}
	if e != nil {
		writeJSON(w, 500, map[string]string{"error": "公告保存失败"})
		return
	}
	f.mu.Lock()
	f.report.Notice = n
	f.mu.Unlock()
	writeJSON(w, 200, n)
}
