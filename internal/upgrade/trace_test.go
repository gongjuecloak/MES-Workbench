package upgrade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTraceReadOnly(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected write %v", r.URL)
			http.Error(w, "write", 405)
			return
		}
		var v any
		q := r.URL.Query()
		switch r.URL.Path {
		case "/mes/serial-no/getDataByScanCode":
			v = map[string]any{"materialId": 11}
		case "/mdm/material/page":
			v = map[string]any{"list": []any{map[string]any{"id": 11, "materialCode": "CH", "materialName": "X580 450", "materialHeight": 450, "extendFields": []any{map[string]any{"fieldName": "架高", "fieldValue": "M"}}}}}
		case "/mdm/material/get":
			v = map[string]any{"id": q.Get("id"), "materialCode": "M" + q.Get("id")}
		case "/project/bom/parent-list":
			v = []any{map[string]int{"id": 1}, map[string]int{"id": 2}, map[string]int{"id": 3}, map[string]int{"id": 1}}
		case "/project/bom/get":
			v = map[string]any{"materialId": "2" + q.Get("id")}
		case "/pmc/work-order/page":
			switch q.Get("materialCode") {
			case "M21":
				v = map[string]any{"list": []any{map[string]string{"materialCode": "M21", "workOrderStatus": "RL", "workOrderNo": "A"}, map[string]string{"materialCode": "M21", "workOrderStatus": "CO", "workOrderNo": "B"}, map[string]string{"materialCode": "M211", "workOrderStatus": "CF"}}}
			case "M22":
				v = map[string]any{"list": []any{}}
			default:
				http.Error(w, "unavailable", 403)
				return
			}
		default:
			t.Errorf("unexpected path %v", r.URL)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": v})
	}))
	defer upstream.Close()
	c := validConfig().connectionConfig
	c.BaseURL = upstream.URL
	s := &server{client: upstream.Client()}
	items, err := s.findCandidates(t.Context(), c, traceInput{Keyword: "X580", Field: "materialName"})
	if err != nil || len(items) != 1 || items[0].Frame != "M" || items[0].Height != "450" {
		t.Fatalf("%+v %v", items, err)
	}
	for _, in := range []traceInput{{Barcode: "TEST"}, {MaterialID: 11}} {
		d, err := s.trace(t.Context(), c, in)
		if err != nil || d.Current.Code != "M11" || len(d.Branches) != 3 || len(d.Branches[0].Orders) != 2 || d.Branches[0].Orders[0].Status != "RL" || len(d.Branches[1].Orders) != 0 || d.Branches[1].Problem != "" || d.Branches[2].Problem == "" {
			t.Fatalf("%+v %v", d, err)
		}
	}
}
