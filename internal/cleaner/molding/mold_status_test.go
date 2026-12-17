package molding

import (
	"os"
	"strings"
	"testing"
)

func TestMoldStatusEffective(t *testing.T) {
	cases := []struct {
		status int
		want   bool
	}{
		{0, false}, // 字典 mold_status：停用，唯一明确排除的值
		{1, true},  // 字典 mold_status：正常
		{7, true},  // 现场导入批次：331/344 条，2185 张历史过账单在用
		{2, true},  // 未知值也不硬挡，由 deleted/is_scrap 继续把关
	}
	for _, c := range cases {
		if got := moldStatusEffective(c.status); got != c.want {
			t.Fatalf("status=%d effective=%v, want %v", c.status, got, c.want)
		}
	}
}

func TestMoldMissReasonExplainsRealRow(t *testing.T) {
	cases := []struct {
		deleted, status, isScrap int
		contains                 string
	}{
		{1, 7, 0, "已删除"},
		{0, 7, 1, "已标记报废"},
		{0, 0, 0, "停用"},
		{0, 9, 0, "status=9"},
	}
	for _, c := range cases {
		got := moldMissReason(c.deleted, c.status, c.isScrap)
		if !strings.Contains(got, c.contains) {
			t.Fatalf("reason=%q, want contains %q", got, c.contains)
		}
	}
}

// 防止把 status=1 写回去：这条假设曾在现场把 96% 的模具判成「不存在」。
func TestMoldQueryDoesNotHardcodeStatusOne(t *testing.T) {
	src, err := os.ReadFile("preview.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Contains(s, "AND status=1") {
		t.Fatal("模具查询又把 status=1 写死了；现场有效模具大量为 status=7")
	}
	if !strings.Contains(s, "status<>0") || !strings.Contains(s, "diagnoseMoldMiss") {
		t.Fatal("缺少有效状态口径或未匹配诊断")
	}
}
