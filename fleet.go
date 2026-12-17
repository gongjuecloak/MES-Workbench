package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/buildinfo"
	"smom-helper-workbench/internal/smomauth"
	"sort"
	"strings"
	"sync"
	"time"
)

type serviceRecord struct {
	User, Host, Version string
	Started             time.Time
	Accounts            []string
}
type serviceReport struct {
	Services     []serviceRecord
	New, Warning string
}
type fleetMonitor struct {
	scanUntil time.Time

	auth   *smomauth.Store
	mu     sync.Mutex
	recent map[string]time.Time
	report serviceReport
	done   chan struct{}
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
	f.mu.Lock()
	if cfg.Account != "" {
		f.recent[label+cfg.Account] = time.Now()
	}
	detail := !remote && r.URL.Query().Get("detail") == "1"
	if detail {
		f.scanUntil = time.Now().Add(35 * time.Second)
	}
	report := f.report
	if !detail {
		report.Services = nil
		report.Warning = ""
	}
	f.mu.Unlock()
	if remote {
		report = serviceReport{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, report)
}
func startFleet(auth *smomauth.Store) *fleetMonitor {
	f := &fleetMonitor{auth: auth, recent: map[string]time.Time{}, done: make(chan struct{})}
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
	defer os.Remove(file)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	nextCheck := time.Time{}
	latest := ""
	updateWarning := ""
	for {
		f.mu.Lock()
		scan := time.Now().Before(f.scanUntil)
		rec.Accounts = nil
		for key, t := range f.recent {
			if time.Since(t) > 2*time.Minute {
				delete(f.recent, key)
			} else {
				rec.Accounts = append(rec.Accounts, key)
			}
		}
		f.mu.Unlock()
		sort.Strings(rec.Accounts)
		report := serviceReport{Services: []serviceRecord{rec}}
		if sharedInstance != "" {
			raw, _ := json.Marshal(rec)
			if os.MkdirAll(dir, 0700) != nil || os.WriteFile(file+".tmp", raw, 0600) != nil || os.Rename(file+".tmp", file) != nil {
				report.Warning = "写入共享状态失败。"
			}
			if scan {
				entries, err := os.ReadDir(dir)
				if err != nil {
					report.Warning = "读取共享状态失败。"
				}
				for _, entry := range entries {
					path := filepath.Join(dir, entry.Name())
					if path == file || filepath.Ext(path) != ".json" || !entry.Type().IsRegular() {
						continue
					}
					info, e := entry.Info()
					if e != nil || info.Size() > 65536 || time.Since(info.ModTime()) > time.Minute || time.Until(info.ModTime()) > time.Minute {
						continue
					}
					var other serviceRecord
					if data, e := os.ReadFile(path); e == nil && json.Unmarshal(data, &other) == nil && other.Host != "" {
						report.Services = append(report.Services, other)
					}
				}
			} else {
				report.Services = nil
			}
			if time.Now().After(nextCheck) {
				latest = ""
				files, err := os.ReadDir(currentUpdateDir())
				if err != nil {
					updateWarning = "暂时无法访问更新文件夹"
				} else {
					updateWarning = ""
					best, _ := versionParts(rec.Version)
					for _, item := range files {
						if !item.IsDir() {
							continue
						}
						version := strings.TrimPrefix(item.Name(), "v")
						parts, valid := versionParts(version)
						if !valid || !newerVersion(parts, best) {
							continue
						}
						file := filepath.Join(currentUpdateDir(), item.Name(), "SMOM助手工作台-v"+version+".exe")
						if _, err := verifyRelease(file, version, updateModulus); err == nil {
							latest = version
							best = parts
						} else {
							updateWarning = "有新版文件缺失或签名未通过校验"
						}
					}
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
		f.report = report
		f.mu.Unlock()
		select {
		case <-f.done:
			return
		case <-ticker.C:
		}
	}
}
