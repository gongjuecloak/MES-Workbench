package routeflow

import (
	"io"
	"log"
	"testing"
	"time"
)

func TestPacerBackoffOnLimit(t *testing.T) {
	p := newPacer(1000*time.Millisecond, log.New(io.Discard, "", 0))
	if p.currentGap() != 1000*time.Millisecond {
		t.Fatalf("初始间隔应为基准 1000ms，实际 %s", p.currentGap())
	}
	p.feedback(true) // 被限流
	if p.currentGap() != 2000*time.Millisecond {
		t.Fatalf("限流后应翻倍到 2000ms，实际 %s", p.currentGap())
	}
	p.feedback(true)
	if p.currentGap() != 4000*time.Millisecond {
		t.Fatalf("再次限流应到 4000ms，实际 %s", p.currentGap())
	}
}

func TestPacerRecoverToBase(t *testing.T) {
	p := newPacer(500*time.Millisecond, log.New(io.Discard, "", 0))
	p.feedback(true)
	p.feedback(true) // 2000ms
	for i := 0; i < pacerOKNeed*40; i++ {
		p.feedback(false)
	}
	if p.currentGap() != p.base {
		t.Fatalf("连续成功后应回落到基准 %s，实际 %s", p.base, p.currentGap())
	}
}

func TestPacerClamps(t *testing.T) {
	p := newPacer(0, log.New(io.Discard, "", 0))
	if p.base != taskGap {
		t.Fatalf("0 应用默认 taskGap，实际 %s", p.base)
	}
	tooSmall := newPacer(10*time.Millisecond, log.New(io.Discard, "", 0))
	if tooSmall.base != pacerMinGap {
		t.Fatalf("过小间隔应夹到 %s，实际 %s", pacerMinGap, tooSmall.base)
	}
	tooBig := newPacer(time.Hour, log.New(io.Discard, "", 0))
	if tooBig.base != pacerMaxGap {
		t.Fatalf("过大间隔应夹到 %s，实际 %s", pacerMaxGap, tooBig.base)
	}
	for i := 0; i < 20; i++ {
		tooBig.feedback(true)
	}
	if tooBig.currentGap() > pacerMaxGap {
		t.Fatalf("退避不应超过上限 %s，实际 %s", pacerMaxGap, tooBig.currentGap())
	}
}

func TestIsRateLimitedMessage(t *testing.T) {
	cases := map[string]bool{
		"SMOM 请求过于频繁：稍后再试":       true,
		"SMOM 拒绝请求（HTTP 502）":     true,
		"业务拒绝：条码不能在当前工序操作":     false,
		"检验方案未审批":                false,
		"too many requests":         true,
	}
	for msg, want := range cases {
		if got := isRateLimitedMessage(msg); got != want {
			t.Errorf("isRateLimitedMessage(%q)=%v, want %v", msg, got, want)
		}
	}
}
