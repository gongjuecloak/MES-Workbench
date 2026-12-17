package wipentry

import (
	"testing"
	"time"
)

func TestNormalizeBarcodes(t *testing.T) {
	got := normalizeBarcodes([]string{" ABC ", "abc", "", "DEF", "  "})
	if len(got) != 2 || got[0] != "ABC" || got[1] != "DEF" {
		t.Fatalf("去重结果不符：%v", got)
	}
}

func TestWipHeadersHaveNoStarPrefix(t *testing.T) {
	// 现场模板表头带「* 」，但 MES 导入解析按不带星号的列名匹配，
	// 带星号会让整行被判成「工单号为空」。这条断言就是防回归。
	for _, header := range wipHeaders() {
		if len(header) > 0 && header[0] == '*' {
			t.Fatalf("表头不能带 * 前缀：%q", header)
		}
	}
	if len(wipHeaders()) != 10 {
		t.Fatalf("表头列数应为 10，实际 %d", len(wipHeaders()))
	}
}

func TestWipRows(t *testing.T) {
	rows := wipRows("GD1", []string{"SN1", "SN2"}, "PROC-196", "补录")
	if len(rows) != 2 {
		t.Fatalf("行数应为 2，实际 %d", len(rows))
	}
	if rows[0][0] != "GD1" || rows[0][1] != "SN1" || rows[0][2] != "PROC-196" || rows[0][5] != "IN_PROCESS" {
		t.Fatalf("首行内容不符：%v", rows[0])
	}
}

func TestWoBomDetailsOrderAndQty(t *testing.T) {
	details := []bomDetail{
		{MaterialID: 2, MaterialCode: "B", UnitID: 39, BaseQty: 2, ItemNo: 20},
		{MaterialID: 1, MaterialCode: "A", UnitID: 39, BaseQty: 0.5, ItemNo: 10, IsKeyMaterial: "1"},
	}
	rows := woBomDetails(details, 4)
	if len(rows) != 2 {
		t.Fatalf("明细行数应为 2，实际 %d", len(rows))
	}
	if rows[0]["materialCode"] != "A" || rows[0]["lineNo"] != 1 {
		t.Fatalf("应按 itemNo 升序编号：%v", rows[0])
	}
	if rows[0]["requiredQty"] != 2.0 {
		t.Fatalf("需求量应为 4 × 0.5 = 2，实际 %v", rows[0]["requiredQty"])
	}
	if rows[0]["issueMethod"] != "FIXED" {
		t.Fatalf("issueMethod 缺省应为 FIXED，实际 %v", rows[0]["issueMethod"])
	}
}

func TestPlanWindowBounds(t *testing.T) {
	start, finish := planWindow("2026-12-04", "2026-12-06")
	startTime := time.UnixMilli(start)
	finishTime := time.UnixMilli(finish)
	if startTime.Day() != 4 || startTime.Hour() != 0 {
		t.Fatalf("开始时间应为 12-04 00:00，实际 %v", startTime)
	}
	if finishTime.Day() != 6 || finishTime.Hour() != 23 {
		t.Fatalf("结束时间应为 12-06 23:59:59，实际 %v", finishTime)
	}
	if !finishTime.After(startTime) {
		t.Fatal("结束时间必须晚于开始时间")
	}
}

func TestPlanWindowReversed(t *testing.T) {
	start, finish := planWindow("2026-12-10", "2026-12-01")
	if finish <= start {
		t.Fatal("结束早于开始时应自动顺延")
	}
}
