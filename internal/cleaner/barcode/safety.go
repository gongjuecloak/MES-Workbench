package barcode

// 执行前的三道安全闸。
//
//   1. 一致性校验：预览时把各表命中行数记成快照，执行前重新算一遍。
//      中间只要有人又打了条码、或别的程序动过这几张表，数字就对不上，直接中止。
//      —— 防的不是手滑，是「你看完之后世界变了」。
//   2. 删除量熔断：一次要删的行数超过阈值，光打确认词不够，还得再打工单号末四位。
//      —— 防的是号段选错时「一把清空整个工单」。
//   3. 动态确认词：确认词由所选号段生成，不再是固定的 CONFIRM。
//      —— 固定单词敲顺手了等于没有确认。
//
// 外加备份 manifest：每个备份目录带一份指纹清单，恢复前先校验，
// 防止 CSV 被手工改过或拷坏之后拿去「恢复」，把脏数据写回库里。

import (
	"fmt"
	"os"
	"smom-helper-workbench/internal/cleaner/model"
	"sort"
	"strconv"
	"strings"
)

// ---------------- 确认词 ----------------

// ConfirmToken 由号段前缀生成确认词：取末尾 4 位（不足则全取），统一大写。
// 例：号段 239DB575V1F → "5V1F"。要求人先看清号段，才打得对。
func ConfirmToken(segPrefix string) string {
	s := strings.ToUpper(strings.TrimSpace(segPrefix))
	s = strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, s)
	if len(s) <= 4 {
		return s
	}
	return s[len(s)-4:]
}

// WoTailOf 取工单号末 4 位，用于删除量过大时的二次确认。
func WoTailOf(woNo string) string {
	s := strings.ToUpper(strings.TrimSpace(woNo))
	s = strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, s)
	if len(s) <= 4 {
		return s
	}
	return s[len(s)-4:]
}

// ---------------- 删除量熔断 ----------------

// DeleteLimit 返回单次允许删除的行数上限。超过就要额外确认工单号末四位。
func DeleteLimit() int {
	if v := os.Getenv("MES_DELETE_LIMIT"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return n
		}
	}
	return 300
}

type fuseInfo struct {
	Limit     int  `json:"limit"`
	DelRows   int  `json:"delRows"`
	Triggered bool `json:"triggered"`
}

// computeDelRows 汇总计划里所有删除语句的预计影响行数。
func computeDelRows(plan []model.PlanItem) int {
	n := 0
	for _, p := range plan {
		if strings.HasPrefix(p.Key, "D") {
			n += p.EstCount
		}
	}
	return n
}

func EvalFuse(plan []model.PlanItem) fuseInfo {
	lim := DeleteLimit()
	n := computeDelRows(plan)
	return fuseInfo{Limit: lim, DelRows: n, Triggered: n > lim}
}

// ---------------- 快照一致性 ----------------

// SnapshotOf 把「这次预览看到的样子」压成一张可比较的表。
// 普通表用命中行数；S8 是号段范围核对，行数恒为 3，必须比较内容（删多少/留多少）。
func SnapshotOf(sels []model.SelectResult) map[string]string {
	m := make(map[string]string, len(sels))
	for _, s := range sels {
		if s.Key == "S8" {
			m[s.Key] = segScopeDigest(s)
			continue
		}
		m[s.Key] = strconv.Itoa(s.Count)
	}
	return m
}

func segScopeDigest(s model.SelectResult) string {
	ci := map[string]int{}
	for i, c := range s.Cols {
		ci[c] = i
	}
	di, ki := ci["will_delete_this_seg"], ci["will_keep_other_seg"]
	del, keep := 0, 0
	for _, row := range s.Rows {
		if di >= 0 && di < len(row) {
			n, _ := strconv.Atoi(row[di])
			del += n
		}
		if ki >= 0 && ki < len(row) {
			n, _ := strconv.Atoi(row[ki])
			keep += n
		}
	}
	return fmt.Sprintf("delete=%d;keep=%d", del, keep)
}

// DiffSnapshot 比较预览快照与当前实况，返回人话描述的差异列表（空表示一致）。
func DiffSnapshot(prev map[string]string, cur []model.SelectResult) []string {
	now := SnapshotOf(cur)
	labels := map[string]string{"S8": "号段范围核对"}
	for _, s := range cur {
		labels[s.Key] = s.Label
	}

	var diffs []string
	keys := make([]string, 0, len(now))
	for k := range now {
		keys = append(keys, k)
	}
	for k := range prev {
		if _, ok := now[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		old, hadOld := prev[k]
		nw, hasNew := now[k]
		if !hasNew {
			diffs = append(diffs, fmt.Sprintf("%s：预览时有数据，现在查不到（可能表被删或权限变了）", labelOf(labels, k)))
			continue
		}
		if !hadOld {
			diffs = append(diffs, fmt.Sprintf("%s：预览时没有这张表，现在有了 %s", labelOf(labels, k), nw))
			continue
		}
		if old == nw {
			continue
		}
		if k == "S8" {
			diffs = append(diffs, fmt.Sprintf("号段范围核对变了：预览时 %s，现在 %s", humanSegDigest(old), humanSegDigest(nw)))
			continue
		}
		diffs = append(diffs, fmt.Sprintf("%s：预览时 %s 行，现在 %s 行", labelOf(labels, k), old, nw))
	}
	return diffs
}

func labelOf(m map[string]string, k string) string {
	if v, ok := m[k]; ok && v != "" {
		return v + "（" + k + "）"
	}
	return k
}

func humanSegDigest(s string) string {
	// delete=12;keep=3 → 删 12 条 / 保留 3 条
	var del, keep string
	for _, part := range strings.Split(s, ";") {
		if strings.HasPrefix(part, "delete=") {
			del = strings.TrimPrefix(part, "delete=")
		}
		if strings.HasPrefix(part, "keep=") {
			keep = strings.TrimPrefix(part, "keep=")
		}
	}
	return "删 " + del + " 条 / 保留 " + keep + " 条"
}

// ---------------- 备份 manifest ----------------
