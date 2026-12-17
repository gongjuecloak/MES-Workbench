package smomauth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/appconfig"
	"smom-helper-workbench/internal/cleaner/appdata"
	"strings"
	"sync"
	"time"
)

const cookieName = "smom_workbench_session"

// targets 由 appconfig 的编译期白名单派生：值为 true 表示该地址允许账号密码登录。
// 保留 map 形式是为了让测试能临时注入本地测试服务器地址。
var targets = buildTargets()

func buildTargets() map[string]bool {
	entries := appconfig.Targets()
	out := make(map[string]bool, len(entries))
	for _, entry := range entries {
		out[entry.BaseURL] = entry.AllowPasswordAuth
	}
	return out
}

type Config struct {
	BaseURL  string `json:"baseUrl"`
	TenantID string `json:"tenantId"`
	Token    string `json:"-"`
	Account  string `json:"-"`
}

func Validate(config Config) (Config, error) {
	config.BaseURL = strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	config.TenantID = strings.TrimSpace(config.TenantID)
	config.Token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(config.Token), "Bearer "))
	if _, ok := targets[config.BaseURL]; !ok {
		return config, errors.New("服务地址不在允许范围内")
	}
	if config.TenantID != "1" && config.TenantID != "11" {
		return config, errors.New("租户只能是 1（正式）或 11（测试）")
	}
	if config.Token == "" || strings.IndexFunc(config.Token, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\n' }) >= 0 {
		return config, errors.New("令牌为空或含空格")
	}
	return config, nil
}

type Store struct {
	verifying   map[string]chan struct{}
	remote      map[string]time.Time
	client      *http.Client
	sessionFile string
	mu          sync.RWMutex
	sessions    map[string]Config
	verified    map[string]time.Time
}

func NewStore(client *http.Client) *Store {
	return newStore(client, appdata.SessionFile)
}

func newStore(client *http.Client, sessionFile string) *Store {
	store := &Store{client: client, sessionFile: sessionFile, sessions: make(map[string]Config), verified: make(map[string]time.Time)}
	if saved, err := loadSession(sessionFile); err == nil && saved.ID != "" {
		if config, err := Validate(saved.config()); err == nil {
			store.sessions[saved.ID] = config
		}
	}
	return store
}

func (s *Store) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/session/login", s.login)
	mux.HandleFunc("GET /api/session", s.status)
	mux.HandleFunc("POST /api/session/logout", s.logout)
}

