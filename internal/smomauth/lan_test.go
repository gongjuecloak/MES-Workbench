package smomauth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLANSeparateLogout(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Store{sessionFile: file, sessions: map[string]Config{"one": {Account: "one"}, "two": {Account: "two"}}, remote: map[string]time.Time{"two": time.Now().Add(time.Hour)}}
	r := httptest.NewRequest("POST", "https://example.invalid/api/session/logout", nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "two"})
	if _, ok := s.Config(r); ok {
		t.Fatal("scope")
	}
	remote := LANRequest(r)
	if _, ok := s.Config(remote); !ok {
		t.Fatal("login")
	}
	s.logout(httptest.NewRecorder(), remote)
	if _, ok := s.Config(remote); ok {
		t.Fatal("logout")
	}
	if _, err := os.Stat(file); err != nil || len(s.sessions) != 1 {
		t.Fatal("host session affected")
	}
}
