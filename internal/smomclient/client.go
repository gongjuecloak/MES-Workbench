// Package smomclient 集中所有 SMOM 助手共用的 HTTP 细节：
// Bearer/tenant-id 请求头、{code,msg,data} 信封校验、502/503/504 重试、
// 令牌脱敏与随机 ID。各业务模块不再各自实现一遍。
package smomclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"smom-helper-workbench/internal/smomauth"
)

const (
	defaultGetTimeout = 30 * time.Second
	postTimeout       = 90 * time.Second
)

// MaxResponseBytes 是单个接口响应的上限。上阶 BOM 明细可能较大，留 8 MB。
var MaxResponseBytes = 8 << 20

// RetryDelays 是 GET 遇到 502/503/504 时的退避间隔，可在测试里调短。
var RetryDelays = []time.Duration{time.Second, 2 * time.Second}

type Envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// BusinessError 是 SMOM 业务拒绝的结构化错误。
// 以前各模块只能拿到一句中文 msg，再用 strings.Contains("不能在当前工序操作")
// 到处猜原因——同一句话被解释成升阶歧义、工位不对、缺扫码等多种情况，
// 反复误判。这里把信封里的 code、msg、trans_key 和 HTTP 状态原样留住，
// 让上层按语义判定而不是按文案猜。
type BusinessError struct {
	Code       int    // 信封 code
	Msg        string // 信封 msg 原文
	TransKey   string // msg 里的 trans_key=XXX，如 PRODUCT_NOT_EXISTS
	HTTPStatus int
	Path       string // 出错的接口路径，便于定位
}

func (e *BusinessError) Error() string {
	if e == nil {
		return ""
	}
	return e.Msg
}

// transKey 提取 trans_key=XXX / transKey:XXX 这类机器码。
// MES 有些失败只给中文文案，没有 trans_key，此时返回空串。
func transKey(msg string) string {
	upper := strings.ToUpper(msg)
	for _, key := range []string{"TRANS_KEY", "TRANSKEY"} {
		i := strings.Index(upper, key)
		if i < 0 {
			continue
		}
		pos := i + len(key) // 在原文（与 upper 等长）里的位置
		for pos < len(msg) && (msg[pos] == ' ' || msg[pos] == '\t') {
			pos++
		}
		if pos >= len(msg) || (msg[pos] != '=' && msg[pos] != ':') {
			continue
		}
		pos++ // 跳过 = 或 :
		for pos < len(msg) && (msg[pos] == ' ' || msg[pos] == '\t') {
			pos++
		}
		tail := msg[pos:]
		if end := strings.IndexAny(tail, " ,;，；)\n\r"); end > 0 {
			tail = tail[:end]
		}
		return strings.TrimSpace(tail)
	}
	return ""
}

// NewBusinessError 从信封与 HTTP 状态构造结构化错误，msg 为空时给占位说明。
func NewBusinessError(code int, msg string, status int, path string) *BusinessError {
	text := strings.TrimSpace(msg)
	if text == "" {
		if code != 0 {
			text = fmt.Sprintf("SMOM 返回错误码 %d", code)
		} else {
			text = fmt.Sprintf("SMOM 拒绝请求（HTTP %d）", status)
		}
	}
	return &BusinessError{Code: code, Msg: text, TransKey: transKey(text), HTTPStatus: status, Path: path}
}

// AsBusinessError 取出结构化错误；不是业务拒绝时返回 nil。
func AsBusinessError(err error) *BusinessError {
	var be *BusinessError
	if errors.As(err, &be) {
		return be
	}
	return nil
}

// HasTransKey 判断业务错误是否带指定机器码（大小写不敏感）。
func HasTransKey(err error, key string) bool {
	be := AsBusinessError(err)
	return be != nil && strings.EqualFold(be.TransKey, key)
}

func SafeError(err error, token string) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	if token != "" {
		message = strings.ReplaceAll(message, token, "[令牌已隐藏]")
	}
	return message
}

func RandomIDErr(byteCount int) (string, error) {
	b := make([]byte, byteCount)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func RandomID(byteCount int) string {
	id, err := RandomIDErr(byteCount)
	if err != nil {
		panic(err)
	}
	return id
}

func WriteJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func WriteError(w http.ResponseWriter, status int, err error) {
	WriteJSON(w, status, map[string]string{"error": err.Error()})
}

// DecodeJSON 限制请求体大小并拒绝未知字段，避免把拼写错误悄悄吞掉。
func DecodeJSON(r io.Reader, target any, maxBytes int64) error {
	decoder := json.NewDecoder(io.LimitReader(r, maxBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("请求格式错误")
	}
	return nil
}

func ParseEnvelope(data []byte) (Envelope, error) {
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return env, errors.New("接口返回不是有效 JSON")
	}
	return env, nil
}

// Request 发起一次 SMOM 调用，返回信封中的 data 原始字节。
func Request(ctx context.Context, client *http.Client, cfg smomauth.Config, method, path string, body any) (json.RawMessage, int, error) {
	if client == nil {
		client = http.DefaultClient
	}
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, cfg.BaseURL+path, payload)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("tenant-id", cfg.TenantID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	callCtx, cancel := context.WithTimeout(ctx, defaultGetTimeout)
	if method == http.MethodPost {
		cancel()
		callCtx, cancel = context.WithTimeout(ctx, postTimeout)
	}
	defer cancel()
	req = req.WithContext(callCtx)

	response, err := client.Do(req)
	if err != nil {
		return nil, 0, errors.New(SafeError(err, cfg.Token))
	}
	defer response.Body.Close()
	status := response.StatusCode
	if status < 200 || status >= 300 {
		return nil, status, fmt.Errorf("HTTP %d", status)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, int64(MaxResponseBytes)))
	if err != nil {
		return nil, status, errors.New(SafeError(err, cfg.Token))
	}
	env, err := ParseEnvelope(raw)
	if err != nil {
		return nil, status, err
	}
	if env.Code != 0 || status < 200 || status >= 300 {
		return nil, status, NewBusinessError(env.Code, env.Msg, status, path)
	}
	return env.Data, status, nil
}

// Get 对临时性网关错误做有限重试。
func Get(ctx context.Context, client *http.Client, cfg smomauth.Config, path string) (json.RawMessage, error) {
	for attempt := 0; ; attempt++ {
		data, status, err := Request(ctx, client, cfg, http.MethodGet, path, nil)
		if err == nil {
			return data, nil
		}
		if status != 502 && status != 503 && status != 504 || attempt >= len(RetryDelays) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(RetryDelays[attempt]):
		}
	}
}

// Post 不重试：创建、下达、woChange 这类写操作一旦超时结果未知，禁止自动重放。
func Post(ctx context.Context, client *http.Client, cfg smomauth.Config, path string, body any) (json.RawMessage, error) {
	data, _, err := Request(ctx, client, cfg, http.MethodPost, path, body)
	return data, err
}
