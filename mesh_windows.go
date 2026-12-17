package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"sync"
	"syscall"
	"time"
)

type meshManager struct {
	mu    sync.Mutex
	cmd   *exec.Cmd
	state string
}

func (m *meshManager) stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != nil {
		m.cmd.Process.Kill()
	}
}
func meshComponents(root string) (string, string) {
	if !filepath.IsAbs(root) {
		return "", ""
	}
	regular := func(path string) bool {
		info, e := os.Lstat(path)
		return e == nil && info.Mode().IsRegular()
	}
	for _, dir := range []string{root, filepath.Join(root, "EasyTier")} {
		core := filepath.Join(dir, "easytier-core.exe")
		if !regular(core) {
			continue
		}
		cli := filepath.Join(dir, "easytier-cli.exe")
		if !regular(cli) {
			cli = ""
		}
		return core, cli
	}
	return "", ""
}
func meshConfig(data string) bool {
	section := ""
	found := map[string]bool{}
	for _, line := range strings.Split(strings.TrimPrefix(data, "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch line {
		case "[network_identity]", "[[peer]]", "[flags]":
			section = line
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return false
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch section + k {
		case "dhcp", "[flags]enable_encryption":
			if v != "true" {
				return false
			}
		case "[network_identity]network_name", "[network_identity]network_secret", "[[peer]]uri":
			if len(v) < 3 || v[0] != v[len(v)-1] || (v[0] != '"' && v[0] != 39) || strings.ContainsRune(v[1:len(v)-1], rune(v[0])) {
				return false
			}
		default:
			return false
		}
		found[section+k] = true
	}
	return len(found) == 5
}
func (m *meshManager) control(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	host, _, _ := net.SplitHostPort(r.Host)
	if smomauth.IsLAN(r) || !net.ParseIP(ip).IsLoopback() || !net.ParseIP(host).IsLoopback() {
		http.Error(w, "仅限本机", 403)
		return
	}
	var in struct{ Action, Config string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&in) != nil {
		http.Error(w, "invalid", 400)
		return
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" || networkPath(local) {
		http.Error(w, "本机目录不可用", 500)
		return
	}
	dir := filepath.Join(local, "SMOM-Workbench", "EasyTier")
	cfg := meshProfile()
	dir = filepath.Dir(cfg)
	core, cli := meshComponents(appdata.DirData)
	m.mu.Lock()
	defer m.mu.Unlock()
	fail := func(msg string) { writeJSON(w, 400, map[string]string{"error": msg}) }
	switch in.Action {
	case "import":
		if m.cmd != nil {
			fail("请先断开连接")
			return
		}
		if !meshConfig(in.Config) {
			fail("请选用含 DHCP、网络名称、密钥、节点和加密选项的基础 TOML 配置")
			return
		}
		if os.MkdirAll(dir, 0700) != nil {
			fail("无法创建本机配置目录")
			return
		}
		f, e := os.CreateTemp(dir, "mesh-*")
		if e != nil {
			fail("本机目录不可写")
			return
		}
		defer os.Remove(f.Name())
		_, e = f.WriteString(strings.TrimPrefix(in.Config, "\ufeff"))
		if f.Close() != nil || e != nil || os.Rename(f.Name(), cfg) != nil {
			fail("保存失败")
			return
		}
	case "start":
		if msg := m.startLocked(cfg, core); msg != "" {
			fail(msg)
			return
		}
	case "stop":
		if m.cmd != nil {
			if m.cmd.Process.Kill() != nil {
				fail("断开失败")
				return
			}
			m.state = "断开中"
		}
	case "status":
	default:
		fail("未知操作")
		return
	}
	saved, err := os.ReadFile(cfg)
	configured := err == nil && meshConfig(string(saved))
	updated := ""
	if fi, e := os.Stat(cfg); e == nil {
		updated = fi.ModTime().Format("2006-01-02 15:04:05")
	}
	info := ""
	if m.cmd != nil && cli != "" && in.Action == "status" {
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, cli, "-p", "127.0.0.1:15840", "peer")
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		c.Dir = filepath.Dir(cli)
		if out, e := c.Output(); e == nil {
			info = strings.TrimSpace(string(out))
			if info == "" || len(strings.Split(info, "\n")) <= 2 {
				info = "核心已响应，暂无节点记录"
			}
		} else if ctx.Err() != nil {
			info = "节点查询超时，将自动重试"
		} else {
			info = "节点查询失败，请检查核心状态和本机端口 15840，将自动重试"
		}
	} else if m.cmd != nil && cli == "" {
		info = "未找到 easytier-cli.exe，请检查组件目录"
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"running": m.cmd != nil, "state": m.state, "configured": configured, "updated": updated, "core": core != "", "cli": cli != "", "peers": info})
}

func (m *meshManager) startLocked(cfg, core string) string {

	if core == "" {
		return "未找到 easytier-core.exe"
	}
	data, e := os.ReadFile(cfg)
	if e != nil || !meshConfig(string(data)) {
		return "请先导入配置"
	}
	if strings.Contains(strings.ReplaceAll(strings.ReplaceAll(string(data), " ", ""), "\t", ""), "enable_encryption=false") {
		return "当前配置已关闭加密，请开启加密后重新导入"
	}
	if m.cmd == nil {
		c := exec.Command(core, "-c", cfg, "--rpc-portal", "127.0.0.1:15840")
		c.Dir = filepath.Dir(core)
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if c.Start() != nil {
			return "启动失败，请检查客户端及运行权限"
		}
		m.cmd = c
		m.state = "核心运行中"
		go func() {
			e := c.Wait()
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.cmd == c {
				m.cmd = nil
				if e != nil && m.state != "断开中" {
					m.state = "启动或连接失败，请检查组件、权限及端口"
				} else {
					m.state = "已断开"
				}
			}
		}()
	}

	return ""
}
func (m *meshManager) autoStart() {
	m.mu.Lock()
	defer m.mu.Unlock()
	core, _ := meshComponents(appdata.DirData)
	if core == "" {
		return
	}
	cfg := meshProfile()
	if _, err := os.Stat(cfg); err != nil {
		return
	}
	if msg := m.startLocked(cfg, core); msg != "" {
		m.state = msg
	}
}
func meshProfile() string {
	common := filepath.Join(appdata.DirData, "EasyTier", "network.toml")
	if filepath.IsAbs(appdata.DirData) {
		if _, e := os.Stat(common); e == nil {
			return common
		}
	}
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "SMOM-Workbench", "EasyTier", "network.toml")
}
