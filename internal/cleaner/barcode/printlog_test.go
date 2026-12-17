package barcode

// mes_label_print_log（打印记录）相关逻辑的纯单元测试：不连库。

import (
	"smom-helper-workbench/internal/cleaner/model"
	"strings"
	"testing"
)

// 打印记录永远要「查」出来，方便人工核对。
func TestBuildOpsAlwaysSelectsPrintLog(t *testing.T) {
	selects, _ := BuildOps(model.Params{WoNo: "WO-1"})
	var found *model.Op
	for i := range selects {
		if selects[i].Key == "S9" {
			found = &selects[i]
		}
	}
	if found == nil {
		t.Fatal("没有生成 S9（mes_label_print_log 查询）")
	}
	if !strings.Contains(found.SQL, `"smom"."mes_label_print_log"`) || !strings.Contains(found.SQL, "wo_no = $1") {
		t.Fatalf("S9 SQL 不对: %s", found.SQL)
	}
	if len(found.Args) != 1 || found.Args[0] != "WO-1" {
		t.Fatalf("S9 参数不对: %v", found.Args)
	}
}

// 默认（不勾选）不能出现任何删除打印记录的语句。
func TestBuildOpsPrintLogDeleteIsOptIn(t *testing.T) {
	_, muts := BuildOps(model.Params{WoNo: "WO-1", SegPrefix: "239DB575V1F"})
	for _, m := range muts {
		if m.Key == "D6" {
			t.Fatal("未勾选时不应生成 D6（删除打印记录）")
		}
	}
}

// 勾选后才生成 D6，且范围只按工单号（这张表没有逐条条码列，无法按号段收窄）。
func TestBuildOpsPrintLogDeleteWhenChecked(t *testing.T) {
	_, muts := BuildOps(model.Params{WoNo: "WO-1", SegPrefix: "239DB575V1F", DelPrintLog: true})
	var d6 *model.Op
	for i := range muts {
		if muts[i].Key == "D6" {
			d6 = &muts[i]
		}
	}
	if d6 == nil {
		t.Fatal("勾选后没有生成 D6")
	}
	if !strings.Contains(d6.SQL, `DELETE FROM "smom"."mes_label_print_log" WHERE wo_no = $1`) {
		t.Fatalf("D6 SQL 不对: %s", d6.SQL)
	}
	if strings.Contains(d6.SQL, "LIKE") {
		t.Fatalf("D6 不应带号段 LIKE 条件: %s", d6.SQL)
	}
	if len(d6.Args) != 1 || d6.Args[0] != "WO-1" {
		t.Fatalf("D6 参数不对: %v", d6.Args)
	}
	// 预计行数要能对回 S9 的查询结果
	if DKeyToSKey["D6"] != "S9" {
		t.Fatalf("D6 未映射到 S9: %v", DKeyToSKey["D6"])
	}
}

// 备份回滚要认识 S9，否则删掉的打印记录恢复不了。
func TestBackupTargetsHasPrintLog(t *testing.T) {
	tgt, ok := model.BackupTargets["S9"]
	if !ok {
		t.Fatal("model.BackupTargets 缺少 S9")
	}
	if tgt.Table != "mes_label_print_log" {
		t.Fatalf("S9 对应表 = %q", tgt.Table)
	}
	if tgt.Serial != "start_serial_no" || tgt.Kind != "insert" {
		t.Fatalf("S9 恢复规则不对: %+v", tgt)
	}
}
