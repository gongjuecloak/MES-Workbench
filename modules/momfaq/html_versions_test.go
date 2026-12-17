package momfaq

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestHTMLVersionLifecycle(t *testing.T) {
	a := App{htmlDir: t.TempDir()}
	path := filepath.Join(a.htmlDir, "demo.html")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	call := func(method, role string, version int, base, content, restore, query string, want int) *httptest.ResponseRecorder {
		t.Helper()
		var b bytes.Buffer
		form := multipart.NewWriter(&b)
		form.WriteField("base", strconv.Itoa(version))
		form.WriteField("hash", htmlHash([]byte(base)))
		if restore != "" {
			form.WriteField("restore", restore)
		} else {
			f, _ := form.CreateFormFile("file", "new.html")
			f.Write([]byte(content))
		}
		form.Close()
		r := httptest.NewRequest(method, "/api/html/versions/demo.html"+query, &b)
		r.SetPathValue("name", "demo.html")
		r.Header.Set("Content-Type", form.FormDataContentType())
		r = r.WithContext(context.WithValue(r.Context(), ctxUser, User{Name: "tester", Role: role}))
		w := httptest.NewRecorder()
		a.handleHTMLVersions(w, r)
		if w.Code != want {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
		return w
	}
	call("POST", "viewer", 1, "old", "new", "", "", 403)
	call("POST", "admin", 1, "old", "new", "", "", 200)
	call("POST", "admin", 1, "old", "conflict", "", "", 409)
	call("POST", "admin", 2, "new", "new", "", "", 200)
	w := call("GET", "admin", 0, "", "", "", "?preview=1", 200)
	if w.Body.String() != "old" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("preview")
	}
	call("POST", "admin", 2, "new", "", "1", "", 200)
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "old" {
		t.Fatal("restore")
	}
	w = call(http.MethodGet, "admin", 0, "", "", "", "", 200)
	if !strings.Contains(w.Body.String(), `"number":3`) || !strings.Contains(w.Body.String(), `"source":1`) {
		t.Fatal(w.Body.String())
	}
}
