package barcode

// 操作计划与差异分析的单测：这两块决定「执行什么」和「人看到什么」，
// 出错不会崩，但会让人照着错的数字去删数据。

import (
	"smom-helper-workbench/internal/cleaner/model"
	"testing"
	"time"
)

func TestRepairCodes(t *testing.T) {
	sels := []model.SelectResult{
		{Key: "S2", Cols: []string{"serial_number"}, Rows: [][]string{{"001"}, {"<NULL>"}}},
		{Key: "S3", Cols: []string{"serial_no"}, Rows: [][]string{{"001"}, {"002"}}},
		{Key: "S4", Cols: []string{"id", "custom_sn"}, Rows: [][]string{{"42", "003"}}},
		{Key: "S5", Cols: []string{"custom_sn"}, Rows: [][]string{{"keep"}}},
	}
	plan := []model.PlanItem{{Key: "D2", EstCount: 2}, {Key: "D3", EstCount: 2}, {Key: "D4", EstCount: 1}}
	got := RepairCodes(sels, plan, "custom_sn")
	if len(got) != 3 || got[0] != "001" || got[1] != "002" || got[2] != "003" {
		t.Fatalf("unexpected codes: %v", got)
	}
}

func TestFingerprintChangesWithParams(t *testing.T) {
	base := model.Params{WoNo: "5133-1", SegPrefix: "ABC", SegSeqID: 7, NewSerialCount: 0, NewCurrentSeq: "1"}
	fp1 := FingerprintOf(base)
	if fp1 != FingerprintOf(base) {
		t.Fatal("同一套参数两次指纹应一致")
	}
	cases := []struct {
		name string
		mut  func(*model.Params)
	}{
		{"工单号", func(p *model.Params) { p.WoNo = "5133-2" }},
		{"号段", func(p *model.Params) { p.SegPrefix = "ABD" }},
		{"计数器 id", func(p *model.Params) { p.SegSeqID = 8 }},
		{"serial_count", func(p *model.Params) { p.NewSerialCount = 1 }},
		{"current_seq", func(p *model.Params) { p.NewCurrentSeq = "2" }},
		{"删除打印记录", func(p *model.Params) { p.DelPrintLog = true }},
	}
	for _, c := range cases {
		p := base
		c.mut(&p)
		if FingerprintOf(p) == fp1 {
			t.Errorf("%s 改了，指纹却没变——旧计划会被误判为仍然有效", c.name)
		}
	}
}

func TestCheckPlanRejects(t *testing.T) {
	p := model.Params{WoNo: "W-1", SegPrefix: "SEG1", NewCurrentSeq: "3"}
	pl := &ExecPlan{
		ID:          "PL-TEST",
		Fingerprint: FingerprintOf(p),
		Snapshot:    map[string]string{"S2": "1"},
		CreatedAt:   time.Now(),
		ExpiresAt:   time.Now().Add(time.Minute),
	}
	PutPlan(pl)

	if _, err := CheckPlan("PL-TEST", p); err != nil {
		t.Fatalf("刚建的计划应当可用，却被拒: %v", err)
	}
	if _, err := CheckPlan("", p); err == nil || err.Code != "no_plan" {
		t.Fatalf("空 planId 应返回 no_plan，实际 %+v", err)
	}
	if _, err := CheckPlan("PL-NOT-EXIST", p); err == nil || err.Code != "plan_unknown" {
		t.Fatalf("未知计划应返回 plan_unknown，实际 %+v", err)
	}

	// 参数改过 → 计划失配
	changed := p
	changed.SegPrefix = "SEG2"
	if _, err := CheckPlan("PL-TEST", changed); err == nil || err.Code != "plan_mismatch" {
		t.Fatalf("参数变了应返回 plan_mismatch，实际 %+v", err)
	}

	// 过期
	planMu.Lock()
	planStore[pl.ID].ExpiresAt = time.Now().Add(-time.Second)
	planMu.Unlock()
	if _, err := CheckPlan(pl.ID, p); err == nil || err.Code != "plan_expired" {
		t.Fatalf("过期计划应返回 plan_expired，实际 %+v", err)
	}

	// 用过
	planMu.Lock()
	planStore[pl.ID].ExpiresAt = time.Now().Add(time.Minute)
	planMu.Unlock()
	MarkPlanUsed(pl.ID)
	if _, err := CheckPlan(pl.ID, p); err == nil || err.Code != "plan_used" {
		t.Fatalf("已用计划应返回 plan_used，实际 %+v", err)
	}
}

