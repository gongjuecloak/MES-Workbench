package serialmove

import (
	"strings"
	"testing"
)

func TestNormalizeBarcodes(t *testing.T) {
	got, err := normalizeBarcodes([]string{" A1, A2\nA1；A3\tA4 ", ""})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"A1", "A2", "A3", "A4"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
	if _, err := normalizeBarcodes([]string{" , ; \n"}); err == nil {
		t.Fatal("空输入应报错")
	}
	many := make([]string, 501)
	for i := range many {
		many[i] = "SN" + string(rune('A'+i%26)) + strings.Repeat("0", i%5) + "-" + itoaTest(i)
	}
	if _, err := normalizeBarcodes(many); err == nil {
		t.Fatal("超过 500 个应报错")
	}
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestBuildRowActions(t *testing.T) {
	target := &targetInfo{WoID: 200, WoNo: "TARGET"}
	src := &dbSerial{ID: 1, SerialNo: "SN1", WoID: 100, WoNo: "OLD", CurrentStatus: "CREATED", RowVersion: 3}

	row := buildRow("SN1", src, target, "")
	if row.Action != "move" || row.TargetWo != "TARGET" || row.TargetStatus != "CREATED" {
		t.Fatalf("迁移行异常: %+v", row)
	}
	row = buildRow("SN1", src, &targetInfo{WoID: 100, WoNo: "OLD"}, "REVOKE")
	if row.Action != "status" || row.TargetWo != "OLD" || row.TargetStatus != "REVOKE" {
		t.Fatalf("状态行异常: %+v", row)
	}
	row = buildRow("SN1", src, target, "JY")
	if row.Action != "move_status" {
		t.Fatalf("迁移+状态行异常: %+v", row)
	}
	row = buildRow("SN1", src, &targetInfo{WoID: 100, WoNo: "OLD"}, "CREATED")
	if row.Action != "skip" {
		t.Fatalf("无需变更应跳过: %+v", row)
	}
	row = buildRow("MISSING", nil, target, "")
	if row.Action != "invalid" || row.Message == "" {
		t.Fatalf("不存在条码应为 invalid: %+v", row)
	}
}

func TestBuildRowWarnings(t *testing.T) {
	target := &targetInfo{WoID: 200, WoNo: "TARGET"}
	src := &dbSerial{ID: 1, WoID: 100, WoNo: "OLD", CurrentStatus: "JY", CurrentProcessID: 9, IsLocked: 1}
	row := buildRow("SN1", src, target, "")
	if row.Action != "move" {
		t.Fatalf("动作异常: %s", row.Action)
	}
	for _, part := range []string{"不同步路线与任务", "当前状态为 JY", "条码已锁定"} {
		if !strings.Contains(row.Warning, part) {
			t.Errorf("缺少告警 %q：%s", part, row.Warning)
		}
	}
}

func TestTransitionFor(t *testing.T) {
	tr := transitionFor("CREATED", "REVOKE", 0, "")
	if tr.FlowType != "revoke" || tr.ToStatus != "revoke" || tr.Reverses {
		t.Fatalf("撤销转换异常: %+v", tr)
	}
	tr = transitionFor("REVOKE", "CREATED", 55, "revoke")
	if tr.FlowType != "create" || tr.FromStatus != "revoke" || tr.ToStatus != "CREATED" || !tr.Reverses {
		t.Fatalf("恢复转换异常: %+v", tr)
	}
	tr = transitionFor("CREATED", "CREATED", 0, "")
	if tr.FlowType != "status" || tr.ToStatus != "CREATED" {
		t.Fatalf("普通状态转换异常: %+v", tr)
	}
}

func TestFingerprintTracksRowVersion(t *testing.T) {
	target := &targetInfo{WoID: 200, WoNo: "TARGET", ReleaseID: 9, ReleaseStatus: "RELEASED"}
	src := &dbSerial{ID: 1, SerialNo: "SN1", WoID: 100, WoNo: "OLD", CurrentStatus: "CREATED", RowVersion: 3}
	a := fingerprintOf(target, "", []rowPlan{buildRow("SN1", src, target, "")})
	src.RowVersion = 4
	b := fingerprintOf(target, "", []rowPlan{buildRow("SN1", src, target, "")})
	if a == b {
		t.Fatal("行版本变化后指纹必须变化")
	}
}

func TestSummarize(t *testing.T) {
	rows := []rowPlan{{Action: "move"}, {Action: "move_status"}, {Action: "status"}, {Action: "skip"}, {Action: "invalid"}}
	s := summarize(rows)
	if s.Total != 5 || s.Ready != 3 || s.Skipped != 1 || s.Invalid != 1 || s.Move != 2 || s.StatusChanged != 2 {
		t.Fatalf("汇总异常: %+v", s)
	}
}
