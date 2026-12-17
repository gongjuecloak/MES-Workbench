package customerlabel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"smom-helper-workbench/internal/smomauth"
)

func TestCheckMatchesOfficialLookup(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch {
		case r.Method == http.MethodGet && r.URL.Path == api+"factory-label/SN1":
			data = map[string]any{"serialNo": "SN1"}
		case r.Method == http.MethodPost && r.URL.Path == api+"customer-label":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			switch body["customer"] {
			case "LABEL1":
				data = map[string]any{"customerLabelNo": "LABEL1", "labelStatus": "PRINTED"}
			case "LABEL2":
				data = map[string]any{"customerLabelNo": "LABEL2", "linkStatus": "ACTIVE", "serialNo": "SN2"}
			default:
				t.Errorf("unexpected customer code: %v", body)
			}
		default:
			t.Errorf("unexpected preview request: %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer upstream.Close()
	s := &server{client: upstream.Client()}
	config := smomauth.Config{BaseURL: upstream.URL}
	ready := s.check(t.Context(), config, pair{Serial: "SN1", Customer: "LABEL1"})
	blocked := s.check(t.Context(), config, pair{Serial: "SN1", Customer: "LABEL2"})
	if ready.Status != "ready" || blocked.Status != "invalid" {
		t.Fatalf("ready=%+v blocked=%+v", ready, blocked)
	}
	rows := []result{ready, ready, blocked}
	markDuplicates(rows)
	if rows[0].Status != "invalid" || rows[1].Status != "invalid" {
		t.Fatalf("duplicate pair remained eligible: %+v", rows)
	}
}
