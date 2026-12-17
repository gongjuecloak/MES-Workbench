package fast25

import "testing"

func TestRoutes(t *testing.T) {
	if Next("成型-移轉", "PROC-227", "—") != "" || Next("補磨接收 (VN)", "PROC-228", "") != "" || Next("补磨接收", "PROC-228", "成型整理") != "成型整理" || Next("补磨接收", "PROC-227", "") != "" || Next("补磨接收", "PROC-228", "補磨接收") != "" {
		t.Fatal("route mapping")
	}
	if Mode("裁切報工") != "report" || Mode("預型自檢") != "inspect" || Mode("膠合品檢(Kiểm tra)") != "inspect" || Mode("成型整理（可选）") != "report" || Mode("品檢接收") != "dispatch" {
		t.Fatal("station mapping")
	}
}
