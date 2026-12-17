package dbx

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"smom-helper-workbench/internal/cleaner/appdata"
)

func TestSSHHostVerifierRejectsUnknownAndChangedKeys(t *testing.T) {
	previous := appdata.DirData
	appdata.DirData = t.TempDir()
	t.Cleanup(func() { appdata.DirData = previous })
	key := func() ssh.PublicKey {
		t.Helper()
		public, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		result, err := ssh.NewPublicKey(public)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	trusted, changed := key(), key()
	const hostname = "workbench-ssh-test.invalid:2222"
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, trusted) + "\n"
	if err := os.WriteFile(filepath.Join(appdata.DirData, "known_hosts"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	verify, err := sshHostVerifier()
	if err != nil {
		t.Fatal(err)
	}
	address := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 2222}
	if err := verify(hostname, address, trusted); err != nil {
		t.Fatalf("trusted host: %v", err)
	}
	if err := verify(hostname, address, changed); err == nil {
		t.Fatal("accepted changed key")
	}
	if err := verify("different-workbench-ssh-test.invalid:2222", address, trusted); err == nil {
		t.Fatal("accepted unknown host")
	}
}

func TestDialSSHHostNegotiatesTrustedKeyType(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	_, edPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecPrivate, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	trusted, err := ssh.NewSignerFromKey(edPrivate)
	if err != nil {
		t.Fatal(err)
	}
	unrecorded, err := ssh.NewSignerFromKey(ecPrivate)
	if err != nil {
		t.Fatal(err)
	}
	server := &ssh.ServerConfig{NoClientAuth: true}
	server.AddHostKey(trusted)
	server.AddHostKey(unrecorded)
	served := make(chan error, 2)
	go func() {
		for i := 0; i < cap(served); i++ {
			conn, err := listener.Accept()
			if err == nil {
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				session, _, _, err := ssh.NewServerConn(conn, server)
				if err == nil {
					_ = session.Close()
				}
				_ = conn.Close()
				served <- err
				continue
			}
			served <- err
			return
		}
	}()
	address := listener.Addr().String()
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize(address)}, trusted.PublicKey()) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	verify, err := knownhosts.New(path)
	if err != nil {
		t.Fatal(err)
	}
	client, err := dialSSHHost(address, &ssh.ClientConfig{User: "test", HostKeyCallback: verify, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	if err := <-served; err == nil {
		t.Fatal("first handshake should reject the unrecorded ECDSA key")
	}
	if err := <-served; err != nil {
		t.Fatalf("trusted ED25519 handshake failed: %v", err)
	}
}
