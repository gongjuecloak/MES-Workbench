package upgrade

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReadOnlyDiagnosis(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected method %s", r.Method)
		}
		var body string
		switch r.URL.Path {
		case "/mes/serial-no/getDataByScanCode":
			body = `{"serialNo":"S","woNo":"W","materialCode":"A"}`
		case "/pmc/work-order/page":
			body = `{"list":[{"workOrderNo":"WX"},{"workOrderNo":"W","materialCode":"B","workOrderStatus":"RL"}]}`
		case "/mes/process-task/page":
			body = `{"list":[],"total":0}`
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
		fmt.Fprintf(w, `{"code":0,"data":%s}`, body)
	}))
	defer upstream.Close()
	c := validConfig().connectionConfig
	c.BaseURL = upstream.URL
	s := &server{client: upstream.Client()}
	rows := s.inspect(t.Context(), c, "serial", "S")
	if len(rows) != 4 || rows[1].State != "异常" || rows[3].State != "异常" {
		t.Fatalf("%+v", rows)
	}
	rows = s.inspect(t.Context(), c, "order", "NO")
	if len(rows) != 1 || rows[0].State != "待核查" {
		t.Fatalf("%+v", rows)
	}
}
