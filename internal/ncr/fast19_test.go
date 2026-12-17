package ncr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"testing"
)

func TestFastStatusUsesExistingLoginAndReadOnlyEndpoints(t *testing.T) {
	for _, station := range []string{"胶合品检", "成型整理", "补磨接收", "入模成型", "成型移转", "品检接收"} {
		t.Run(station, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer current-session" || r.Header.Get("tenant-id") != "1" {
					t.Error("wrong method or session")
				}
				var data any
				switch r.URL.Path {
				case "/mes/serial-no/getDataByScanCode":
					data = map[string]any{"serialNo": "DEMO001", "currentStatus": "WG", "currentProcessName": "准备", "nextProcessId": 252, "nextProcessName": station, "woNo": "WO-1"}
				case "/trc/serial-trace/detail":
					data = map[string]any{"serialNo": "DEMO001"}
				case "/trc/serial-trace/flows":
					data = map[string]any{"total": 0, "list": []any{}}
				case "/mes/serial-no/getMesSerialNoByCode":
					if station != "胶合品检" || r.URL.Query().Get("code") != "DEMO001" || r.URL.Query().Get("processId") != "252" || r.URL.Query().Get("inspectionStage") != "IPQC" {
						t.Error("wrong station")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 82361, "msg": "SN已满【82361】"})
					return
				case "/mes/process-task/page":
					if station != "成型整理" && station != "品检接收" {
						t.Error("unexpected task lookup")
					}
					data = map[string]any{"total": 1, "list": []any{map[string]any{"woNo": "WO-1", "processId": 252, "remainingQty": 2, "taskStatus": 1}}}
				default:
					t.Error(r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
			}))
			defer upstream.Close()
			s := &server{client: upstream.Client()}
			cfg := smomauth.Config{BaseURL: upstream.URL, TenantID: "1", Token: "current-session"}
			ctx := context.WithValue(context.Background(), configKey{}, cfg)
			row := s.lookupBarcode(ctx, cfg.Token, "DEMO001", true, true)
			if row.Error != "" || row.fastFields()["completed"] != true {
				t.Fatal(row)
			}
			switch station {
			case "胶合品检":
				if row.NextAvailability != "Rejected" || !strings.Contains(row.NextReason, "82361") {
					t.Fatal(row)
				}
			case "成型整理", "品检接收":
				if row.NextAvailability != "TaskFound" {
					t.Fatal(row)
				}
			default:
				if row.NextAvailability != "readOnly" {
					t.Fatal(row)
				}
			}
		})
	}
}
