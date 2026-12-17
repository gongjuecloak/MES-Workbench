package ipqc

import (
	"errors"
	"testing"

	"smom-helper-workbench/internal/smomclient"
)

func TestClassifyMESByTransKey(t *testing.T) {
	// 有结构化机器码时，即使 msg 里带「不能在当前工序操作」也不能误判成工序不匹配。
	be := smomclient.NewBusinessError(500,
		"条码不能在当前工序操作 trans_key=PRODUCT_NOT_EXISTS", 200, "/create")
	if got := classifyMES(be); got != mesKindNoProduct {
		t.Fatalf("trans_key 应优先于文案，期望 mesKindNoProduct，实际 %d", got)
	}
}

func TestClassifyMESByMessageFallback(t *testing.T) {
	cases := []struct {
		msg  string
		want mesKind
	}{
		{"条码不能在当前工序操作。请确认工序是否选对", mesKindProcessMoved},
		{"多个升阶方向，请手动选择下一阶任务 [A/19/1, B/5/1]", mesKindUpgrade},
		{"检验方案不存在", mesKindNoPlan},
		{"检验方案未审批", mesKindNoPlan},
		{"未找到责任记录，请先扫描员工或团队", mesKindNoResponsibility},
		{"产品不存在", mesKindNoProduct},
		{"未知错误", mesKindOther},
	}
	for _, c := range cases {
		if got := classifyMES(errors.New(c.msg)); got != c.want {
			t.Errorf("classifyMES(%q) = %d, want %d", c.msg, got, c.want)
		}
	}
}

func TestClassifyMESWrapped(t *testing.T) {
	be := smomclient.NewBusinessError(1, "失败 trans_key=PRODUCT_NOT_EXISTS", 200, "/create")
	wrapped := errors.Join(errors.New("按同料号自动升阶后 MES 仍拒绝"), be)
	if got := classifyMES(wrapped); got != mesKindNoProduct {
		t.Fatalf("包装错误应保留结构化分类，实际 %d", got)
	}
}
