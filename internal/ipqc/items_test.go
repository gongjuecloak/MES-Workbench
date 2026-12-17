package ipqc

import "testing"

func TestPublicItemsIncludesOptionalItems(t *testing.T) {
	// 现场无法在 SMOM 后台勾选「必填」，方案里大量项目 is_required=0，
	// 这些非必填项同样要展示给操作员，只标注「选填」。
	groups := [][]standard{
		{{ItemID: 2, ItemCode: "ITEM0001", ItemName: "重量", DataType: "number", StdValue: "516", IsRequired: 0}},
		{{ItemID: 102, ItemCode: "ITEM0101", ItemName: "豎管外徑", DataType: "boolean", IsRequired: 0}},
		{{ItemID: 111, ItemCode: "ITEM0110", ItemName: "碟剎座間距", DataType: "boolean", IsRequired: 1}},
	}
	items := publicItems(groups)
	if len(items) != 3 {
		t.Fatalf("非必填项也要展示，应为 3 项，实际 %d 项", len(items))
	}
	if !items[0].Optional || !items[1].Optional {
		t.Fatalf("is_required=0 的项目应标记为选填：%+v", items)
	}
	if items[2].Optional {
		t.Fatalf("is_required=1 的项目不应标记为选填：%+v", items[2])
	}
}

func TestPublicItemsSkipsEmptyGroups(t *testing.T) {
	items := publicItems([][]standard{nil, {}, {{ItemID: 2, ItemCode: "ITEM0001", IsRequired: 0}}})
	if len(items) != 1 {
		t.Fatalf("空分组应被跳过，实际 %d 项", len(items))
	}
}

func TestPublicItemsKeepsPlanOrder(t *testing.T) {
	groups := [][]standard{
		{{ItemID: 3, ItemCode: "C"}},
		{{ItemID: 1, ItemCode: "A"}},
		{{ItemID: 2, ItemCode: "B"}},
	}
	items := publicItems(groups)
	if len(items) != 3 {
		t.Fatalf("应为 3 项，实际 %d 项", len(items))
	}
	if items[0].ItemCode != "C" || items[1].ItemCode != "A" || items[2].ItemCode != "B" {
		t.Fatalf("应保持方案排序，实际 %+v", items)
	}
}
