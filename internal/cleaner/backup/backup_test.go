package backup

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"smom-helper-workbench/internal/cleaner/appdata"
	"strings"
	"testing"
)

// 说明：这些用例只验证「不碰数据库」的纯逻辑（备份解析、去重、号段分组、CSV 生成）。
// 真正写库的 COPY / INSERT 需要连库，由 UI 上的「检查可恢复范围」做只读核对。
//
// 仓库只存源码：备份目录里的 CSV 是真实条码与工单，不入库。
// 所以这些用例改成「本机有历史备份就跑，没有就跳过」，clone 下来 go test 依然全绿。

// sampleBackup 是本机真实执行留下的备份目录（跟着 appdata.DirBackups 走，路径改动不会让测试失效）。
func sampleBackup() string {
	return filepath.Join(appdata.DirBackups, "backup-20261026-152222")
}

// needSampleBackup 在没有本机备份样例时跳过用例，而不是判失败。
func needSampleBackup(t *testing.T) {
	t.Helper()
	if st, err := os.Stat(sampleBackup()); err != nil || !st.IsDir() {
		t.Skipf("跳过：本机没有备份样例 %s（仓库只存源码，备份数据不入库）", sampleBackup())
	}
}

func TestLoadBackupEntriesDedup(t *testing.T) {
	needSampleBackup(t)
	entries, err := loadBackupEntries(sampleBackup())
	if err != nil {
		t.Fatalf("读取备份失败: %v", err)
	}
	// S1..S5 原始共 16 行，S1 是 S2 的子集、S5 是 S4 的子集 → 去重后应为 12 行
	if len(entries) != 12 {
		t.Fatalf("去重后行数 = %d，期望 12", len(entries))
	}
	seen := map[string]bool{}
	for _, e := range entries {
		k := e.Table + "|" + e.ID
		if seen[k] {
			t.Fatalf("重复行未去重: %s", k)
		}
		seen[k] = true
	}
	// 两张号段各 6 行（3 张表 × 2 条条码）
	bySeg := map[string]int{}
	for _, e := range entries {
		bySeg[e.Seg]++
	}
	if bySeg["2494A450V1LS"] != 6 || bySeg["2494A460V1LS"] != 6 {
		t.Fatalf("号段分组不对: %v", bySeg)
	}
}

func TestLoadBackupEntriesColumnLen(t *testing.T) {
	needSampleBackup(t)
	entries, err := loadBackupEntries(sampleBackup())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if len(e.Row) != len(e.Cols) {
			t.Fatalf("%s id=%s 列数不匹配: row=%d cols=%d", e.Table, e.ID, len(e.Row), len(e.Cols))
		}
	}
}

func TestLoadCounters(t *testing.T) {
	needSampleBackup(t)
	cs := loadCounters(sampleBackup())
	if len(cs) != 2 {
		t.Fatalf("计数值条数 = %d，期望 2", len(cs))
	}
	got := map[string]string{}
	for _, c := range cs {
		got[c.Table] = c.OldVal
	}
	if got["pmc_wo"] != "4" {
		t.Errorf("pmc_wo.serial_count 旧值 = %q，期望 4", got["pmc_wo"])
	}
	if got["sys_code_seq"] != "2" {
		t.Errorf("sys_code_seq.current_seq 旧值 = %q，期望 2", got["sys_code_seq"])
	}
}

func TestListBackups(t *testing.T) {
	list := listBackups()
	if len(list) < 2 {
		t.Skipf("跳过：本机 backups/ 里不足 2 份样例（仓库只存源码，备份数据不入库）")
	}
	// 应按时间倒序
	if list[0].Dir < list[1].Dir {
		t.Errorf("未按时间倒序: %s, %s", list[0].Dir, list[1].Dir)
	}
	if list[0].InsRows != 12 {
		t.Errorf("去重行数 = %d，期望 12（不应把 S1/S5 的重复计入）", list[0].InsRows)
	}
	if list[0].Stamp == "" || list[0].Stamp[4] != '-' {
		t.Errorf("时间戳格式不对: %q", list[0].Stamp)
	}
}

// 备份里 label_data 是带双引号逗号的 JSON，必须能被原样往返，否则恢复会错列。
// 注意必须按表分别往返：三张表的列数不同，混在一起读会被当成同一张表的行。
func TestRestoreCSVRoundTrip(t *testing.T) {
	needSampleBackup(t)
	entries, err := loadBackupEntries(sampleBackup())
	if err != nil {
		t.Fatal(err)
	}
	byTable := map[string][]rbEntry{}
	var order []string
	for _, e := range entries {
		if _, ok := byTable[e.Table]; !ok {
			order = append(order, e.Table)
		}
		byTable[e.Table] = append(byTable[e.Table], e)
	}
	if len(order) != 3 {
		t.Fatalf("表数 = %d，期望 3", len(order))
	}
	for _, tbl := range order {
		rows := byTable[tbl]
		var buf bytes.Buffer
		cw := csv.NewWriter(&buf)
		for _, e := range rows {
			if err := cw.Write(e.Row); err != nil {
				t.Fatal(err)
			}
		}
		cw.Flush()
		back, err := csv.NewReader(&buf).ReadAll()
		if err != nil {
			t.Fatalf("%s 回读失败: %v", tbl, err)
		}
		if len(back) != len(rows) {
			t.Fatalf("%s 往返行数 = %d，期望 %d", tbl, len(back), len(rows))
		}
		for i := range back {
			if len(back[i]) != len(rows[i].Row) {
				t.Fatalf("%s 第 %d 行列数变了: %d vs %d", tbl, i, len(back[i]), len(rows[i].Row))
			}
			for j := range back[i] {
				if back[i][j] != rows[i].Row[j] {
					t.Fatalf("%s 第 %d 行第 %d 列内容变了", tbl, i, j)
				}
			}
		}
	}
}

