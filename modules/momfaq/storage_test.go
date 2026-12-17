package momfaq

import (
	"path/filepath"
	"testing"

	"momfaq/internal/content"
	"momfaq/internal/service"
	"momfaq/internal/store"
)

// newTestService 构造一个隔离的数据目录：SQLite + content + history 全部在 temp 下。
func newTestService(t *testing.T, dir string) (*service.Service, *store.Store, *content.Store) {
	t.Helper()
	repo, err := store.Open(filepath.Join(dir, "momfaq.db"))
	if err != nil {
		t.Fatal(err)
	}
	cs, err := content.New(filepath.Join(dir, "content"))
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(service.Deps{
		Store: repo, Content: cs, DataDir: dir,
		HistoryDir: filepath.Join(dir, "history"), HistoryKeep: 50,
	})
	t.Cleanup(func() { _ = repo.Close() })
	return svc, repo, cs
}
