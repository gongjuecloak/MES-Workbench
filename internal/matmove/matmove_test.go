package matmove

import (
	"strings"
	"testing"
)

func TestDiffRule(t *testing.T) {
	so, sn, err := diffRule("61fc2491abb485na", "61FC2491ABB485NB")
	if err != nil {
		t.Fatal(err)
	}
	if so != "NA" || sn != "NB" {
		t.Fatalf("unexpected rule %q -> %q", so, sn)
	}
	if _, _, err := diffRule("61FC2491ABB485NA", "61FC2491ABB485NA"); err == nil {
		t.Fatal("相同料号应报错")
	}
	if _, _, err := diffRule("61FC2491ABB485NA", "61FC2491ABB485N"); err == nil {
		t.Fatal("长度不同应报错")
	}
}

func TestQualifiesAndMap(t *testing.T) {
	old := "61FC2491ABB485NA"
	cases := map[string]string{
		"61FC2491ABB485NA": "61FC2491ABB485NB",
		"62FC2491ABB485NA": "62FC2491ABB485NB",
		"63FC2491ABB485NA": "63FC2491ABB485NB",
		"64FM2491ABB485NA": "64FM2491ABB485NB",
	}
	for in, want := range cases {
		if !qualifies(in, old, "NA") {
			t.Fatalf("%s 应属于升阶链", in)
		}
		if got := mapCode(in, "NA", "NB"); got != want {
			t.Fatalf("mapCode(%s)=%s want %s", in, got, want)
		}
	}
	if qualifies("65FM2491ABB485NA01", old, "NA") {
		t.Fatal("长度不一致不应匹配")
	}
	if qualifies("61FC2491ABB485XX", old, "NA") {
		t.Fatal("尾缀不一致不应匹配")
	}
}

func TestNormalizeBarcodes(t *testing.T) {
	got, err := normalizeBarcodes([]string{" A1, A2\nA1；A3\tA4 ", ""})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"A1", "A2", "A3", "A4"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v want %v", got, want)
	}
	if _, err := normalizeBarcodes([]string{" , ; \n"}); err == nil {
		t.Fatal("空输入应报错")
	}
	many := make([]string, 201)
	for i := range many {
		many[i] = "SN" + itoaTest(i)
	}
	if _, err := normalizeBarcodes(many); err == nil {
		t.Fatal("超过 200 个应报错")
	}
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
