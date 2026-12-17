package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestExpandQuerySynonyms(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "syn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	terms := s.expandQuery("条形码异常")
	if len(terms) < 2 {
		t.Fatalf("期望原词+同义词变体，得到 %v", terms)
	}
	if terms[0] != "条形码异常" {
		t.Fatalf("原词必须排第一，得到 %v", terms[0])
	}
	joined := ""
	for _, x := range terms {
		joined += x + "|"
	}
	if !strings.Contains(joined, "条码异常") || !strings.Contains(joined, "barcode异常") {
		t.Fatalf("同义词扩展不完整: %v", terms)
	}

	// 无同义词时只返回原词
	only := s.expandQuery("完全陌生的词")
	if len(only) != 1 || only[0] != "完全陌生的词" {
		t.Fatalf("无同义词时应只有原词，得到 %v", only)
	}
}
