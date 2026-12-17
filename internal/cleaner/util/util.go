package util

// 跨文件复用的小工具。
//
// 这些函数原先散落在各自的业务文件里（ContainsStr 在 diff.go、itoa 在 seq.go、
// EnvOr 在 cli.go、orDefault 在 log.go），改个名字要全项目 grep，容易漏。
// 统一收到这里，业务文件只管业务。

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// WriteJSON 是统一 JSON 响应写法：固定 Content-Type，再编码。
// 各个 handler 包（httpapi / molding / backup / logx）都要用，所以放在这里。
func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// EnvOr 读环境变量，没设置时返回默认值。
func EnvOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// StringOr 字符串兜底。与 EnvOr 的区别：这个不读环境，只是「空就用默认」。
// 原来叫 orDefault，改名是为了让两个兜底函数一眼能分辨。
func StringOr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// FormatInt 把 int64 转成十进制字符串。
// 原名 itoa，容易和 strconv.Itoa（收 int）混淆，这里明确是 int64。
func FormatInt(n int64) string { return strconv.FormatInt(n, 10) }

// ContainsStr 判断字符串切片里是否包含某个值。
func ContainsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// QuoteIdent 给 SQL 标识符加双引号，并转义内部的引号。
// 备份/回滚与条码清理都要拼表名列名，所以放在这里共用。
func QuoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// OperatorName 取操作员名字（写进备份清单，便于追责）。
// 优先读环境变量，取不到时退化为固定文案。
func OperatorName() string {
	for _, k := range []string{"MES_OPERATOR", "USERNAME", "USER"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return "本机操作员"
}
