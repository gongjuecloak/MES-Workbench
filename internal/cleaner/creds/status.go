package creds

import (
	"context"
	"net/http"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"time"
)

// Connection status never includes endpoint details, driver errors or credentials.
func ServerCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	start := time.Now()
	ap := model.APIParams{UseSaved: true}
	reply := func(code int, msg string) {
		util.WriteJSON(w, code, map[string]any{"ok": code == 200, "message": msg, "elapsed": time.Since(start).Milliseconds(), "ssh": ap.SSHHost != "", "configured": ap.Host != ""})
	}
	if r.Method != http.MethodPost || r.ContentLength != 0 || r.URL.RawQuery != "" {
		reply(400, "自检不接受连接参数")
		return
	}
	FillCreds(&ap)
	if ap.Host == "" {
		reply(503, "尚未加载连接，请检查配置或联系管理员")
		return
	}
	conn, _, _, release, err := dbx.DialAndConnect(ap)
	if err != nil {
		reply(503, err.Error())
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var n int
	if conn.QueryRow(ctx, "SELECT 1").Scan(&n) != nil || n != 1 {
		reply(503, "数据库只读自检失败，请重新检测")
		return
	}
	reply(200, "数据库可用")
}
