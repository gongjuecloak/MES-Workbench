package httpapi

import (
	"reflect"
	"testing"
)

func TestAnalyzeSequencesFindsInternalAndTrailingGaps(t *testing.T) {
	values := []int64{0, 70, 10, 10}
	for i := int64(1); i <= 70; i++ {
		if i <= 10 || i >= 31 {
			values = append(values, i)
		}
	}
	got := analyzeSequences(values, 75)
	if got.Highest != 70 || !reflect.DeepEqual(got.Used, []sequenceRange{{1, 10}, {31, 70}}) ||
		!reflect.DeepEqual(got.Missing, []sequenceRange{{11, 30}, {71, 75}}) {
		t.Fatalf("unexpected ranges: %+v", got)
	}
	empty := analyzeSequences(nil, 10)
	if !reflect.DeepEqual(empty.Missing, []sequenceRange{{1, 10}}) {
		t.Fatalf("unexpected gaps before first print: %+v", empty)
	}
}
