package appdata

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSharedProfiles(t *testing.T) {
	if root := os.Getenv("WB_TEST_SHARED_DIR"); root != "" {
		profile := os.Getenv("WB_TEST_PROFILE")
		if err := InitShared(root, profile); err != nil {
			t.Fatal(err)
		}
		if DirData != root || VaultFile != LocalVaultPath() || filepath.Dir(VaultFile) == filepath.Join(root, "config") {
			t.Fatal("shared configuration moved")
		}
		for _, name := range []string{"config.json", "molding.json", "legacy-transfer.json", "connection.vault", "faq-admins.json"} {
			b, e := os.ReadFile(ExistingConfigPath(name))
			if e != nil || string(b) != "shared fixture" {
				t.Fatal(name, e)
			}
		}
		for _, p := range []string{SessionFile, AuditFile, filepath.Join(DirBackups, "backup"), filepath.Join(RuntimeDir(), "queue", "pending", "task")} {
			if err := WriteConfig(p, []byte(profile)); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	root := t.TempDir()
	for _, name := range []string{"config.json", "molding.json", "legacy-transfer.json", "connection.vault", "faq-admins.json"} {
		if err := WriteConfig(filepath.Join(root, "config", name), []byte("shared fixture")); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 2)
	for _, profile := range []string{"userA", "userB"} {
		go func() {
			cmd := exec.Command(os.Args[0], "-test.run=^TestSharedProfiles$")
			cmd.Env = append(os.Environ(), "WB_TEST_SHARED_DIR="+root, "WB_TEST_PROFILE="+profile)
			if b, e := cmd.CombinedOutput(); e != nil {
				done <- fmt.Errorf("%w: %s", e, b)
				return
			}
			done <- nil
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	for _, profile := range []string{"userA", "userB"} {
		for _, file := range []string{"config/smom-session.dat", "logs/audit.jsonl", "backups/backup", "queue/pending/task"} {
			b, e := os.ReadFile(filepath.Join(root, "users", profile, file))
			if e != nil || string(b) != profile {
				t.Fatal(file, e)
			}
		}
	}
}
