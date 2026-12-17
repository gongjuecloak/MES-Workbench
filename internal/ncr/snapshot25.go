package ncr

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/xuri/excelize/v2"
	"net/http"
	"smom-helper-workbench/internal/smomauth"
	"sync"
	"time"
)

type snapshot25 struct {
	row   barcodeStatus
	id    string
	owner [32]byte
	until time.Time
}

var snapshots = map[string]snapshot25{}
var snapMu sync.Mutex

func owner25(cfg smomauth.Config) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%q|%v|%q|%q", cfg.BaseURL, cfg.TenantID, cfg.Account, cfg.Token)))
}
func saveSnapshot(row barcodeStatus, cfg smomauth.Config) string {
	var key [20]byte
	if _, err := rand.Read(key[:]); err != nil {
		return ""
	}
	id := fmt.Sprintf("%x", key)
	snapMu.Lock()
	defer snapMu.Unlock()
	now := time.Now()
	if len(snapshots) >= 10000 {
		for k, s := range snapshots {
			if now.After(s.until) {
				delete(snapshots, k)
			}
		}
		if len(snapshots) >= 10000 {
			return ""
		}
	}
	snapshots[id] = snapshot25{row, row.measureID, owner25(cfg), now.Add(10 * time.Minute)}
	return id
}
func takeSnapshot(key, code string, cfg smomauth.Config) (snapshot25, bool) {
	snapMu.Lock()
	defer snapMu.Unlock()
	s, ok := snapshots[key]
	if !ok || s.owner != owner25(cfg) || s.row.Barcode != code || time.Now().After(s.until) {
		return snapshot25{}, false
	}
	delete(snapshots, key)
	return s, true
}
func export25(w http.ResponseWriter, r *http.Request) {
	var data [][]string
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&data) != nil || len(data) < 2 || len(data) > 10001 {
		http.Error(w, "invalid rows", 400)
		return
	}
	f := excelize.NewFile()
	defer f.Close()
	f.SetSheetName("Sheet1", "条码明细")
	f.NewSheet("核对依据")
	for i, row := range data {
		if len(row) < 7 || len(row) > 32 {
			http.Error(w, "invalid columns", 400)
			return
		}
		for j, v := range row {
			cell, _ := excelize.CoordinatesToCellName(j+1, i+1)
			if err := f.SetCellStr("条码明细", cell, v); err != nil {
				http.Error(w, "export failed", 500)
				return
			}
		}
		for j, col := range []int{0, 5, 6} {
			cell, _ := excelize.CoordinatesToCellName(j+1, i+1)
			f.SetCellStr("核对依据", cell, row[col])
		}
	}
	f.SetColWidth("条码明细", "A", "P", 24)
	f.SetColWidth("核对依据", "A", "A", 26)
	f.SetColWidth("核对依据", "B", "C", 75)
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", "attachment; filename=Fast25.xlsx")
	f.Write(w)
}
