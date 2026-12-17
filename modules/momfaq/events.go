package momfaq

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// notifyChange 广播「内容或索引已更新」。通道容量为 1，短时间内多次写入会被合并，
// 前端收到通知后再拉一次 /api/state 即可，不需要为每个写操作单独发事件。
func (a *App) notifyChange() {
	if a.notifyCh == nil {
		return
	}
	select {
	case a.notifyCh <- struct{}{}:
	default:
	}
}

// handleEvents 是 SSE 端点，替代 2s+3s 双轮询。
// 每条事件只带 rev 与 items，前端据此决定是否拉完整状态。
func (a *App) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "不支持流式响应")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	writeRev := func() {
		items, _, _, err := a.st.Stats()
		if err != nil {
			items = 0
		}
		payload, _ := json.Marshal(map[string]any{"rev": a.svc.Rev(), "items": items})
		fmt.Fprintf(w, "event: rev\ndata: %s\n\n", payload)
		flusher.Flush()
	}
	writeRev()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case <-a.notifyCh:
			writeRev()
		}
	}
}
