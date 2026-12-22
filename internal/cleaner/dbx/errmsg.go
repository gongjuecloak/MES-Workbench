package dbx

// 把底层驱动的英文报错翻译成「说人话 + 该怎么办」。
//
// 这个工具的使用者不一定会读 PostgreSQL / SSH 的原始报错。原始信息仍然保留
// （附在最后，方便拿去搜索或贴给别人），但前面先给出结论和处置建议。

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// FriendlyErr 返回面向使用者的中文说明；无法识别时原样返回，不硬编造原因。
func FriendlyErr(err error) string {
	if err == nil {
		return ""
	}
	raw := err.Error()
	low := strings.ToLower(raw)

	// ---- PostgreSQL 错误码优先（最准）----
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if msg, ok := pgCodeHint(pgErr); ok {
			return msg
		}
	}

	// ---- SSH 相关 ----
	switch {
	case strings.Contains(raw, "unable to authenticate"),
		strings.Contains(raw, "no supported methods remain"):
		return "SSH 认证失败：服务器拒绝了这个账号的密码或密钥。\n" +
			"可能原因：① 密码里带了尾部空格或换行（复制粘贴常见）；② 账号不允许密码登录，只收密钥；③ 密码已被改。\n" +
			"处理：先用同样的账号在终端 ssh 一次确认能登录，再回来点「解锁管理」重新保存连接信息。\n" +
			"原始报错：" + raw
	case strings.Contains(low, "ssh: handshake failed"):
		return "SSH 握手失败：能连到端口，但协商不成功。\n" +
			"可能原因：SSH 端口填错（不是 22）、服务器只允许特定加密算法、或中间有防火墙拦截。\n" +
			"原始报错：" + raw
	case strings.Contains(low, "ssh 需要密码或私钥"):
		return "SSH 没填密码也没填私钥路径，无法登录。请至少填一项。"
	case strings.Contains(low, "读取私钥失败"), strings.Contains(low, "解析私钥失败"):
		return "SSH 私钥读取失败：路径不对，或私钥有口令保护（本工具不支持带口令的私钥）。\n" +
			"处理：改填 SSH 密码，或换一份无口令的私钥。\n" +
			"原始报错：" + raw
	}

	// ---- 网络相关 ----
	switch {
	case strings.Contains(low, "connection refused"),
		strings.Contains(low, "actively refused"),
		strings.Contains(low, "connectex"):
		return "连接被拒绝：目标端口上没有服务在监听。\n" +
			"常见情况：数据库不在 127.0.0.1（远程库必须走 SSH 隧道，主机保持 127.0.0.1）、端口填错、或数据库服务没启动。\n" +
			"原始报错：" + raw
	case strings.Contains(low, "no such host"),
		strings.Contains(low, "server misbehaving"),
		strings.Contains(low, "lookup "):
		return "主机名解析失败：这个地址在本机解析不出来。\n" +
			"处理：确认主机名/IP 没打错；内网地址需要先连上公司网络或 VPN。\n" +
			"原始报错：" + raw
	case strings.Contains(low, "i/o timeout"),
		strings.Contains(low, "context deadline exceeded"),
		strings.Contains(low, "timeout"):
		return "连接超时：目标没有在预期时间内响应。\n" +
			"常见情况：防火墙丢包、SSH 隧道地址不可达、或数据库负载过高。\n" +
			"原始报错：" + raw
	case strings.Contains(low, "connection reset"),
		strings.Contains(low, "broken pipe"),
		strings.Contains(low, "unexpected eof"):
		return "连接被对端中断：链路不稳定，或服务端主动断开了空闲连接。\n" +
			"处理：重试一次；反复出现请检查网络或数据库的连接数限制。\n" +
			"原始报错：" + raw
	}

	return raw
}

// pgCodeHint 按 PostgreSQL 错误码给出针对性建议。
func pgCodeHint(e *pgconn.PgError) (string, bool) {
	switch e.Code {
	case "28P01": // invalid_password
		return "数据库密码错误：账号 " + e.Severity + " 认证未通过。\n" +
			"处理：核对用户名/密码；如果刚改过密码，需要「解锁管理」后重新保存连接信息。", true
	case "28000":
		return "数据库拒绝了这个账号（认证方式不匹配）。\n" +
			"处理：确认账号允许从当前来源登录，必要时让 DBA 检查 pg_hba.conf。", true
	case "3D000": // invalid_catalog_name
		return "数据库不存在：连接串里的库名 " + quoteNameForMsg(e.Message) + " 找不到。\n" +
			"处理：核对数据库名；本工具默认用 smom。", true
	case "42P01": // undefined_table
		return "表不存在：这条语句引用的表在当前库里没有。\n" +
			"处理：确认连的是 MES 正式库（schema smom），而不是测试库。\n" + e.Message, true
	case "42501": // insufficient_privilege
		return "权限不足：当前数据库账号没有执行这个操作的权限。\n" +
			"处理：删除需要 DELETE 权限、更新需要 UPDATE 权限，请让 DBA 授权。\n" + e.Message, true
	case "57014": // query_canceled
		return "查询被取消（多半是执行超时）。\n" +
			"处理：数据量太大时，先缩小范围（选定号段）再重试。", true
	case "53300": // too_many_connections
		return "数据库连接数已满：服务端拒绝了新连接。\n" +
			"处理：稍后重试，或让 DBA 检查连接池。", true
	}
	return "", false
}

func quoteNameForMsg(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "（空）"
	}
	if len(s) > 60 {
		s = s[:60] + "…"
	}
	return "「" + s + "」"
}

// wrapErr 给错误加上「做什么失败」的前缀，并翻译底层原因。
func wrapErr(prefix string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s：%s", prefix, FriendlyErr(err))
}

// ConnectionMessage returns fixed, non-sensitive diagnostics for connection failures.
func ConnectionMessage(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "known_hosts"), strings.Contains(msg, "主机密钥"), strings.Contains(msg, "主机未受信任"):
		return "SSH 主机公钥未通过校验，请管理员核对信任记录"
	case strings.Contains(msg, "unable to authenticate"), strings.Contains(msg, "ssh 认证失败"), strings.Contains(msg, "私钥"), strings.Contains(msg, "ssh 需要密码"):
		return "SSH 认证失败，请管理员核对认证配置"
	case strings.Contains(msg, "28p01"), strings.Contains(msg, "password authentication failed"), strings.Contains(msg, "28000"):
		return "数据库认证失败，请管理员核对连接配置"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"), strings.Contains(msg, "超时"):
		return "网络连接超时，请检查内网或 VPN"
	case strings.Contains(msg, "ssh"):
		return "SSH 隧道建立失败，请检查网络和 SSH 服务"
	default:
		return "数据库连接失败，请检查网络和数据库服务"
	}
}
