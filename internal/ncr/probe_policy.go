package ncr

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"smom-helper-workbench/internal/smomauth"
	"strings"
)

// Per-installation mapping. A browser cannot supply an employee or a grant.
type probeGrant struct {
	EmployeeID   string `json:"employeeId"`
	EmployeeName string `json:"employeeName"`
}

var employeePattern = regexp.MustCompile("^EMP[0-9]{1,20}$")

func (d *desktop25) grant(r *http.Request) (probeGrant, bool) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if smomauth.IsLAN(r) || !net.ParseIP(host).IsLoopback() || r.Header.Get("Origin") != "http://"+r.Host || d.policyFile == "" {
		return probeGrant{}, false
	}
	cfg, ok := d.auth.Config(r)
	if !ok || cfg.TenantID != "1" || cfg.Account == "" || strings.TrimSuffix(cfg.BaseURL, "/admin-api") != "http://192.168.30.31:48080" {
		return probeGrant{}, false
	}
	return readProbeGrant(d.policyFile, cfg.Account)
}
func readProbeGrant(file, account string) (probeGrant, bool) {
	raw, err := os.ReadFile(file)
	if err != nil || len(raw) > 65536 || account == "" {
		return probeGrant{}, false
	}
	var grants map[string]probeGrant
	if json.Unmarshal(raw, &grants) != nil {
		return probeGrant{}, false
	}
	g, ok := grants[account]
	if !ok || !employeePattern.MatchString(g.EmployeeID) || strings.TrimSpace(g.EmployeeName) != g.EmployeeName || g.EmployeeName == "" || len([]rune(g.EmployeeName)) > 50 || strings.ContainsAny(g.EmployeeName, "\r\n\t") {
		return probeGrant{}, false
	}
	return g, true
}
func probeAccess(g probeGrant, ok bool) map[string]any {
	reason := ""
	if !ok {
		reason = "当前账号未配置实测权限，仅可查询"
	}
	return map[string]any{"allowed": ok, "reason": reason, "employee": g.EmployeeID}
}

func (d *desktop25) policy(w http.ResponseWriter, r *http.Request) {
	g, ok := d.grant(r)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(probeAccess(g, ok))
}
func newDesktop25(auth *smomauth.Store, dataDir string) *desktop25 {
	d := &desktop25{auth: auth}
	if dataDir != "" {
		d.policyFile = filepath.Join(dataDir, "barcode-probe.json")
	}
	return d
}