func (s *Store) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.Config(r); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "请先登录 SMOM"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireVerified checks that a current SMOM login backs local privileged actions.
// A locally stored or pasted token alone is not proof of an authenticated user.
func (s *Store) RequireVerified(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		config, ok := s.Config(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "请先登录 SMOM"})
			return
		}
		cookie, _ := r.Cookie(cookieName)
		for {
			s.mu.Lock()
			if time.Now().Before(s.verified[cookie.Value]) {
				s.mu.Unlock()
				break
			}
			if wait := s.verifying[cookie.Value]; wait != nil {
				s.mu.Unlock()
				select {
				case <-r.Context().Done():
					return
				case <-wait:
				}
				s.mu.RLock()
				valid := time.Now().Before(s.verified[cookie.Value])
				s.mu.RUnlock()
				if !valid {
					writeJSON(w, 401, map[string]string{"error": "会话验证失败，请重试"})
					return
				}
				var active bool
				config, active = s.Config(r)
				if !active {
					writeJSON(w, 401, map[string]string{"error": "请先登录 SMOM"})
					return
				}
				continue
			}
			if s.verifying == nil {
				s.verifying = make(map[string]chan struct{})
			}
			done := make(chan struct{})
			s.verifying[cookie.Value] = done
			s.mu.Unlock()
			account, err := s.verifySession(r.Context(), config)
			s.mu.Lock()
			delete(s.verifying, cookie.Value)
			close(done)
			current, active := s.sessions[cookie.Value]
			active = active && current.BaseURL == config.BaseURL && current.TenantID == config.TenantID && current.Token == config.Token
			if err == nil && active {
				current.Account = account
				s.sessions[cookie.Value] = current
				s.verified[cookie.Value] = time.Now().Add(2 * time.Minute)
			}
			s.mu.Unlock()
			if err != nil {
				writeJSON(w, 401, map[string]string{"error": err.Error()})
				return
			}
			if !active {
				writeJSON(w, 401, map[string]string{"error": "SMOM 会话已切换，请重试"})
				return
			}
			break
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Store) verifySession(ctx context.Context, config Config) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, config.BaseURL+"/system/auth/get-permission-info", nil)
	if err != nil {
		return "", errors.New("无法创建 SMOM 会话校验请求")
	}
	req.Header.Set("Authorization", "Bearer "+config.Token)
	req.Header.Set("tenant-id", config.TenantID)
	response, err := s.client.Do(req)
	if err != nil {
		return "", errors.New("无法联系 SMOM 验证会话，请检查网络")
	}
	defer response.Body.Close()
	var result struct {
		Code *int `json:"code"`
		Data struct {
			User json.RawMessage `json:"user"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&result) != nil || response.StatusCode != http.StatusOK || result.Code == nil || *result.Code != 0 || len(result.Data.User) == 0 || string(result.Data.User) == "null" {
		return "", errors.New("SMOM 会话校验未通过，请重新登录后再操作")
	}
	var user struct {
		Username string          `json:"username"`
		ID       json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(result.Data.User, &user); err == nil {
		if name := strings.TrimSpace(user.Username); name != "" {
			return name, nil
		}
		if id := strings.Trim(string(user.ID), "\""); id != "" && id != "null" {
			return "ID " + id, nil
		}
	}
	return "", errors.New("SMOM 未返回可核对的登录账号")
}

func (s *Store) Config(r *http.Request) (Config, bool) {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return Config{}, false
	}
	s.mu.RLock()
	config, ok := s.sessions[cookie.Value]
	expiry, lan := s.remote[cookie.Value]
	if lan != IsLAN(r) || lan && time.Now().After(expiry) {
		ok = false
		config = Config{}
	}
	s.mu.RUnlock()
	return config, ok
}

func (s *Store) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		BaseURL  string `json:"baseUrl"`
		TenantID string `json:"tenantId"`
		Username string `json:"username"`
		Password string `json:"password"`
		Token    string `json:"token"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	config := Config{BaseURL: strings.TrimRight(strings.TrimSpace(input.BaseURL), "/"), TenantID: strings.TrimSpace(input.TenantID)}
	credentialLogin, ok := targets[config.BaseURL]
	if !ok || (config.TenantID != "1" && config.TenantID != "11") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "服务地址或租户不在允许范围内"})
		return
	}
	config.Token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(input.Token), "Bearer "))
	// Cache the identity only after SMOM returns the account for this token.
	tokenLogin := config.Token != ""
	if !tokenLogin {
		if !credentialLogin {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "外网地址仅支持粘贴令牌"})
			return
		}
		var err error
		config.Token, err = s.passwordLogin(r.Context(), config, strings.TrimSpace(input.Username), input.Password)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}
		config.Account = strings.TrimSpace(input.Username)
	}
	if strings.IndexFunc(config.Token, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\n' }) >= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "令牌格式无效"})
		return
	}
	if tokenLogin {
		account, err := s.verifySession(r.Context(), config)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}
		config.Account = account
	}
	id, err := randomID()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法创建登录会话"})
		return
	}
	if !IsLAN(r) {
		if err := saveSession(s.sessionFile, newSavedSession(id, config)); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "登录成功，但无法安全保存本机会话：" + err.Error()})
			return
		}
	}
	s.mu.Lock()
	if IsLAN(r) {
		if s.remote == nil {
			s.remote = make(map[string]time.Time)
		}
		for key, expiry := range s.remote {
			if time.Now().After(expiry) {
				delete(s.sessions, key)
				delete(s.verified, key)
				delete(s.remote, key)
			}
		}
		s.remote[id] = time.Now().Add(12 * time.Hour)
	}
	// 多个会话共存：浏览器里的登录和不间断运行的外部脚本各持一个 cookie，
	// 以前这里直接整体替换，谁后登录就把别人顶掉，表现为「明明登录了却提示请先登录」。
	if s.sessions == nil {
		s.sessions = make(map[string]Config)
	}
	s.sessions[id] = config
	if s.verified == nil {
		s.verified = make(map[string]time.Time)
	}
	if tokenLogin {
		s.verified[id] = time.Now().Add(2 * time.Minute)
	}
	s.mu.Unlock()
	cookie := persistentCookie(id)
	if IsLAN(r) {
		cookie.Secure = r.TLS != nil
		cookie.MaxAge = 0
		cookie.Expires = time.Time{}
	}
	if fn, ok := r.Context().Value(loginObserver{}).(func(string)); ok {
		fn(config.Account)
	}
	http.SetCookie(w, cookie)
	writeJSON(w, http.StatusOK, publicConfig(config))
}

