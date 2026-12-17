package ipqc

import (
	"context"
	"testing"

	"smom-helper-workbench/internal/smomauth"
)

func TestMarkAutoItemsHidesAutomatable(t *testing.T) {
	items := publicItems([][]standard{
		{{ItemID: 1, ItemCode: "ITEM0001", ItemName: "重量", DataType: "number", IsRequired: 0}},
		{{ItemID: 2, ItemCode: "ITEM0101", ItemName: "豎管外徑", DataType: "boolean", IsRequired: 1}},
		{{ItemID: 3, ItemCode: "ITEM0102", ItemName: "总长", DataType: "number", FormulaID: 9}},
		{{ItemID: 4, ItemCode: "ITEM0103", ItemName: "外观", DataType: "text", IsRequired: 0}},
		{{ItemID: 5, ItemCode: "ITEM0104", ItemName: "最终物料", DataType: "enums"}},
	})
	items[0].Suggested = "1020.9"
	items[0].SuggestedNote = "历史 909 条均值 · 同工序"
	markAutoItems(items)

	wantAuto := []bool{true, true, true, false, false}
	for i, want := range wantAuto {
		if items[i].Auto != want {
			t.Fatalf("第 %d 项 ItemID=%d Auto=%v，期望 %v", i, items[i].ItemID, items[i].Auto, want)
		}
	}
	if items[0].AutoNote == "" || items[1].AutoNote != "默认 OK" || items[2].AutoNote == "" {
		t.Fatalf("自动项应带说明：%+v", items)
	}
	if got := countManual(items); got != 2 {
		t.Fatalf("需要人工填写的应为 2 项，实际 %d 项", got)
	}
	suggestions := suggestionsOf(items)
	if len(suggestions) != 1 || suggestions[1] != "1020.9" {
		t.Fatalf("只应收集重量项的建议值，实际 %+v", suggestions)
	}
}

func TestResolveActualsFillsAutoValues(t *testing.T) {
	// 页面不再展示布尔项与重量项，前端不会回传它们；
	// 提交时必须用默认 OK 和历史均值补齐，否则过站记录会缺数据。
	s := &server{}
	d := draft{
		Items: [][]standard{
			{{ItemID: 1, ItemCode: "ITEM0001", DataType: "number", IsRequired: 0}},
			{{ItemID: 2, ItemCode: "ITEM0101", DataType: "boolean", IsRequired: 0}},
			{{ItemID: 3, ItemCode: "ITEM0103", DataType: "text", IsRequired: 0}},
		},
		Suggestions: map[int64]string{1: "1020.9"},
	}
	actuals, err := s.resolveActuals(context.Background(), smomauth.Config{}, d, map[int64]valueInput{})
	if err != nil {
		t.Fatalf("自动项应能补齐，实际报错：%v", err)
	}
	if len(actuals) != 2 {
		t.Fatalf("应有 2 项自动值，实际 %+v", actuals)
	}
	if actuals[1] != 1020.9 {
		t.Fatalf("重量项应使用历史均值 1020.9，实际 %v", actuals[1])
	}
	if actuals[2] != 1 {
		t.Fatalf("布尔项应默认 1(OK)，实际 %v", actuals[2])
	}
	if _, ok := actuals[3]; ok {
		t.Fatalf("无值又无建议的项应跳过，实际 %+v", actuals)
	}
}
