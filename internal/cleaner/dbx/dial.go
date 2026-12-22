package dbx

// 连接建立：直连 / SSH 隧道 / 连接缓存入口。

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/deployment"
	"smom-helper-workbench/internal/cleaner/model"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// DialAndConnect 取一条连接（必要时建立 SSH 隧道）。
//
// 现在它走连接缓存：同一套参数在 90 秒内复用同一条连接，省掉重复的 SSH 握手。
// 返回的 cleanup 是「归还」而不是「关闭」——调用方的写法不用改，连接留给下一个请求。
// ctx 属于连接本身，不随单次请求取消；单条语句的超时由 statement_timeout 兜住。
func DialAndConnect(ap model.APIParams) (*pgx.Conn, context.Context, context.CancelFunc, func(), error) {
	e, err := acquire(ap)
	if err != nil {
		return nil, nil, nil, nil, errors.New(ConnectionMessage(err))
	}
	return e.conn, e.ctx, nil, e.release, nil
}

// setupTunnel 建立 SSH 客户端并在本地监听随机端口，将连接转发到远程数据库。
func setupTunnel(ap model.APIParams) (int, func(), error) {
	sshPort := ap.SSHPort
	if sshPort == "" {
		sshPort = "22"
	}
	if appdata.RuntimeDir() != appdata.DirData && ap.SSHKeyFile != "" {
		return 0, nil, errors.New("共享连接不支持本地私钥")
	}
	verifyHost, err := sshHostVerifier()
	if err != nil {
		return 0, nil, err
	}
	cfg := &ssh.ClientConfig{
		User:            ap.SSHUser,
		HostKeyCallback: verifyHost,
		Timeout:         15 * time.Second,
	}
	if appdata.RuntimeDir() != appdata.DirData {
		cfg.HostKeyAlgorithms = []string{ssh.KeyAlgoED25519}
	}
	if ap.SSHPassword != "" {
		cfg.Auth = append(cfg.Auth, ssh.Password(ap.SSHPassword))
	}
	if ap.SSHKeyFile != "" {
		key, err := os.ReadFile(ap.SSHKeyFile)
		if err != nil {
			return 0, nil, fmt.Errorf("读取私钥失败: %w", err)
		}
		signer, err := ssh.ParsePrivateKey(key)
		if err != nil {
			return 0, nil, fmt.Errorf("解析私钥失败: %w", err)
		}
		cfg.Auth = append(cfg.Auth, ssh.PublicKeys(signer))
	}
	if len(cfg.Auth) == 0 {
		return 0, nil, errors.New("SSH 需要密码或私钥")
	}
	client, err := dialSSHHost(net.JoinHostPort(ap.SSHHost, sshPort), cfg)
	if err != nil {
		var keyError *knownhosts.KeyError
		if errors.As(err, &keyError) {
			if len(keyError.Want) == 0 {
				return 0, nil, errors.New("SSH 主机未受信任，请向管理员确认主机公钥并加入 known_hosts")
			}
			return 0, nil, errors.New("SSH 主机密钥与 known_hosts 不一致，请向管理员核实")
		}
		return 0, nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = client.Close()
		return 0, nil, err
	}
	localPort := listener.Addr().(*net.TCPAddr).Port
	remote := net.JoinHostPort(ap.Host, func() string {
		if ap.Port == "" {
			return "5432"
		}
		return ap.Port
	}())
	go func() {
		for {
			local, err := listener.Accept()
			if err != nil {
				return
			}
			go forward(local, client, remote)
		}
	}()
	cleanup := func() {
		_ = listener.Close()
		_ = client.Close()
	}
	return localPort, cleanup, nil
}

func dialSSHHost(address string, config *ssh.ClientConfig) (*ssh.Client, error) {
	cfg := *config
	var presented ssh.PublicKey
	cfg.HostKeyCallback = func(host string, remote net.Addr, key ssh.PublicKey) error {
		err := config.HostKeyCallback(host, remote, key)
		if err != nil {
			presented = key
		}
		return err
	}
	client, err := ssh.Dial("tcp", address, &cfg)
	var keyErr *knownhosts.KeyError
	if !errors.As(err, &keyErr) || presented == nil || len(keyErr.Want) == 0 {
		return client, err
	}
	// An SSH server can offer several key types. If it chose an unrecorded type,
	// negotiate again using the trusted types and enforce the same key check.
	algorithms := make(map[string]bool)
	for _, known := range keyErr.Want {
		keyType := known.Key.Type()
		if keyType == presented.Type() {
			return nil, err
		}
		algorithms[keyType] = true
		switch keyType {
		case ssh.KeyAlgoRSA:
			algorithms[ssh.KeyAlgoRSASHA256], algorithms[ssh.KeyAlgoRSASHA512] = true, true
		case ssh.CertAlgoRSAv01:
			algorithms[ssh.CertAlgoRSASHA256v01], algorithms[ssh.CertAlgoRSASHA512v01] = true, true
		}
	}
	cfg.HostKeyAlgorithms = nil
	for _, algorithm := range ssh.SupportedAlgorithms().HostKeys {
		if algorithms[algorithm] {
			cfg.HostKeyAlgorithms = append(cfg.HostKeyAlgorithms, algorithm)
		}
	}
	if len(cfg.HostKeyAlgorithms) == 0 {
		return nil, err
	}
	cfg.HostKeyCallback = config.HostKeyCallback
	return ssh.Dial("tcp", address, &cfg)
}

func sshHostVerifier() (ssh.HostKeyCallback, error) {
	if appdata.RuntimeDir() != appdata.DirData {
		marker, hosts, key, _, rest, err := ssh.ParseKnownHosts(deployment.HostRecord)
		if err != nil || marker != "" || len(hosts) != 1 || len(rest) > 0 || key.Type() != ssh.KeyAlgoED25519 {
			return nil, errors.New("共享版缺少可信 SSH 主机公钥")
		}
		verify := ssh.FixedHostKey(key)
		return func(addr string, remote net.Addr, k ssh.PublicKey) error {
			if knownhosts.Normalize(addr) != hosts[0] || verify(addr, remote, k) != nil {
				return errors.New("SSH 主机密钥与 known_hosts 不一致")
			}
			return nil
		}, nil
	}
	paths := []string{filepath.Join(filepath.Dir(appdata.VaultFile), "known_hosts")}
	if appdata.RuntimeDir() == appdata.DirData {
		paths = append(paths, filepath.Join(appdata.DirData, "known_hosts"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".ssh", "known_hosts"))
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			return knownhosts.New(path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("无法读取 SSH known_hosts: %w", err)
		}
	}
	return nil, errors.New("未找到 SSH known_hosts，请将管理员确认的主机公钥加入工作台数据目录或用户 .ssh 下的 known_hosts")
}

// forward 把一个本地连接通过 SSH 通道双向转发到 remote。
func forward(local net.Conn, client *ssh.Client, remote string) {
	defer local.Close()
	remoteConn, err := client.Dial("tcp", remote)
	if err != nil {
		return
	}
	defer remoteConn.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(remoteConn, local); done <- struct{}{} }()
	go func() { _, _ = io.Copy(local, remoteConn); done <- struct{}{} }()
	<-done
}

func connect(dsn string) (*pgx.Conn, context.Context, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	return conn, ctx, cancel, nil
}
