package smomauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPageWorkCancelledOnLogout(t *testing.T) {
	s := newStore(http.DefaultClient, "")
	s.sessions["first"] = Config{TenantID: "1", Account: "worker"}
	r := httptest.NewRequest("POST", "/api/session/logout", nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "first"})
	profile, ctx, finish, ok := s.PageContext(r)
	if !ok || profile == pageProfile("next") {
		t.Fatal("missing isolated profile")
	}
	defer finish()
	s.logout(httptest.NewRecorder(), r)
	select {
	case <-ctx.Done():
		if ctx.Err() != context.Canceled {
			t.Fatal(ctx.Err())
		}
	case <-time.After(time.Second):
		t.Fatal("logout left active query")
	}
	if _, _, _, still := s.PageContext(r); still {
		t.Fatal("revoked workbench login reused")
	}
}
