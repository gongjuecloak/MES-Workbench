package molding

import (
	"net/http"
	"smom-helper-workbench/internal/cleaner/util"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"sync"
	"time"
)

type moldingProgress struct {
	PlanID      string `json:"planId"`
	Total       int    `json:"total"`
	Completed   int    `json:"completed"`
	Success     int    `json:"success"`
	Failed      int    `json:"failed"`
	Partial     int    `json:"partial"`
	Unknown     int    `json:"unknown"`
	Current     string `json:"current,omitempty"`
	Done        bool   `json:"done"`
	StartedAt   string `json:"startedAt"`
	UpdatedAt   string `json:"updatedAt"`
	updated     time.Time
	environment smomauth.Config
}

var moldingProgressStore = struct {
	sync.RWMutex
	items map[string]moldingProgress
}{items: make(map[string]moldingProgress)}

func startMoldingProgress(planID string, total int, config smomauth.Config) {
	now := time.Now()
	moldingProgressStore.Lock()
	defer moldingProgressStore.Unlock()
	for id, item := range moldingProgressStore.items {
		if now.Sub(item.updated) > 2*time.Hour {
			delete(moldingProgressStore.items, id)
		}
	}
	moldingProgressStore.items[planID] = moldingProgress{PlanID: planID, Total: total, StartedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339), updated: now, environment: smomauth.Config{BaseURL: config.BaseURL, TenantID: config.TenantID}}
}

func updateMoldingProgress(planID string, result moldingResult) {
	now := time.Now()
	moldingProgressStore.Lock()
	defer moldingProgressStore.Unlock()
	item, ok := moldingProgressStore.items[planID]
	if !ok {
		return
	}
	item.Completed++
	item.Current = result.SerialNo
	switch result.Status {
	case "success":
		item.Success++
	case "partial":
		item.Partial++
	case "unknown":
		item.Unknown++
	default:
		item.Failed++
	}
	item.UpdatedAt, item.updated = now.Format(time.RFC3339), now
	moldingProgressStore.items[planID] = item
}

func finishMoldingProgress(planID string) {
	now := time.Now()
	moldingProgressStore.Lock()
	defer moldingProgressStore.Unlock()
	item, ok := moldingProgressStore.items[planID]
	if !ok {
		return
	}
	item.Done, item.UpdatedAt, item.updated = true, now.Format(time.RFC3339), now
	moldingProgressStore.items[planID] = item
}

func getMoldingProgress(planID string) (moldingProgress, bool) {
	moldingProgressStore.RLock()
	defer moldingProgressStore.RUnlock()
	item, ok := moldingProgressStore.items[planID]
	return item, ok
}

func HandleMoldingProgress(auth *smomauth.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		config, _ := auth.Config(r)
		item, ok := getMoldingProgress(strings.TrimSpace(r.URL.Query().Get("id")))
		if !ok || config.BaseURL != item.environment.BaseURL || config.TenantID != item.environment.TenantID {
			util.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "作业进度尚未生成"})
			return
		}
		util.WriteJSON(w, http.StatusOK, item)
	}
}
