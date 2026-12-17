package dbx

// 连接复用。
//
// 走 SSH 隧道时，每建一次连接都要做一遍「TCP 握手 → SSH 协商 → 认证 → 起本地转发 →
// PostgreSQL 认证」，一次靠近乎一两秒。而一次清理流程要点四下（抓号段、预览打印记录、
// 查询这几张表、执行），原来就是四次完整握手。
//
// 这里做一个很克制的连接缓存：同一套连接参数复用同一条连接，空闲超过 90 秒自动关掉。
// 不引入连接池库、不做并发共享 —— pgx.Conn 本身不是并发安全的，所以每条连接配一把
// 互斥锁，同一时刻只允许一个请求使用；对单用户本地工具来说，这反而顺带避免了
// 「两个执行请求同时跑」这种更危险的情况。
//
// 连接在复用时先 Ping 一次：隧道被 NAT 悄悄掐断、服务器重启，都能在几毫秒内发现并重连，
// 比让用户对着一个 5 秒超时等半天要好。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	poolIdleTTL     = 90 * time.Second // 空闲这么久就主动断开
	poolMaxUse      = 300              // 一条连接最多复用多少次，防止长跑后状态漂移
	poolPingAfter   = 5 * time.Second  // 空闲超过这个时长才值得 Ping 一次
	poolJanitorTick = 30 * time.Second
)