func TestIdempotencyCache(t *testing.T) {
	key := "test-idem-" + NewOpID()
	if _, _, ok := IdemGet(key); ok {
		t.Fatal("未写入的键不该命中")
	}
	IdemPut(key, 200, map[string]any{"ok": true, "delRows": 3})
	code, body, ok := IdemGet(key)
	if !ok || code != 200 {
		t.Fatalf("写入后应命中，实际 ok=%v code=%d", ok, code)
	}
	if len(body) == 0 {
		t.Fatal("缓存内容不应为空")
	}
	if _, _, ok := IdemGet(""); ok {
		t.Fatal("空键绝不能命中，否则所有请求会被视为重复")
	}
}

func TestBuildDiff(t *testing.T) {
	p := model.Params{WoNo: "W-1", SegPrefix: "ABC", SerialCol: "serial_no", NewSerialCount: 0, NewCurrentSeq: "5", SampleLimit: 200}
	sels := []model.SelectResult{
		{Key: "S2", Label: "sys_label_print_record", Cols: []string{"id", "serial_number"},
			Rows: [][]string{{"1", "ABC26001"}, {"2", "ABC26002"}}, Count: 2},
		{Key: "S3", Label: "mes_serial_no_flow", Cols: []string{"id", "serial_no"},
			Rows: [][]string{{"3", "ABC26001"}, {"4", "ABC26009"}}, Count: 2},
		{Key: "S6", Cols: []string{"wo_no", "serial_count"}, Rows: [][]string{{"W-1", "2"}}, Count: 1},
		{Key: "S7", Cols: []string{"id", "seg_merge", "current_seq"}, Rows: [][]string{{"9", "ABC26_00000_", "2"}}, Count: 1},
		{Key: "S8", Cols: []string{"tbl", "will_delete_this_seg", "will_keep_other_seg", "del_min", "del_max"}, Rows: [][]string{
			{"sys_label_print_record", "2", "0", "ABC26001", "ABC26002"},
			{"mes_serial_no_flow", "1", "1", "ABC26001", "ABC26001"},
			{"mes_serial_no", "0", "0", "", ""},
		}, Count: 3},
	}
	plan := []model.PlanItem{
		{Key: "D2", EstCount: 2},
		{Key: "D3", EstCount: 1},
		{Key: "D4", EstCount: 0},
		{Key: "U1"},
		{Key: "U2"},
	}
	d := BuildDiff(p, sels, plan)

	if len(d.Tables) != 2 {
		t.Fatalf("应聚合成 2 张业务表（计数器单独列），实际 %d：%+v", len(d.Tables), d.Tables)
	}
	byTable := map[string]diffTable{}
	for _, tb := range d.Tables {
		byTable[tb.Table] = tb
	}
	lp := byTable["sys_label_print_record"]
	if lp.Delete != 2 || lp.Keep != 0 || lp.DelMin != "ABC26001" || lp.DelMax != "ABC26002" {
		t.Errorf("打印记录表差异不对：%+v", lp)
	}
	fl := byTable["mes_serial_no_flow"]
	if fl.Delete != 1 || fl.Keep != 1 {
		t.Errorf("流水表应删 1 留 1，实际 %+v", fl)
	}
	if d.DelRows != 3 {
		t.Errorf("合计删除应为 3，实际 %d", d.DelRows)
	}

	if len(d.Counters) != 2 {
		t.Fatalf("应有 2 项计数器变更，实际 %d", len(d.Counters))
	}
	if d.Counters[0].Before != "2" || d.Counters[0].After != "0" || !d.Counters[0].Changed {
		t.Errorf("pmc_wo 计数器前后值不对：%+v", d.Counters[0])
	}
	if d.Counters[1].Before != "2" || d.Counters[1].After != "5" || !d.Counters[1].Changed {
		t.Errorf("sys_code_seq 计数器前后值不对：%+v", d.Counters[1])
	}

	// ABC26001 同时出现在两张表里，应当被归成一组关联条码
	found := false
	for _, g := range d.Links {
		if g.Serial == "ABC26001" && len(g.Tables) == 2 {
			found = true
		}
	}
	if !found {
		t.Errorf("ABC26001 应关联两张表，实际 %+v", d.Links)
	}
}
