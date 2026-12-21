package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestPublishedBinary(t *testing.T) {
	path := os.Getenv("SMOM_RELEASE_TEST_FILE")
	if path == "" {
		t.Skip("only runs after signing")
	}
	var pub struct{ Modulus string }
	data, err := os.ReadFile("release-public.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &pub); err != nil {
		t.Fatal(err)
	}
	v := os.Getenv("SMOM_RELEASE_TEST_VERSION")
	if _, err = verifyRelease(path, v, pub.Modulus); err != nil {
		t.Fatal(err)
	}
	if _, err = verifyRelease(path, v+".0", pub.Modulus); err == nil {
		t.Fatal("wrong version accepted")
	}
}
