// Package matmove 实现「料号迁移」助手：把条码及其整条升阶链（裁切/预型/成型/胶合…）
// 从旧料号（如 61FC2491ABB485NA）迁到同尾缀的新料号（61FC2491ABB485NB）。
//
// 现场场景：
//   - 条码已经过多个工段，旧料号作废，需要把条码主档、工序流水、报工、移转、检验任务、
//     成型绑定、标签记录一并改到新料号的新工单链上；
//   - 流程卡按流水/报工/检验任务实时关联料号，若只改 mes_serial_no 会出现流程卡仍是旧料号、
//     扫码报「前道来源与原报工关联的单据或明细不符」，所以必须整链迁移；
//   - 升阶链里的新工单若存在多个候选，必须由操作人指定，找不到新工单则阻断并提示补建。
//
// 口径（与 2026-12-21 手工迁移 2491B485ABGF2600037/0038 保持一致）：
//   - 会改：mes_serial_no、mes_serial_no_flow（含 source_snapshot 的 serial/allocationProof）、
//     mes_production_report、mes_process_transfer、mes_process_start、mes_serial_scan_record、
//     qms_process_inspection_task、mes_molding_bind_product/order、sys_label_print_record、
//     pmc_wo.need_serial_label；
//   - 不会改：任务/工单累计数量（completed_qty 等）、mes_label_print_log、sys_label_print_task、
//     mes_serial_no_sync、mes_production_report_detail（明细无归属字段）。
//   - 执行前自动备份受影响行；所有更新在单事务内完成，任一条码行版本变化整体回滚。
package matmove

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"smom-helper-workbench/internal/cleaner/appdata"
	"smom-helper-workbench/internal/cleaner/audit"
	"smom-helper-workbench/internal/cleaner/creds"
	"smom-helper-workbench/internal/cleaner/dbx"
	"smom-helper-workbench/internal/cleaner/model"
	"smom-helper-workbench/internal/platform"
	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
)

//go:embed web/index.html
var webFiles embed.FS

const (
	maxBarcodes = 200
	previewTTL  = 10 * time.Minute
)

type server struct {
	auth    *smomauth.Store
	client  *http.Client
	log     *log.Logger
	mu      sync.Mutex
	applyMu sync.Mutex
	pending map[string]*plan
}

type operatorInfo struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type materialInfo struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	RouteID     int64  `json:"routeId"`
	ProductID   int64  `json:"productId"`
	ProductCode string `json:"productCode"`
	ProductName string `json:"productName"`
}

type woOption struct {
	ID            int64  `json:"id"`
	No            string `json:"no"`
	Status        string `json:"status"`
	PlanQty       string `json:"planQty"`
	ReleaseID     int64  `json:"releaseId"`
	ReleaseStatus string `json:"releaseStatus"`
}

type taskMapRow struct {
	OldTaskID      int64  `json:"oldTaskId"`
	OldTaskNo      string `json:"oldTaskNo"`
	RouteProcessID int64  `json:"routeProcessId"`
	ProcessName    string `json:"processName"`
	NewTaskID      int64  `json:"newTaskId"`
	NewTaskNo      string `json:"newTaskNo"`
}

type oldWoPlan struct {
	WoID       int64        `json:"woId"`
	WoNo       string       `json:"woNo"`
	Material   string       `json:"material"`
	Status     string       `json:"status"`
	PlanQty    string       `json:"planQty"`
	Candidates []woOption   `json:"candidates"`
	ChosenNo   string       `json:"chosenNo"`
	ChosenID   int64        `json:"chosenId"`
	Auto       bool         `json:"auto"`
	Issue      string       `json:"issue,omitempty"`
	Tasks      []taskMapRow `json:"tasks"`
}

type stagePlan struct {
	OldMaterial string      `json:"oldMaterial"`
	NewMaterial string      `json:"newMaterial"`
	NewRouteID  int64       `json:"newRouteId"`
	OldWos      []oldWoPlan `json:"oldWos"`
}

type changeRow struct {
	Table string `json:"table"`
	Label string `json:"label"`
	Count int    `json:"count"`
	Note  string `json:"note"`
}

type serialPlan struct {
	Serial   string      `json:"serial"`
	Material string      `json:"material"`
	WoNo     string      `json:"woNo"`
	Status   string      `json:"status"`
	Action   string      `json:"action"` // ready / blocked / invalid
	Message  string      `json:"message"`
	Changes  []changeRow `json:"changes,omitempty"`
	Warnings []string    `json:"warnings,omitempty"`

	serialID   int64
	rowVersion int64
	materialID int64
}

type summary struct {
	Total   int `json:"total"`
	Ready   int `json:"ready"`
	Blocked int `json:"blocked"`
	Invalid int `json:"invalid"`
	Stages  int `json:"stages"`
	OldWos  int `json:"oldWos"`
	NewWos  int `json:"newWos"`
}

type assessment struct {
	OldCode      string       `json:"oldCode"`
	NewCode      string       `json:"newCode"`
	Stages       []stagePlan  `json:"stages"`
	Serials      []serialPlan `json:"serials"`
	Changes      []changeRow  `json:"changes"`
	Summary      summary      `json:"summary"`
	Steps        []string     `json:"steps"`
	Consequences []string     `json:"consequences"`
	Warnings     []string     `json:"warnings"`
	Missing      []string     `json:"missing"`
	fingerprint  string
	res          *resolution
}

type plan struct {
	config    smomauth.Config
	operator  operatorInfo
	barcodes  []string
	oldCode   string
	newCode   string
	overrides map[string]string
	assess    assessment
	until     time.Time
}

// ---------- 内部解析结果 ----------

type newWoInternal struct {
	ID            int64
	No            string
	RouteID       int64
	ReleaseID     int64
	ReleaseStatus string
	MaterialCode  string
	Material      *materialInfo
	TaskByRP      map[int64]int64
	TaskNoByID    map[int64]string
}

type taskOldInfo struct {
	ID             int64
	TaskNo         string
	WoID           int64
	RouteProcessID int64
	ProcessName    string
}

type dbSerial struct {
	ID             int64
	SerialNo       string
	MaterialID     int64
	MaterialCode   string
	MaterialName   string
	ProductID      int64
	ProductCode    string
	ProductName    string
	WoID           int64
	WoNo           string
	TaskID         int64
	RouteID        int64
	RouteProcessID int64
	CurrentStatus  string
	RowVersion     int64
}

type resolution struct {
	oldCode, newCode     string
	suffixOld, suffixNew string
	newMatByCode         map[string]*materialInfo
	oldByWoID            map[int64]*oldWoPlan
	oldWoByNo            map[string]*oldWoPlan
	woMap                map[int64]int64
	newWoByID            map[int64]*newWoInternal
	taskMap              map[int64]int64
	newWoByTask          map[int64]*newWoInternal
	oldTaskByID          map[int64]taskOldInfo
	stages               []stagePlan
	fingerprint          string
}

