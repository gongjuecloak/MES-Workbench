package main

import "testing"

func TestNetworkPaths(t *testing.T) {
	for _, s := range []string{`\\server\shared\folder`, `\\?\UNC\server\shared`, `//server/share/test`} {
		if !networkPath(s) {
			t.Error(s)
		}
	}
	if networkPath(t.TempDir()) {
		t.Fatal("local temp misclassified")
	}
}
