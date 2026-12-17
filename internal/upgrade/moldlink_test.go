package upgrade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMoldLink(t *testing.T) {
	for _, mode := range []string{"new", "later", "exists", "inactive", "unknown", "ambiguous"} {
		t.Run(mode, func(t *testing.T) {
			writes := 0
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var v any
				switch r.URL.Path {
				case "/mdm/material/page":
					items := []any{map[string]any{"id": 11, "materialCode": "P1", "isLatest": 1}}
					if mode == "ambiguous" {
						items = append(items, items[0])
					}
					v = map[string]any{"list": items}
				case "/mdm/material/get":
					v = map[string]any{"id": 11, "materialCode": "P1", "materialName": "Frame", "materialModel": "M"}
				case "/mdm/mold/get":
					v = map[string]any{"id": 8, "moldCode": "F8", "moldName": "Tool"}
				case "/mdm/mold-product/page":
					rows := []any{}
					if mode == "exists" || mode == "inactive" || mode == "new" && writes > 0 {
						state := 1
						if mode == "inactive" {
							state = 0
						}
						rows = append(rows, map[string]any{"moldId": 8, "materialId": 11, "status": state})
					}
					v = map[string]any{"list": rows}
					if mode == "later" {
						mold := 7
						if r.URL.Query().Get("pageNo") == "2" {
							mold = 8
						}
						v = map[string]any{"total": 2, "list": []any{map[string]any{"materialId": 11, "moldId": mold, "status": 1}}}
					}
				case "/mdm/mold-product/create":
					writes++
					var d map[string]any
					json.NewDecoder(r.Body).Decode(&d)
					if r.Method != "POST" || d["materialId"] != float64(11) || d["moldId"] != float64(8) || d["materialModel"] != "M" || d["status"] != float64(1) {
						t.Errorf("payload %v", d)
					}
					v = 123
				default:
					t.Errorf("unexpected %v", r.URL)
				}
				json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": v})
			}))
			defer up.Close()
			s := &server{client: up.Client()}
			cfg := validConfig().connectionConfig
			cfg.BaseURL = up.URL
			result, err := s.linkMaterial(t.Context(), cfg, moldRequest{8, "F8", "P1"})
			want := mode
			if mode == "later" {
				want = "exists"
			}
			count := 0
			if mode == "new" {
				want = "success"
				count = 1
			}
			if mode == "unknown" {
				count = 1
			}
			if mode == "ambiguous" {
				want = ""
			}
			if result.Status != want || writes != count || (err != nil) != (mode == "ambiguous") {
				t.Fatalf("%v %v %d", result, err, writes)
			}
		})
	}
}

func TestBindingsByMold(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || q.Get("moldId") != "8" || r.URL.Path != "/mdm/mold-product/page" {
			t.Errorf("unexpected request %v", r.URL)
		}
		page := q.Get("pageNo")
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": 4, "list": []any{
			map[string]any{"moldId": 8, "materialCode": "M" + page, "status": 1, "cavityNo": 2},
			map[string]any{"moldId": 9, "materialCode": "OTHER"},
		}}})
	}))
	defer up.Close()
	s := &server{client: up.Client()}
	cfg := validConfig().connectionConfig
	cfg.BaseURL = up.URL
	list, err := s.moldBindings(t.Context(), cfg, 8, "F8")
	if err != nil || len(list) != 2 || list[1].Code != "M2" || list[0].Cavity != "2" {
		t.Fatalf("%v %v", list, err)
	}
}
