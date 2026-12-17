package smomauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type slowPage struct {
	started chan struct{}
	stopped chan struct{}
}

func (p slowPage) Start(ctx context.Context, profile, account, password string) error {
	close(p.started)
	<-ctx.Done()
	close(p.stopped)
	return ctx.Err()
}
func (p slowPage) End(profile string) {}
func TestBarcodeInitDoesNotBlockLogin(t *testing.T) {
	s := newStore(http.DefaultClient, "")
	p := slowPage{make(chan struct{}), make(chan struct{})}
	s.SetPageLogin(p)
	s.sessions["first"] = Config{TenantID: "1", Account: "demo"}
	s.preparePage("first", "demo", "test")
	select {
	case <-p.started:
	case <-time.After(time.Second):
		t.Fatal("background start missing")
	}
	r := httptest.NewRequest("POST", "/api/session/logout", nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "first"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.WaitPage(r, ctx); err != context.Canceled {
		t.Fatal("early query must not pass a pending page login")
	}
	s.logout(httptest.NewRecorder(), r)
	select {
	case <-p.stopped:
	case <-time.After(time.Second):
		t.Fatal("logout did not cancel background login")
	}
}
