package backup

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/buildinfo"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/cleaner/util"
	"sort"
	"strings"
	"time"
)

// 备份清单（manifest.json）：记录每个 CSV 的行数/大小/校验值、表结构指纹与号段快照。
// 恢复前用它确认「备份是不是完整、有没有被改过」，所以和恢复逻辑放在同一个包。

const manifestName = "manifest.json"

type manifestFile struct {
	Key    string `json:"key"`
	Table  string `json:"table"`
	Rows   int    `json:"rows"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// counterSnap 记录「执行前」的计数器原值，恢复时按它还原。
type counterSnap struct {
	Table string `json:"table"`
	Key   string `json:"key"`
	Field string `json:"field"`
	Value string `json:"value"`
}

type backupManifest struct {
	Version   int               `json:"version"`
	Tool      string            `json:"tool"`
	CreatedAt string            `json:"createdAt"`
	Finished  bool              `json:"finished"` // 执行成功后置 true
	WoNo      string            `json:"woNo"`
	SegPrefix string            `json:"segPrefix"`
	DelRows   int               `json:"delRows"`
	KeepRows  int               `json:"keepRows,omitempty"`
	UpdSteps  int               `json:"updSteps,omitempty"`
	Counts    map[string]int    `json:"counts"`
	Files     []manifestFile    `json:"files"`
	Steps     []string          `json:"steps,omitempty"`
	Extra     map[string]string `json:"extra,omitempty"`

	// 审计与恢复校验用：操作 ID、来源计划、操作员、表结构指纹、计数器原值。
	OpID       string            `json:"opId,omitempty"`
	PlanID     string            `json:"planId,omitempty"`
	Operator   string            `json:"operator,omitempty"`
	SchemaHash map[string]string `json:"schemaHash,omitempty"`
	Counters   []counterSnap     `json:"counters,omitempty"`
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// csvRowCount 数 CSV 的数据行（不含表头）。
func csvRowCount(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	n := 0
	for {
		_, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		n++
	}
	if n > 0 {
		n-- // 去掉表头
	}
	return n, nil
}

// BuildManifest 扫描备份目录里的 CSV，生成带指纹的清单。
func BuildManifest(dir string, woNo, segPrefix string, counts map[string]int) (*backupManifest, error) {
	m := &backupManifest{
		Version:   2,
		Tool:      "mes-barcode-cleaner " + buildinfo.VersionLabel(),
		CreatedAt: time.Now().Format("2006-01-02 15:04:05"),
		WoNo:      woNo,
		SegPrefix: segPrefix,
		Counts:    counts,
	}
	keys := make([]string, 0, len(model.BackupTargets))
	for k := range model.BackupTargets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		path := filepath.Join(dir, k+".csv")
		if _, err := os.Stat(path); err != nil {
			continue
		}
		sum, size, err := fileSHA256(path)
		if err != nil {
			return nil, fmt.Errorf("计算 %s 指纹失败：%w", k+".csv", err)
		}
		rows, err := csvRowCount(path)
		if err != nil {
			return nil, fmt.Errorf("统计 %s 行数失败：%w", k+".csv", err)
		}
		m.Files = append(m.Files, manifestFile{
			Key: k, Table: model.BackupTargets[k].Table, Rows: rows, Bytes: size, SHA256: sum,
		})
	}
	return m, nil
}

// CounterSnapshots 从只读结果里取「执行前」的计数值，写进 manifest。
// 恢复时按这份原值还原，不再依赖 CSV 现算 —— CSV 是给人看的，清单才是给程序校验的。
func CounterSnapshots(p model.Params, sels []model.SelectResult) []counterSnap {
	var out []counterSnap
	if s6 := model.FindSel(sels, "S6"); s6 != nil {
		ci := model.ColIndex(s6.Cols)
		for _, row := range s6.Rows {
			wo := model.Cell(row, ci, "wo_no")
			if wo == "" {
				wo = p.WoNo
			}
			out = append(out, counterSnap{Table: "pmc_wo", Key: wo, Field: "serial_count", Value: model.Cell(row, ci, "serial_count")})
		}
	}
	if s7 := model.FindSel(sels, "S7"); s7 != nil {
		ci := model.ColIndex(s7.Cols)
		for _, row := range s7.Rows {
			id := model.Cell(row, ci, "id")
			seg := model.Cell(row, ci, "seg_merge")
			out = append(out, counterSnap{Table: "sys_code_seq", Key: "id=" + id + "（" + seg + "）", Field: "current_seq", Value: model.Cell(row, ci, "current_seq")})
		}
	}
	return out
}

func WriteManifest(dir string, m *backupManifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, manifestName+".tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, manifestName))
}

func readManifest(dir string) (*backupManifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return nil, err
	}
	var m backupManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// verifyManifest 校验备份是否被改动过。
// 返回值：清单（可能为 nil）、警告（不影响恢复）、错误（必须拒绝恢复）。
func verifyManifest(dir string) (*backupManifest, []string, error) {
	m, err := readManifest(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, []string{"这个备份目录没有 manifest.json（可能是旧版本产生的），本次跳过完整性校验。"}, nil
		}
		return nil, nil, fmt.Errorf("读取 manifest.json 失败：%w", err)
	}
	var problems []string
	for _, f := range m.Files {
		path := filepath.Join(dir, f.Key+".csv")
		sum, size, err := fileSHA256(path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s.csv 读不出来（%v）", f.Key, err))
			continue
		}
		if size != f.Bytes {
			problems = append(problems, fmt.Sprintf("%s.csv 大小变了：备份时 %d 字节，现在 %d 字节", f.Key, f.Bytes, size))
			continue
		}
		if !strings.EqualFold(sum, f.SHA256) {
			problems = append(problems, fmt.Sprintf("%s.csv 内容指纹不一致（文件被改动过）", f.Key))
			continue
		}
		if rows, err := csvRowCount(path); err == nil && rows != f.Rows {
			problems = append(problems, fmt.Sprintf("%s.csv 行数变了：备份时 %d 行，现在 %d 行", f.Key, f.Rows, rows))
		}
	}
	if len(problems) > 0 {
		return m, nil, fmt.Errorf("备份完整性校验未通过，已拒绝恢复：\n· %s", strings.Join(problems, "\n· "))
	}
	var warns []string
	if !m.Finished {
		warns = append(warns, "这份备份记录显示它对应的那次执行没有正常结束（可能中途失败并回滚），恢复前请再看一眼要插回的内容。")
	}
	if m.CreatedAt != "" {
		warns = append(warns, fmt.Sprintf("备份生成于 %s（工单 %s，号段 %s）。", m.CreatedAt, m.WoNo, util.StringOr(m.SegPrefix, "未选")))
	}
	return m, warns, nil
}
