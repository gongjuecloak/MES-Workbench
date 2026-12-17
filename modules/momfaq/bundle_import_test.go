package momfaq

import (
	"archive/zip"
	"momfaq/internal/docs"
	"momfaq/internal/model"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyDetails(t *testing.T) {
	p := docs.Parse("# FAQ\n## Group\n<details>\n<summary><strong>Q1: A &amp; B</strong></summary>\n\nanswer\n</details>\n### Q2: example\ntext")
	if len(p.Items) != 2 || p.Items[0].Q != "A & B" || p.Items[0].A != "answer" {
		t.Fatal(p)
	}
}
func TestUserFAQBundle(t *testing.T) {
	dir := os.Getenv("FAQ_SAMPLE")
	if dir == "" {
		t.Skip()
	}
	z, e := zip.OpenReader(dir + ".zip")
	if e != nil {
		t.Fatal(e)
	}
	defer z.Close()
	src, files, e := readBundle(&z.Reader)
	if e != nil {
		t.Fatal(e)
	}
	dst := model.DefaultState()
	a, _ := mergeFAQBundle(dst, src)
	b, s := mergeFAQBundle(dst, src)
	if a != 5 || b != 0 || s != 5 || len(files) != 17 || len(dst.Languages) != 3 {
		t.Fatal(a, b, s, len(files))
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	md, e := os.ReadFile(paths[0])
	if e != nil {
		t.Fatal(e)
	}
	p := docs.Parse(string(md))
	if len(p.Items) != 5 {
		t.Fatal(len(p.Items))
	}
	for _, v := range p.Items {
		if v.A == "" || strings.Contains(v.A, "</details>") {
			t.Fatal(v.Q)
		}
	}
	t.Log("MD 5, ZIP 5, languages 3, files 17, duplicate 0")
}
