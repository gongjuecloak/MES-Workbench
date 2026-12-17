package platform

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"smom-helper-workbench/internal/cleaner/appdata"
	"strings"
	"testing"
)

func TestConfigExposesSharedRuntimeSettings(t *testing.T) {
	recorder := httptest.NewRecorder()
	handleConfig(recorder, httptest.NewRequest(http.MethodGet, "/api/platform/config", nil))
	body := recorder.Body.String()
	for _, field := range []string{`"httpTimeout":30`, `"logRetentionDays":30`, `"vault"`} {
		if !strings.Contains(body, field) {
			t.Fatalf("shared config missing %s: %s", field, body)
		}
	}
}

func TestMoldingConfigDefaultsAndPersists(t *testing.T) {
	old := appdata.DirData
	appdata.DirData = t.TempDir()
	defer func() { appdata.DirData = old }()
	if got := MoldingTargetProcess(); got != "入模成型" {
		t.Fatalf("default target=%q", got)
	}
	recorder := httptest.NewRecorder()
	handleMoldingConfig(recorder, httptest.NewRequest(http.MethodPost, "/api/platform/molding", bytes.NewBufferString(`{"targetProcess":"热压成型"}`)))
	if recorder.Code != http.StatusOK || MoldingTargetProcess() != "热压成型" {
		t.Fatalf("status=%d body=%s target=%q", recorder.Code, recorder.Body.String(), MoldingTargetProcess())
	}
}
