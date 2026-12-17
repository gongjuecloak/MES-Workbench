// Package model 存放跨包共享的数据结构。
//
// 这里只有「数据形状」，不含任何业务逻辑或 SQL —— 目的是让 barcode / backup /
// molding / httpapi 这些包都能引用同一份类型，而不必互相 import。
package model

// Params 收集一次清理任务的全部可配置输入（CLI flag 与网页表单最终都归一到它）。
type Params struct {
	DSN            string
	WoNo           string
	WoNoSerial     string
	BusinessNo     string
	SerialPrefix   string
	SerialCol      string
	SegPrefix      string // 选定号段的条码前缀（如 2392A595ABGF）：删除必须限定在此前缀内，否则会误删同工单其它号段
	SegMergePrefix string
	SegMergeExact  string // 从工单自动抓到的完整 seg_merge（精确匹配，优先于 prefix）
	SegSeqID       int64  // sys_code_seq.id（最精确，优先于 SegMergeExact）
	NewSerialCount int
	NewCurrentSeq  string
	DelPrintLog    bool // 是否同时删除 mes_label_print_log 的打印记录（默认不删，只查）
	BackupDir      string
	NoBackup       bool
	SampleLimit    int
	PrintPlan      bool
}

// Op 表示一条操作（只读查询 / 删除 / 更新）。
type Op struct {
	Key   string
	Label string
	Kind  string
	SQL   string
	Args  []any
}

// SelectResult 是一条只读查询的结果集。
type SelectResult struct {
	Key   string     `json:"key"`
	Label string     `json:"label"`
	Cols  []string   `json:"cols"`
	Rows  [][]string `json:"rows"`
	Count int        `json:"count"`
}

// PlanItem 是待执行的变更语句（带估算影响行数）。
type PlanItem struct {
	Seq      int    `json:"seq"`
	Key      string `json:"key"`
	Label    string `json:"label"`
	SQL      string `json:"sql"`
	Args     []any  `json:"args"`
	EstCount int    `json:"estCount"`
}

// CodeSeqRow 是 sys_code_seq 中的一条号段计数记录。
type CodeSeqRow struct {
	ID         int64  `json:"id"`
	SegMerge   string `json:"segMerge"`
	CurrentSeq int64  `json:"currentSeq"`
}

// SegSource 表示某个号段在某张表里命中多少条记录，便于判断该改哪个。
type SegSource struct {
	Table string `json:"table"`
	Rows  int    `json:"rows"`
}

// SegCandidate 是从工单流水号解析出的一个号段，以及它对应的计数器记录。
type SegCandidate struct {
	Prefix   string       `json:"prefix"`
	Sources  []SegSource  `json:"sources"`
	Samples  []string     `json:"samples"`
	CodeSeqs []CodeSeqRow `json:"codeSeqs"`
}

// DetectResp 是「按工单号自动识别号段」的响应。
type DetectResp struct {
	WorkOrder string         `json:"workOrder"`
	Segments  []SegCandidate `json:"segments"`
	Warnings  []string       `json:"warnings"`
}

// APIParams 是网页提交的参数。
type APIParams struct {
	// UseSaved 表示前端没有（也不该有）连接信息，请后端整份用已保存配置。
	UseSaved       bool   `json:"useSaved"`
	DSN            string `json:"dsn"`
	Host           string `json:"host"`
	Port           string `json:"port"`
	User           string `json:"user"`
	Password       string `json:"password"`
	Database       string `json:"database"`
	SSLMode        string `json:"sslmode"`
	SSHHost        string `json:"sshHost"`
	SSHPort        string `json:"sshPort"`
	SSHUser        string `json:"sshUser"`
	SSHPassword    string `json:"sshPassword"`
	SSHKeyFile     string `json:"sshKeyFile"`
	WoNo           string `json:"woNo"`
	WoNoSerial     string `json:"woNoSerial"`
	BusinessNo     string `json:"businessNo"`
	SerialPrefix   string `json:"serialPrefix"`
	SegMergePrefix string `json:"segMergePrefix"`
	SegPrefix      string `json:"segPrefix"`
	SegMergeExact  string `json:"segMergeExact"`
	SegSeqID       int64  `json:"segSeqId"`
	SerialCount    int    `json:"serialCount"`
	CurrentSeq     string `json:"currentSeq"`
	SerialCol      string `json:"serialCol"`
	DelPrintLog    bool   `json:"delPrintLog"`
}

// backupTarget 说明备份 CSV 的 key 对应哪张表、用哪个列解析号段、以及恢复方式。
type backupTarget struct {
	Table  string
	Serial string
	Kind   string
}

// BackupTargets 是全部备份目标。key 与只读查询的 S* 编号一致。
// S1 与 S2 同为 sys_label_print_record（S1 是 S2 的子集），恢复时按 (表,id) 去重合并，
// 避免同一行被插入两次。
var BackupTargets = map[string]backupTarget{
	"S1": {"sys_label_print_record", "serial_number", "insert"},
	"S2": {"sys_label_print_record", "serial_number", "insert"},
	"S3": {"mes_serial_no_flow", "serial_no", "insert"},
	"S4": {"mes_serial_no", "serial_no", "insert"},
	"S5": {"mes_serial_no", "serial_no", "insert"},
	"S6": {"pmc_wo", "", "update"},
	"S7": {"sys_code_seq", "", "update"},
	// 打印记录按「起始流水号」归号段，恢复时才能按号段勾选还原。
	"S9": {"mes_label_print_log", "start_serial_no", "insert"},
}
