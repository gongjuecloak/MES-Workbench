package model

// 结果集访问小工具：查询结果是 [][]string + 列名，读单元格的代码到处都要用。

import "strings"

func FindSel(sels []SelectResult, key string) *SelectResult {
	for i := range sels {
		if sels[i].Key == key {
			return &sels[i]
		}
	}
	return nil
}

func ColIndex(cols []string) map[string]int {
	m := make(map[string]int, len(cols))
	for i, c := range cols {
		m[c] = i
	}
	return m
}

func Cell(row []string, ci map[string]int, col string) string {
	i, ok := ci[col]
	if !ok || i < 0 || i >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[i])
}
