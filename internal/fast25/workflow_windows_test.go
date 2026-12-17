//go:build windows && amd64 && status_integration

package fast25

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/windows"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

func TestEmbeddedWorkflow(t *testing.T) {
	var shown atomic.Bool
	done := make(chan struct{})
	defer close(done)
	go func() {
		user := windows.NewLazySystemDLL("user32.dll")
		enum := user.NewProc("EnumWindows")
		pid := user.NewProc("GetWindowThreadProcessId")
		visible := user.NewProc("IsWindowVisible")
		callback := windows.NewCallback(func(handle uintptr, _ uintptr) uintptr {
			var process uint32
			pid.Call(handle, uintptr(unsafe.Pointer(&process)))
			if process == uint32(os.Getpid()) {
				v, _, _ := visible.Call(handle)
				if v != 0 {
					shown.Store(true)
				}
			}
			return 1
		})
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				enum.Call(callback, 0)
			}
		}
	}()

	var logins, submits, lookups atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/project/") || strings.HasPrefix(r.URL.Path, "/pmc/") {
			lookups.Add(1)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/favicon.ico" {
			w.WriteHeader(204)
			return
		}
		if r.URL.Path == "/signed-in" {
			submits.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "demo", Value: "1", Path: "/", HttpOnly: true})
			http.Redirect(w, r, "/trc/scanTraceability", 302)
			return
		}
		if r.URL.Path == "/login" {
			logins.Add(1)
			fmt.Fprint(w, `<html><head><meta charset="utf-8"></head><body><div class="el-dialog" style="display:none" aria-modal="true"></div><div class="verifybox" style="display:none"></div><form><input placeholder="请输入租户名称" disabled value=""><input placeholder="请输入用户名"><input type="password" placeholder="请输入密码"><label><input type="checkbox" checked>记住我</label><button type="button" onclick="if(document.querySelector('input[type=password]').value==='local-demo' && document.querySelector('input[placeholder=请输入用户名]').value==='demo-user' && !document.querySelector('input[type=checkbox]').checked){setTimeout(()=>location.assign('/signed-in'),500)}">登录</button></form><script>setTimeout(()=>document.querySelector('input[placeholder=请输入租户名称]').value='carbotec-vn',400)</script></body></html>`)
			return
		}
		if _, e := r.Cookie("demo"); e != nil {
			http.Redirect(w, r, "/login", 302)
			return
		}
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><main class="v-menu__title">Offline</main>
 <input placeholder="请输入产品S/N、B/N批次号码查询"><button onclick="readCard()">扫码查询/追溯</button><h2></h2>
 <div>当前状态：生产中</div>
 <dl><dt>当前工序工位</dt><dd>入模成型</dd><dt>当前工艺路线</dt><dd>PROC-227</dd><dt>物料编码</dt><dd>ITEM001</dd><dt>工单号码</dt><dd>WO001</dd><dt>下道工位</dt><dd>WS003</dd><dt>后续工序</dt><dd>成型水检</dd></dl>
 <div class="route-canvas"><div class="route-node">1<br>入模成型<br><span id="done">已完成</span></div><div class="route-node">2<br>成型水检<br>待执行</div></div>
 <script>function readCard(){const sn=document.querySelector('input').value;document.querySelector('h2').textContent=sn;document.querySelector('#done').textContent=sn.endsWith('1')?'已完成':'执行中'}</script>`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	opts := Input{Barcodes: "DEMO001\nDEMO002", Origin: server.URL, Parallelism: 2, Profile: fmt.Sprintf("mock-%d", time.Now().UnixNano())}
	opts.OperatorID = "EMP0001"
	opts.OperatorName = "离线测试"
	started := time.Now()
	if err := openPage(ctx, server.URL, opts.Profile, "demo-user", "local-demo"); err != nil {
		t.Fatal(err)
	}
	t.Logf("offline login %v", time.Since(started))
	started = time.Now()
	var rows []map[string]any
	var batch, fatal string
	read := func(line []byte) error {
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			return err
		}
		if m["fatal"] != nil {
			fatal = fmt.Sprint(m["fatal"])
		}
		if m["barcode"] != nil {
			rows = append(rows, m)
			t.Logf("%v %v %v %v %v %v", m["barcode"], m["process"], m["completed"], m["target"], m["message"], m["source"])
		}
		if m["done"] == true {
			batch, _ = m["batch"].(string)
		}
		return nil
	}
	if err := Run(ctx, opts, read); err != nil {
		t.Fatal(err)
	}
	if fatal != "" || len(rows) != 2 || batch == "" {
		t.Fatalf("fatal=%s, returned %d", fatal, len(rows))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i]["barcode"].(string) < rows[j]["barcode"].(string) })
	for i, target := range []string{"成型水检", "入模成型"} {
		r := rows[i]
		if r["canMeasure"] != true || r["elapsedMs"] == nil || r["target"] != target || r["completed"] != (i == 0) || r["barcode"] != fmt.Sprintf("DEMO00%d", i+1) {
			t.Errorf("unexpected row %v", r)
		}
	}
	t.Logf("offline first two cards %v", time.Since(started))
	started = time.Now()
	rows = nil
	previous := batch
	opts.Barcodes = "DEMO003"
	if err := Run(ctx, opts, read); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || batch == previous || rows[0]["target"] != "入模成型" {
		t.Fatal("repeat query failed", fatal, rows)
	}
	t.Logf("offline next card %v", time.Since(started))
	t.Logf("login views=%d, login submits=%d, cards=3, batches=2", logins.Load(), submits.Load())
	if submits.Load() != 1 {
		t.Fatalf("unexpected login submission count: %d", submits.Load())
	}
	if logins.Load() != 1 {
		t.Fatalf("expected one login, got %d", logins.Load())
	}
	if lookups.Load() != 0 {
		t.Fatalf("unexpected speculative route loads: %d", lookups.Load())
	}
	opts.Probe = true
	opts.Batch = "expired"
	if err := Run(ctx, opts, read); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fatal, "已失效") {
		t.Fatalf("expected stale refusal, got %v", fatal)
	}
	opts.Probe = false
	opts.Batch = ""
	opts.Profile = fmt.Sprintf("logged-out-%d", time.Now().UnixNano())
	fatal = ""
	rows = nil
	if err := Run(ctx, opts, read); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fatal, "重新登录") || len(rows) != 0 || submits.Load() != 1 {
		t.Fatalf("lost login: %q rows=%d submits=%d", fatal, len(rows), submits.Load())
	}
	if shown.Load() {
		t.Fatal("unexpected visible workbench window")
	}
	t.Log("PASS: expired page stopped, no extra login submission or visible window")
}
