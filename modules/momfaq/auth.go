package momfaq

import (
	"context"
	"net/http"
	"strings"

	"momfaq/internal/store"
)

type User = store.User

type identity struct{ name, tenant string }
type identityKey struct{}

// BindAccount accepts only the identity supplied by the workbench after SMOM verification.
func BindAccount(r *http.Request, account, tenant string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), identityKey{}, identity{strings.TrimSpace(account), tenant}))
}

func roleRank(role string) int {
	switch role {
	case "admin":
		return 3
	case "editor":
		return 2
	case "viewer":
		return 1
	}
	return 0
}

type httpError string

func (e httpError) Error() string { return string(e) }

type ctxKey int

const ctxUser ctxKey = 1

// currentUser 取出本次请求的已认证用户（中间件写入）。
func currentUser(r *http.Request) (User, bool) {
	u, ok := r.Context().Value(ctxUser).(User)
	return u, ok
}

// requireRole 在 handler 内做角色门槛：audit 的错误信息直接给前端。
func requireRole(r *http.Request, minRole string) error {
	u, ok := currentUser(r)
	if !ok {
		return httpError("未认证")
	}
	if roleRank(u.Role) < roleRank(minRole) {
		return httpError("需要 " + minRole + " 权限，当前角色：" + u.Role)
	}
	return nil
}

// isPageRoute 判断是否为 SPA 前端页面导航（可免登录返回 index.html）。
// 只有明确的页面路径才放行；API、图片、附件、二维码、打印等一律返回 false 继续走鉴权。
func isPageRoute(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := r.URL.Path
	if strings.Contains(p, ".") { // 带扩展名 = 静态文件，交给各自 handler
		return false
	}
	switch p {
	case "/", "/login":
		return true
	}
	for _, prefix := range []string{
		"/faq", "/maintain",
		"/work/", "/knowledge", "/content/", "/resources/", "/analytics/", "/system/",
		"/wiki/", "/recent-changes", "/discussions", "/contributions",
	} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func (a *App) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := r.Context().Value(identityKey{}).(identity)
		if !ok || id.name == "" || id.tenant == "" {
			writeErr(w, 401, "请先登录 SMOM")
			return
		}
		user := User{Name: id.name, Role: "viewer"}
		if id.tenant == "1" && a.admins.has(id.name) {
			user.Role = "admin"
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !csrfOK(r) {
				writeErr(w, 403, "跨站请求被拒绝")
				return
			}
			if user.Role != "admin" {
				writeErr(w, 403, "只读账号没有修改权限")
				return
			}
		}
		auditRequest(user, r)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxUser, user)))
	})
}

func (a *App) handleMe(w http.ResponseWriter, r *http.Request) {
	u, ok := currentUser(r)
	if !ok {
		writeErr(w, 401, "请先登录 SMOM")
		return
	}
	writeJSON(w, 200, map[string]any{"role": u.Role, "name": u.Name, "authEnabled": true})
}