func Handler(auth *smomauth.Store, appLog *log.Logger, client *http.Client) http.Handler {
	s := &server{auth: auth, client: client, log: appLog, pending: make(map[string]*plan)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("POST /api/preview", s.preview)
	mux.HandleFunc("POST /api/apply", s.apply)
	return auth.Require(mux)
}

func (s *server) index(w http.ResponseWriter, r *http.Request) {
	b, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "页面加载失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

// ---------- 纯逻辑 ----------

func normalizeBarcodes(input []string) ([]string, error) {
	seen := make(map[string]bool)
	out := make([]string, 0, len(input))
	for _, raw := range input {
		tokens := strings.FieldsFunc(raw, func(r rune) bool {
			switch r {
			case ' ', '\t', '\r', '\n', ',', '，', ';', '；':
				return true
			}
			return false
		})
		for _, token := range tokens {
			token = strings.TrimSpace(token)
			if token == "" {
				continue
			}
			if len(token) > 160 {
				return nil, errors.New("条码过长，单个条码不能超过 160 个字符")
			}
			if seen[token] {
				continue
			}
			seen[token] = true
			out = append(out, token)
			if len(out) > maxBarcodes {
				return nil, fmt.Errorf("单批最多 %d 个条码，请分批处理", maxBarcodes)
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("请粘贴至少一个条码")
	}
	return out, nil
}

// diffRule 计算新旧料号的尾缀替换规则，例如 61FC2491ABB485NA → 61FC2491ABB485NB：suffixOld=NA、suffixNew=NB。
func isAlpha(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func diffRule(oldCode, newCode string) (string, string, error) {
	oldCode = strings.ToUpper(strings.TrimSpace(oldCode))
	newCode = strings.ToUpper(strings.TrimSpace(newCode))
	if oldCode == "" || newCode == "" {
		return "", "", errors.New("请填写旧料号与新料号")
	}
	if len(oldCode) != len(newCode) {
		return "", "", errors.New("新旧料号长度必须一致，只能尾部后缀不同")
	}
	if oldCode == newCode {
		return "", "", errors.New("新旧料号相同，无需迁移")
	}
	k := 0
	for k < len(oldCode) && oldCode[k] == newCode[k] {
		k++
	}
	// 把差异点之前连续的字母并入尾缀：…485NA → …485NB 得 NA→NB，而不是 A→B。
	for k > 0 && isAlpha(oldCode[k-1]) && isAlpha(newCode[k-1]) {
		k--
	}
	suffixOld, suffixNew := oldCode[k:], newCode[k:]
	if suffixOld == "" || suffixNew == "" {
		return "", "", errors.New("新旧料号必须只有尾部后缀不同")
	}
	return suffixOld, suffixNew, nil
}

// qualifies 判断料号是否属于同一升阶链（等长且旧尾缀结尾）。
func qualifies(material, oldCode, suffixOld string) bool {
	material = strings.ToUpper(strings.TrimSpace(material))
	if len(material) != len(oldCode) || !strings.HasSuffix(material, suffixOld) {
		return false
	}
	return true
}

func mapCode(material, suffixOld, suffixNew string) string {
	material = strings.ToUpper(strings.TrimSpace(material))
	if !strings.HasSuffix(material, suffixOld) {
		return ""
	}
	return material[:len(material)-len(suffixOld)] + suffixNew
}

func sortOverrides(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}

func fingerprintOf(res *resolution, serials []dbSerial) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "C:%s>%s\n", res.oldCode, res.newCode)
	for _, st := range res.stages {
		fmt.Fprintf(&sb, "S:%s>%s\n", st.OldMaterial, st.NewMaterial)
		for _, ow := range st.OldWos {
			fmt.Fprintf(&sb, "W:%d|%s|%s|%d|%s\n", ow.WoID, ow.WoNo, ow.ChosenNo, ow.ChosenID, ow.Issue)
			for _, t := range ow.Tasks {
				fmt.Fprintf(&sb, "T:%d>%d\n", t.OldTaskID, t.NewTaskID)
			}
		}
	}
	for _, s := range serials {
		fmt.Fprintf(&sb, "R:%d|%s|%s|%d|%d|%d|%d|%d|%s\n", s.ID, s.SerialNo, s.MaterialCode, s.WoID, s.TaskID, s.MaterialID, s.ProductID, s.RowVersion, s.CurrentStatus)
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

// ---------- 数据库读取 ----------

func tenantIDOf(cfg smomauth.Config) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(cfg.TenantID), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("当前登录租户无效")
	}
	return id, nil
}

func openConn() (*pgx.Conn, context.Context, func(), error) {
	params := model.APIParams{UseSaved: true}
	creds.FillCreds(&params)
	if strings.TrimSpace(params.Host) == "" {
		return nil, nil, nil, errors.New("尚未配置 MES 数据库连接，请先在「系统配置」确认数据库连接")
	}
	conn, ctx, _, release, err := dbx.DialAndConnect(params)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("无法连接工作台已配置的 MES 数据库：%s", dbx.FriendlyErr(err))
	}
	return conn, ctx, release, nil
}

func argHolders(start, n int) string {
	holders := make([]string, n)
	for i := 0; i < n; i++ {
		holders[i] = "$" + strconv.Itoa(start+i)
	}
	return strings.Join(holders, ",")
}

func stringArgs(vals []string) []any {
	out := make([]any, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}

func loadMaterialByCode(ctx context.Context, conn *pgx.Conn, tenant int64, code string) (*materialInfo, error) {
	var m materialInfo
	err := conn.QueryRow(ctx, `SELECT m.id, m.material_code, COALESCE(m.material_name,''), COALESCE(m.route_id,0),
 COALESCE(p.id,0), COALESCE(p.product_name,'')
FROM smom.mdm_material m
LEFT JOIN LATERAL (SELECT id, product_name FROM smom.edm_product WHERE tenant_id=$1 AND product_code=m.material_code AND deleted=0 ORDER BY id DESC LIMIT 1) p ON TRUE
WHERE m.tenant_id=$1 AND m.material_code=$2 AND m.deleted=0 ORDER BY m.id DESC LIMIT 1`, tenant, code).
		Scan(&m.ID, &m.Code, &m.Name, &m.RouteID, &m.ProductID, &m.ProductName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询物料 %s 失败：%s", code, dbx.FriendlyErr(err))
	}
	m.ProductCode = m.Code
	return &m, nil
}

func loadSerials(ctx context.Context, conn *pgx.Conn, tenant int64, barcodes []string) (map[string]*dbSerial, error) {
	args := append([]any{tenant}, stringArgs(barcodes)...)
	query := fmt.Sprintf(`SELECT id, serial_no, COALESCE(material_id,0), COALESCE(material_code,''), COALESCE(product_id,0),
 COALESCE(product_code,''), COALESCE(product_name,''), COALESCE(wo_id,0), COALESCE(wo_no,''), COALESCE(task_id,0),
 COALESCE(route_id,0), COALESCE(route_process_id,0), COALESCE(current_status,''), COALESCE(row_version,0)
FROM smom.mes_serial_no WHERE tenant_id=$1 AND serial_no IN (%s) AND deleted=0`, argHolders(2, len(barcodes)))
	rows, err := conn.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询条码失败：%s", dbx.FriendlyErr(err))
	}
	defer rows.Close()
	out := make(map[string]*dbSerial, len(barcodes))
	for rows.Next() {
		var s dbSerial
		if err := rows.Scan(&s.ID, &s.SerialNo, &s.MaterialID, &s.MaterialCode, &s.ProductID, &s.ProductCode, &s.ProductName,
			&s.WoID, &s.WoNo, &s.TaskID, &s.RouteID, &s.RouteProcessID, &s.CurrentStatus, &s.RowVersion); err != nil {
			return nil, fmt.Errorf("读取条码数据失败：%s", dbx.FriendlyErr(err))
		}
		cp := s
		out[s.SerialNo] = &cp
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取条码数据失败：%s", dbx.FriendlyErr(err))
	}
	return out, nil
}

type woRow struct {
	ID       int64
	No       string
	Material string
	Status   string
	PlanQty  string
	RouteID  int64
}

func loadWoRows(ctx context.Context, conn *pgx.Conn, tenant int64, ids []int64) (map[int64]woRow, error) {
	out := make(map[int64]woRow)
	if len(ids) == 0 {
		return out, nil
	}
	holders := make([]string, len(ids))
	args := []any{tenant}
	for i, id := range ids {
		holders[i] = "$" + strconv.Itoa(i+2)
		args = append(args, id)
	}
	rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT id, wo_no, COALESCE(material_code,''), COALESCE(wo_status,''), COALESCE(plan_qty::text,''), COALESCE(route_id,0)
FROM smom.pmc_wo WHERE tenant_id=$1 AND deleted=0 AND id IN (%s)`, strings.Join(holders, ",")), args...)
	if err != nil {
		return nil, fmt.Errorf("查询工单失败：%s", dbx.FriendlyErr(err))
	}
	defer rows.Close()
	for rows.Next() {
		var w woRow
		if err := rows.Scan(&w.ID, &w.No, &w.Material, &w.Status, &w.PlanQty, &w.RouteID); err != nil {
			return nil, fmt.Errorf("读取工单数据失败：%s", dbx.FriendlyErr(err))
		}
		out[w.ID] = w
	}
	return out, rows.Err()
}

func loadCandidates(ctx context.Context, conn *pgx.Conn, tenant int64, materialCode string) ([]woOption, error) {
	rows, err := conn.Query(ctx, `SELECT w.id, w.wo_no, COALESCE(w.wo_status,''), COALESCE(w.plan_qty::text,''),
 COALESCE(l.id,0), COALESCE(l.release_status,'')
FROM smom.pmc_wo w
LEFT JOIN LATERAL (SELECT id, release_status FROM smom.pmc_wo_release_log WHERE tenant_id=w.tenant_id AND wo_id=w.id AND deleted=0 ORDER BY id DESC LIMIT 1) l ON TRUE
WHERE w.tenant_id=$1 AND w.material_code=$2 AND w.deleted=0 ORDER BY w.id DESC LIMIT 20`, tenant, materialCode)
	if err != nil {
		return nil, fmt.Errorf("查询新料号工单失败：%s", dbx.FriendlyErr(err))
	}
	defer rows.Close()
	var out []woOption
	for rows.Next() {
		var o woOption
		if err := rows.Scan(&o.ID, &o.No, &o.Status, &o.PlanQty, &o.ReleaseID, &o.ReleaseStatus); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func loadTasksOfWo(ctx context.Context, conn *pgx.Conn, tenant, woID int64) ([]taskOldInfo, error) {
	rows, err := conn.Query(ctx, `SELECT id, COALESCE(task_no,''), COALESCE(wo_id,0), COALESCE(route_process_id,0), COALESCE(process_name,'')
FROM smom.mes_process_task WHERE tenant_id=$1 AND wo_id=$2 AND deleted=0 ORDER BY route_process_id, id`, tenant, woID)
	if err != nil {
		return nil, fmt.Errorf("查询工单任务失败：%s", dbx.FriendlyErr(err))
	}
	defer rows.Close()
	var out []taskOldInfo
	for rows.Next() {
		var t taskOldInfo
		if err := rows.Scan(&t.ID, &t.TaskNo, &t.WoID, &t.RouteProcessID, &t.ProcessName); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// buildResolution 解析升阶链、映射旧工单→新工单、旧任务→新任务。
func buildResolution(ctx context.Context, conn *pgx.Conn, tenant int64, oldCode, newCode string, barcodes []string, overrides map[string]string) (*resolution, []dbSerial, map[string]*dbSerial, error) {
	oldCode = strings.ToUpper(strings.TrimSpace(oldCode))
	newCode = strings.ToUpper(strings.TrimSpace(newCode))
	suffixOld, suffixNew, err := diffRule(oldCode, newCode)
	if err != nil {
		return nil, nil, nil, err
	}
	oldMat, err := loadMaterialByCode(ctx, conn, tenant, oldCode)
	if err != nil {
		return nil, nil, nil, err
	}
	if oldMat == nil {
		return nil, nil, nil, fmt.Errorf("旧料号 %s 在物料档案中不存在", oldCode)
	}
	newMat, err := loadMaterialByCode(ctx, conn, tenant, newCode)
	if err != nil {
		return nil, nil, nil, err
	}
	if newMat == nil {
		return nil, nil, nil, fmt.Errorf("新料号 %s 在物料档案中不存在，请先建档", newCode)
	}
	serialsMap, err := loadSerials(ctx, conn, tenant, barcodes)
	if err != nil {
		return nil, nil, nil, err
	}
	res := &resolution{
		oldCode: oldCode, newCode: newCode, suffixOld: suffixOld, suffixNew: suffixNew,
		newMatByCode: map[string]*materialInfo{newCode: newMat},
		oldByWoID:    map[int64]*oldWoPlan{}, oldWoByNo: map[string]*oldWoPlan{},
		newWoByID: map[int64]*newWoInternal{}, taskMap: map[int64]int64{},
		newWoByTask: map[int64]*newWoInternal{}, oldTaskByID: map[int64]taskOldInfo{},
	}

	// 收集条码涉及的旧工单 id
	woIDSet := map[int64]bool{}
	var barcodeList []string
	for _, bc := range barcodes {
		barcodeList = append(barcodeList, bc)
	}
	var serialList []dbSerial
	for _, bc := range barcodes {
		s := serialsMap[bc]
		if s == nil {
			continue
		}
		serialList = append(serialList, *s)
		if s.WoID > 0 {
			woIDSet[s.WoID] = true
		}
	}
	if len(serialList) > 0 {
		rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT DISTINCT COALESCE(wo_id,0), COALESCE(from_wo_id,0), COALESCE(from_mo_id,0)
FROM smom.mes_serial_no_flow WHERE tenant_id=$1 AND deleted=0 AND serial_no IN (%s)`, argHolders(2, len(barcodeList))),
			append([]any{tenant}, stringArgs(barcodeList)...)...)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("查询条码流水失败：%s", dbx.FriendlyErr(err))
		}
		for rows.Next() {
			var a, b, c int64
			if err := rows.Scan(&a, &b, &c); err != nil {
				rows.Close()
				return nil, nil, nil, err
			}
			for _, v := range []int64{a, b, c} {
				if v > 0 {
					woIDSet[v] = true
				}
			}
		}
		rows.Close()
	}
	var woIDs []int64
	for id := range woIDSet {
		woIDs = append(woIDs, id)
	}
	oldWos, err := loadWoRows(ctx, conn, tenant, woIDs)
	if err != nil {
		return nil, nil, nil, err
	}

	// 找出属于升阶链的旧工单（料号符合尾缀规则且存在对应新料号）
	type stageAcc struct {
		oldMaterial string
		newMat      *materialInfo
		oldWos      []woRow
	}
	stageMap := map[string]*stageAcc{}
	for _, w := range oldWos {
		if !qualifies(w.Material, oldCode, suffixOld) {
			continue
		}
		nmCode := mapCode(w.Material, suffixOld, suffixNew)
		nm := res.newMatByCode[nmCode]
		if nm == nil {
			nm, err = loadMaterialByCode(ctx, conn, tenant, nmCode)
			if err != nil {
				return nil, nil, nil, err
			}
			if nm == nil {
				continue
			}
			res.newMatByCode[nmCode] = nm
		}
		acc := stageMap[w.Material]
		if acc == nil {
			acc = &stageAcc{oldMaterial: w.Material, newMat: nm}
			stageMap[w.Material] = acc
		}
		acc.oldWos = append(acc.oldWos, w)
	}

	// 逐个旧工单：选新工单、映射任务
	missing := []string{}
	for _, acc := range stageMap {
		sort.Slice(acc.oldWos, func(i, j int) bool { return acc.oldWos[i].ID < acc.oldWos[j].ID })
		st := stagePlan{OldMaterial: acc.oldMaterial, NewMaterial: acc.newMat.Code, NewRouteID: acc.newMat.RouteID}
		for _, w := range acc.oldWos {
			op := oldWoPlan{WoID: w.ID, WoNo: w.No, Material: w.Material, Status: w.Status, PlanQty: w.PlanQty}
			cands, err := loadCandidates(ctx, conn, tenant, acc.newMat.Code)
			if err != nil {
				return nil, nil, nil, err
			}
			op.Candidates = cands
			chosenNo := strings.TrimSpace(overrides[w.No])
			if chosenNo == "" {
				chosenNo = strings.TrimSpace(overrides[strconv.FormatInt(w.ID, 10)])
			}
			if chosenNo == "" && len(cands) == 1 {
				chosenNo = cands[0].No
				op.Auto = true
			}
			if chosenNo == "" {
				if len(cands) == 0 {
					op.Issue = fmt.Sprintf("新料号 %s 没有可用工单，请先补建并下达", acc.newMat.Code)
					missing = append(missing, fmt.Sprintf("%s（%s）缺新料号 %s 工单", w.No, w.Material, acc.newMat.Code))
				} else {
					op.Issue = fmt.Sprintf("新料号 %s 有 %d 个候选工单，请在下方选择目标工单后重新预检", acc.newMat.Code, len(cands))
				}
			} else {
				var chosen *woOption
				for i := range cands {
					if strings.EqualFold(cands[i].No, chosenNo) || strconv.FormatInt(cands[i].ID, 10) == chosenNo {
						chosen = &cands[i]
						break
					}
				}
				if chosen == nil {
					op.Issue = fmt.Sprintf("指定的目标工单 %s 不是新料号 %s 的工单", chosenNo, acc.newMat.Code)
				} else if chosen.ReleaseStatus != "" && !strings.EqualFold(chosen.ReleaseStatus, "RELEASED") {
					op.Issue = fmt.Sprintf("目标工单 %s 最新下达状态为 %s，仅支持已下达（RELEASED）的工单", chosen.No, chosen.ReleaseStatus)
				} else if chosen.ReleaseID == 0 {
					op.Issue = fmt.Sprintf("目标工单 %s 尚无下达记录，请先下达", chosen.No)
				} else {
					op.ChosenNo = chosen.No
					op.ChosenID = chosen.ID
				}
			}
			if op.ChosenID > 0 {
				nw := &newWoInternal{ID: op.ChosenID, No: op.ChosenNo, MaterialCode: acc.newMat.Code, Material: acc.newMat,
					TaskByRP: map[int64]int64{}, TaskNoByID: map[int64]string{}}
				for _, c := range cands {
					if c.ID == op.ChosenID {
						nw.ReleaseID, nw.ReleaseStatus = c.ReleaseID, c.ReleaseStatus
					}
				}
				var routeID int64
				if err := conn.QueryRow(ctx, `SELECT COALESCE(route_id,0) FROM smom.pmc_wo WHERE tenant_id=$1 AND id=$2`, tenant, nw.ID).Scan(&routeID); err == nil {
					nw.RouteID = routeID
				}
				newTasks, err := loadTasksOfWo(ctx, conn, tenant, nw.ID)
				if err != nil {
					return nil, nil, nil, err
				}
				for _, nt := range newTasks {
					if _, exists := nw.TaskByRP[nt.RouteProcessID]; !exists {
						nw.TaskByRP[nt.RouteProcessID] = nt.ID
					}
					nw.TaskNoByID[nt.ID] = nt.TaskNo
					res.newWoByTask[nt.ID] = nw
				}
				oldTasks, err := loadTasksOfWo(ctx, conn, tenant, w.ID)
				if err != nil {
					return nil, nil, nil, err
				}
				for _, ot := range oldTasks {
					res.oldTaskByID[ot.ID] = ot
					row := taskMapRow{OldTaskID: ot.ID, OldTaskNo: ot.TaskNo, RouteProcessID: ot.RouteProcessID, ProcessName: ot.ProcessName}
					if ntID, ok := nw.TaskByRP[ot.RouteProcessID]; ok {
						row.NewTaskID, row.NewTaskNo = ntID, nw.TaskNoByID[ntID]
						res.taskMap[ot.ID] = ntID
					} else {
						// 某节点缺任务不直接阻断整单，仅记录；条码当前任务缺映射时才阻断
						_ = missing
					}
					op.Tasks = append(op.Tasks, row)
				}
				res.newWoByID[nw.ID] = nw
			}
			opCopy := op
			res.oldByWoID[w.ID] = &opCopy
			res.oldWoByNo[w.No] = &opCopy
			st.OldWos = append(st.OldWos, op)
		}
		res.stages = append(res.stages, st)
	}
	sort.Slice(res.stages, func(i, j int) bool { return res.stages[i].NewRouteID < res.stages[j].NewRouteID })
	// 重新绑定指针：stages 中的副本不是 map 里的指针，需要按 woId 回填更新结果
	resold := map[int64]*oldWoPlan{}
	for i := range res.stages {
		for j := range res.stages[i].OldWos {
			ow := &res.stages[i].OldWos[j]
			// 任务映射已加入 res.taskMap；回填到映射引用
			resold[ow.WoID] = ow
		}
	}
	// 以 stages 中的值作为权威来源（它们包含任务映射与选定结果）
	for id, ow := range resold {
		cp := *ow
		res.oldByWoID[id] = &cp
		res.oldWoByNo[cp.WoNo] = &cp
	}
	res.fingerprint = "" // 由调用方填充
	res.woMap = map[int64]int64{}
	for oid, ow := range res.oldByWoID {
		if ow.ChosenID > 0 {
			res.woMap[oid] = ow.ChosenID
		}
	}

	// 组装 serial 列表顺序：按输入条码顺序
	ordered := make([]dbSerial, 0, len(barcodes))
	for _, bc := range barcodes {
		if s := serialsMap[bc]; s != nil {
			ordered = append(ordered, *s)
		}
	}
	return res, ordered, serialsMap, nil
}

