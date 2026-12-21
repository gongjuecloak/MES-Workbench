package main

import (
	"crypto/rsa"
	"errors"
	"net/http"
	"os"
	"smom-helper-workbench/internal/cleaner/audit"
	"smom-helper-workbench/internal/smomauth"
	"sort"
	"strings"
	"sync"
	"time"
)

type packageCheck struct {
	Version, Hash, Result string
	Valid                 bool
}

func updateReason(e error) string {
	switch {
	case e == nil:
		return ""
	case errors.Is(e, os.ErrPermission):
		return "权限不足，请核对共享读取权限和安装目录写入权限"
	case errors.Is(e, os.ErrNotExist):
		return "未找到文件，请检查版本目录和文件名"
	case errors.Is(e, rsa.ErrVerification):
		return "签名不匹配或文件损坏，请用原发布账户构建并核对哈希"
	case errors.Is(e, errTargetConflict):
		return "安装目录已有不同内容的同名文件"
	}
	switch e.Error() {
	case "release version mismatch", "incomplete update":
		return "包不完整或版本标记错误，请检查版本和签名"
	case "invalid release key":
		return "本机缺少有效发布公钥，请使用正式版"
	}
	return "请检查共享网络、磁盘空间和操作日志"
}
func inspectPackages(dir, key string) ([]packageCheck, error) {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	versions := map[string][3]uint64{}
	for _, entry := range entries {
		v := strings.TrimPrefix(entry.Name(), "v")
		if !entry.IsDir() {
			m := updateFilename.FindStringSubmatch(entry.Name())
			if m == nil {
				continue
			}
			v = m[1]
		}
		if p, ok := versionParts(v); ok {
			versions[v] = p
		}
	}
	var names []string
	for v := range versions {
		names = append(names, v)
	}
	sort.Slice(names, func(i, j int) bool { return newerVersion(versions[names[i]], versions[names[j]]) })
	out := []packageCheck{}
	for _, v := range names[:min(len(names), 3)] {
		path, _ := updateFile(dir, v)
		h, err := verifyRelease(path, v, key)
		msg := updateReason(err)
		if err == nil {
			msg = "版本和签名通过"
		}
		out = append(out, packageCheck{v, h, msg, err == nil})
	}
	return out, nil
}

type serviceIssue struct {
	At      time.Time
	Message string
}

var incidents struct {
	sync.Mutex
	rows []serviceIssue
}

func recordIssue(msg string) {
	if msg == "" {
		return
	}
	incidents.Lock()
	defer incidents.Unlock()
	for _, i := range incidents.rows {
		if i.Message == msg && time.Since(i.At) < 5*time.Minute {
			return
		}
	}
	incidents.rows = append([]serviceIssue{{time.Now(), msg}}, incidents.rows[:min(99, len(incidents.rows))]...)
}
func registerCenters(mux *http.ServeMux, auth *smomauth.Store) {
	var scan sync.Mutex
	mux.Handle("GET /api/center/{kind}", auth.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		fail := func(code int, msg string) { writeJSON(w, code, map[string]string{"error": msg}) }
		cfg, ok := auth.Config(r)
		if !ok || smomauth.IsLAN(r) {
			fail(403, "请在本机登录后查看")
			return
		}
		switch r.PathValue("kind") {
		case "packages":
			if !scan.TryLock() {
				fail(409, "正在体检，请稍后刷新")
				return
			}
			defer scan.Unlock()
			rows, e := inspectPackages(currentUpdateDir(), updateModulus)
			if e != nil {
				recordIssue(updateReason(e))
				fail(503, updateReason(e))
				return
			}
			for _, p := range rows {
				if !p.Valid {
					recordIssue(p.Version + " " + p.Result)
				}
			}
			writeJSON(w, 200, rows)
		case "issues":
			incidents.Lock()
			rows := append([]serviceIssue{}, incidents.rows...)
			incidents.Unlock()
			writeJSON(w, 200, rows)
		case "audit":
			if !isFleetAdmin(cfg) {
				fail(403, "跨账号审计仅限本机服务管理员")
				return
			}
			rows, e := audit.Recent(500)
			if e != nil {
				fail(500, "无法读取审计文件")
				return
			}
			writeJSON(w, 200, rows)
		default:
			http.NotFound(w, r)
		}
	})))
}