// StatementTimeoutMs 是服务端单条语句的超时。默认 120 秒：
// 这个工具的删除/更新都是小范围操作，真跑超过两分钟基本就是选错了范围，
// 与其让界面干转，不如让数据库自己取消并给出明确报错。
func StatementTimeoutMs() int {
	if v := os.Getenv("MES_STATEMENT_TIMEOUT_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 120000
}

type pooledConn struct {
	key    string
	mu     sync.Mutex // 独占使用：持有期间别的请求排队
	conn   *pgx.Conn
	ctx    context.Context
	cancel context.CancelFunc
	tunnel func()

	lastUse atomic.Int64 // UnixNano；清理线程会在锁外读，必须用原子操作
	uses    int
}

// touch 记录最近一次使用时间。
func (e *pooledConn) touch() { e.lastUse.Store(time.Now().UnixNano()) }

// idle 返回空闲时长，可在不持有 e.mu 的情况下安全调用。
func (e *pooledConn) idle() time.Duration {
	stamp := e.lastUse.Load()
	if stamp == 0 {
		return time.Since(time.Time{})
	}
	return time.Since(time.Unix(0, stamp))
}

func (e *pooledConn) usable() bool {
	if e.conn == nil || e.conn.IsClosed() {
		return false
	}
	if e.uses >= poolMaxUse {
		return false
	}
	return e.idle() < poolIdleTTL
}

// dial 在已持有 e.mu 的前提下建立连接（必要时先起 SSH 隧道）。
func (e *pooledConn) dial(ap model.APIParams) error {
	if ap.Host == "" {
		return fmt.Errorf("未提供数据库主机（Host）")
	}
	dbPort := ap.Port
	if dbPort == "" {
		dbPort = "5432"
	}
	host := ap.Host
	var tunnelClean func()

	if ap.SSHHost != "" {
		lp, clean, err := setupTunnel(ap)
		if err != nil {
			return fmt.Errorf("SSH 隧道建立失败：%s", FriendlyErr(err))
		}
		tunnelClean = clean
		host = "127.0.0.1"
		dbPort = strconv.Itoa(lp) // 关键：DSN 必须用转发端口，否则隧道白建
	}

	ssl := ap.SSLMode
	if ssl == "" {
		ssl = "disable"
	}
	dsn := fmt.Sprintf("postgres://%s@%s:%s/%s?sslmode=%s",
		url.UserPassword(ap.User, ap.Password), host, dbPort, ap.Database, ssl)

	// 这条 ctx 归属于连接本身，不随请求结束而取消；请求级的超时由 statement_timeout 兜。
	ctx, cancel := context.WithCancel(context.Background())
	setup, stopSetup := context.WithTimeout(ctx, 10*time.Second)
	defer stopSetup()
	conn, err := pgx.Connect(setup, dsn)
	if err != nil {
		cancel()
		if tunnelClean != nil {
			tunnelClean()
		}
		return err
	}

	// 语句级超时 + 便于 DBA 在 pg_stat_activity 里认出是谁。
	if _, err := conn.Exec(setup, fmt.Sprintf("SET statement_timeout = %d", StatementTimeoutMs())); err != nil {
		_ = conn.Close(ctx)
		cancel()
		if tunnelClean != nil {
			tunnelClean()
		}
		return err
	}
	_, _ = conn.Exec(setup, "SET application_name = 'mes-barcode-cleaner'")

	// 只在「新建」时记一条，复用不记：这样日志里能直接看出省掉了多少次握手。
	if ap.SSHHost != "" {
		logx.LogInfo("[连接池] 新建连接：DB %s:%s/%s（经 SSH %s:%s 转发到本地 %s）",
			ap.Host, util.StringOr(ap.Port, "5432"), ap.Database, ap.SSHHost, util.StringOr(ap.SSHPort, "22"), dbPort)
	} else {
		logx.LogInfo("[连接池] 新建连接：DB %s:%s/%s", ap.Host, util.StringOr(ap.Port, "5432"), ap.Database)
	}

	e.conn = conn
	e.ctx = ctx
	e.cancel = cancel
	e.tunnel = tunnelClean
	e.uses = 0
	e.touch()
	return nil
}

func (e *pooledConn) closeLocked() {
	if e.conn != nil {
		_ = e.conn.Close(e.ctx)
		e.conn = nil
	}
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
	if e.tunnel != nil {
		e.tunnel()
		e.tunnel = nil
	}
}

// poolMaxConns 是同一套参数最多并存的连接数。
// 只读预览有十来条独立 SELECT，走 SSH 隧道时串行跑要等好几轮往返；
// 放开到 3 条就能并行，又不至于把对方数据库连接数占满。
const poolMaxConns = 3

// connPool 是同一套连接参数下的几条连接。
type connPool struct {
	mu    sync.Mutex
	conns []*pooledConn
}

var (
	poolMu sync.Mutex
	pool   = map[string]*connPool{}
)

// poolKey 把连接参数折叠成一个指纹。密码参与计算但不会以明文留在内存键里。
func poolKey(ap model.APIParams) string {
	h := sha256.New()
	for _, s := range []string{
		ap.Host, ap.Port, ap.Database, ap.User, ap.Password, ap.SSLMode,
		ap.SSHHost, ap.SSHPort, ap.SSHUser, ap.SSHPassword, ap.SSHKeyFile,
	} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// PreviewConcurrency 返回只读预览的并发度：默认 3，可用 MES_PREVIEW_CONCURRENCY 调小到 1（串行）。
// 上限受 poolMaxConns 限制，避免并发数大于连接数、白白排队。
func PreviewConcurrency() int {
	n := poolMaxConns
	if v := os.Getenv("MES_PREVIEW_CONCURRENCY"); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x > 0 {
			n = x
		}
	}
	if n > poolMaxConns {
		n = poolMaxConns
	}
	if n < 1 {
		n = 1
	}
	return n
}

// acquire 取一条可用连接并独占它。调用方必须通过 release 归还。
//
// 优先复用空闲连接；都在忙就再开一条（最多 poolMaxConns 条）；
// 到上限后排队等第一条 —— 本地单用户工具不会真排队，但语义上是安全的。
func acquire(ap model.APIParams) (*pooledConn, error) {
	key := poolKey(ap)

	poolMu.Lock()
	cp := pool[key]
	if cp == nil {
		cp = &connPool{}
		pool[key] = cp
	}
	poolMu.Unlock()

	cp.mu.Lock()
	var e *pooledConn
	for _, c := range cp.conns {
		if c.mu.TryLock() {
			e = c
			break
		}
	}
	if e == nil && len(cp.conns) < poolMaxConns {
		e = &pooledConn{key: key}
		cp.conns = append(cp.conns, e)
		e.mu.Lock()
	}
	if e == nil {
		e = cp.conns[0]
		cp.mu.Unlock()
		e.mu.Lock() // 全忙：排队
	} else {
		cp.mu.Unlock()
	}

	if e.usable() {
		if idle := e.idle(); idle > poolPingAfter {
			pctx, pcancel := context.WithTimeout(e.ctx, 3*time.Second)
			err := e.conn.Ping(pctx)
			pcancel()
			if err == nil {
				e.uses++
				e.touch()
				return e, nil
			}
			// Ping 失败八成是隧道断了，直接重连
			e.closeLocked()
		} else {
			e.uses++
			e.touch()
			return e, nil
		}
	} else {
		e.closeLocked()
	}

	if err := e.dial(ap); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	e.uses = 1
	e.touch()
	return e, nil
}

// release 归还连接（不关闭）。
func (e *pooledConn) release() {
	e.touch()
	e.mu.Unlock()
}

// drop 把这条连接标记作废，下次请求会重连。
func (e *pooledConn) drop() {
	e.closeLocked()
}

// StartPoolJanitor 启动后台清理：空闲过久的连接主动断开，避免隧道在服务器侧堆积。
func StartPoolJanitor() {
	go func() {
		t := time.NewTicker(poolJanitorTick)
		defer t.Stop()
		for range t.C {
			poolMu.Lock()
			victims := make([]*pooledConn, 0, len(pool))
			for k, cp := range pool {
				cp.mu.Lock()
				keep := cp.conns[:0]
				for _, e := range cp.conns {
					if e.idle() > poolIdleTTL && e.mu.TryLock() {
						victims = append(victims, e)
						continue
					}
					keep = append(keep, e)
				}
				cp.conns = keep
				empty := len(cp.conns) == 0
				cp.mu.Unlock()
				if empty {
					delete(pool, k)
				}
			}
			poolMu.Unlock()
			for _, e := range victims {
				e.closeLocked()
				e.mu.Unlock()
			}
		}
	}()
}

// CloseAllConns 在退出前收拾干净（命令行模式下用不到，网页模式 Ctrl+C 时有用）。
func CloseAllConns() {
	poolMu.Lock()
	var list []*pooledConn
	for k, cp := range pool {
		cp.mu.Lock()
		list = append(list, cp.conns...)
		cp.conns = nil
		cp.mu.Unlock()
		delete(pool, k)
	}
	poolMu.Unlock()
	for _, e := range list {
		if e.mu.TryLock() {
			e.closeLocked()
			e.mu.Unlock()
		}
	}
}
