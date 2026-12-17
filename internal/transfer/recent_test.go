package transfer

import (
	"errors"
	"smom-helper-workbench/internal/smomauth"
	"strings"
	"testing"
	"time"
)

func TestReceiveHistory(t *testing.T) {
	c := smomauth.Config{BaseURL: "prod", TenantID: "1", Account: "operator"}
	in := executeRequest{TransferType: "TRANSFER_IN", ScanCode: "9977DC600V1F2600027", ProcessName: "胶合-接收(Dán keo - Tiếp nhận)"}
	cause := errors.New("条码【9977DC600V1F2600027】现在应在【胶合-接收(Dán keo - Tiếp nhận)（PROC-284）】进行【接收】。你选的是【膠合品檢】")
	full := errors.New("工序任务SN已满")
	recordReceive(c, in, full)
	defer ClearReceiveFailure(c, in.ScanCode)
	got := ExplainReceive(c, in.ScanCode, cause)
	if !errors.Is(got, cause) || !strings.Contains(got.Error(), full.Error()) {
		t.Fatal(got)
	}
	other := c
	other.Account = "other"
	if ExplainReceive(other, in.ScanCode, cause) != cause {
		t.Fatal("different account")
	}
	other = c
	other.TenantID = "11"
	if ExplainReceive(other, in.ScanCode, cause) != cause || ExplainReceive(c, "other", cause) != cause {
		t.Fatal("tenant or barcode mismatch")
	}
	for _, msg := range []string{"现在应在【其他站】进行【接收】", strings.Replace(cause.Error(), "【接收】", "【检验】", 1)} {
		err := errors.New(msg)
		if ExplainReceive(c, in.ScanCode, err) != err {
			t.Fatal(msg)
		}
	}
	recent.Lock()
	recent.failures[keyFor(c, in.ScanCode)] = receiveFailure{in.ProcessName, time.Now().Add(-31 * time.Minute)}
	recent.Unlock()
	if ExplainReceive(c, in.ScanCode, cause) != cause {
		t.Fatal("expired")
	}
	recordReceive(c, in, full)
	recordReceive(c, in, nil)
	if ExplainReceive(c, in.ScanCode, cause) != cause {
		t.Fatal("successful retry")
	}
}
