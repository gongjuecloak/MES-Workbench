package momfaq

// 架构守门测试：数据库访问必须集中在 internal/store。
// 业务代码（handler / service / docs / auth 等）不允许出现 SQL 语句或直接使用 database/sql。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoSQLOutsideStorePackage(t *testing.T) {
	root := "."
	sqlHints := []string{
		"SELECT ", "INSERT INTO ", "UPDATE ", "DELETE FROM ", "CREATE TABLE", "ALTER TABLE",
		"pragma_table_info", "sql.Open", "database/sql",
	}
	allowedDirs := []string{
		filepath.Clean("internal/store"),
	}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "dist" || name == "web" || name == "data" || name == "docs" || name == ".playwright-cli" {
				return filepath.SkipDir
			}
			for _, a := range allowedDirs {
				if filepath.Clean(p) == a || strings.HasPrefix(filepath.Clean(p), a+string(filepath.Separator)) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		src := string(raw)
		for _, hint := range sqlHints {
			if strings.Contains(src, hint) {
				t.Errorf("%s 出现了 SQL / 数据库访问痕迹 %q：请移到 internal/store 的语义化方法里", p, hint)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
