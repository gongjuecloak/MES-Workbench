package momfaq

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"momfaq/internal/model"
)

func TestEmbeddedPagesAndSessionIsolation(t *testing.T) {
	if len(model.DefaultState().Items) != 0 {
		t.Fatal("new workspace contains FAQ entries")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "guide.html"), []byte("<title>Guide</title>"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config", "faq-admins.json")
	admins, err := loadAdmins(path)
	if err != nil {
		t.Fatal(err)
	}
	app := &App{htmlDir: dir, admins: admins}
	handler := app.authMiddleware(newMux(app))
	request := func(method, path, body, session string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := BindAccount(httptest.NewRequest(method, path, strings.NewReader(body)), session, "1")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	page := request("GET", "/", "", "one", nil)
	if w := request("GET", "/html/guide.html", "", "reader", nil); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox allow-scripts") || !strings.Contains(w.Body.String(), "Guide") {
		t.Fatal("HTML preview failed")
	}
	if w := request("GET", "/html/guide.html", "", "", &http.Cookie{Name: "smom_faq_token", Value: "legacy"}); w.Code != 401 {
		t.Fatal("old cookie accepted")
	}
	assets := regexp.MustCompile(`"/assets/[^"]+"`).FindAllString(page.Body.String(), -1)
	if len(assets) < 2 {
		t.Fatal("missing UI assets")
	}
	for _, asset := range assets {
		if w := request("GET", strings.Trim(asset, `"`), "", "one", nil); w.Code != 200 || w.Body.Len() == 0 {
			t.Fatal(asset)
		}
	}

	for _, tc := range []struct{ name, tenant, role string }{{"zengxin", "1", "admin"}, {"wangciping", "1", "admin"}, {"wangciping", "11", "viewer"}, {"former-editor", "1", "viewer"}, {"admin", "1", "viewer"}, {"zengxin", "11", "viewer"}} {
		r := BindAccount(httptest.NewRequest("GET", "/api/me?token=bogus", nil), tc.name, tc.tenant)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "\"role\":\""+tc.role+"\"") || len(w.Result().Cookies()) != 0 {
			t.Fatal(w.Body.String())
		}
	}
	if request("GET", "/api/me", "", "", nil).Code != 401 {
		t.Fatal("missing account accepted")
	}
	for _, who := range []string{"zengxin", "wangciping"} {
		if w := request("GET", "/api/users", "", who, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "wangciping") || strings.Count(w.Body.String(), `"admin"`) != 2 {
			t.Fatalf("%s: administrator list %d %s", who, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/api/users", "/api/html", "/api/share/track", "/api/history/restore"} {
		if w := request("POST", path, "", "former-editor", nil); w.Code != 403 {
			t.Fatalf("viewer POST %s: %d", path, w.Code)
		}
	}
	if request("PUT", "/api/state", "", "other", nil).Code != 403 {
		t.Fatal("viewer may write")
	}

	change := func(actor, action, name string, want int) {
		t.Helper()
		w := request("POST", "/api/users", `{"action":"`+action+`","name":"`+name+`"}`, actor, nil)
		if w.Code != want {
			t.Fatalf("%s %s %s: %d %s", actor, action, name, w.Code, w.Body.String())
		}
	}
	change("other", "add", "other", 403)
	change("zengxin", "add", "bad name", 400)
	change("zengxin", "add", "other", 200)
	change("wangciping", "add", " OTHER ", 409)
	change("other", "remove", "wangciping", 200)
	change("wangciping", "add", "wangciping", 403)
	change("other", "remove", "zengxin", 200)
	change("other", "remove", "OTHER", 409)
	saved, err := loadAdmins(path)
	if err != nil || !saved.has("other") || saved.has("zengxin") || saved.has("wangciping") {
		t.Fatal("incorrect persisted roles", err)
	}
	admins.path = filepath.Join(dir, "missing", "test.json")
	change("other", "add", "failed", 500)
	if admins.has("failed") {
		t.Fatal("failed save changed permissions")
	}
}
