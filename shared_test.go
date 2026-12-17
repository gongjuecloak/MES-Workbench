package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSharedProfileKey(t *testing.T) {
	a := profileKey("PC1", "user1")
	if a == profileKey("PC2", "user1") || a == profileKey("PC1", "user2") || a != profileKey("pc1", "user1") {
		t.Fatal("incorrect shared profile boundary")
	}
}
func TestSharedListenerIsolation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"app":"smom-helper-workbench","instance":"a"}`)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	if l, _, err := listenAt(addr, "a"); err != nil || l != nil {
		t.Fatal("same profile should reuse listener")
	}
	if l, _, err := listenAt(addr, "b"); err == nil {
		if l != nil {
			l.Close()
		}
		t.Fatal("different profiles must not reuse listener")
	}
}
