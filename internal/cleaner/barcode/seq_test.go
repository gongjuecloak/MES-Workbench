package barcode

import (
	"smom-helper-workbench/internal/cleaner/model"
	"testing"
)

// 构造一份 S10 + S7 的查询结果，用来测推算逻辑（不连库）。
func seqSels(del, keep, keepMax, keepMin, old string) []model.SelectResult {
	return []model.SelectResult{
		{Key: "S10", Cols: []string{"del_distinct", "keep_distinct", "keep_max", "keep_min"},
			Rows: [][]string{{del, keep, keepMax, keepMin}}},
		{Key: "S7", Cols: []string{"id", "seg_merge", "current_seq"},
			Rows: [][]string{{"4472", "2491X300470K26_00000_", old}}},
	}
}

var seqParams = model.Params{WoNo: "5133-261026006", SegPrefix: "2491X300470K", SegMergeExact: "2491X300470K26_00000_"}

func TestSeqSuggestionTail(t *testing.T) {
	// 删的是尾部：224 → 剩下最大 170，就该回退到 170。
	sug := BuildSeqSuggestion(seqParams, seqSels("54", "170", "170", "1", "224"))
	if sug == nil {
		t.Fatal("应当给出推荐值")
	}
	if sug.Mode != "auto" || sug.Suggested != 170 || sug.Delta != -54 {
		t.Fatalf("尾部删除算错了: mode=%s suggested=%d delta=%d", sug.Mode, sug.Suggested, sug.Delta)
	}
}

func TestSeqSuggestionKeepWhenNotTail(t *testing.T) {
	// 删的是中间号：还有 224 在用，重置值必须维持 224，否则撞号。
	sug := BuildSeqSuggestion(seqParams, seqSels("1", "214", "224", "1", "224"))
	if sug.Mode != "keep" || sug.Suggested != 224 || sug.Delta != 0 {
		t.Fatalf("中间删除应当维持原值: mode=%s suggested=%d", sug.Mode, sug.Suggested)
	}
}

func TestSeqSuggestionEmptySegment(t *testing.T) {
	// 号段从来没用过（计数器也是 0），整段清空后重置为 0 是安全的。
	sug := BuildSeqSuggestion(seqParams, seqSels("50", "0", "0", "0", "0"))
	if sug.Mode != "empty" || sug.Suggested != 0 {
		t.Fatalf("整段清空应当重置为 0: mode=%s suggested=%d", sug.Mode, sug.Suggested)
	}
	if sug.Risk == "" {
		t.Fatal("整段清空必须给风险提示")
	}
}

func TestSeqSuggestionEmptyButCounterAdvanced(t *testing.T) {
	// 库里一条不剩，但计数器已经跑到 50：这些号确实发出去过（记录被删/标签还在产线）。
	// 这时推荐值必须维持 50，回 0 会让下一批从 00001 重发、与手里的标签重号。
	sug := BuildSeqSuggestion(seqParams, seqSels("50", "0", "0", "0", "50"))
	if sug.Mode != "empty_hold" || sug.Suggested != 50 || sug.Delta != 0 {
		t.Fatalf("计数器已推进时不应归零: mode=%s suggested=%d delta=%d", sug.Mode, sug.Suggested, sug.Delta)
	}
	if sug.Risk == "" {
		t.Fatal("维持原值也必须说明为什么")
	}
}

func TestSeqSuggestionInconsistent(t *testing.T) {
	// current_seq 比库里已有的流水还小：数据本身不一致，不能闷头写回。
	sug := BuildSeqSuggestion(seqParams, seqSels("1", "214", "224", "1", "100"))
	if sug.Mode != "inconsistent" {
		t.Fatalf("应当判为数据不一致: mode=%s", sug.Mode)
	}
	if sug.Risk == "" {
		t.Fatal("数据不一致必须给风险提示")
	}
}

func TestSeqSuggestionNoS10(t *testing.T) {
	// 没选号段时后端不生成 S10，界面就不显示推荐值。
	if sug := BuildSeqSuggestion(seqParams, []model.SelectResult{{Key: "S7"}}); sug != nil {
		t.Fatal("没有 S10 时不应给出推荐值")
	}
}
