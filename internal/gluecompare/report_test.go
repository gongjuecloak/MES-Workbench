package gluecompare

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"testing"
)

func TestDirectReport(t *testing.T) {
	const day = "2026-12-17"
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/admin-api/report/go-view/data/get-by-sql" || r.Header.Get("tenant-id") != "1" {
			t.Error("unexpected destination")
		}
		var payload map[string]string
		if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload) != 1 || !strings.Contains(payload["sql"], day) {
			t.Error("missing business day")
		}
		records := `{"stage":"胶合","day":"2026-12-17","complete":true,"rows":[{"sn":"0001","id":"9007199254740995","dir":"OUT","status":"0","qty":1}],"count":1,"summary":[{"model":"A","IN":0,"OUT":1}],"total":{"IN":0,"OUT":1}}`
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"source": []map[string]string{{"records": records}}}})
	}))
	defer srv.Close()
	cfg := smomauth.Config{BaseURL: srv.URL + "/admin-api", TenantID: "1"}
	got, err := readStageReport(context.Background(), srv.Client(), cfg, day, "胶合")
	if err != nil || !strings.Contains(string(got), `"sn":"0001"`) || !strings.Contains(string(got), `"status":"0"`) {
		t.Fatal(err, string(got))
	}
	for _, invalid := range []string{"2026-02-29", "2026-12-17'", "2026-12-17 08:00:00"} {
		if _, err := readStageReport(context.Background(), srv.Client(), cfg, invalid, "胶合"); err == nil {
			t.Errorf("accepted invalid day %v", invalid)
		}
	}
	cfg.TenantID = "2"
	if _, err := readStageReport(context.Background(), srv.Client(), cfg, day, "胶合"); err == nil || calls != 1 {
		t.Error("unexpected call")
	}
}
func TestIncompleteReportsAreNeverZero(t *testing.T) {
	const sample = `{"stage":"胶合","day":"2026-12-17","rows":[],"summary":[],"total":{"IN":0,"OUT":0},"count":0,"complete":true}`
	for i, b := range []string{sample, strings.Replace(sample, "true", "false", 1), strings.Replace(sample, "17", "18", 1), strings.Replace(sample, `"count":0`, `"count":3`, 1), strings.Replace(sample, `,"OUT":0`, "", 1), strings.Replace(sample, `"rows":[]`, `"rows":null`, 1), "null", "{"} {
		_, err := decodeStageReport([]byte(fmt.Sprintf(`{"source":[{"records":%q}]}`, b)), "2026-12-17", "胶合")
		if (i == 0) != (err == nil) {
			t.Errorf("case %d: %v", i, err)
		}
	}
}
func TestReportNumericQuantities(t *testing.T) {
	for _, n := range []string{"1.000000", "1", "0.0", "1.0000000000000000001", "1.5", "-2", "null", "true"} {
		records := fmt.Sprintf(`{"stage":"胶合","day":"2026-12-17","complete":true,"count":1,"summary":[],"rows":[{"sn":"0001","qty":1}],"total":{"IN":%s,"OUT":0.000}}`, n)
		for _, field := range []string{records, fmt.Sprintf("%q", records)} {
			got, err := decodeStageReport([]byte(fmt.Sprintf(`{"source":[{"records":%s}]}`, field)), "2026-12-17", "胶合")
			valid := n == "1.000000" || n == "1" || n == "0.0"
			if valid != (err == nil) {
				t.Errorf("units %s: %v", n, err)
			}
			if valid && !strings.Contains(string(got), `"OUT":0}`) {
				t.Errorf("expected integer unit in %s", got)
			}
		}
	}
}
func TestReportStageBoundary(t *testing.T) {
	for _, s := range []string{"裁切", "预型", "成型", "胶合", "补磨", "涂装"} {
		q, e := reportQuery("2026-12-17", s)
		if e != nil || strings.Contains(q, "%!") || !strings.Contains(q, "'stage','"+s+"'") {
			t.Fatal(s, e)
		}
	}
	if _, err := reportQuery("2026-12-17", "其他"); err == nil {
		t.Fatal("unknown stage")
	}
	if _, err := decodeStageReport([]byte(`{"source":[{"records":{"day":"2026-12-17","stage":"胶合","complete":true,"count":0,"rows":[],"summary":[],"total":{"IN":0,"OUT":0}}}]}`), "2026-12-17", "成型"); err == nil {
		t.Fatal("wrong stage")
	}
}
func TestStageMappingUsesMovementDirection(t *testing.T) {
	for _, tc := range []struct{ stage, record string }{
		{"裁切", "'裁切',NULL,204,204"}, {"预型", "'预型',47,207,207"}, {"成型", "'成型',48,252,254"},
		{"胶合", "'胶合',49,269,256"}, {"补磨", "'补磨',50,274,258"}, {"涂装", "'涂装',52,275,262"},
	} {
		q, err := reportQuery("2026-12-17", tc.stage)
		if err != nil || !strings.Contains(q, tc.record) || !strings.Contains(q, "s.stage='"+tc.stage+"'") ||
			!strings.Contains(q, "t.to_process_id=(SELECT recv FROM stations)") || !strings.Contains(q, "t.from_process_id=(SELECT send FROM stations)") {
			t.Fatal(tc.stage, err)
		}
	}
}
