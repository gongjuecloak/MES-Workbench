package transfer

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/smomauth"
)

type receiveKey struct{ base, tenant, account, barcode string }
type receiveFailure struct {
	station string
	at      time.Time
}

var recent = struct {
	sync.Mutex
	failures map[receiveKey]receiveFailure
}{failures: make(map[receiveKey]receiveFailure)}

var processSuffix = regexp.MustCompile(`\s*[（(]PROC-[^）)]+[）)]$`)

func keyFor(c smomauth.Config, code string) receiveKey {
	return receiveKey{c.BaseURL, c.TenantID, c.Account, code}
}

// Only retain the known capacity failure, never tokens or arbitrary server text.
func recordReceive(c smomauth.Config, in executeRequest, err error) {
	if in.TransferType != "TRANSFER_IN" || c.Account == "" {
		return
	}
	k := keyFor(c, in.ScanCode)
	recent.Lock()
	defer recent.Unlock()
	delete(recent.failures, k)
	if err == nil || !strings.Contains(strings.ReplaceAll(err.Error(), " ", ""), "工序任务SN已满") {
		return
	}
	now := time.Now()
	if len(recent.failures) >= 5000 {
		for key, f := range recent.failures {
			if now.Sub(f.at) >= 30*time.Minute {
				delete(recent.failures, key)
			}
		}
		if len(recent.failures) >= 5000 {
			return
		}
	}
	recent.failures[k] = receiveFailure{processSuffix.ReplaceAllString(strings.TrimSpace(in.ProcessName), ""), now}
}

func ClearReceiveFailure(c smomauth.Config, code string) {
	recent.Lock()
	defer recent.Unlock()
	delete(recent.failures, keyFor(c, code))
}

func ExplainReceive(c smomauth.Config, code string, cause error) error {
	_, tail, ok := strings.Cut(cause.Error(), "现在应在【")
	if !ok {
		return cause
	}
	station, _, ok := strings.Cut(tail, "】进行【接收】")
	if !ok {
		return cause
	}
	recent.Lock()
	f, found := recent.failures[keyFor(c, code)]
	recent.Unlock()
	if !found || f.station == "" || time.Since(f.at) >= 30*time.Minute || f.station != processSuffix.ReplaceAllString(station, "") {
		return cause
	}
	return fmt.Errorf("上次接收失败（%s）：工序任务SN已满。请核对接收任务余量，补齐工单后重新扫码。本次 IPQC 返回：%w", f.at.Format("15:04:05"), cause)
}
