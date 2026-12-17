package ncr

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProbeGrant(t *testing.T) {
	f := filepath.Join(t.TempDir(), "barcode-probe.json")
	if _, ok := readProbeGrant(f, "demo"); ok {
		t.Fatal("missing policy allowed")
	}
	if err := os.WriteFile(f, []byte(`{"demo":{"employeeId":"EMP0001","employeeName":"测试员"},"bad":{"employeeId":"x","employeeName":"测试员"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"bad", "other", "DEMO", ""} {
		if _, ok := readProbeGrant(f, user); ok {
			t.Fatalf("unexpected grant for %q", user)
		}
	}
	g, ok := readProbeGrant(f, "demo")
	if !ok || g.EmployeeID != "EMP0001" {
		t.Fatal("expected exact employee")
	}
}
