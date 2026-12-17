package backup

// 备份目录的读取与展示：CSV 装载、按号段归组、恢复分组。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/barcode"
	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"sort"
	"strconv"
	"strings"

	"encoding/csv"
	"net/http"
	"path/filepath"

	"github.com/jackc/pgx/v5"
)

// loadBackupCSV 读取备份目录里的一个 CSV，返回表头与数据行。
func loadBackupCSV(path string) ([]string, [][]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	all, err := r.ReadAll()
	if err != nil {
		return nil, nil, err
	}
	if len(all) == 0 {
		return nil, nil, nil
	}
	return all[0], all[1:], nil
}

// stampFromDir 把 backup-20261026-152222 转成可读时间 2026-10-26 15:22:22。
func stampFromDir(name string) string {
	i := strings.Index(name, "-20")
	if i < 0 {
		return name
	}
	s := name[i+1:]
	if len(s) >= 15 {
		return fmt.Sprintf("%s-%s-%s %s:%s:%s", s[0:4], s[4:6], s[6:8], s[9:11], s[11:13], s[13:15])
	}
	return name
}

type backupFileInfo struct {
	Key   string `json:"key"`
	Table string `json:"table"`
	Kind  string `json:"kind"`
	Rows  int    `json:"rows"`
}

type backupInfo struct {
	Dir     string           `json:"dir"`
	Stamp   string           `json:"stamp"`
	Files   []backupFileInfo `json:"files"`
	InsRows int              `json:"insRows"`
	// manifest 信息：用来区分「执行成功的那次」和「中途失败回滚的那次」。
	HasManifest bool   `json:"hasManifest"`
	Finished    bool   `json:"finished"`
	WoNo        string `json:"woNo"`
	SegPrefix   string `json:"segPrefix"`
	DelRows     int    `json:"delRows"`
	CreatedAt   string `json:"createdAt"`
	OpID        string `json:"opId"`
	PlanID      string `json:"planId"`
	Operator    string `json:"operator"`
	KeepRows    int    `json:"keepRows"`
	UpdSteps    int    `json:"updSteps"`
	Version     int    `json:"manifestVersion"`
	HasSchema   bool   `json:"hasSchema"`
}

// listBackups 扫描 backups/ 目录，列出所有可用于回滚的备份（时间倒序）。
func listBackups() []backupInfo {
	entries, err := os.ReadDir(appdata.DirBackups)
	if err != nil {
		return nil
	}
	var out []backupInfo
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		bi := backupInfo{Dir: name, Stamp: stampFromDir(name)}
		for _, k := range []string{"S1", "S2", "S3", "S4", "S5", "S6", "S7", "S9"} {
			tgt := model.BackupTargets[k]
			cols, rows, err := loadBackupCSV(filepath.Join(appdata.DirBackups, name, k+".csv"))
			if err != nil || len(cols) == 0 {
				continue
			}
			bi.Files = append(bi.Files, backupFileInfo{Key: k, Table: tgt.Table, Kind: tgt.Kind, Rows: len(rows)})
		}
		if len(bi.Files) == 0 {
			continue
		}
		// 行数按 (表,id) 去重后统计：S1 是 S2 的子集，直接累加会虚高。
		if entries, err := loadBackupEntries(filepath.Join(appdata.DirBackups, name)); err == nil {
			bi.InsRows = len(entries)
		}
		if m, err := readManifest(filepath.Join(appdata.DirBackups, name)); err == nil {
			bi.HasManifest = true
			bi.Finished = m.Finished
			bi.WoNo = m.WoNo
			bi.SegPrefix = m.SegPrefix
			bi.DelRows = m.DelRows
			bi.CreatedAt = m.CreatedAt
			bi.OpID = m.OpID
			bi.PlanID = m.PlanID
			bi.Operator = m.Operator
			bi.KeepRows = m.KeepRows
			bi.UpdSteps = m.UpdSteps
			bi.Version = m.Version
			bi.HasSchema = len(m.SchemaHash) > 0
		}
		out = append(out, bi)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir > out[j].Dir })
	return out
}

func HandleBackups(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 GET"})
		return
	}
	list := listBackups()
	logx.LogInfo("查看备份列表，共 %d 个备份目录", len(list))
	util.WriteJSON(w, 200, map[string]any{"backups": list})
}

// rbEntry 是备份里的一条待恢复行，附带它所属的号段前缀。
type rbEntry struct {
	Table  string
	Cols   []string
	Row    []string
	Seg    string
	ID     string
	Serial string
}

