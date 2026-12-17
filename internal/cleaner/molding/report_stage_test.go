package molding

import (
	"os"
	"strings"
	"testing"
)

// 只有「入模成型工序」的报工才算已报工；裁切( DISPATCH )/預型自檢( INSPECTION )
// 是过账前的正常前置工序。曾因按「任意报工明细」判定，把 9 个已接收待成型的
// 在制品误报成「已经存在报工明细」（2026-11-17 莹信 SMOM 现场）。
func TestReportCheckOnlyCountsFormingProcess(t *testing.T) {
	src, err := os.ReadFile("preview.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	// 报工子查询必须关联到工序，且限定 process_type='FORMING'。
	if !strings.Contains(s, "rp.process_type='FORMING'") {
		t.Fatal("报工判定未限定成型工序；前道报工会再次误挡待成型的在制品")
	}
	// 旧的裸查明细口径不能回来。
	if strings.Contains(s, "FROM smom.mes_production_report_detail d\n     WHERE d.serial_no=i.serial_no") {
		t.Fatal("报工判定退回「任意报工明细」口径")
	}
}

func TestApplyUsesMESAPIWithoutDirectDatabaseWrites(t *testing.T) {
	src, err := os.ReadFile("apply.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, endpoint := range []string{"/mes/molding-bind-order/complete-once", "/mes/molding-bind-order/unbind"} {
		if !strings.Contains(s, endpoint) {
			t.Fatalf("执行段缺少 MES 接口 %s", endpoint)
		}
	}
	for _, writeSQL := range []string{"INSERT INTO ", "UPDATE smom.", "DELETE FROM "} {
		if strings.Contains(strings.ToUpper(s), strings.ToUpper(writeSQL)) {
			t.Fatalf("执行段仍包含数据库写入：%s", writeSQL)
		}
	}
	preview, err := os.ReadFile("preview.go")
	if err != nil || !strings.Contains(string(preview), "/mes/molding-bind-order/scan-code") {
		t.Fatal("执行前复核缺少 MES 产品扫码接口")
	}
}

func TestReportErrorMessageNamesForming(t *testing.T) {
	if got := moldingErrorMessage("PRODUCTION_REPORT_ALREADY_EXISTS"); got != "已经完成入模成型报工" {
		t.Fatalf("报工错误文案=%q，应明确指向入模成型", got)
	}
}

func TestPreviewUsesCurrentWorkOrderCandidateAndOfficialScan(t *testing.T) {
	src, err := os.ReadFile("preview.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, want := range []string{"form_task.wo_id=sn.wo_id", "form_process.process_type='FORMING'", "form_process.process_name ILIKE", "verifyMoldingPreview", "/mes/molding-bind-order/scan-code"} {
		if !strings.Contains(s, want) {
			t.Fatalf("成型任务匹配缺少 %q", want)
		}
	}
}

func TestPreviewReadsCurrentStateAndDirectNextRoute(t *testing.T) {
	src, err := os.ReadFile("preview.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, want := range []string{"sn.current_status", "sn.pass_status", "sn.is_locked", "current_rp.next_process_ids", "direct_next_process.process_name"} {
		if !strings.Contains(s, want) {
			t.Fatalf("执行队列前置校验缺少 %q", want)
		}
	}
}

func TestPreviewFallsBackToConfiguredFormingWorkstation(t *testing.T) {
	src, err := os.ReadFile("preview.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, want := range []string{
		"COALESCE(form_task.workstation_id,form_route_process.workstation_id,form_process.workstation_id,0) AS resolved_workstation_id",
		"COALESCE(ft.resolved_workstation_id,0)",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("成型工作站匹配缺少回退逻辑 %q", want)
		}
	}
}

func TestApplyRechecksTheResourcesSelectedByThePlan(t *testing.T) {
	src, err := os.ReadFile("apply.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if !strings.Contains(s, "verifyMoldingPreview(ctx, conn, client, config, current, employee, item.Resources, item.CavityNo, cfg)") {
		t.Fatal("执行前复核没有锁定计划选择的模具和设备")
	}
	if !strings.Contains(s, "for index, item := range plan.Items") || !strings.Contains(s, `batch.Items[index].Status != "pending"`) {
		t.Fatal("成型计划没有按输入顺序只执行核对通过的条码")
	}
}
