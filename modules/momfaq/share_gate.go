package momfaq

// 分享链接治理：
//   GET  /api/share/config  读当前有效期 / 访问口令设置（admin）
//   POST /api/share/config  保存设置（admin）：有效期从保存那一刻起算
//   GET  /api/share/report  导出分享周报 CSV（editor，带 BOM 可直接 Excel 打开）
//
// /share 阅读页在 main.go 的路由包装里先过 a.shareGate：
//   过期 → 410 提示页；设了口令且未验证 → PIN 输入页，验证通过写 Cookie 放行。

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type ShareCfg struct {
	PIN       string    `json:"pin,omitempty"`       // 空 = 无口令
	ExpiresAt time.Time `json:"expiresAt,omitempty"` // 零值 = 永久有效
}

func (a *App) shareCfgPath() string { return filepath.Join(a.dataDir, "share.json") }

func (a *App) loadShareCfg() ShareCfg {
	var c ShareCfg
	if raw, err := os.ReadFile(a.shareCfgPath()); err == nil {
		_ = json.Unmarshal(raw, &c)
	}
	return c
}

func (a *App) saveShareCfg(c ShareCfg) error {
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(a.shareCfgPath(), raw, 0o600)
}

func (a *App) handleShareConfig(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "admin"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	switch r.Method {
	case http.MethodGet:
		c := a.loadShareCfg()
		exp := ""
		if !c.ExpiresAt.IsZero() {
			exp = c.ExpiresAt.Format("2006-01-02 15:04")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"pin":       c.PIN != "",
			"expiresAt": exp,
			"expired":   !c.ExpiresAt.IsZero() && time.Now().After(c.ExpiresAt),
		})
	case http.MethodPost:
		var body struct {
			Days int    `json:"days"` // 0=永久 7=7天 30=30天
			Pin  string `json:"pin"`  // 空=清除口令
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		c := ShareCfg{}
		if body.Days > 0 {
			c.ExpiresAt = time.Now().AddDate(0, 0, body.Days)
		}
		c.PIN = strings.TrimSpace(body.Pin)
		if err := a.saveShareCfg(c); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存失败："+err.Error())
			return
		}
		if u, ok := currentUser(r); ok {
			desc := "永久有效"
			if body.Days > 0 {
				desc = fmt.Sprintf("有效期 %d 天", body.Days)
			}
			if c.PIN != "" {
				desc += " · 需访问口令"
			}
			writeAudit(u.Name, u.Role, "share.config", desc)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "只支持 GET / POST")
	}
}

// shareGate 挡在 /share 页面前的有效期与口令检查。返回 true = 放行。
func (a *App) shareGate(w http.ResponseWriter, r *http.Request) bool {
	c := a.loadShareCfg()
	if !c.ExpiresAt.IsZero() && time.Now().After(c.ExpiresAt) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusGone)
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><title>链接已过期</title>
<div style="font-family:sans-serif;max-width:420px;margin:18vh auto;text-align:center;color:#334155">
<div style="font-size:44px">⏳</div><h2>分享链接已过期</h2>
<p style="color:#64748b">请联系分享给您的人重新生成链接。</p></div>`)
		return false
	}
	if c.PIN == "" {
		return true
	}
	if ck, err := r.Cookie("share_pin"); err == nil && tokenEqual(ck.Value, c.PIN) {
		return true
	}
	// 表单提交 ?pin=xxx 验证
	if pin := r.URL.Query().Get("pin"); pin != "" {
		if tokenEqual(strings.TrimSpace(pin), c.PIN) {
			http.SetCookie(w, &http.Cookie{
				Name: "share_pin", Value: c.PIN, Path: "/", HttpOnly: true,
				SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600,
			})
			http.Redirect(w, r, "/share", http.StatusFound)
			return false
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnauthorized)
	fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><title>访问口令</title>
<style>body{font-family:sans-serif;background:#f4f6f9;display:flex;align-items:center;justify-content:center;height:100vh;margin:0}
form{background:#fff;padding:28px;border:1px solid #e5e7eb;border-radius:14px;width:300px;text-align:center}
input{width:100%;padding:9px;margin:10px 0;border-radius:8px;border:1px solid #d1d5db;box-sizing:border-box;text-align:center;letter-spacing:4px}
button{width:100%%;padding:9px;border-radius:8px;border:0;background:#1d4ed8;color:#fff;font-weight:600;cursor:pointer}</style>
<form method="get"><h3>🔒 请输入访问口令</h3>
<p style="color:#64748b;font-size:13px">这份 FAQ 设置了访问口令，请向分享人获取。</p>
<input name="pin" placeholder="访问口令" autofocus><button type="submit">打开阅读页</button></form>`)
	return false
}

// handleShareReport 导出分享数据周报 CSV（热门搜索 / 零结果缺口 / 反馈）。
func (a *App) handleShareReport(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	st, err := a.st.ShareStats()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", contentDisposition("分享数据周报_"+time.Now().Format("20060102")+".csv"))
	w.Write([]byte{0xEF, 0xBB, 0xBF}) // BOM：Excel 直接打开不乱码
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"分享数据报告", time.Now().Format("2006-01-02 15:04")})
	_ = cw.Write([]string{})
	_ = cw.Write([]string{"—— 热门搜索词 ——"})
	_ = cw.Write([]string{"关键词", "次数"})
	for _, k := range st.TopKw {
		_ = cw.Write([]string{k.Kw, itoa(k.N)})
	}
	_ = cw.Write([]string{})
	_ = cw.Write([]string{"—— 内容缺口（搜了没结果）——"})
	_ = cw.Write([]string{"关键词", "搜索次数"})
	for _, k := range st.ZeroKw {
		_ = cw.Write([]string{k.Kw, itoa(k.N)})
	}
	_ = cw.Write([]string{})
	_ = cw.Write([]string{"—— 条目反馈 ——"})
	_ = cw.Write([]string{"条目", "有用", "没用", "浏览"})
	for _, f := range st.Feedback {
		_ = cw.Write([]string{f.ItemID, itoa(f.Helpful), itoa(f.NotHelp), itoa(f.Views)})
	}
	cw.Flush()
}

// handleShareLink 给「在线分享」页面用：返回阅读页地址（本机 + 各局域网 IP）。
// 前端只需要拼 scheme://ip:port/share，不必自己算网卡地址。
func (a *App) handleShareLink(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	host, port := r.Host, "8787"
	if i := strings.LastIndex(host, ":"); i >= 0 {
		port = host[i+1:]
		host = host[:i]
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	lan := []string{}
	local := scheme + "://127.0.0.1:" + port + "/share"
	writeJSON(w, http.StatusOK, map[string]any{
		"path":     "/share",
		"local":    local,
		"lan":      lan,
		"port":     port,
		"scheme":   scheme,
		"hostname": host,
	})
}
