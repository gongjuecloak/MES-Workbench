package ipqc

import (
	"context"
	"io"
	"log"
	"testing"
)

func TestBarcodePrefixStripsYearAndSequence(t *testing.T) {
	cases := map[string]string{
		"2466X560SB1V2F2603226":  "2466X560SB1V2F",
		"239DB300K2602246":       "239DB300K",
		"2526DB300470V1K2600585": "2526DB300470V1K",
		"S2635300450R3K2600001":  "S2635300450R3K",
		"8818D2UD385.5P2602310":  "8818D2UD385.5P",
		"11168J26CV20171":        "",
		"2301LE2600326":          "2301LE",
		"SHORT":                  "",
	}
	for code, want := range cases {
		if got := barcodePrefix(code); got != want {
			t.Errorf("barcodePrefix(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestIsWeightItemOnlyNumericWeight(t *testing.T) {
	yes := []standard{
		{DataType: "number", ItemName: "Trọng lượng\n重量"},
		{DataType: "number", ItemName: "總重量"},
		{DataType: "number", ItemName: "Tổng trọng lượng"},
	}
	for _, item := range yes {
		if !isWeightItem(item) {
			t.Errorf("isWeightItem(%q) = false, want true", item.ItemName)
		}
	}
	no := []standard{
		{DataType: "number", ItemName: "頭管長度"},
		{DataType: "boolean", ItemName: "重量"},
		{DataType: "text", ItemName: "重量"},
	}
	for _, item := range no {
		if isWeightItem(item) {
			t.Errorf("isWeightItem(%+v) = true, want false", item)
		}
	}
}

func TestFormatWeightKeepsOneDecimal(t *testing.T) {
	cases := map[float64]string{
		1013.3:  "1013.3",
		600:     "600",
		599.95:  "600",
		542.66:  "542.7",
		0:       "0",
		157.68:  "157.7",
	}
	for value, want := range cases {
		if got := formatWeight(value); got != want {
			t.Errorf("formatWeight(%v) = %q, want %q", value, got, want)
		}
	}
}

func TestLikePatternEscapesWildcards(t *testing.T) {
	cases := map[string]string{
		"2466X560SB1V2F": "2466X560SB1V2F%",
		"8818D2UD385.5P": "8818D2UD385.5P%",
		"A_B%C":          `A\_B\%C%`,
	}
	for prefix, want := range cases {
		if got := likePattern(prefix); got != want {
			t.Errorf("likePattern(%q) = %q, want %q", prefix, got, want)
		}
	}
}

func TestFillWeightSuggestionsWithoutCredentialsKeepsItems(t *testing.T) {
	s := &server{log: log.New(io.Discard, "", 0)}
	items := []publicItem{{ItemID: 7, ItemName: "Trọng lượng\n重量", DataType: "number"}}
	groups := [][]standard{{{ItemID: 7, ItemName: "Trọng lượng\n重量", DataType: "number", ItemCode: "ITEM0001"}}}

	s.fillWeightSuggestions(context.Background(), "2466X560SB1V2F2603226", 207, "", items, groups)

	if items[0].Suggested != "" || items[0].SuggestedNote != "" {
		t.Fatalf("无数据库凭据时不应填默认值，得到 %+v", items[0])
	}
	if countSuggested(items) != 0 {
		t.Fatalf("countSuggested = %d, want 0", countSuggested(items))
	}
}

func TestFillWeightSuggestionsIgnoresMalformedBarcode(t *testing.T) {
	s := &server{log: log.New(io.Discard, "", 0)}
	items := []publicItem{{ItemID: 7, ItemName: "重量", DataType: "number"}}
	groups := [][]standard{{{ItemID: 7, ItemName: "重量", DataType: "number", ItemCode: "ITEM0001"}}}

	s.fillWeightSuggestions(context.Background(), "11168J26CV20171", 207, "", items, groups)

	if items[0].Suggested != "" {
		t.Fatalf("前缀无法识别时不填默认值，得到 %q", items[0].Suggested)
	}
}
