package logx

import (
	"sync"
	"time"
)

// Only successful shared browsing requests use the buffer. Changes and errors
// keep synchronous logging. Backpressure falls back to the existing writer.
type browseLine struct {
	at   time.Time
	text string
}

var browsing struct {
	sync.RWMutex
	queue chan browseLine
}

func StartBrowseLog() func() {
	q := make(chan browseLine, 512)
	done := make(chan struct{})
	dir := opDir()
	browsing.Lock()
	browsing.queue = q
	browsing.Unlock()
	go func() {
		defer close(done)
		var batch string
		var at time.Time
		flush := func() {
			if batch == "" {
				return
			}
			if err := appendOperation(dir, at, batch); err != nil {
				LogError("操作日志写入失败 %v %s", err, batch)
			}
			batch = ""
		}
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case line, ok := <-q:
				if !ok {
					flush()
					return
				}
				if at.YearDay() != line.at.YearDay() {
					flush()
				}
				at = line.at
				batch += line.text
				if len(batch) >= 16384 {
					flush()
				}
			case <-tick.C:
				flush()
			}
		}
	}()
	return func() {
		browsing.Lock()
		browsing.queue = nil
		close(q)
		browsing.Unlock()
		<-done
	}
}
func enqueueBrowse(at time.Time, line string) bool {
	browsing.RLock()
	defer browsing.RUnlock()
	select {
	case browsing.queue <- browseLine{at, line}:
		return true
	default:
		return false
	}
}
