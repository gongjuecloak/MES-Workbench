package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestReleaseVerification(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	modulus := base64.StdEncoding.EncodeToString(key.N.Bytes())
	content := []byte("test executable SMOM:1.11.3")
	digest := sha256.Sum256(content)
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "release.exe")
	data := append(content, signature...)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := verifyRelease(path, "1.11.3", modulus)
	if err != nil {
		t.Fatal(err)
	}
	if reuse, err := existingRelease(path, "1.11.3", hash, modulus); !reuse || err != nil {
		t.Fatal("identical signed release rejected", err)
	}
	if reuse, err := existingRelease(path, "1.11.3", "different", modulus); reuse || err != errTargetConflict {
		t.Fatal("conflicting release accepted")
	}
	if _, err := verifyRelease(path, "1.11.4", modulus); err == nil {
		t.Fatal("wrong version accepted")
	}
	data[0] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyRelease(path, "1.11.3", modulus); err == nil {
		t.Fatal("modified file accepted")
	}
}

func TestInstallWhileBusy(t *testing.T) {
	u := &updateManager{state: "ready", version: "1.11.3"}
	u.gate.RLock()
	defer u.gate.RUnlock()
	w := httptest.NewRecorder()
	u.install(w, httptest.NewRequest(http.MethodPost, "/api/update/install?version=1.11.3", nil))
	if w.Code != http.StatusConflict || u.restarting {
		t.Fatal("install attempted during active request")
	}
}

func TestFindUpdate(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"SMOM助手工作台-v1.9.99.exe", "SMOM助手工作台-v1.10.2.exe", "SMOM助手工作台-v1.10.11.exe", "SMOM助手工作台-v2.0.0.exe.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "SMOM助手工作台-v3.0.0.exe"), 0700); err != nil {
		t.Fatal(err)
	}
	if name, version := findUpdate(dir, "1.10.1"); version != "1.10.11" || name != "SMOM助手工作台-v1.10.11.exe" {
		t.Fatalf("unexpected release %q (%q)", name, version)
	}
	if name, _ := findUpdate(dir, "1.10.11"); name != "" {
		t.Fatalf("same version selected: %q", name)
	}
	if name, _ := findUpdate(filepath.Join(dir, "missing"), "1.0.0"); name != "" {
		t.Fatalf("missing folder returned %q", name)
	}
}

func TestFindUpdateVersionFolder(t *testing.T) {
	dir := t.TempDir()
	add := func(folder, file string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, folder), 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, folder, file)
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	name := "SMOM助手工作台-v1.11.0.exe"
	add("", name)
	release := add("1.11.0", name)
	add("v1.12.0", "SMOM助手工作台-v1.12.0.exe")
	add("1.13.0", "SMOM助手工作台-v1.12.0.exe")
	if path, _ := updateFile(dir, "1.11.0"); path != release {
		t.Fatalf("expected version folder, got %q", path)
	}
	if _, version := findUpdate(dir, "1.10.86"); version != "1.12.0" {
		t.Fatalf("expected latest complete release, got %q", version)
	}
}
