package gluecompare

import (
	"bytes"
	"encoding/json"
	"github.com/xuri/excelize/v2"
	"net/http/httptest"
	"testing"
)

func TestExportPreservesSerialAndText(t *testing.T) {
	in := map[string]any{"day": "2026-12-17", "sheets": []any{
		map[string]any{"title": "核对结果", "rows": [][]any{{"条码", "型号", "数量"}, {"00001234567890123456", "=A2", 3}}},
		map[string]any{"title": "单边明细", "rows": [][]any{{"条码"}}}}}
	raw, _ := json.Marshal(in)
	w := httptest.NewRecorder()
	excel(w, httptest.NewRequest("POST", "/excel", bytes.NewReader(raw)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	file, err := excelize.OpenReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if len(file.GetSheetList()) != 2 {
		t.Fatal("sheet count")
	}
	for k, want := range map[string]string{"A2": "00001234567890123456", "B2": "=A2", "C2": "3"} {
		v, err := file.GetCellValue("核对结果", k)
		if err != nil || v != want {
			t.Fatal(k, v, err)
		}
	}
	formula, _ := file.GetCellFormula("核对结果", "B2")
	if formula != "" {
		t.Fatal("text became formula")
	}
}
func TestReadModes(t *testing.T) {
	if valid("2026-02-29", "new", nil) || valid("2026-12-17", "board", nil) || !valid("2026-12-17", "new", nil) || valid("2026-12-17", "history", []string{"x\ny"}) || valid("2026-12-17", "probe", nil) || valid("2026-12-17", "new", []string{"000001"}) || !valid("2026-12-17", "history", []string{"000001"}) {
		t.Fatal("invalid request guard")
	}
}
