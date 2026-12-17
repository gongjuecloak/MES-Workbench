package reporting

import (
	"encoding/json"
	"testing"
)

func TestResolveWithoutReport(t *testing.T) {
	for _, raw := range []string{`{"success":true,"taskId":9}`, `{"successfulSerials":[{"serialNo":"OTHER","reportId":123}]}`, `{"successfulSerials":[{"serialNo":"ABC123"}]}`} {
		var result scanResult
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		if responseFor(result, "ABC123").Status == "success" {
			t.Fatal(raw)
		}
	}
}
