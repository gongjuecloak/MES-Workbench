package httpapi

// 执行流水的查询接口。只读，不提供删除/修改 —— 审计文件改了就等于没审计。

import (
	"net/http"
	"smom-helper-workbench/internal/cleaner/audit"
	"smom-helper-workbench/internal/cleaner/util"
	"strconv"
)

func handleAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		util.WriteJSON(w, 405, map[string]string{"error": "仅支持 GET"})
		return
	}
	n := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x > 0 && x <= 500 {
			n = x
		}
	}
	list, err := audit.Recent(n)
	if err != nil {
		util.WriteJSON(w, 500, map[string]string{"error": "读取执行流水失败：" + err.Error()})
		return
	}
	util.WriteJSON(w, 200, map[string]any{"items": list, "count": len(list)})
}
