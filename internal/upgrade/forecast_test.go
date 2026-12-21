package upgrade

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUpperRouteForecast(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected method %s", r.Method)
		}
		var data string
		switch r.URL.Path {
		case "/mdm/material/page":
			data = `{"list":[{"id":1,"materialCode":"X"}]}`
		case "/project/bom/parent-list":
			data = `[{"id":10},{"id":20}]`
		case "/project/bom/get":
			if r.URL.Query().Get("id") == "10" {
				data = `{"materialId":2,"materialCode":"P","details":[{"materialId":1},{"materialId":1}]}`
			} else {
				data = `{"materialId":3,"materialCode":"Q"}`
			}
		case "/edm/route/list":
			if r.URL.Query().Get("materialId") == "2" {
				data = `[{"id":30,"routeName":"路线A"},{"id":31,"routeName":"路线B"},{"id":32,"isLatest":0}]`
			} else {
				data = "[]"
			}
		case "/edm/route-process/list":
			if r.URL.Query().Get("routeId") == "30" {
				data = `[{"processSeq":20,"processName":"包装"},{"processSeq":"10","processName":"胶合"}]`
			} else {
				data = `[{"processSeq":1,"processId":4}]`
			}
		case "/edm/process/get":
			data = `{"processName":"裁切"}`
		default:
			t.Errorf("unexpected path %s", r.URL)
		}
		fmt.Fprintf(w, `{"code":0,"data":%s}`, data)
	}))
	defer upstream.Close()
	c := validConfig().connectionConfig
	c.BaseURL = upstream.URL
	s := &server{client: upstream.Client()}
	got, e := s.predict(t.Context(), c, "X")
	if e != nil || len(got.Branches) != 3 || got.Branches[0].Process != "胶合" || got.Branches[1].Process != "裁切" || got.Branches[2].Parent != "Q" || got.Branches[2].Problem == "" {
		t.Fatalf("%+v %v", got, e)
	}
}
func TestUncertainFirstProcess(t *testing.T) {
	for _, seq := range []string{"1", ""} {
		if _, reason := firstRouteStep([]map[string]any{{"processSeq": "1"}, {"processSeq": seq}}); reason == "" {
			t.Fatal("ambiguous sequence accepted")
		}
	}
}