// ---------- 预检评估 ----------

func count1(ctx context.Context, conn *pgx.Conn, sql string, args ...any) (int, error) {
	var n int
	err := conn.QueryRow(ctx, sql, args...).Scan(&n)
	return n, err
}

func buildSerialPlan(ctx context.Context, conn *pgx.Conn, tenant int64, bc string, s *dbSerial, res *resolution) serialPlan {
	sp := serialPlan{Serial: bc}
	if s == nil {
		sp.Action = "invalid"
		sp.Message = "条码不存在或已删除"
		return sp
	}
	sp.Material, sp.WoNo, sp.Status = s.MaterialCode, s.WoNo, s.CurrentStatus
	sp.serialID, sp.rowVersion, sp.materialID = s.ID, s.RowVersion, s.MaterialID
	if !qualifies(s.MaterialCode, res.oldCode, res.suffixOld) {
		sp.Action = "invalid"
		sp.Message = fmt.Sprintf("条码料号 %s 不在 %s → %s 的替换规则内", s.MaterialCode, res.oldCode, res.newCode)
		return sp
	}
	nmCode := mapCode(s.MaterialCode, res.suffixOld, res.suffixNew)
	if res.newMatByCode[nmCode] == nil {
		sp.Action = "blocked"
		sp.Message = fmt.Sprintf("新料号 %s 未建档，无法迁移", nmCode)
		return sp
	}
	ow := res.oldByWoID[s.WoID]
	if ow == nil {
		sp.Action = "blocked"
		sp.Message = fmt.Sprintf("当前工单 %s（料号 %s）不在升阶链中，或工单已删除", s.WoNo, s.MaterialCode)
		return sp
	}
	if ow.Issue != "" {
		sp.Action = "blocked"
		sp.Message = ow.Issue
		return sp
	}
	nw := res.newWoByID[ow.ChosenID]
	if nw == nil {
		sp.Action = "blocked"
		sp.Message = "未解析到目标工单"
		return sp
	}
	if s.TaskID > 0 {
		if _, ok := res.taskMap[s.TaskID]; !ok {
			sp.Action = "blocked"
			sp.Message = fmt.Sprintf("旧任务 #%d 在目标工单 %s 缺少同工序节点任务", s.TaskID, nw.No)
			return sp
		}
	}
	sp.Action = "ready"
	if s.TaskID > 0 {
		sp.Message = fmt.Sprintf("料号 %s → %s，工单 %s → %s", s.MaterialCode, nmCode, s.WoNo, nw.No)
	} else {
		sp.Message = fmt.Sprintf("料号 %s → %s，工单 %s → %s", s.MaterialCode, nmCode, s.WoNo, nw.No)
	}

	// 统计影响行数
	add := func(table, label, note, sql string, args ...any) {
		n, err := count1(ctx, conn, sql, args...)
		if err != nil {
			return
		}
		if n > 0 {
			sp.Changes = append(sp.Changes, changeRow{Table: table, Label: label, Count: n, Note: note})
		}
	}
	add("mes_serial_no", "条码主档", "料号/产品/工单/任务/下达记录", `SELECT count(*) FROM smom.mes_serial_no WHERE tenant_id=$1 AND id=$2`, tenant, s.ID)
	add("mes_serial_no_flow", "工序流水", "归属/任务/来源快照/校验快照", `SELECT count(*) FROM smom.mes_serial_no_flow WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0`, tenant, bc)
	add("mes_production_report", "生产报工", "工单/任务/产品/物料（含明细关联的报工头）", `SELECT count(*) FROM smom.mes_production_report WHERE tenant_id=$1 AND deleted=0 AND (serial_no=$2 OR id IN (SELECT report_id FROM smom.mes_production_report_detail WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0))`, tenant, bc)
	add("mes_process_transfer", "工序移转", "工单/任务/产品/物料/路线", `SELECT count(*) FROM smom.mes_process_transfer WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0`, tenant, bc)
	add("mes_process_start", "开工记录", "工单/任务/路线", `SELECT count(*) FROM smom.mes_process_start WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0`, tenant, bc)
	add("mes_serial_scan_record", "扫码记录", "工单/任务", `SELECT count(*) FROM smom.mes_serial_scan_record WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0`, tenant, bc)
	add("qms_process_inspection_task", "过程检验任务", "工单/产品/检验方案", `SELECT count(*) FROM smom.qms_process_inspection_task WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0`, tenant, bc)
	add("mes_molding_bind_product", "成型绑定明细", "产品/绑定单归属", `SELECT count(*) FROM smom.mes_molding_bind_product WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0`, tenant, bc)
	add("sys_label_print_record", "标签打印记录", "业务单/料号/任务", `SELECT count(*) FROM smom.sys_label_print_record WHERE tenant_id=$1 AND serial_number=$2 AND deleted=0`, tenant, bc)
	add("pmc_wo", "目标工单", "need_serial_label 置为 1", `SELECT count(*) FROM smom.pmc_wo WHERE tenant_id=$1 AND id=$2 AND deleted=0 AND COALESCE(need_serial_label,'0')<>'1'`, tenant, nw.ID)
	return sp
}