func TestSafeBackupDir(t *testing.T) {
	if _, err := safeBackupDir("../../etc"); err == nil {
		t.Error("目录穿越未被拦截")
	}
	// 合法目录这条只在样例存在时验证，否则 safeBackupDir 会因目录不存在而拒绝。
	if st, err := os.Stat(sampleBackup()); err == nil && st.IsDir() {
		if _, err := safeBackupDir(filepath.Base(sampleBackup())); err != nil {
			t.Errorf("合法目录被拒: %v", err)
		}
	}
}

func TestStampFromDir(t *testing.T) {
	if got := stampFromDir("backup-20261026-152222"); got != "2026-10-26 15:22:22" {
		t.Errorf("stampFromDir = %q", got)
	}
	if got := stampFromDir("pre-rollback-20261026-152001"); got != "2026-10-26 15:20:01" {
		t.Errorf("pre-rollback stampFromDir = %q", got)
	}
}

// ---- 以下用例原属 barcode 包，重构后备份清单/撤销属于 backup 域，随实现一起迁过来 ----
func TestManifestRoundTripAndVerify(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "S2.csv"), []byte("id,serial_number\n1,ABC\n2,DEF\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := BuildManifest(dir, "W1", "SEG", map[string]int{"S2": 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files) != 1 || m.Files[0].Rows != 2 {
		t.Fatalf("manifest files = %+v", m.Files)
	}
	if err := WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}

	got, warns, err := verifyManifest(dir)
	if err != nil {
		t.Fatalf("刚写好的备份不该校验失败: %v", err)
	}
	if got == nil || got.Files[0].SHA256 == "" {
		t.Fatal("manifest 未读回或缺少指纹")
	}
	if len(warns) == 0 {
		t.Error("尚未标记 finished 的备份应给出提示")
	}

	// 改动一个字节：必须被指纹抓出来
	if err := os.WriteFile(filepath.Join(dir, "S2.csv"), []byte("id,serial_number\n1,ABX\n2,DEF\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := verifyManifest(dir); err == nil {
		t.Fatal("内容被改动却通过了校验")
	}
}

func TestVerifyManifestMissingIsSoft(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "S2.csv"), []byte("id\n1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, warns, err := verifyManifest(dir)
	if err != nil {
		t.Fatalf("旧备份没有 manifest 不该直接拒绝: %v", err)
	}
	if m != nil {
		t.Error("没有 manifest 时应返回 nil")
	}
	if len(warns) == 0 {
		t.Error("应提示跳过完整性校验")
	}
}

func TestManifestFinishedFlag(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "S3.csv"), []byte("id,serial_no\n1,X\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ := BuildManifest(dir, "W1", "SEG", nil)
	if m.Finished {
		t.Fatal("刚建好的清单不应标为已完成")
	}
	m.Finished = true
	if err := WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	got, warns, err := verifyManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Finished {
		t.Error("finished 标记未持久化")
	}
	for _, w := range warns {
		if strings.Contains(w, "没有正常结束") {
			t.Error("已完成的一次不该再提示中途失败")
		}
	}
}

func TestLatestUndoablePrefersNewestFinished(t *testing.T) {
	oldBackups := appdata.DirBackups
	defer func() { appdata.DirBackups = oldBackups }()
	appdata.DirBackups = t.TempDir()

	mk := func(name string, finished bool) {
		d := filepath.Join(appdata.DirBackups, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(d, "S2.csv"), []byte("id\n1\n"), 0o644)
		m, _ := BuildManifest(d, "W", "S", nil)
		m.Finished = finished
		_ = WriteManifest(d, m)
	}
	mk("backup-20261001-100000", true)
	mk("backup-20261002-100000", false) // 最近一次但失败了，不该被撤销
	mk("pre-rollback-20261003-100000", true)

	name, m := latestUndoable()
	if name != "backup-20261001-100000" {
		t.Fatalf("latestUndoable = %q, want 最早那次成功的备份", name)
	}
	if m == nil {
		t.Fatal("应同时返回 manifest")
	}
}
func TestCounterIDParse(t *testing.T) {
	cases := map[string]string{
		"id=12（2392A595ABGF26_00000_）": "12",
		"id=7":                         "7",
		"2392A595ABGF26_00000_":        "2392A595ABGF26_00000_",
	}
	for in, want := range cases {
		if got := counterID(in); got != want {
			t.Errorf("counterID(%q)=%q，期望 %q", in, got, want)
		}
	}
}
