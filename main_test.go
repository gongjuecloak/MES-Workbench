package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"smom-helper-workbench/internal/cleaner/logx"
	"smom-helper-workbench/internal/smomauth"
)

func TestWorkbenchPageContainsIntegratedModules(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"/upgrade/", "/route/", "/transfer/", "/legacy-transfer/", "/report/", "/ipqc/", "/flow-compare/", "/cleaner/"} {
		if !strings.Contains(string(b), marker) {
			t.Fatalf("workbench page is missing %s", marker)
		}
	}
}

func TestLoginDefaultsToProductionTenant(t *testing.T) {
	recorder := httptest.NewRecorder()
	index(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(recorder.Body.String(), `<option value="1" selected>正式库 1</option>`) {
		t.Fatal("统一登录默认租户不是正式库 1")
	}
}

func TestPlatformConfigAndLogHaveOneWorkbenchEntry(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, `data-module="connection"`) || strings.Count(s, `data-module="settings"`) != 1 || strings.Count(s, `data-module="logs"`) != 1 {
		t.Fatal("平台连接、配置或日志仍存在重复入口")
	}
	recorder := httptest.NewRecorder()
	index(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	body := recorder.Body.String()
	if strings.Count(body, `id="wbBase"`) != 1 || strings.Count(body, `id="wbTenant"`) != 1 || strings.Contains(body, `data-view="settings"`) || strings.Contains(body, `data-view="log"`) {
		t.Fatal("共享环境、配置或日志仍由业务模块重复维护")
	}
}

func TestMoldingIsStandaloneProductionAssistant(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `data-module="molding"`) || !strings.Contains(s, `molding:{title:'成型过站'`) {
		t.Fatal("成型过站没有作为独立生产助手接入")
	}
	if strings.Contains(s, `data-cleaner-view="molding"`) {
		t.Fatal("成型过站仍嵌套在条码修复子导航")
	}
}

func TestTransferIsStandaloneProductionAssistant(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `data-module="transfer"`) || !strings.Contains(s, `transfer:{title:'移转接收'`) || !strings.Contains(s, `url:'/transfer/'`) {
		t.Fatal("移转接收没有作为独立生产助手接入")
	}
}

func TestLegacyTransferIsStandaloneProductionAssistant(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `data-module="legacyTransfer"`) || !strings.Contains(s, `legacyTransfer:{title:'旧系统自助拨交'`) || !strings.Contains(s, `url:'/legacy-transfer/'`) {
		t.Fatal("旧系统自助拨交没有作为独立生产助手接入")
	}
}

func TestCompletionReportingIsStandaloneProductionAssistant(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `data-module="report"`) || !strings.Contains(s, `report:{title:'完工报工'`) || !strings.Contains(s, `url:'/report/'`) {
		t.Fatal("完工报工没有作为独立生产助手接入")
	}
}

func TestIPQCIsStandaloneQualityAssistant(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, `data-module="ipqc"`) || !strings.Contains(s, `ipqc:{title:'IPQC 过站'`) || !strings.Contains(s, `url:'/ipqc/'`) {
		t.Fatal("IPQC 过站没有作为独立质量助手接入")
	}
}

func TestWorkbenchAlwaysOpensOverview(t *testing.T) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "selectModule('home')") || strings.Contains(s, "location.hash.slice(1)") ||
		!strings.Contains(s, "if(current!=='home')navigateCleaner") || !strings.Contains(s, "if(cleanerView.hidden)return") {
		t.Fatal("工作台启动时没有固定进入总览")
	}
}

func TestSecurityHeadersAllowOnlySameOriginEmbedding(t *testing.T) {
	recorder := httptest.NewRecorder()
	securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if got := recorder.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options = %q", got)
	}
	if policy := recorder.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "frame-ancestors 'self'") || !strings.Contains(policy, "frame-src 'self'") {
		t.Fatalf("unexpected content security policy: %s", policy)
	}
}

func TestRequestLoggerPreservesFlusher(t *testing.T) {
	var got http.Flusher
	handler := logx.LogRequests(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		got, _ = w.(http.Flusher)
		w.WriteHeader(http.StatusNoContent)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/legacy-transfer/api/execute", nil))
	if got == nil {
		t.Fatal("日志中间件吞掉了 http.Flusher，旧系统拨交的实时进度将不可用")
	}
}

func TestWorkbenchRejectsAnonymousSettingsAndCrossSitePosts(t *testing.T) {
	protected := protectWorkbench(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), smomauth.NewStore(http.DefaultClient))
	for _, test := range []struct {
		path, origin string
		status       int
	}{
		{"/api/platform/molding", "", http.StatusUnauthorized},
		{"/api/platform/connection/test", "", http.StatusUnauthorized},
		{"/cleaner/api/detect", "", http.StatusUnauthorized},
		{"/mesconv/api/convert", "", http.StatusUnauthorized},
		{"/mesconv/download", "", http.StatusUnauthorized},
		{"/mesconv/api/config", "https://example.test", http.StatusForbidden},
		{"/api/platform/connection/test", "https://example.test", http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18879"+test.path, nil)
		if test.origin != "" {
			req.Header.Set("Origin", test.origin)
		}
		response := httptest.NewRecorder()
		protected.ServeHTTP(response, req)
		if response.Code != test.status {
			t.Fatalf("%s with origin %q returned %d, want %d", test.path, test.origin, response.Code, test.status)
		}
	}
}

func TestIndexInjectsCleanerWorkspaceDirectly(t *testing.T) {
	recorder := httptest.NewRecorder()
	index(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	body := recorder.Body.String()
	if recorder.Code != http.StatusOK || !strings.Contains(body, `id="cleanerWorkspace"`) || strings.Contains(body, "<!-- CLEANER_WORKSPACE -->") {
		t.Fatalf("cleaner workspace was not injected: status=%d", recorder.Code)
	}
}

func TestCleanerQuickActionsAreExcludedFromGlobalButtonFill(t *testing.T) {
	recorder := httptest.NewRecorder()
	index(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(recorder.Body.String(), `class="quick-action"`) {
		t.Fatal("cleaner quick actions are missing their surface style hook")
	}
	theme, err := webFiles.ReadFile("web/theme.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(theme), ":not(:where(.quick-action") {
		t.Fatal("global button fill would override cleaner quick actions")
	}
}

func TestModulePagesUseSharedTheme(t *testing.T) {
	files := []struct {
		name string
		body string
	}{
		{"upgrade", mustRead(t, "internal/upgrade/web/index.html")},
		{"route", mustRead(t, "internal/route/web/index.html")},
		{"transfer", mustRead(t, "internal/transfer/web/index.html")},
		{"legacytransfer", mustRead(t, "internal/legacytransfer/web/index.html")},
		{"reporting", mustRead(t, "internal/reporting/web/index.html")},
		{"ipqc", mustRead(t, "internal/ipqc/web/index.html")},
		{"flowcompare", mustRead(t, "internal/flowcompare/web/index.html")},
		{"cleaner", mustRead(t, "internal/cleaner/httpapi/static/index.html")},
	}
	for _, file := range files {
		if !strings.Contains(file.body, "/assets/theme.css") || !strings.Contains(file.body, "workbench-nav") {
			t.Fatalf("%s does not use the shared workbench shell", file.name)
		}
	}
	home := mustRead(t, "web/index.html")
	if !strings.Contains(home, "shell-side") || !strings.Contains(home, "module-frame") || !strings.Contains(home, "frameHost") {
		t.Fatal("home does not provide the integrated workbench shell")
	}
}

func mustRead(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
