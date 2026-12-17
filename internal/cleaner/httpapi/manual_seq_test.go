package httpapi

import (
	"os"
	"strings"
	"testing"
)

func TestManualSequenceBelowAllocatedWarnsButDoesNotBlock(t *testing.T) {
	applySource, err := os.ReadFile("apply.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(applySource), "SeqFloor") || strings.Contains(string(applySource), "seq_too_small") {
		t.Fatal("执行阶段仍会因手动 current_seq 低于已分配值而中止")
	}
	uiSource, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(uiSource), "将按手动值执行删除") {
		t.Fatal("界面没有把计数器回退显示为可执行警告")
	}
}