func (s *Store) passwordLogin(ctx context.Context, config Config, username, password string) (string, error) {
	if len(username) < 4 || len(username) > 64 || len(password) < 4 || len(password) > 128 {
		return "", errors.New("账号或密码格式无效")
	}
	body := map[string]any{"username": username, "password": password, "rememberMe": true}
	if config.TenantID == "11" {
		body["tenantName"] = "test"
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, config.BaseURL+"/system/auth/login", strings.NewReader(string(payload)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("tenant-id", config.TenantID)
	response, err := s.client.Do(req)
	if err != nil {
		return "", errors.New("登录请求失败：" + err.Error())
	}
	defer response.Body.Close()
	var envelope struct {
		Code int            `json:"code"`
		Msg  string         `json:"msg"`
		Data map[string]any `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&envelope); err != nil {
		return "", errors.New("登录响应无法解析")
	}
	if response.StatusCode != http.StatusOK || envelope.Code != 0 {
		if envelope.Msg == "" {
			envelope.Msg = response.Status
		}
		return "", errors.New("登录失败：" + envelope.Msg)
	}
	for _, key := range []string{"accessToken", "access_token", "token"} {
		if token, ok := envelope.Data[key].(string); ok && strings.TrimSpace(token) != "" {
			return strings.TrimSpace(token), nil
		}
	}
	return "", errors.New("登录成功但响应中没有令牌")
}

func (s *Store) status(w http.ResponseWriter, r *http.Request) {
	config, ok := s.Config(r)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
		return
	}
	result := publicConfig(config)
	result["authenticated"] = true
	writeJSON(w, http.StatusOK, result)
}

func (s *Store) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(cookieName); err == nil {
		s.mu.Lock()
		if _, remote := s.remote[cookie.Value]; remote == IsLAN(r) {
			delete(s.remote, cookie.Value)
			delete(s.sessions, cookie.Value)
			delete(s.verified, cookie.Value)
		}
		s.mu.Unlock()
	}
	if !IsLAN(r) {
		_ = os.Remove(s.sessionFile)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func publicConfig(config Config) map[string]any {
	return map[string]any{"baseUrl": config.BaseURL, "tenantId": config.TenantID, "account": config.Account}
}

func randomID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

type savedSession struct {
	ID       string `json:"id"`
	BaseURL  string `json:"baseUrl"`
	TenantID string `json:"tenantId"`
	Token    string `json:"token"`
	Account  string `json:"account,omitempty"`
}

func newSavedSession(id string, config Config) savedSession {
	return savedSession{ID: id, BaseURL: config.BaseURL, TenantID: config.TenantID, Token: config.Token, Account: config.Account}
}

func (s savedSession) config() Config {
	return Config{BaseURL: s.BaseURL, TenantID: s.TenantID, Token: s.Token, Account: s.Account}
}

func persistentCookie(id string) *http.Cookie {
	const tenYears = 10 * 365 * 24 * time.Hour
	return &http.Cookie{Name: cookieName, Value: id, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(tenYears.Seconds()), Expires: time.Now().Add(tenYears)}
}

func saveSession(path string, session savedSession) error {
	raw, err := json.Marshal(session)
	if err != nil {
		return err
	}
	protected, err := protectSession(raw)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, protected, 0o600)
}

func loadSession(path string) (savedSession, error) {
	var session savedSession
	protected, err := os.ReadFile(path)
	if err != nil {
		return session, err
	}
	raw, err := unprotectSession(protected)
	if err != nil {
		return session, err
	}
	if err := json.Unmarshal(raw, &session); err != nil {
		return session, err
	}
	return session, nil
}

func decodeJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("请求格式错误")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type lanKey struct{}

func IsLAN(r *http.Request) bool { return r.Context().Value(lanKey{}) == true }
func LANRequest(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), lanKey{}, true))
}
func (s *Store) ClearLAN() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.remote {
		delete(s.sessions, k)
		delete(s.verified, k)
		delete(s.remote, k)
	}
}

type loginObserver struct{}

func ObserveLogin(r *http.Request, fn func(string)) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), loginObserver{}, fn))
}
