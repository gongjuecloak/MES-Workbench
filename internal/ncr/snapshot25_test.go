package ncr

import (
	"github.com/xuri/excelize/v2"
	"net/http/httptest"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"testing"
)

func TestSnapshot25(t *testing.T) {
	cfg := smomauth.Config{Account: "alice"}
	id := saveSnapshot(barcodeStatus{Barcode: "ABC123", measureID: "44"}, cfg)
	if _, ok := takeSnapshot(id, "ABC123", smomauth.Config{Account: "bob"}); ok {
		t.Fatal("account mismatch")
	}
	if _, ok := takeSnapshot(id, "ABC124", cfg); ok {
		t.Fatal("wrong code")
	}
	if s, ok := takeSnapshot(id, "ABC123", cfg); !ok || s.id != "44" {
		t.Fatal("target")
	}
	if _, ok := takeSnapshot(id, "ABC123", cfg); ok {
		t.Fatal("replay")
	}
}
func TestExport25(t *testing.T) {
	w := httptest.NewRecorder()
	export25(w, httptest.NewRequest("POST", "/", strings.NewReader(`[["a","b","c","d","e","f","g"],["001","","","","","ok","=123"]]`)))
	f, e := excelize.OpenReader(w.Body)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if v, _ := f.GetCellValue("核对依据", "C2"); v != "=123" {
		t.Fatal(v)
	}
}
