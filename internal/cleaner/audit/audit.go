package audit

// 执行流水：每做一次清理或撤销，就往 _data/audit.jsonl 追加一行。
//
// 备份目录里已经有 manifest.json，但它是「一次操作一个文件夹」，散在几十个目录里，
// 想回答「上个月谁把这个号段清空了」得挨个翻。这里用单文件按时间追加，
// 一行一次操作，既方便人看，也方便用 jq / Excel 直接分析。
//
// 只追加、不改写：审计文件被篡改就等于没审计，所以这里没有更新和删除接口。

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"sync"
	"time"
)

// Entry 是一次操作的完整画像。
type Entry struct {
	At            string `json:"at"`
	Op            string `json:"op"` // clean | undo | molding
	OpID          string `json:"opId,omitempty"`
	WoNo          string `json:"woNo,omitempty"`
	SegPrefix     string `json:"segPrefix,omitempty"`
	Operator      string `json:"operator,omitempty"`
	DelRows       int    `json:"delRows"`
	KeepRows      int    `json:"keepRows"`
	Steps         int    `json:"steps"`
	SerialBefore  string `json:"serialBefore,omitempty"`
	SerialAfter   string `json:"serialAfter,omitempty"`
	SeqBefore     string `json:"seqBefore,omitempty"`
	SeqAfter      string `json:"seqAfter,omitempty"`
	BackupDir     string `json:"backupDir,omitempty"`
	SerialNo      string `json:"serialNo,omitempty"`
	MaterialCode  string `json:"materialCode,omitempty"`
	TaskNo        string `json:"taskNo,omitempty"`
	MoldCode      string `json:"moldCode,omitempty"`
	EquipmentCode string `json:"equipmentCode,omitempty"`
	BindID        string `json:"bindId,omitempty"`
	RequestID     string `json:"requestId,omitempty"`
	Result        string `json:"result,omitempty"`
	Reported      bool   `json:"reported,omitempty"`
	Unbound       bool   `json:"unbound,omitempty"`
	DurMs         int64  `json:"durMs"`
	OK            bool   `json:"ok"`
	Error         string `json:"error,omitempty"`
}

var mu sync.Mutex

// Append 追加一条流水。失败不返回给用户：审计写不进去不该让已经成功的清理变成失败。
func Append(e Entry) error {
	if e.At == "" {
		e.At = time.Now().Format("2006-01-02 15:04:05")
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	b = append(b, '\n')

	mu.Lock()
	defer mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(appdata.AuditFile), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(appdata.AuditFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(b)
	return err
}

// Recent 倒序返回最近 n 条流水（最新的在前）。
func Recent(n int) ([]Entry, error) {
	return RecentMatching(n, nil)
}

func RecentMatching(n int, matches func(Entry) bool) ([]Entry, error) {
	if n <= 0 {
		n = 50
	}
	f, err := os.Open(appdata.AuditFile)
	if err != nil {
		if os.IsNotExist(err) {
			return []Entry{}, nil
		}
		return nil, err
	}
	defer f.Close()

	// 文件不会太大（一次操作一行），直接顺序读、只保留最后 n 条环形缓冲。
	buf := make([]Entry, 0, n)
	next := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var e Entry
		if json.Unmarshal(line, &e) != nil {
			continue // 坏行跳过：宁可少一条，不让整个面板打不开
		}
		if matches != nil && !matches(e) {
			continue
		}
		if len(buf) < n {
			buf = append(buf, e)
		} else {
			buf[next] = e
			next = (next + 1) % n
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	out := make([]Entry, len(buf))
	for i := range out {
		out[i] = buf[(next+len(buf)-1-i)%len(buf)]
	}
	return out, nil
}
