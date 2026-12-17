package logx

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadTailReturnsLastLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tail.log")
	var sb strings.Builder
	for i := 1; i <= 5000; i++ {
		fmt.Fprintf(&sb, "line-%05d 填充内容用于撑大单行长度\n", i)
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatalf("写入日志失败: %v", err)
	}

	got, err := readTail(path, 10, 1<<20)
	if err != nil {
		t.Fatalf("读取尾部失败: %v", err)
	}
	lines := splitNonEmpty(got)
	if len(lines) != 10 {
		t.Fatalf("期望 10 行，实际 %d 行", len(lines))
	}
	if !strings.HasPrefix(lines[len(lines)-1], "line-05000") {
		t.Fatalf("最后一行应为 line-05000，实际 %q", lines[len(lines)-1])
	}
	if !strings.HasPrefix(lines[0], "line-04991") {
		t.Fatalf("第一行应为 line-04991，实际 %q", lines[0])
	}
}

func TestReadTailRespectsByteLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "huge.log")
	var sb strings.Builder
	for i := 1; i <= 20000; i++ {
		fmt.Fprintf(&sb, "row-%06d-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n", i)
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatalf("写入日志失败: %v", err)
	}
	const limit = 8 << 10
	got, err := readTail(path, 400, limit)
	if err != nil {
		t.Fatalf("读取尾部失败: %v", err)
	}
	if len(got) > limit+64 {
		t.Fatalf("读取字节数 %d 明显超过上限 %d", len(got), limit)
	}
	if !strings.Contains(got, "row-020000") {
		t.Fatal("必须包含最后一行")
	}
}

func TestCleanupOldLogsUsesFileNameDate(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().AddDate(0, 0, -60)
	oldName := "workbench-" + old.Format("2006-01-02") + ".log"
	newName := "workbench-" + time.Now().Format("2006-01-02") + ".log"
	otherName := "notes.log"

	writeFile := func(name string) string {
		full := filepath.Join(dir, name)
		if err := os.WriteFile(full, []byte("x\n"), 0o600); err != nil {
			t.Fatalf("写入 %s 失败: %v", name, err)
		}
		return full
	}
	oldPath := writeFile(oldName)
	newPath := writeFile(newName)
	otherPath := writeFile(otherName)

	// 把旧日志的修改时间刷成「刚刚」，模拟被备份/杀毒软件碰过；
	// 把今天的日志修改时间改成很久以前。按文件名日期判定时，
	// 前者仍应删除，后者必须保留。
	now := time.Now()
	if err := os.Chtimes(oldPath, now, now); err != nil {
		t.Fatalf("修改时间失败: %v", err)
	}
	if err := os.Chtimes(newPath, old, old); err != nil {
		t.Fatalf("修改时间失败: %v", err)
	}

	cleanupOldLogs(dir, 30)

	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("按文件名判断应删除 %s（即使修改时间是新的）", oldName)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("今天的日志必须保留（即使修改时间是旧的）：%v", err)
	}
	if _, err := os.Stat(otherPath); err != nil {
		t.Fatalf("非 workbench 前缀的文件不应被清理：%v", err)
	}
}

func splitNonEmpty(s string) []string {
	out := make([]string, 0, 16)
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}
