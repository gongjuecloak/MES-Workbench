package creds

import (
	"bytes"
	"os"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/deployment"
	"testing"
)

func TestSharedConfiguration(t *testing.T) {
	old, material, state := appdata.DirData, deployment.Material, credState
	defer func() {
		appdata.DirData = old
		deployment.Material = material
		credState = state
		sharedState.digest = [32]byte{}
		sharedState.problem = ""
		sharedState.admin = nil
	}()
	appdata.DirData = t.TempDir()
	deployment.Material = bytes.Repeat([]byte{1}, 32)
	key := keyFilePrefix + "\n" + b64(bytes.Repeat([]byte{2}, 32))
	cfg := connConfig{Host: "example.invalid", User: "fixture", Password: "private-fixture", Database: "test"}
	if e := writeShared(cfg, key); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(sharedPath())
	if e != nil || bytes.Contains(raw, []byte(cfg.Password)) {
		t.Fatal("invalid vault")
	}
	sharedState.digest = [32]byte{}
	credState = credStore{}
	if reloadShared() != nil || credState.admin || credState.cfg != cfg {
		t.Fatal("second client")
	}
	if unlockShared(keyFilePrefix+"\n"+b64(make([]byte, 32))) == nil || unlockShared(key) != nil {
		t.Fatal("management key")
	}
	cfg.Password = "replacement"
	if writeShared(cfg, "") != nil || credState.admin {
		t.Fatal("save and lock")
	}
	updated, _ := os.ReadFile(sharedPath())
	if appdata.WriteConfig(sharedPath(), raw) != nil || reloadShared() != nil || credState.cfg == cfg {
		t.Fatal("refresh")
	}
	if appdata.WriteConfig(sharedPath(), updated) != nil || reloadShared() != nil || credState.cfg != cfg {
		t.Fatal("refresh changed")
	}
	updated[len(updated)/2] ^= 1
	if appdata.WriteConfig(sharedPath(), updated) != nil || reloadShared() == nil || credState.configured {
		t.Fatal("corruption")
	}
}