// loadBackupEntries 把备份目录里 insert 类行按 (表,id) 去重合并 —— S1/S2 会对同一行重复记录。
func loadBackupEntries(dir string) ([]rbEntry, error) {
	seen := map[string]bool{}
	var out []rbEntry
	for _, k := range []string{"S1", "S2", "S3", "S4", "S5", "S9"} {
		tgt := model.BackupTargets[k]
		cols, rows, err := loadBackupCSV(filepath.Join(dir, k+".csv"))
		if err != nil || len(cols) == 0 {
			continue
		}
		idIdx, serIdx := -1, -1
		for i, c := range cols {
			if c == "id" {
				idIdx = i
			}
			if c == tgt.Serial {
				serIdx = i
			}
		}
		if idIdx < 0 {
			continue
		}
		for _, row := range rows {
			if len(row) != len(cols) {
				continue
			}
			id := row[idIdx]
			key := tgt.Table + "|" + id
			if seen[key] {
				continue
			}
			seen[key] = true
			seg := ""
			serial := ""
			if serIdx >= 0 && serIdx < len(row) {
				serial = row[serIdx]
				seg = barcode.ParseSegmentPrefix(serial)
			}
			out = append(out, rbEntry{Table: tgt.Table, Cols: cols, Row: row, Seg: seg, ID: id, Serial: serial})
		}
	}
	return out, nil
}

type rbGroup struct {
	Table   string   `json:"table"`
	Seg     string   `json:"seg"`
	Rows    int      `json:"rows"`
	Exists  int      `json:"exists"`
	Samples []string `json:"samples"`
}

type rbCounter struct {
	Table  string `json:"table"`
	Key    string `json:"key"`
	Field  string `json:"field"`
	OldVal string `json:"oldVal"`
}

// existingIDs 查询这些 id 在库里是否已存在（存在说明无需恢复）。
func existingIDs(ctx context.Context, conn *pgx.Conn, table string, ids []string) map[string]bool {
	res := map[string]bool{}
	var nums []int64
	for _, s := range ids {
		if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			nums = append(nums, n)
		}
	}
	if len(nums) == 0 {
		return res
	}
	rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT id FROM %s WHERE id = ANY($1)`, barcode.QuoteTable(table)), nums)
	if err != nil {
		return res
	}
	defer rows.Close()
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err == nil {
			res[strconv.FormatInt(n, 10)] = true
		}
	}
	return res
}

// loadCounters 读出备份里记录的「执行前」计数值，用于还原。
// 优先用 manifest 里的 counters（v2 起由后端记录，带 key/field，不会被 CSV 顺序影响）；
// 旧备份没有这一段，退回读 S6/S7.csv。
func loadCounters(dir string) []rbCounter {
	if m, err := readManifest(dir); err == nil && len(m.Counters) > 0 {
		out := make([]rbCounter, 0, len(m.Counters))
		for _, c := range m.Counters {
			out = append(out, rbCounter{Table: c.Table, Key: c.Key, Field: c.Field, OldVal: c.Value})
		}
		return out
	}
	var out []rbCounter
	if cols, rows, err := loadBackupCSV(filepath.Join(dir, "S6.csv")); err == nil {
		for _, row := range rows {
			if len(row) != len(cols) {
				continue
			}
			m := map[string]string{}
			for i, c := range cols {
				m[c] = row[i]
			}
			out = append(out, rbCounter{Table: "pmc_wo", Key: m["wo_no"], Field: "serial_count", OldVal: m["serial_count"]})
		}
	}
	if cols, rows, err := loadBackupCSV(filepath.Join(dir, "S7.csv")); err == nil {
		for _, row := range rows {
			if len(row) != len(cols) {
				continue
			}
			m := map[string]string{}
			for i, c := range cols {
				m[c] = row[i]
			}
			out = append(out, rbCounter{Table: "sys_code_seq", Key: fmt.Sprintf("id=%s（%s）", m["id"], m["seg_merge"]), Field: "current_seq", OldVal: m["current_seq"]})
		}
	}
	return out
}

// safeBackupDir 只允许 backups/ 下的一级目录名，防止目录穿越读到任意文件。
func safeBackupDir(dir string) (string, error) {
	base := filepath.Base(strings.TrimSpace(dir))
	if base == "" || base == "." || base == ".." {
		return "", errors.New("备份目录无效")
	}
	full := filepath.Join(appdata.DirBackups, base)
	if st, err := os.Stat(full); err != nil || !st.IsDir() {
		return "", fmt.Errorf("备份目录不存在: %s", base)
	}
	return full, nil
}

func segOrBare(seg string) string {
	if seg == "" {
		return "（无法识别号段）"
	}
	return seg
}
