package momfaq

// 答案质量待办队列：把散在反馈、复核、审核里的信号聚合成一张按优先级排序的清单。
// 只读数据，不改任何内容；排序权重只服务于「先修哪条」，可由前端解释。

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

type qualityRow struct {
	ItemID    string `json:"itemId"`
	Title     string `json:"title"`
	Category  string `json:"category"`
	Lang      string `json:"lang"`
	Status    string `json:"status"`
	NotHelp   int    `json:"notHelp"`   // 分享页"没帮助"次数
	Overdue   int    `json:"overdue"`   // 复核超期天数
	Review    bool   `json:"review"`    // 是否待审核
	UpdatedAt string `json:"updatedAt"`
	Score     int    `json:"score"`     // 优先级得分
	Reasons   []string `json:"reasons"` // 人读的触发原因
}

func (a *App) handleQualityQueue(w http.ResponseWriter, r *http.Request) {
	if err := requireRole(r, "editor"); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}

	// 1. 反馈信号：每个条目的"没帮助"次数（匿名埋点，来自分享页 + 站内）。
	stats, err := a.st.ShareStats()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	notHelp := map[string]int{}
	for _, fb := range stats.Feedback {
		if fb.NotHelp > 0 {
			notHelp[fb.ItemID] = fb.NotHelp
		}
	}

	// 2. 内容信号：复核超期与待审核，从内容文件投影读取。
	st, err := a.svc.Load()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	now := time.Now()
	rows := []qualityRow{}
	for _, it := range st.Items {
		tr := it.TranslationOf(st.MasterLang)
		if strings.TrimSpace(tr.Q) == "" {
			continue
		}
		row := qualityRow{
			ItemID: it.ID, Title: tr.Q, Category: it.Category,
			Lang: st.MasterLang, Status: tr.Status, UpdatedAt: it.UpdatedAt,
			NotHelp: notHelp[it.ID],
		}
		// 复核超期天数：reviewDays 为 0 表示不启用。
		if it.ReviewDays > 0 && it.UpdatedAt != "" {
			if t, e := time.Parse("2006-01-02 15:04:05", it.UpdatedAt); e == nil {
				days := int(now.Sub(t).Hours() / 24) - it.ReviewDays
				if days > 0 {
					row.Overdue = days
				}
			}
		}
		row.Review = tr.Status == "review"

		// 权重：一条"没帮助"= 5 分，超期每天 1 分（封顶 30），待审核 3 分。
		row.Score = row.NotHelp*5 + minInt(row.Overdue, 30)
		if row.Review {
			row.Score += 3
		}
		if row.NotHelp > 0 {
			row.Reasons = append(row.Reasons, itoaLocal(row.NotHelp)+" 人反馈没帮助")
		}
		if row.Overdue > 0 {
			row.Reasons = append(row.Reasons, "复核超期 "+itoaLocal(row.Overdue)+" 天")
		}
		if row.Review {
			row.Reasons = append(row.Reasons, "待审核")
		}
		if row.Score > 0 {
			rows = append(rows, row)
		}
	}

	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Score > rows[j].Score })
	writeJSON(w, http.StatusOK, map[string]any{
		"items": rows, "total": len(rows), "generatedAt": now.Format("2006-01-02 15:04:05"),
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func itoaLocal(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	buf := make([]byte, 0, 12)
	for v > 0 {
		buf = append([]byte{byte('0' + v%10)}, buf...)
		v /= 10
	}
	if neg {
		buf = append([]byte{'-'}, buf...)
	}
	return string(buf)
}
