package store

import (
	"strings"
	"testing"
)

func TestUNCPath(t *testing.T) {
	for _, path := range []string{"//192.168.30.13/共用區/MES 助手/_data/faq/momfaq.db", "//?/UNC/192.168.30.13/共用區/MES 助手/_data/faq/momfaq.db"} {
		dsn := databaseDSN(path)
		if !strings.HasPrefix(strings.ReplaceAll(dsn, "\\", "/"), "//192.168.30.13/共用區/MES 助手/_data/faq/momfaq.db?") || !strings.Contains(dsn, "journal_mode(DELETE)") {
			t.Fatal(dsn)
		}
	}
	if !strings.Contains(databaseDSN("C:/中文/#1/momfaq.db"), "journal_mode(WAL)") {
		t.Fatal("local journal changed")
	}
}
