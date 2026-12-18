package gluecompare

import (
	"encoding/json"
	"fmt"
	"github.com/xuri/excelize/v2"
	"net/http"
	"net/url"
	"time"
)

// The browser sends data cells only. All labels and SN are written as text.
type workbookData struct {
	Stage  string
	Day    string
	Sheets []struct {
		Title string
		Rows  [][]any
	}
}

func excel(w http.ResponseWriter, r *http.Request) {
	var input workbookData
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&input) != nil || len(input.Sheets) < 1 || len(input.Sheets) > 8 {
		http.Error(w, "导出明细无效或超过 32 MB", 400)
		return
	}
	if _, err := time.Parse("2006-01-02", input.Day); err != nil {
		http.Error(w, "日期有误", 400)
		return
	}
	if input.Stage == "" {
		input.Stage = "胶合"
	}
	if !validStage(input.Stage) {
		http.Error(w, "工段无效", 400)
		return
	}
	file := excelize.NewFile()
	defer file.Close()
	head, err := file.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true, Color: "FFFFFF", Size: 11}, Fill: excelize.Fill{Type: "pattern", Color: []string{"126960"}, Pattern: 1}, Alignment: &excelize.Alignment{Vertical: "center"}})
	if err != nil {
		http.Error(w, "表头初始化失败", 500)
		return
	}
	for i, s := range input.Sheets {
		if len(s.Rows) < 1 || len(s.Rows[0]) < 1 || len(s.Rows[0]) > 30 || len(s.Rows) > 100001 {
			http.Error(w, "工作表超出范围", 400)
			return
		}
		if i == 0 {
			err = file.SetSheetName("Sheet1", s.Title)
		} else {
			_, err = file.NewSheet(s.Title)
		}
		if err != nil || file.GetSheetName(i) != s.Title {
			http.Error(w, "工作表名称无效", 400)
			return
		}
		widths := make([]float64, len(s.Rows[0]))
		for j, row := range s.Rows {
			if len(row) != len(widths) {
				http.Error(w, "导出列数不一致", 400)
				return
			}
			for k, v := range row {
				cell, _ := excelize.CoordinatesToCellName(k+1, j+1)
				switch val := v.(type) {
				case float64:
					err = file.SetCellFloat(s.Title, cell, val, -1, 64)
				case string:
					n := float64(4)
					for _, c := range val {
						if c > 127 {
							n += 2
						} else {
							n++
						}
					}
					if n > widths[k] {
						widths[k] = min(n, 72)
					}
					err = file.SetCellStr(s.Title, cell, val)
				case nil:
					continue
				default:
					http.Error(w, "仅支持数字和文本", 400)
					return
				}
				if err != nil {
					http.Error(w, "写入明细失败", 500)
					return
				}
			}
		}
		for k, width := range widths {
			col, _ := excelize.ColumnNumberToName(k + 1)
			file.SetColWidth(s.Title, col, col, max(width, 14))
		}
		last, _ := excelize.ColumnNumberToName(len(widths))
		file.SetCellStyle(s.Title, "A1", last+"1", head)
		file.SetRowHeight(s.Title, 1, 25)
		file.SetPanes(s.Title, &excelize.Panes{Freeze: true, YSplit: 1, XSplit: 1, TopLeftCell: "B2", ActivePane: "bottomRight"})
		if len(s.Rows) > 1 {
			file.AutoFilter(s.Title, fmt.Sprintf("A1:%s%d", last, len(s.Rows)), nil)
		}
	}
	buf, err := file.WriteToBuffer()
	if err != nil {
		http.Error(w, "生成工作簿失败", 500)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(input.Stage+"收拨核对_"+input.Day+".xlsx"))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}
