package route

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateConfig(t *testing.T) {
	material := int64(8)
	config, err := validateConfig(requestConfig{
		BaseURL:  "http://192.168.30.31:48080/admin-api",
		TenantID: "1", Token: "abc", RouteID: 4, MaterialID: &material,
	})
	if err != nil || config.RouteID != 4 {
		t.Fatalf("valid configuration rejected: %v", err)
	}
	_, err = validateConfig(requestConfig{BaseURL: "http://example.com", TenantID: "1", Token: "abc", RouteID: 4})
	if err == nil {
		t.Fatal("unexpected external service allowed")
	}
}

func TestMakePayload(t *testing.T) {
	config := requestConfig{RouteID: 4}
	body, err := makePayload(workOrder{ID: 10, WorkOrderNo: "GD1", RoutingID: 4, WorkOrderStatus: "RL", PlanQty: "10.00"}, config)
	if err != nil || body["planQty"] != "10.00" {
		t.Fatalf("payload mismatch: %#v, %v", body, err)
	}
}

func TestSafeErrorRedactsToken(t *testing.T) {
	err := safeError(fmt.Errorf("upstream echoed token secret-value"), "secret-value")
	if strings.Contains(err, "secret-value") || !strings.Contains(err, "[令牌已隐藏]") {
		t.Fatalf("token was not redacted: %q", err)
	}
}

func TestRunJobProgress(t *testing.T) {
	dir := t.TempDir()
	job := &runJob{
		LogDir:    dir,
		Total:     2,
		Results:   []resultRow{{ID: 1, WorkOrder: "GD1", Status: "排队"}, {ID: 2, WorkOrder: "GD2", Status: "排队"}},
		StartedAt: time.Now(),
	}
	job.update("GD1", 0, resultRow{ID: 1, WorkOrder: "GD1", Status: "保存成功"})
	if got := job.snapshot()["completed"]; got != 1 {
		t.Fatalf("completed = %v, want 1", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); err != nil {
		t.Fatalf("run state was not persisted: %v", err)
	}
}

func TestEmbeddedPageFitsWorkbenchAndShowsCompletion(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"*{box-sizing:border-box}", "overflow-x:hidden", `id="jobNotice"`, "路线保存完成"} {
		if !strings.Contains(s, want) {
			t.Fatalf("route UI missing %q", want)
		}
	}
}
