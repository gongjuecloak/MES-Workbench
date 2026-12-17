package ipqc

import (
	"io"
	"log"
	"testing"
)

func TestUpgradeGroupKeyGroupsSameBatch(t *testing.T) {
	cases := []struct {
		name     string
		material string
		barcode  string
		want     string
	}{
		{"同物料同前缀", "64FM239DPNB430AA", "R2526DB600R2F2600007", "64FM239DPNB430AA|R2526DB600R2F"},
		{"流水号不同仍是同批", "64FM239DPNB430AA", "R2526DB600R2F2600099", "64FM239DPNB430AA|R2526DB600R2F"},
		{"料号不同就是另一批", "64FM239DPNB430AB", "R2526DB600R2F2600007", "64FM239DPNB430AB|R2526DB600R2F"},
	}
	for _, c := range cases {
		if got := upgradeGroupKey(c.material, c.barcode); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
	sameA := upgradeGroupKey("M1", "R2526DB600R2F2600007")
	sameB := upgradeGroupKey("M1", "R2526DB600R2F2600008")
	if sameA != sameB {
		t.Fatalf("同物料同前缀应同组: %q != %q", sameA, sameB)
	}
	if upgradeGroupKey("M1", "R2526DB600R2F2600007") == upgradeGroupKey("M2", "R2526DB600R2F2600007") {
		t.Fatal("不同物料不能并成一批")
	}
	// 结构不规整（取不到前缀）时退回整条条码，不能被并成一批。
	if upgradeGroupKey("M1", "X1") == upgradeGroupKey("M1", "X2") {
		t.Fatal("取不到前缀时不应把不同条码并成一批")
	}
}

func TestUpgradeChoiceRememberAndMatch(t *testing.T) {
	s := &server{log: log.New(io.Discard, "", 0)}
	key := upgradeGroupKey("64FM239DPNB430AA", "R2526DB600R2F2600007")
	s.rememberUpgrade(key, candidate{TaskID: 501, MaterialCode: "62FC239DPNB595AA", RouteID: 19, ProcessID: 208})

	choice, ok := s.rememberedUpgrade(key)
	if !ok || choice.RouteID != 19 || choice.ProcessID != 208 {
		t.Fatalf("选择没有记住: %#v ok=%v", choice, ok)
	}
	if _, ok := s.rememberedUpgrade(upgradeGroupKey("m-other", "R2526DB600R2F2600007")); ok {
		t.Fatal("别的批次不应该读到这条选择")
	}

	options := []candidate{
		{TaskID: 601, MaterialCode: "62FC239DPNB595AA", RouteID: 19, ProcessID: 208},
		{TaskID: 602, MaterialCode: "62FC239DPNB595AA", RouteID: 5, ProcessID: 210},
	}
	picked, ok := matchUpgradeChoice(options, choice)
	if !ok || picked.TaskID != 601 {
		t.Fatalf("应按路线 + 工序选中同方向的任务，得到 %#v ok=%v", picked, ok)
	}

	// 条码自己那一批的选项里没有同方向时，不能瞎选。
	if _, ok := matchUpgradeChoice([]candidate{{TaskID: 701, MaterialCode: "X", RouteID: 7, ProcessID: 999}}, choice); ok {
		t.Fatal("没有匹配方向时不应返回结果")
	}
}
