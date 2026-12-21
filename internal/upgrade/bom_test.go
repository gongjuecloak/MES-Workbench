package upgrade

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBOMNeighbors(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected method %s", r.Method)
		}
		var body string
		switch r.URL.Path {
		case "/project/bom/parent-list":
			body = `[{"id":7},{"id":7},{"id":8}]`
		case "/project/bom/page":
			body = `{"list":[{"id":9},{"id":10,"isLatest":0}]}`
		case "/project/bom/get":
			switch r.URL.Query().Get("id") {
			case "7":
				body = `{"materialId":22,"materialCode":"P","details":[{"materialId":11,"baseQty":2},{"materialId":12}]}`
			case "8":
				body = `{"materialId":23,"materialCode":"Q"}`
			case "9":
				body = `{"materialId":11,"bomDetails":[{"materialId":31,"materialCode":"C","baseQty":0.25},{"materialId":31,"materialCode":"C","baseQty":3},{"materialId":11,"materialCode":"A"},{"materialId":12,"status":"0"}]}`
			default:
				t.Errorf("unexpected BOM %s", r.URL)
			}
		default:
			t.Errorf("unexpected URL %s", r.URL)
		}
		fmt.Fprintf(w, `{"code":0,"data":%s}`, body)
	}))
	defer upstream.Close()
	c := validConfig().connectionConfig
	c.BaseURL = upstream.URL
	s := &server{client: upstream.Client()}
	up, err := s.bomNeighbors(t.Context(), c, 11, true)
	if err != nil || len(up.Warnings) != 0 || len(up.Nodes) != 2 || up.Nodes[0].Qty != "2" || up.Nodes[1].Code != "Q" {
		t.Fatalf("up %+v %v", up, err)
	}
	down, err := s.bomNeighbors(t.Context(), c, 11, false)
	if err != nil || len(down.Warnings) != 0 || len(down.Nodes) != 3 || down.Nodes[0].Qty != "0.25" || down.Nodes[2].ID != "11" {
		t.Fatalf("down %+v %v", down, err)
	}
}