func aggregateChanges(serials []serialPlan) []changeRow {
	order := []string{"mes_serial_no", "mes_serial_no_flow", "mes_production_report", "mes_process_transfer", "mes_process_start", "mes_serial_scan_record", "qms_process_inspection_task", "mes_molding_bind_product", "sys_label_print_record", "pmc_wo"}
	agg := map[string]*changeRow{}
	for _, sp := range serials {
		for _, c := range sp.Changes {
			a := agg[c.Table]
			if a == nil {
				cp := c
				cp.Count = 0
				a = &cp
				agg[c.Table] = a
			}
			a.Count += c.Count
		}
	}
	out := make([]changeRow, 0, len(agg))
	for _, t := range order {
		if a := agg[t]; a != nil {
			out = append(out, *a)
		}
	}
	return out
}

func assessWithConn(ctx context.Context, conn *pgx.Conn, tenant int64, oldCode, newCode string, barcodes []string, overrides map[string]string) (assessment, error) {
	var a assessment
	a.OldCode = strings.ToUpper(strings.TrimSpace(oldCode))
	a.NewCode = strings.ToUpper(strings.TrimSpace(newCode))
	res, ordered, serialsMap, err := buildResolution(ctx, conn, tenant, oldCode, newCode, barcodes, overrides)
	if err != nil {
		return a, err
	}
	res.fingerprint = fingerprintOf(res, ordered)
	a.fingerprint = res.fingerprint
	a.res = res
	a.Stages = res.stages

	// 按输入顺序生成 serialPlan（无效条码也保留）
	var serials []serialPlan
	for _, bc := range barcodes {
		serials = append(serials, buildSerialPlan(ctx, conn, tenant, bc, serialsMap[bc], res))
	}
	a.Serials = serials
	a.Changes = aggregateChanges(serials)

	seenNew := map[int64]bool{}
	seenOld := map[int64]bool{}
	newSet := map[string]bool{}
	for _, sp := range serials {
		switch sp.Action {
		case "ready":
			a.Summary.Ready++
		case "blocked":
			a.Summary.Blocked++
		case "invalid":
			a.Summary.Invalid++
		}
	}
	a.Summary.Total = len(serials)
	a.Summary.Stages = len(res.stages)
	for _, st := range res.stages {
		for _, ow := range st.OldWos {
			if !seenOld[ow.WoID] {
				seenOld[ow.WoID] = true
				a.Summary.OldWos++
			}
			if ow.ChosenID > 0 && !seenNew[ow.ChosenID] {
				seenNew[ow.ChosenID] = true
				newSet[ow.ChosenNo] = true
			}
		}
	}
	a.Summary.NewWos = len(seenNew)

	missing := map[string]bool{}
	for _, st := range res.stages {
		for _, ow := range st.OldWos {
			if ow.Issue != "" && strings.Contains(ow.Issue, "没有可用工单") {
				missing[fmt.Sprintf("%s（%s）缺新料号 %s 工单", ow.WoNo, ow.Material, st.NewMaterial)] = true
			}
			for _, t := range ow.Tasks {
				if t.NewTaskID == 0 {
					missing[fmt.Sprintf("%s 缺路线节点 %d（%s）任务", ow.ChosenNo, t.RouteProcessID, t.ProcessName)] = true
				}
			}
		}
	}
	for k := range missing {
		a.Missing = append(a.Missing, k)
	}
	sort.Strings(a.Missing)

	a.Steps = []string{
		"1. 输入条码与新旧料号：新旧料号等长，仅尾部后缀不同（如 61FC…NA → 61FC…NB）。",
		"2. 预检解析：按条码流水的工单履历识别升阶链各阶段（裁切/预型/成型/胶合…），逐阶段找到同后缀的新料号、新工单与同工序任务。",
		"3. 核对映射：新工单有多个候选时必须在升阶链映射里选定；缺新工单或缺路线节点任务的阶段会被阻断，请先补建工单/任务。",
		"4. 确认执行：系统自动备份受影响行，在单个数据库事务内更新全部归属、料号与来源快照，任一条码行版本变化整体回滚。",
		"5. 查看结果：成功后可回流程卡与检验页面复核；如需回退可用备份目录的数据恢复。",
	}
	a.Consequences = []string{
		"会修改：条码主档、工序流水（含来源快照 serial 与校验快照 allocationProof）、生产报工、工序移转、开工记录、扫码记录、过程检验任务（含按新料号匹配检验方案）、成型绑定明细/单、标签打印记录、目标工单 need_serial_label。",
		"不会修改：任务/工单累计数量（completed_qty 等）不重算；mes_label_print_log、sys_label_print_task、mes_serial_no_sync 等批次级记录不动；mes_production_report_detail 不改。",
		"扫码校验依赖流水快照里的 allocationProof（任务/工单成员/单据引用），助手会同步改写；若仍有其它来源校验不通过，需要按提示单独处理。",
		"执行人为当前登录的 SMOM 账号（写入 updater / operator_id），请确认账号与现场操作一致。",
		"执行前自动生成备份目录；失败时整体回滚，但已生成的历史业务单据（报工/移转/检验）的归属会按新工单链重算，请知悉对报表口径的影响。",
	}
	a.Warnings = []string{
		"本操作会同时改动多个业务表，不可在无备份情况下手工重复执行；请务必先预检并核对升阶链映射与受影响行数。",
		"同一条码重复执行会提示「已在目标」或阻断，不会重复累积。",
	}
	return a, nil
}

// ---------- HTTP ----------

func (s *server) currentOperator(ctx context.Context, cfg smomauth.Config) (operatorInfo, error) {
	raw, _, err := smomclient.Request(ctx, s.client, cfg, http.MethodGet, "/system/user/profile/get", nil)
	if err != nil {
		return operatorInfo{}, fmt.Errorf("读取当前用户资料失败：%s", smomclient.SafeError(err, cfg.Token))
	}
	var profile struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Nickname string `json:"nickname"`
	}
	if err := json.Unmarshal(raw, &profile); err != nil {
		return operatorInfo{}, errors.New("当前用户资料响应格式异常")
	}
	if profile.ID <= 0 {
		return operatorInfo{}, errors.New("当前用户缺少有效用户 ID")
	}
	name := strings.TrimSpace(profile.Nickname)
	if name == "" {
		name = strings.TrimSpace(profile.Username)
	}
	if name == "" {
		name = cfg.Account
	}
	return operatorInfo{ID: profile.ID, Name: name}, nil
}

