package momfaq

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

type adminList struct {
	mu    sync.RWMutex
	path  string
	names []string
}

var validAccount = regexp.MustCompile(`^[\p{L}\p{N}_][\p{L}\p{N}_.@-]{0,127}$`)

func loadAdmins(path string) (*adminList, error) {
	l := &adminList{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		l.names = []string{"zengxin", "wangciping"}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		return l, l.save(l.names)
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &l.names); err != nil {
		return nil, err
	}
	if len(l.names) == 0 {
		return nil, errors.New("empty FAQ administrator list")
	}
	for i, n := range l.names {
		if !validAccount.MatchString(n) || indexAccount(l.names[:i], n) >= 0 {
			return nil, errors.New("invalid or duplicate FAQ administrator")
		}
	}
	return l, nil
}

func (l *adminList) save(names []string) error {
	f, err := os.CreateTemp(filepath.Dir(l.path), "faq-admins-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(names)
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), l.path)
}

func indexAccount(names []string, name string) int {
	return slices.IndexFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
}

func (l *adminList) has(name string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return indexAccount(l.names, name) >= 0
}

func (l *adminList) respond(w http.ResponseWriter, actor string) {
	users := make([]User, len(l.names))
	for i, n := range l.names {
		users[i] = User{Name: n, Role: "admin"}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"users": users, "current": indexAccount(l.names, actor)})
}

func (a *App) changeAdmin(w http.ResponseWriter, r *http.Request) {
	var req struct{ Action, Name string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !validAccount.MatchString(req.Name) {
		writeErr(w, 400, "请输入有效的 SMOM 登录账号")
		return
	}
	l := a.admins
	l.mu.Lock()
	defer l.mu.Unlock()
	actor, role := actorOf(r)
	if role != "admin" || indexAccount(l.names, actor) < 0 {
		writeErr(w, 403, "仅管理员可修改名单")
		return
	}
	names := slices.Clone(l.names)
	idx := indexAccount(names, req.Name)
	switch req.Action {
	case "add":
		if idx >= 0 {
			writeErr(w, 409, "该账号已是管理员")
			return
		}
		names = append(names, req.Name)
	case "remove":
		if idx < 0 {
			writeErr(w, 409, "该账号已不在名单中，请刷新")
			return
		}
		if len(names) == 1 || strings.EqualFold(actor, req.Name) {
			writeErr(w, 409, "不能移除自己或最后一位管理员")
			return
		}
		names = slices.Delete(names, idx, idx+1)
	default:
		writeErr(w, 400, "未知操作")
		return
	}
	if err := l.save(names); err != nil {
		writeErr(w, 500, "保存失败，请检查配置目录写入权限")
		return
	}
	l.names = names
	writeAudit(actor, role, "faq.admin."+req.Action, req.Name)
	l.respond(w, actor)
}
