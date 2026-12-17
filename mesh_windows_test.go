package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMeshLocalControl(t *testing.T) {
	m := &meshManager{}
	r := httptest.NewRequest("POST", "http://127.0.0.1:20202/api/easytier", strings.NewReader(`{"action":"status"}`))
	w := httptest.NewRecorder()
	m.control(w, r)
	if w.Code != 403 {
		t.Fatal("remote control enabled")
	}
	if path := os.Getenv("WB_TEST_MESH_CONFIG"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil || !meshConfig(string(b)) {
			t.Fatal("TOML incompatible")
		}
		if meshConfig(string(b) + "\n[extra]\nfoo=1") {
			t.Fatal("unsupported keys")
		}
	}
}

func TestMeshReplacement(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	send := func(m *meshManager, action, data string) int {
		raw, _ := json.Marshal(map[string]string{"action": action, "config": data})
		r := httptest.NewRequest("POST", "http://127.0.0.1:20202/api/easytier", strings.NewReader(string(raw)))
		r.RemoteAddr = "127.0.0.1:40000"
		w := httptest.NewRecorder()
		m.control(w, r)
		if strings.Contains(w.Body.String(), "fixture-secret") {
			t.Fatal("secret exposed")
		}
		return w.Code
	}
	cfg := "dhcp=true\n[network_identity]\nnetwork_name='demo'\nnetwork_secret='fixture-secret'\n[[peer]]\nuri='tcp://example.invalid:1234'\n[flags]\nenable_encryption=true"
	next := strings.Replace(cfg, "demo", "second", 1)
	if send(&meshManager{}, "import", cfg) != 200 || send(&meshManager{}, "import", next) != 200 || send(&meshManager{}, "import", "invalid") != 400 {
		t.Fatal("configuration update")
	}
	data, e := os.ReadFile(filepath.Join(dir, "SMOM-Workbench", "EasyTier", "network.toml"))
	if e != nil || string(data) != next {
		t.Fatal("replacement did not persist")
	}
}

func TestMeshComponentsDataDirectory(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "EasyTier")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"easytier-core.exe", "easytier-cli.exe"} {
		if err := os.WriteFile(filepath.Join(sub, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if core, cli := meshComponents(root); filepath.Dir(core) != sub || filepath.Dir(cli) != sub {
		t.Fatal("subfolder")
	}
	if err := os.WriteFile(filepath.Join(root, "easytier-core.exe"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if core, cli := meshComponents(root); filepath.Dir(core) != root || cli != "" {
		t.Fatal("mixed component directories")
	}
	if err := os.WriteFile(filepath.Join(root, "easytier-cli.exe"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if core, cli := meshComponents(root); filepath.Dir(core) != root || filepath.Dir(cli) != root {
		t.Fatal("data directory")
	}
}
