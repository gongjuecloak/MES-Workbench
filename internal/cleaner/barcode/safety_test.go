package barcode

// 新增安全闸的单元测试。
//
// 这几条逻辑都不连库，纯函数/纯文件操作，所以要测到「边界」而不是「跑通」：
// 号段短于 4 位、末位是小写、CSV 被改一个字节、manifest 缺失（老备份）等。

import (
	"smom-helper-workbench/internal/cleaner/model"
	"strings"
	"testing"
)

func TestConfirmToken(t *testing.T) {
	cases := []struct{ in, want string }{
		{"239DB575V1F", "5V1F"},
		{"239db575v1f", "5V1F"}, // 大小写不敏感
		{"ABC", "ABC"},          // 不足 4 位就全取
		{"", ""},
		{" 239DB575V1F ", "5V1F"}, // 前后空白要吃掉
		{"23-9D/B5 75V1F", "5V1F"},
	}
	for _, c := range cases {
		if got := ConfirmToken(c.in); got != c.want {
			t.Errorf("ConfirmToken(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestWoTailOf(t *testing.T) {
	cases := []struct{ in, want string }{
		{"5133-261020075", "0075"},
		{"WORK", "WORK"},
		{"", ""},
	}
	for _, c := range cases {
		if got := WoTailOf(c.in); got != c.want {
			t.Errorf("WoTailOf(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFuseTriggeredOverLimit(t *testing.T) {
	t.Setenv("MES_DELETE_LIMIT", "10")
	plan := []model.PlanItem{{Key: "D2", EstCount: 6}, {Key: "D3", EstCount: 5}, {Key: "U1", EstCount: 999}}
	f := EvalFuse(plan)
	if f.DelRows != 11 {
		t.Fatalf("DelRows = %d, want 11（只统计 D 开头，U 不计入）", f.DelRows)
	}
	if !f.Triggered || f.Limit != 10 {
		t.Fatalf("fuse = %+v, want triggered with limit 10", f)
	}
}

func TestFuseNotTriggeredAtBoundary(t *testing.T) {
	t.Setenv("MES_DELETE_LIMIT", "10")
	f := EvalFuse([]model.PlanItem{{Key: "D2", EstCount: 10}})
	if f.Triggered {
		t.Fatalf("刚好等于阈值不应触发熔断: %+v", f)
	}
}

func TestSnapshotDiffDetectsRowChange(t *testing.T) {
	prev := SnapshotOf([]model.SelectResult{
		{Key: "S2", Label: "sys_label_print_record", Count: 12},
		{Key: "S3", Label: "mes_serial_no_flow", Count: 3},
	})
	cur := []model.SelectResult{
		{Key: "S2", Label: "sys_label_print_record", Count: 13}, // 多了一行
		{Key: "S3", Label: "mes_serial_no_flow", Count: 3},
	}
	diffs := DiffSnapshot(prev, cur)
	if len(diffs) != 1 {
		t.Fatalf("diff = %v, want 恰好 1 条", diffs)
	}
	if !strings.Contains(diffs[0], "12") || !strings.Contains(diffs[0], "13") {
		t.Errorf("差异描述应包含前后行数: %s", diffs[0])
	}
}

func TestSnapshotDiffSameNumbers(t *testing.T) {
	prev := SnapshotOf([]model.SelectResult{{Key: "S2", Count: 12}})
	cur := []model.SelectResult{{Key: "S2", Count: 12}}
	if d := DiffSnapshot(prev, cur); len(d) != 0 {
		t.Fatalf("行数没变不应报差异: %v", d)
	}
}

// S8 行数恒为 3，必须比较内容，否则「删多少/留多少」变了也发现不了。
func TestSnapshotDiffDetectsSegmentScopeChange(t *testing.T) {
	cols := []string{"tbl", "will_delete_this_seg", "will_keep_other_seg"}
	s8 := func(del, keep string) model.SelectResult {
		return model.SelectResult{Key: "S8", Cols: cols, Rows: [][]string{
			{"sys_label_print_record", del, keep},
			{"mes_serial_no_flow", del, keep},
			{"mes_serial_no", del, keep},
		}, Count: 3}
	}
	prev := SnapshotOf([]model.SelectResult{s8("2", "10")})
	diffs := DiffSnapshot(prev, []model.SelectResult{s8("2", "11")})
	if len(diffs) != 1 {
		t.Fatalf("S8 内容变化应被发现: %v", diffs)
	}
	if !strings.Contains(diffs[0], "保留") {
		t.Errorf("差异描述应说明保留条数: %s", diffs[0])
	}
}

func TestSnapshotDiffHandlesMissingTable(t *testing.T) {
	prev := map[string]string{"S9": "6"}
	diffs := DiffSnapshot(prev, nil)
	if len(diffs) != 1 {
		t.Fatalf("预览有、现在查不到，应报差异: %v", diffs)
	}
}