type previewRequest struct {
	OldCode   string            `json:"oldCode"`
	NewCode   string            `json:"newCode"`
	Barcodes  []string          `json:"barcodes"`
	Overrides map[string]string `json:"overrides"`
}

func (s *server) preview(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.auth.Config(r)
	if !ok {
		smomclient.WriteError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	var input previewRequest
	if err := smomclient.DecodeJSON(r.Body, &input, 512<<10); err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	barcodes, err := normalizeBarcodes(input.Barcodes)
	if err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	oldCode := strings.ToUpper(strings.TrimSpace(input.OldCode))
	newCode := strings.ToUpper(strings.TrimSpace(input.NewCode))
	if _, _, err := diffRule(oldCode, newCode); err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	if input.Overrides == nil {
		input.Overrides = map[string]string{}
	}
	tenant, err := tenantIDOf(cfg)
	if err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	op, err := s.currentOperator(r.Context(), cfg)
	if err != nil {
		smomclient.WriteError(w, http.StatusBadGateway, err)
		return
	}
	conn, ctx, release, err := openConn()
	if err != nil {
		smomclient.WriteError(w, http.StatusBadGateway, err)
		return
	}
	defer release()
	a, err := assessWithConn(ctx, conn, tenant, oldCode, newCode, barcodes, input.Overrides)
	if err != nil {
		smomclient.WriteError(w, http.StatusConflict, err)
		return
	}
	id, err := smomclient.RandomIDErr(18)
	if err != nil {
		smomclient.WriteError(w, http.StatusInternalServerError, errors.New("无法生成预检编号"))
		return
	}
	s.mu.Lock()
	for key, saved := range s.pending {
		if time.Now().After(saved.until) || saved.config == cfg {
			delete(s.pending, key)
		}
	}
	s.pending[id] = &plan{
		config: cfg, operator: op, barcodes: barcodes, oldCode: oldCode, newCode: newCode,
		overrides: input.Overrides, assess: a, until: time.Now().Add(previewTTL),
	}
	s.mu.Unlock()
	smomclient.WriteJSON(w, http.StatusOK, map[string]any{
		"previewId":    id,
		"operator":     op,
		"oldCode":      a.OldCode,
		"newCode":      a.NewCode,
		"stages":       a.Stages,
		"serials":      a.Serials,
		"changes":      a.Changes,
		"summary":      a.Summary,
		"steps":        a.Steps,
		"consequences": a.Consequences,
		"warnings":     a.Warnings,
		"missing":      a.Missing,
	})
}

type applyRequest struct {
	PreviewID string `json:"previewId"`
}

type applyResult struct {
	OK        bool     `json:"ok"`
	OpID      string   `json:"opId"`
	BackupDir string   `json:"backupDir,omitempty"`
	Ready     int      `json:"ready"`
	Blocked   int      `json:"blocked"`
	Invalid   int      `json:"invalid"`
	Tables    []string `json:"tables"`
	NewWos    []string `json:"newWos"`
}

func (s *server) apply(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.auth.Config(r)
	if !ok {
		smomclient.WriteError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	var input applyRequest
	if err := smomclient.DecodeJSON(r.Body, &input, 4096); err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(input.PreviewID) == "" {
		smomclient.WriteError(w, http.StatusBadRequest, errors.New("缺少预检编号，请先预检"))
		return
	}
	if !s.applyMu.TryLock() {
		smomclient.WriteError(w, http.StatusConflict, errors.New("已有变更正在执行，请稍候"))
		return
	}
	defer s.applyMu.Unlock()

	s.mu.Lock()
	saved, exists := s.pending[input.PreviewID]
	if exists && saved.config == cfg {
		delete(s.pending, input.PreviewID)
	} else {
		exists = false
	}
	s.mu.Unlock()
	if !exists || time.Now().After(saved.until) {
		smomclient.WriteError(w, http.StatusConflict, errors.New("预检已失效，请重新预检"))
		return
	}
	tenant, err := tenantIDOf(cfg)
	if err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	conn, ctx, release, err := openConn()
	if err != nil {
		smomclient.WriteError(w, http.StatusBadGateway, err)
		return
	}
	defer release()

	current, err := assessWithConn(ctx, conn, tenant, saved.oldCode, saved.newCode, saved.barcodes, saved.overrides)
	if err != nil {
		smomclient.WriteError(w, http.StatusConflict, fmt.Errorf("执行前复核失败：%v", err))
		return
	}
	if current.fingerprint != saved.assess.fingerprint {
		smomclient.WriteError(w, http.StatusConflict, errors.New("预检后数据已变化，请重新预检"))
		return
	}
	var ready []serialPlan
	for _, sp := range current.Serials {
		if sp.Action == "ready" {
			ready = append(ready, sp)
		}
	}
	if len(ready) == 0 {
		smomclient.WriteError(w, http.StatusConflict, errors.New("没有可执行的条码：全部被阻断或无效，请按提示处理后再预检"))
		return
	}

	// 备份
	if err := os.MkdirAll(appdata.DirBackups, 0o755); err != nil {
		smomclient.WriteError(w, http.StatusInternalServerError, errors.New("无法创建备份目录"))
		return
	}
	backupDir, err := os.MkdirTemp(appdata.DirBackups, "material-move-")
	if err != nil {
		smomclient.WriteError(w, http.StatusInternalServerError, errors.New("无法创建执行前备份目录"))
		return
	}
	serialList := make([]string, 0, len(ready))
	for _, sp := range ready {
		serialList = append(serialList, sp.Serial)
	}
	inList := argHolders(2, len(serialList))
	snArgs := append([]any{tenant}, stringArgs(serialList)...)
	backupRows := []model.Op{
		{Key: "serials", Label: "mes_serial_no", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.mes_serial_no WHERE tenant_id=$1 AND serial_no IN (%s) ORDER BY id", inList), Args: snArgs},
		{Key: "serial-flows", Label: "mes_serial_no_flow", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.mes_serial_no_flow WHERE tenant_id=$1 AND serial_no IN (%s) ORDER BY id", inList), Args: snArgs},
		{Key: "reports", Label: "mes_production_report", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.mes_production_report WHERE tenant_id=$1 AND (serial_no IN (%s) OR id IN (SELECT report_id FROM smom.mes_production_report_detail WHERE tenant_id=$1 AND serial_no IN (%s))) ORDER BY id", inList, inList), Args: snArgs},
		{Key: "transfers", Label: "mes_process_transfer", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.mes_process_transfer WHERE tenant_id=$1 AND serial_no IN (%s) ORDER BY id", inList), Args: snArgs},
		{Key: "starts", Label: "mes_process_start", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.mes_process_start WHERE tenant_id=$1 AND serial_no IN (%s) ORDER BY id", inList), Args: snArgs},
		{Key: "scans", Label: "mes_serial_scan_record", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.mes_serial_scan_record WHERE tenant_id=$1 AND serial_no IN (%s) ORDER BY id", inList), Args: snArgs},
		{Key: "qms-tasks", Label: "qms_process_inspection_task", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.qms_process_inspection_task WHERE tenant_id=$1 AND serial_no IN (%s) ORDER BY id", inList), Args: snArgs},
		{Key: "molding-products", Label: "mes_molding_bind_product", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.mes_molding_bind_product WHERE tenant_id=$1 AND serial_no IN (%s) ORDER BY id", inList), Args: snArgs},
		{Key: "label-records", Label: "sys_label_print_record", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.sys_label_print_record WHERE tenant_id=$1 AND serial_number IN (%s) ORDER BY id", inList), Args: snArgs},
		{Key: "molding-orders", Label: "mes_molding_bind_order", Kind: "select", SQL: fmt.Sprintf("SELECT * FROM smom.mes_molding_bind_order WHERE tenant_id=$1 AND id IN (SELECT bind_id FROM smom.mes_molding_bind_product WHERE tenant_id=$1 AND serial_no IN (%s)) ORDER BY id", inList), Args: snArgs},
	}
	var targetWoIDs []int64
	seenTarget := map[int64]bool{}
	for _, st := range current.res.stages {
		for _, ow := range st.OldWos {
			if ow.ChosenID > 0 && !seenTarget[ow.ChosenID] {
				seenTarget[ow.ChosenID] = true
				targetWoIDs = append(targetWoIDs, ow.ChosenID)
			}
		}
	}
	if len(targetWoIDs) > 0 {
		backupRows = append(backupRows, model.Op{Key: "target-wos", Label: "pmc_wo", Kind: "select",
			SQL: "SELECT * FROM smom.pmc_wo WHERE tenant_id=$1 AND id = ANY($2) ORDER BY id", Args: []any{tenant, targetWoIDs}})
	}
	if err := dbx.BackupRows(ctx, conn, backupRows, backupDir); err != nil {
		smomclient.WriteError(w, http.StatusInternalServerError, fmt.Errorf("执行前备份失败，已中止：%s", dbx.FriendlyErr(err)))
		return
	}

	started := time.Now()
	entry := audit.Entry{Op: "material_move", OpID: smomclient.RandomID(16), WoNo: saved.newCode,
		Operator: saved.operator.Name, KeepRows: len(ready), Steps: len(ready), BackupDir: backupDir}
	result := applyResult{OK: true, OpID: entry.OpID, BackupDir: backupDir, Ready: len(ready)}
	for _, sp := range current.Serials {
		switch sp.Action {
		case "blocked":
			result.Blocked++
		case "invalid":
			result.Invalid++
		}
	}
	defer func() {
		entry.DurMs = time.Since(started).Milliseconds()
		if err := audit.Append(entry); err != nil {
			s.log.Printf("料号迁移流水保存失败：%v", err)
		}
	}()

	platform.ActiveJobs.Add(1)
	defer platform.ActiveJobs.Add(-1)
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		smomclient.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": "无法开始数据库事务", "ok": false, "backupDir": backupDir})
		return
	}
	defer tx.Rollback(ctx)
	fail := func(message string) {
		_ = tx.Rollback(ctx)
		entry.OK = false
		entry.Error = message
		smomclient.WriteJSON(w, http.StatusInternalServerError, map[string]any{
			"error": message, "ok": false, "backupDir": backupDir, "rolledBack": true,
		})
	}
	opID := strconv.FormatInt(saved.operator.ID, 10)
	noteTables := map[string]bool{}
	noteNewWo := map[string]bool{}
	res := current.res
	for _, sp := range ready {
		if err := applySerial(ctx, tx, tenant, opID, saved.newCode, sp, res, noteTables, noteNewWo); err != nil {
			fail(err.Error())
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		entry.Error = "提交结果待确认，请重新预检核对"
		smomclient.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": entry.Error, "ok": false, "backupDir": backupDir})
		return
	}
	entry.OK = true
	entry.Result = fmt.Sprintf("迁移 %d 个条码，阻断 %d 个，无效 %d 个", result.Ready, result.Blocked, result.Invalid)
	for t := range noteTables {
		result.Tables = append(result.Tables, t)
	}
	sort.Strings(result.Tables)
	for t := range noteNewWo {
		result.NewWos = append(result.NewWos, t)
	}
	sort.Strings(result.NewWos)
	s.log.Printf("INFO material_move op=%s %s->%s ready=%d blocked=%d invalid=%d backup=%s",
		entry.OpID, saved.oldCode, saved.newCode, result.Ready, result.Blocked, result.Invalid, backupDir)
	smomclient.WriteJSON(w, http.StatusOK, result)
}

// ---------- 执行单个条码 ----------

func toInt64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case int64:
		return x
	case int:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

func mapIntList(v any, m map[int64]int64) ([]any, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]any, len(arr))
	changed := false
	for i, it := range arr {
		id := toInt64(it)
		if nid, ok := m[id]; ok && nid != id {
			out[i] = nid
			changed = true
		} else {
			out[i] = it
		}
	}
	return out, changed
}

// rewriteSnapshot 把 source_snapshot 中的 serial 对象与 allocationProof 改到新工单链。
func rewriteSnapshot(raw []byte, serialNo string, res *resolution, nw *newWoInternal) ([]byte, bool, error) {
	if len(raw) == 0 {
		return raw, false, nil
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return raw, false, nil
	}
	changed := false
	if so, ok := root["serial"].(map[string]any); ok {
		if a, ok := res.oldByWoID[toInt64(so["woId"])]; ok && a.ChosenID > 0 {
			if toInt64(so["woId"]) != a.ChosenID {
				so["woId"] = a.ChosenID
				so["woNo"] = a.ChosenNo
				changed = true
			}
		}
		if tid := toInt64(so["taskId"]); tid > 0 {
			if nt, ok := res.taskMap[tid]; ok && nt != tid {
				so["taskId"] = nt
				changed = true
			}
		}
		if nw != nil && nw.Material != nil {
			if toInt64(so["materialId"]) != nw.Material.ID {
				so["materialId"] = nw.Material.ID
				so["materialCode"] = nw.Material.Code
				so["materialName"] = nw.Material.Name
				changed = true
			}
			if nw.Material.ProductID > 0 && toInt64(so["productId"]) != nw.Material.ProductID {
				so["productId"] = nw.Material.ProductID
				so["productCode"] = nw.Material.ProductCode
				so["productName"] = nw.Material.ProductName
				changed = true
			}
			if _, has := so["releaseLogId"]; has && nw.ReleaseID > 0 && toInt64(so["releaseLogId"]) != nw.ReleaseID {
				so["releaseLogId"] = nw.ReleaseID
				changed = true
			}
		}
	}
	if proof, ok := root["allocationProof"].(map[string]any); ok {
		if tid := toInt64(proof["taskId"]); tid > 0 {
			if nt, ok := res.taskMap[tid]; ok && nt != tid {
				proof["taskId"] = nt
				changed = true
			}
		}
		for _, key := range []string{"memberIds", "sourceMemberIds"} {
			if arr, ok := mapIntList(proof[key], woIDMap(res)); ok {
				proof[key] = arr
				changed = true
			}
		}
		if refs, ok := proof["references"].([]any); ok {
			for _, it := range refs {
				rm, ok := it.(map[string]any)
				if !ok {
					continue
				}
				if tid := toInt64(rm["taskId"]); tid > 0 {
					if nt, ok := res.taskMap[tid]; ok && nt != tid {
						rm["taskId"] = nt
						changed = true
					}
				}
			}
		}
	}
	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(root)
	if err != nil {
		return raw, false, err
	}
	return out, true, nil
}

func woIDMap(res *resolution) map[int64]int64 {
	if res.woMap != nil {
		return res.woMap
	}
	m := map[int64]int64{}
	for oid, ow := range res.oldByWoID {
		if ow.ChosenID > 0 {
			m[oid] = ow.ChosenID
		}
	}
	return m
}

func mapID(id int64, m map[int64]int64) int64 {
	if n, ok := m[id]; ok {
		return n
	}
	return id
}

func applySerial(ctx context.Context, tx pgx.Tx, tenant int64, opID, newCode string, sp serialPlan, res *resolution, tables, newWos map[string]bool) error {
	var s dbSerial
	err := tx.QueryRow(ctx, `SELECT id, serial_no, COALESCE(material_id,0), COALESCE(material_code,''), COALESCE(product_id,0),
 COALESCE(product_code,''), COALESCE(product_name,''), COALESCE(wo_id,0), COALESCE(wo_no,''), COALESCE(task_id,0),
 COALESCE(route_id,0), COALESCE(route_process_id,0), COALESCE(current_status,''), COALESCE(row_version,0)
FROM smom.mes_serial_no WHERE tenant_id=$1 AND id=$2 AND deleted=0 FOR UPDATE`, tenant, sp.serialID).
		Scan(&s.ID, &s.SerialNo, &s.MaterialID, &s.MaterialCode, &s.ProductID, &s.ProductCode, &s.ProductName,
			&s.WoID, &s.WoNo, &s.TaskID, &s.RouteID, &s.RouteProcessID, &s.CurrentStatus, &s.RowVersion)
	if err != nil {
		return fmt.Errorf("条码 %s 读取失败：%s", sp.Serial, dbx.FriendlyErr(err))
	}
	if s.RowVersion != sp.rowVersion {
		return fmt.Errorf("条码 %s 在执行期间已发生变化，已整体回滚，请重新预检", sp.Serial)
	}
	ow := res.oldByWoID[s.WoID]
	if ow == nil || ow.ChosenID == 0 {
		return fmt.Errorf("条码 %s 的工单映射已失效，请重新预检", sp.Serial)
	}
	nw := res.newWoByID[ow.ChosenID]
	if nw == nil || nw.Material == nil {
		return fmt.Errorf("条码 %s 的目标工单信息缺失，请重新预检", sp.Serial)
	}
	woMap := woIDMap(res)

	// 1) mes_serial_no
	newTaskID := mapID(s.TaskID, res.taskMap)
	tag, err := tx.Exec(ctx, `UPDATE smom.mes_serial_no SET material_id=$1, material_code=$2, product_id=$3, product_code=$4,
 product_name=$5, wo_id=$6, wo_no=$7, task_id=$8, release_log_id=$9, row_version=COALESCE(row_version,0)+1,
 updater=$10, update_time=now()
WHERE tenant_id=$11 AND id=$12 AND COALESCE(row_version,0)=$13`,
		nw.Material.ID, nw.Material.Code, nullIfZero(nw.Material.ProductID), nw.Material.ProductCode, nw.Material.ProductName,
		nw.ID, nw.No, newTaskID, nw.ReleaseID, opID, tenant, s.ID, s.RowVersion)
	if err != nil {
		return fmt.Errorf("条码 %s 更新主档失败：%s", sp.Serial, dbx.FriendlyErr(err))
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("条码 %s 主档行版本已变化，已整体回滚，请重新预检", sp.Serial)
	}
	tables["mes_serial_no"] = true

	// 2) mes_serial_no_flow
	if err := applyFlows(ctx, tx, tenant, opID, sp.Serial, res, woMap, tables); err != nil {
		return err
	}
	// 3) mes_production_report
	if err := applyReports(ctx, tx, tenant, opID, sp.Serial, res, woMap, tables); err != nil {
		return err
	}
	// 4) mes_process_transfer
	if err := applyTransfers(ctx, tx, tenant, opID, sp.Serial, res, woMap, tables); err != nil {
		return err
	}
	// 5) mes_process_start & 6) mes_serial_scan_record
	if err := applyStartAndScan(ctx, tx, tenant, opID, sp.Serial, res, woMap, tables); err != nil {
		return err
	}
	// 7) qms_process_inspection_task
	if err := applyQms(ctx, tx, tenant, opID, sp.Serial, res, woMap, tables); err != nil {
		return err
	}
	// 8) mes_molding_bind_product/order
	if err := applyMolding(ctx, tx, tenant, opID, sp.Serial, res, woMap, tables); err != nil {
		return err
	}
	// 9) sys_label_print_record
	if err := applyLabelRecords(ctx, tx, tenant, opID, sp.Serial, res, woMap, tables); err != nil {
		return err
	}
	// 10) pmc_wo need_serial_label
	if _, err := tx.Exec(ctx, `UPDATE smom.pmc_wo SET need_serial_label='1', updater=$3, update_time=now()
WHERE tenant_id=$1 AND id=$2 AND COALESCE(need_serial_label,'0')<>'1'`, tenant, nw.ID, opID); err != nil {
		return fmt.Errorf("目标工单 %s 标记更新失败：%s", nw.No, dbx.FriendlyErr(err))
	}
	tables["pmc_wo"] = true
	newWos[nw.No] = true
	return nil
}

func nullIfZero(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func isZeroID(id int64) bool { return id <= 0 }

func applyFlows(ctx context.Context, tx pgx.Tx, tenant int64, opID, serial string, res *resolution, woMap map[int64]int64, tables map[string]bool) error {
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(wo_id,0), COALESCE(wo_no,''), COALESCE(route_id,0), COALESCE(task_id,0),
 COALESCE(from_wo_id,0), COALESCE(from_task_id,0), COALESCE(from_mo_id,0), COALESCE(from_route_id,0),
 COALESCE(flow_type,''), COALESCE(biz_type,''), COALESCE(biz_id,0), COALESCE(biz_detail_id,0), COALESCE(source_snapshot::text,'')
FROM smom.mes_serial_no_flow WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0 ORDER BY id FOR UPDATE`, tenant, serial)
	if err != nil {
		return fmt.Errorf("条码 %s 读取流水失败：%s", serial, dbx.FriendlyErr(err))
	}
	type flowRow struct {
		id, woID, routeID, taskID, fromWoID, fromTaskID, fromMoID, fromRouteID, bizID, bizDetailID int64
		woNo, flowType, bizType, snapshot                                                          string
	}
	var list []flowRow
	for rows.Next() {
		var f flowRow
		var snap string
		if err := rows.Scan(&f.id, &f.woID, &f.woNo, &f.routeID, &f.taskID, &f.fromWoID, &f.fromTaskID, &f.fromMoID, &f.fromRouteID,
			&f.flowType, &f.bizType, &f.bizID, &f.bizDetailID, &snap); err != nil {
			rows.Close()
			return fmt.Errorf("条码 %s 读取流水失败：%s", serial, dbx.FriendlyErr(err))
		}
		f.snapshot = snap
		list = append(list, f)
	}
	rows.Close()

	for _, f := range list {
		nWoID := mapID(f.woID, woMap)
		var nWo *newWoInternal
		if nWoID != f.woID {
			nWo = res.newWoByID[nWoID]
		}
		nTaskID := mapID(f.taskID, res.taskMap)
		nFromWoID := mapID(f.fromWoID, woMap)
		nFromTaskID := mapID(f.fromTaskID, res.taskMap)
		nFromMoID := mapID(f.fromMoID, woMap)
		nRoute := f.routeID
		if nWo != nil {
			nRoute = nWo.RouteID
		}
		nFromRoute := f.fromRouteID
		if nFromWoID != f.fromWoID {
			if fw := res.newWoByID[nFromWoID]; fw != nil {
				nFromRoute = fw.RouteID
			}
		}
		// 快照
		var snapArg any
		if strings.TrimSpace(f.snapshot) != "" {
			// 该流水所属旧工单对应的新工单（拿它的新料号）
			nwForSnap := res.newWoByID[mapID(f.woID, woMap)]
			out, changed, err := rewriteSnapshot([]byte(f.snapshot), serial, res, nwForSnap)
			if err != nil {
				return fmt.Errorf("条码 %s 快照解析失败：%v", serial, err)
			}
			if changed {
				snapArg = string(out)
			}
		}
		// 报工明细回填
		var detailArg any
		if strings.EqualFold(f.flowType, "PRODUCTION_REPORT_SOURCE") && f.bizID > 0 && f.bizDetailID == 0 {
			var did int64
			var cnt int
			err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM smom.mes_production_report_detail WHERE tenant_id=$1 AND report_id=$2 AND serial_no=$3 AND deleted=0 ORDER BY id LIMIT 1),0),
 (SELECT count(*) FROM smom.mes_production_report_detail WHERE tenant_id=$1 AND report_id=$2 AND serial_no=$3 AND deleted=0)`, tenant, f.bizID, serial).Scan(&did, &cnt)
			if err == nil && cnt == 1 && did > 0 {
				detailArg = did
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE smom.mes_serial_no_flow SET wo_id=$1, wo_no=$2, route_id=$3, task_id=$4,
 from_wo_id=$5, from_task_id=$6, from_mo_id=$7, from_route_id=$8,
 source_snapshot=CASE WHEN $9::text IS NULL THEN source_snapshot ELSE $9::jsonb END,
 biz_detail_id=COALESCE($10::bigint, biz_detail_id), updater=$11, update_time=now()
WHERE tenant_id=$12 AND id=$13`,
			nullIfZero(nWoID), mapWoNo(f.woID, nWoID, f.woNo, res), nullIfZero(nRoute), nullIfZero(nTaskID),
			nullIfZero(nFromWoID), nullIfZero(nFromTaskID), nullIfZero(nFromMoID), nullIfZero(nFromRoute),
			snapArg, detailArg, opID, tenant, f.id); err != nil {
			return fmt.Errorf("条码 %s 更新流水 #%d 失败：%s", serial, f.id, dbx.FriendlyErr(err))
		}
	}
	if len(list) > 0 {
		tables["mes_serial_no_flow"] = true
	}
	return nil
}

func mapWoNo(oldID, newID int64, oldNo string, res *resolution) string {
	if newID == oldID || newID == 0 {
		return oldNo
	}
	if nw := res.newWoByID[newID]; nw != nil {
		return nw.No
	}
	return oldNo
}

func applyReports(ctx context.Context, tx pgx.Tx, tenant int64, opID, serial string, res *resolution, woMap map[int64]int64, tables map[string]bool) error {
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(wo_id,0), COALESCE(wo_no,''), COALESCE(task_id,0)
FROM smom.mes_production_report WHERE tenant_id=$1 AND deleted=0 AND (serial_no=$2 OR id IN (
  SELECT report_id FROM smom.mes_production_report_detail WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0)) FOR UPDATE`, tenant, serial)
	if err != nil {
		return fmt.Errorf("条码 %s 读取报工失败：%s", serial, dbx.FriendlyErr(err))
	}
	type rr struct {
		id, woID, taskID int64
		woNo             string
	}
	var list []rr
	for rows.Next() {
		var r rr
		if err := rows.Scan(&r.id, &r.woID, &r.woNo, &r.taskID); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	rows.Close()
	for _, r := range list {
		ow := res.oldByWoID[r.woID]
		if ow == nil || ow.ChosenID == 0 {
			continue
		}
		nw := res.newWoByID[ow.ChosenID]
		if nw == nil || nw.Material == nil {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE smom.mes_production_report SET wo_id=$1, wo_no=$2, task_id=$3,
 product_id=COALESCE($4, product_id), material_id=$5, updater=$6, update_time=now() WHERE tenant_id=$7 AND id=$8`,
			nw.ID, nw.No, mapID(r.taskID, res.taskMap), nullIfZero(nw.Material.ProductID), nw.Material.ID, opID, tenant, r.id); err != nil {
			return fmt.Errorf("条码 %s 更新报工 #%d 失败：%s", serial, r.id, dbx.FriendlyErr(err))
		}
	}
	if len(list) > 0 {
		tables["mes_production_report"] = true
	}
	return nil
}

func applyTransfers(ctx context.Context, tx pgx.Tx, tenant int64, opID, serial string, res *resolution, woMap map[int64]int64, tables map[string]bool) error {
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(wo_id,0), COALESCE(wo_no,''), COALESCE(route_id,0), COALESCE(task_id,0),
 COALESCE(from_task_id,0), COALESCE(target_task_id,0)
FROM smom.mes_process_transfer WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0 ORDER BY id FOR UPDATE`, tenant, serial)
	if err != nil {
		return fmt.Errorf("条码 %s 读取移转失败：%s", serial, dbx.FriendlyErr(err))
	}
	type tr struct {
		id, woID, routeID, taskID, fromTaskID, targetTaskID int64
		woNo                                                string
	}
	var list []tr
	for rows.Next() {
		var t tr
		if err := rows.Scan(&t.id, &t.woID, &t.woNo, &t.routeID, &t.taskID, &t.fromTaskID, &t.targetTaskID); err != nil {
			rows.Close()
			return err
		}
		list = append(list, t)
	}
	rows.Close()
	for _, t := range list {
		// 确定归属新工单：优先 wo_id；空则从任务映射推断
		var nw *newWoInternal
		if ow := res.oldByWoID[t.woID]; ow != nil && ow.ChosenID > 0 {
			nw = res.newWoByID[ow.ChosenID]
		}
		if nw == nil {
			for _, tid := range []int64{t.taskID, t.fromTaskID, t.targetTaskID} {
				if nt := mapID(tid, res.taskMap); nt != tid {
					if cand := res.newWoByTask[nt]; cand != nil {
						nw = cand
						break
					}
				}
			}
		}
		if nw == nil || nw.Material == nil {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE smom.mes_process_transfer SET wo_id=$1, wo_no=$2, route_id=$3,
 task_id=$4, from_task_id=$5, target_task_id=$6,
 product_id=COALESCE($7, product_id), material_id=$8, updater=$9, update_time=now()
WHERE tenant_id=$10 AND id=$11`,
			nw.ID, nw.No, nw.RouteID, mapID(t.taskID, res.taskMap), mapID(t.fromTaskID, res.taskMap), mapID(t.targetTaskID, res.taskMap),
			nullIfZero(nw.Material.ProductID), nw.Material.ID, opID, tenant, t.id); err != nil {
			return fmt.Errorf("条码 %s 更新移转 #%d 失败：%s", serial, t.id, dbx.FriendlyErr(err))
		}
	}
	if len(list) > 0 {
		tables["mes_process_transfer"] = true
	}
	return nil
}

func applyStartAndScan(ctx context.Context, tx pgx.Tx, tenant int64, opID, serial string, res *resolution, woMap map[int64]int64, tables map[string]bool) error {
	for _, kind := range []string{"start", "scan"} {
		table := "smom.mes_process_start"
		if kind == "scan" {
			table = "smom.mes_serial_scan_record"
		}
		rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT id, COALESCE(wo_id,0), COALESCE(wo_no,''), COALESCE(task_id,0)
FROM %s WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0 ORDER BY id FOR UPDATE`, table), tenant, serial)
		if err != nil {
			return fmt.Errorf("条码 %s 读取%s失败：%s", serial, kind, dbx.FriendlyErr(err))
		}
		type sr struct {
			id, woID, taskID int64
			woNo             string
		}
		var list []sr
		for rows.Next() {
			var r sr
			if err := rows.Scan(&r.id, &r.woID, &r.woNo, &r.taskID); err != nil {
				rows.Close()
				return err
			}
			list = append(list, r)
		}
		rows.Close()
		for _, r := range list {
			ow := res.oldByWoID[r.woID]
			if ow == nil || ow.ChosenID == 0 {
				continue
			}
			nw := res.newWoByID[ow.ChosenID]
			if nw == nil {
				continue
			}
			if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET wo_id=$1, wo_no=$2, task_id=$3, updater=$4, update_time=now()
WHERE tenant_id=$5 AND id=$6`, table), nw.ID, nw.No, mapID(r.taskID, res.taskMap), opID, tenant, r.id); err != nil {
				return fmt.Errorf("条码 %s 更新%s #%d 失败：%s", serial, kind, r.id, dbx.FriendlyErr(err))
			}
		}
		if len(list) > 0 {
			if kind == "start" {
				tables["mes_process_start"] = true
			} else {
				tables["mes_serial_scan_record"] = true
			}
		}
	}
	return nil
}

func applyQms(ctx context.Context, tx pgx.Tx, tenant int64, opID, serial string, res *resolution, woMap map[int64]int64, tables map[string]bool) error {
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(wo_id,0), COALESCE(wo_no,''), COALESCE(process_id,0), COALESCE(route_process_id,0),
 COALESCE(product_id,0), COALESCE(inspection_plan_id,0)
FROM smom.qms_process_inspection_task WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0 ORDER BY id FOR UPDATE`, tenant, serial)
	if err != nil {
		return fmt.Errorf("条码 %s 读取检验任务失败：%s", serial, dbx.FriendlyErr(err))
	}
	type qt struct {
		id, woID, procID, rpID, prodID, planID int64
		woNo                                   string
	}
	var list []qt
	for rows.Next() {
		var q qt
		if err := rows.Scan(&q.id, &q.woID, &q.woNo, &q.procID, &q.rpID, &q.prodID, &q.planID); err != nil {
			rows.Close()
			return err
		}
		list = append(list, q)
	}
	rows.Close()
	for _, q := range list {
		ow := res.oldByWoID[q.woID]
		if ow == nil || ow.ChosenID == 0 {
			continue
		}
		nw := res.newWoByID[ow.ChosenID]
		if nw == nil || nw.Material == nil {
			continue
		}
		var planID int64
		var planVer string
		err := tx.QueryRow(ctx, `SELECT b.plan_id, COALESCE(p.plan_ver,'1') FROM smom.edm_inspection_bind b
JOIN smom.edm_inspection_plan p ON p.id=b.plan_id AND p.deleted=0 AND p.status::text='1'
WHERE b.tenant_id=$1 AND b.deleted=0 AND b.material_id=$2 AND (b.process_id=$3 OR b.route_process_id=$4)
ORDER BY CASE WHEN b.process_id=$3 THEN 0 ELSE 1 END, b.id DESC LIMIT 1`, tenant, nw.Material.ID, q.procID, q.rpID).Scan(&planID, &planVer)
		if err != nil {
			planID, planVer = 0, ""
		}
		if planID > 0 && planID != q.planID {
			// 用新料号匹配到的检验方案
			if _, err := tx.Exec(ctx, `UPDATE smom.qms_process_inspection_task SET wo_id=$1, wo_no=$2, product_id=COALESCE($3, product_id),
 inspection_plan_id=$4, inspection_plan_version=$5, updater=$6, update_time=now() WHERE tenant_id=$7 AND id=$8`,
				nw.ID, nw.No, nullIfZero(nw.Material.ProductID), planID, planVer, opID, tenant, q.id); err != nil {
				return fmt.Errorf("条码 %s 更新检验任务 #%d 失败：%s", serial, q.id, dbx.FriendlyErr(err))
			}
		} else {
			if _, err := tx.Exec(ctx, `UPDATE smom.qms_process_inspection_task SET wo_id=$1, wo_no=$2, product_id=COALESCE($3, product_id),
 updater=$4, update_time=now() WHERE tenant_id=$5 AND id=$6`,
				nw.ID, nw.No, nullIfZero(nw.Material.ProductID), opID, tenant, q.id); err != nil {
				return fmt.Errorf("条码 %s 更新检验任务 #%d 失败：%s", serial, q.id, dbx.FriendlyErr(err))
			}
		}
	}
	if len(list) > 0 {
		tables["qms_process_inspection_task"] = true
	}
	return nil
}

func applyMolding(ctx context.Context, tx pgx.Tx, tenant int64, opID, serial string, res *resolution, woMap map[int64]int64, tables map[string]bool) error {
	rows, err := tx.Query(ctx, `SELECT p.id, p.bind_id, COALESCE(o.wo_id,0), COALESCE(o.wo_no,''), COALESCE(o.task_id,0)
FROM smom.mes_molding_bind_product p JOIN smom.mes_molding_bind_order o ON o.id=p.bind_id AND o.tenant_id=p.tenant_id
WHERE p.tenant_id=$1 AND p.serial_no=$2 AND p.deleted=0 ORDER BY p.id FOR UPDATE OF p`, tenant, serial)
	if err != nil {
		return fmt.Errorf("条码 %s 读取成型绑定失败：%s", serial, dbx.FriendlyErr(err))
	}
	type mr struct {
		pid, bindID, woID, taskID int64
		woNo                      string
	}
	var list []mr
	for rows.Next() {
		var m mr
		if err := rows.Scan(&m.pid, &m.bindID, &m.woID, &m.woNo, &m.taskID); err != nil {
			rows.Close()
			return err
		}
		list = append(list, m)
	}
	rows.Close()
	for _, m := range list {
		ow := res.oldByWoID[m.woID]
		if ow == nil || ow.ChosenID == 0 {
			continue
		}
		nw := res.newWoByID[ow.ChosenID]
		if nw == nil || nw.Material == nil {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE smom.mes_molding_bind_order SET wo_id=$1, wo_no=$2, task_id=$3,
 product_id=COALESCE($4, product_id), product_code=$5, product_name=$6, updater=$7, update_time=now()
WHERE tenant_id=$8 AND id=$9`, nw.ID, nw.No, mapID(m.taskID, res.taskMap),
			nullIfZero(nw.Material.ProductID), nw.Material.ProductCode, nw.Material.ProductName, opID, tenant, m.bindID); err != nil {
			return fmt.Errorf("条码 %s 更新成型绑定单 #%d 失败：%s", serial, m.bindID, dbx.FriendlyErr(err))
		}
		if _, err := tx.Exec(ctx, `UPDATE smom.mes_molding_bind_product SET product_id=COALESCE($1, product_id), product_code=$2,
 product_name=$3, updater=$4, update_time=now() WHERE tenant_id=$5 AND id=$6`,
			nullIfZero(nw.Material.ProductID), nw.Material.ProductCode, nw.Material.ProductName, opID, tenant, m.pid); err != nil {
			return fmt.Errorf("条码 %s 更新成型绑定明细 #%d 失败：%s", serial, m.pid, dbx.FriendlyErr(err))
		}
		tables["mes_molding_bind_product"] = true
	}
	return nil
}

func applyLabelRecords(ctx context.Context, tx pgx.Tx, tenant int64, opID, serial string, res *resolution, woMap map[int64]int64, tables map[string]bool) error {
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(business_id,0), COALESCE(business_no,''), COALESCE(task_id,0), COALESCE(material_code,'')
FROM smom.sys_label_print_record WHERE tenant_id=$1 AND serial_number=$2 AND deleted=0 ORDER BY id FOR UPDATE`, tenant, serial)
	if err != nil {
		return fmt.Errorf("条码 %s 读取标签记录失败：%s", serial, dbx.FriendlyErr(err))
	}
	type lr struct {
		id, bizID, taskID int64
		bizNo, matCode    string
	}
	var list []lr
	for rows.Next() {
		var l lr
		if err := rows.Scan(&l.id, &l.bizID, &l.bizNo, &l.taskID, &l.matCode); err != nil {
			rows.Close()
			return err
		}
		list = append(list, l)
	}
	rows.Close()
	for _, l := range list {
		nBizID := l.bizID
		nBizNo := l.bizNo
		if nw := res.newWoByID[nBizID]; nw == nil {
			if mapped, ok := woMap[l.bizID]; ok && mapped != l.bizID {
				if nw := res.newWoByID[mapped]; nw != nil {
					nBizID, nBizNo = nw.ID, nw.No
				}
			}
		}
		nTaskID := mapID(l.taskID, res.taskMap)
		var nMatCode, nMatName string
		var nMatID int64
		if l.matCode != "" && qualifies(l.matCode, res.oldCode, res.suffixOld) {
			nm := mapCode(l.matCode, res.suffixOld, res.suffixNew)
			if info := res.newMatByCode[nm]; info != nil {
				nMatID, nMatCode, nMatName = info.ID, info.Code, info.Name
			} else {
				nMatCode = nm
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE smom.sys_label_print_record SET business_id=$1, business_no=$2, task_id=$3,
 material_id=COALESCE($4, material_id), material_code=COALESCE(NULLIF($5,''), material_code),
 material_name=COALESCE(NULLIF($6,''), material_name), updater=$7, update_time=now()
WHERE tenant_id=$8 AND id=$9`, nullIfZero(nBizID), nBizNo, nullIfZero(nTaskID), nullIfZero(nMatID), nMatCode, nMatName, opID, tenant, l.id); err != nil {
			return fmt.Errorf("条码 %s 更新标签记录 #%d 失败：%s", serial, l.id, dbx.FriendlyErr(err))
		}
	}
	if len(list) > 0 {
		tables["sys_label_print_record"] = true
	}
	return nil
}
