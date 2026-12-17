package wipentry

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildWorkbook(t *testing.T) {
	headers := []string{"工单号", "产品序列号", "当前工序编码", "当前工序名称", "当前现场位置", "WIP状态", "质量状态", "旧系统来源编码", "旧系统记录ID", "备注"}
	rows := [][]string{{"NOPE-1", "PARSE-PROBE-1", "PROC-196", "", "", "IN_PROCESS", "PENDING", "", "", "解析探测"}}
	data, err := buildWorkbook("SN_WIP_IMPORT", headers, rows)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	target := filepath.Join(os.TempDir(), "wipentry_probe.xlsx")
	if err := os.WriteFile(target, data, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	t.Logf("wrote %s (%d bytes)", target, len(data))
}
