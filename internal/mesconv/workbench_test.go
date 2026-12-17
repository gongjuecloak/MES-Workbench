package mesconv

import (
	"bytes"
	"encoding/json"
	"github.com/xuri/excelize/v2"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkbenchConversions(t *testing.T) {
	old, logs, out := exeDirOverride, workbenchLogs, workbenchOutput
	defer func() { exeDirOverride, workbenchLogs, workbenchOutput = old, logs, out }()
	root := t.TempDir()
	mux := http.StripPrefix("/mesconv", Handler(root))
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/mesconv"+path, nil))
		return w
	}
	for _, path := range []string{"/", "/api/config", "/api/orders/config", "/api/bom/config", "/api/stats"} {
		if w := get(path); w.Code != 200 || w.Body.Len() == 0 {
			t.Fatalf("%s %d", path, w.Code)
		}
	}
	for _, tc := range []struct {
		path, field  string
		head, values []string
	}{
		{"", "source", []string{"MB001", "MB002", "MB003", "MB004", "MB005"}, []string{"P001", "Test", "ABC", "PCS", "01"}},
		{"/orders", "order", []string{"訂單單號", "品號", "訂單數量", "交貨日期", "單價", "幣別"}, []string{"SO001", "P001", "5", "2026-12-20", "10", "USD"}},
		{"/bom", "source", []string{"主件品号", "主件品名", "", "项次", "子件品号", "", "", "单位", "", "组成用量", "底数", "损耗率"}, []string{"P001", "Product", "", "1", "C001", "", "", "PCS", "", "2", "1", "0"}},
	} {
		t.Run("convert"+tc.path, func(t *testing.T) {
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			add := func(key string, head, row []string) {
				book := excelize.NewFile()
				defer book.Close()
				sheet := book.GetSheetName(0)
				book.SetSheetRow(sheet, "A1", &head)
				book.SetSheetRow(sheet, "A2", &row)
				part, _ := mw.CreateFormFile(key, key+".xlsx")
				if err := book.Write(part); err != nil {
					t.Fatal(err)
				}
			}
			add(tc.field, tc.head, tc.values)
			if tc.path == "/orders" {
				add("work", []string{"製令編號", "產品品號", "預計產量", "生產線別", "預計開工日"}, []string{"WO001", "P001", "5", "L1", "2026-12-18"})
			}
			mw.Close()
			r := httptest.NewRequest("POST", "/mesconv/api"+tc.path+"/convert", &buf)
			r.Header.Set("Content-Type", mw.FormDataContentType())
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			var result struct {
				OK          bool
				File, Error string
				Report      string `json:"report_id"`
			}
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || !result.OK || result.File == "" {
				t.Fatalf("conversion failure %.450s", w.Body.String())
			}
			dl := get("/download?file=" + result.File)
			book, err := excelize.OpenReader(dl.Body)
			if err != nil {
				t.Fatal(err)
			}
			defer book.Close()
			expected := map[string]map[string]string{
				"":        {"物料档案": "P001"},
				"/orders": {"销售订单主表": "SO001", "销售订单明细": "SO001", "工单": "WO001"},
				"/bom":    {"BOM主表": "P001", "BOM明细": "P001"},
			}[tc.path]
			if len(expected) == 0 || len(book.GetSheetList()) != len(expected) {
				t.Fatalf("unexpected sheets %v", book.GetSheetList())
			}
			for sheet, code := range expected {
				rows, err := book.GetRows(sheet)
				if err != nil || len(rows) < 2 {
					t.Fatalf("%s empty: %v", sheet, err)
				}
				if len(rows[1]) == 0 || rows[1][0] != code {
					t.Fatalf("%s expected %s, got %v", sheet, code, rows[1])
				}
			}
			if !strings.Contains(get("/api"+tc.path+"/history").Body.String(), result.File) {
				t.Fatal("missing history")
			}
			if result.Report == "" || get("/api/report?id="+result.Report).Code != 200 {
				t.Fatal("missing report")
			}
			if _, err = os.Stat(filepath.Join(root, "exports", "mesconv", result.File)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
