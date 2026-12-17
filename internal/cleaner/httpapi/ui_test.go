package httpapi

import (
	"strings"
	"testing"
)

func TestUnifiedLogUsesStructuredRowsAndSharedFilters(t *testing.T) {
	html, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	page, script := string(html), string(js)
	for _, marker := range []string{`id="logRows"`, `id="logLevel"`, `id="logSource"`, `id="logSearch"`, `id="logTechnical"`} {
		if !strings.Contains(page, marker) {
			t.Fatalf("structured log UI missing %s", marker)
		}
	}
	for _, marker := range []string{"parsePlatformLog", "logModules", "renderPlatformLog", "查看原始日志"} {
		if !strings.Contains(script, marker) {
			t.Fatalf("structured log behavior missing %s", marker)
		}
	}
}

func TestMoldingRuleAndReleaseTimelineAreInSharedSettings(t *testing.T) {
	html, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{`id="moldingTargetProcess"`, `id="btnMoldingConfigSave"`, `id="releaseNotes"`} {
		if !strings.Contains(string(html), marker) {
			t.Fatalf("settings UI missing %s", marker)
		}
	}
	for _, marker := range []string{"/api/platform/molding", "release-timeline", "下一工序"} {
		if !strings.Contains(string(js), marker) {
			t.Fatalf("settings behavior missing %s", marker)
		}
	}
}
