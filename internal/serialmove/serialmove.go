// Package serialmove 实现「条码迁移」助手：把条码迁移到指定工单，并可按需更新条码状态。
//
// 现场场景：
//  1. 条码打印或报工时挂错了工单，需要把条码归属改到正确的工单；
//  2. 条码状态卡在 REVOKE / NG 等中间态，需要人工恢复或改成指定状态。
//
// 与手工改库保持一致的口径：
//   - 迁移只更新条码归属（mes_serial_no、mes_serial_no_flow、sys_label_print_record），
//     并把目标工单的 need_serial_label 置为 '1'；
//   - mes_label_print_log、sys_label_print_task、mes_serial_no_sync 属于批次级记录，不随单个条码迁移；
//   - 状态变更会同步在 mes_serial_no_flow 追加一条流转流水，原最后一条标记 is_last=0；
//   - 执行前先备份受影响行，保存与修改在同一事务里完成，任一条码行版本变化都会整体回滚。
package serialmove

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
	maxBarcodes = 500
	previewTTL  = 10 * time.Minute
)

// allowedStatuses 是 mes_serial_no.current_status 的已知状态集合。
// 界面通过输入提示给出这些值，服务端仍做白名单校验，避免手滑写入不存在的状态。
var allowedStatuses = []string{"CREATED", "JY", "KG", "WG", "OK", "NG", "TC", "BF", "REVOKE", "FG"}

var allowedStatusSet = func() map[string]bool {
	m := make(map[string]bool, len(allowedStatuses))
	for _, s := range allowedStatuses {
		m[s] = true
	}
	return m
}()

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

type targetInfo struct {
	WoID            int64  `json:"woId"`
	WoNo            string `json:"woNo"`
	WoStatus        string `json:"woStatus"`
	NeedSerialLabel string `json:"needSerialLabel"`
	PlanQty         string `json:"planQty"`
	ReleaseID       int64  `json:"releaseId"`
	ReleaseStatus   string `json:"releaseStatus"`
}

type dbSerial struct {
	ID               int64
	SerialNo         string
	WoID             int64
	WoNo             string
	CurrentStatus    string
	CurrentProcessID int64
	TaskID           int64
	RowVersion       int64
	IsLocked         int64
}

type rowPlan struct {
	Serial        string `json:"serial"`
	CurrentWo     string `json:"currentWo"`
	CurrentStatus string `json:"currentStatus"`
	TargetWo      string `json:"targetWo"`
	TargetStatus  string `json:"targetStatus"`
	Action        string `json:"action"` // move / status / move_status / skip / invalid
	Message       string `json:"message,omitempty"`
	Warning       string `json:"warning,omitempty"`

	serialID      int64
	currentWoID   int64
	rowVersion    int64
	hasRelatedJob bool
}

type summary struct {
	Total         int `json:"total"`
	Ready         int `json:"ready"`
	Skipped       int `json:"skipped"`
	Invalid       int `json:"invalid"`
	Move          int `json:"move"`
	StatusChanged int `json:"statusChanged"`
}

type assessment struct {
	Target      *targetInfo `json:"target,omitempty"`
	Rows        []rowPlan   `json:"rows"`
	Summary     summary     `json:"summary"`
	Warnings    []string    `json:"warnings"`
	fingerprint string
}

type plan struct {
	config      smomauth.Config
	operator    operatorInfo
	targetWo    string
	targetState string
	barcodes    []string
	assess      assessment
	until       time.Time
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

// ---------- 纯逻辑（便于单元测试） ----------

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

func buildRow(serial string, src *dbSerial, target *targetInfo, targetStatus string) rowPlan {
	row := rowPlan{Serial: serial, TargetStatus: targetStatus}
	if src == nil {
		row.Action = "invalid"
		row.Message = "条码不存在或已删除"
		return row
	}
	row.CurrentWo = src.WoNo
	row.CurrentStatus = src.CurrentStatus
	row.serialID = src.ID
	row.currentWoID = src.WoID
	row.rowVersion = src.RowVersion
	row.hasRelatedJob = src.CurrentProcessID > 0 || src.TaskID > 0

	if target == nil {
		row.TargetWo = src.WoNo
	} else {
		row.TargetWo = target.WoNo
	}
	effectiveStatus := src.CurrentStatus
	if targetStatus != "" {
		effectiveStatus = targetStatus
	}
	row.TargetStatus = effectiveStatus

	move := target != nil && src.WoID != target.WoID
	changeStatus := targetStatus != "" && src.CurrentStatus != targetStatus
	switch {
	case !move && !changeStatus:
		row.Action = "skip"
		row.Message = "已在目标工单且状态一致"
	case move && changeStatus:
		row.Action = "move_status"
		row.Message = "迁移到目标工单并更新状态"
	case move:
		row.Action = "move"
		row.Message = "迁移到目标工单"
	default:
		row.Action = "status"
		row.Message = "仅更新条码状态"
	}

	if row.Action != "skip" {
		var warns []string
		if move && row.hasRelatedJob {
			warns = append(warns, "已有工序/任务记录，本次只改归属，不同步路线与任务")
		}
		if move && src.CurrentStatus != "CREATED" && src.CurrentStatus != "REVOKE" {
			warns = append(warns, "当前状态为 "+src.CurrentStatus+"，迁移前请确认")
		}
		if src.IsLocked == 1 {
			warns = append(warns, "条码已锁定")
		}
		row.Warning = strings.Join(warns, "；")
	}
	return row
}

func summarize(rows []rowPlan) summary {
	var s summary
	s.Total = len(rows)
	for _, r := range rows {
		switch r.Action {
		case "invalid":
			s.Invalid++
		case "skip":
			s.Skipped++
		case "move", "status", "move_status":
			s.Ready++
			if r.Action == "move" || r.Action == "move_status" {
				s.Move++
			}
			if r.Action == "status" || r.Action == "move_status" {
				s.StatusChanged++
			}
		}
	}
	return s
}

func fingerprintOf(target *targetInfo, targetStatus string, rows []rowPlan) string {
	var sb strings.Builder
	if target != nil {
		fmt.Fprintf(&sb, "T:%d|%s|%s|%s|%d|%s|%s\n", target.WoID, target.WoNo, target.WoStatus, target.NeedSerialLabel, target.ReleaseID, target.ReleaseStatus, target.PlanQty)
	} else {
		sb.WriteString("T:none\n")
	}
	fmt.Fprintf(&sb, "S:%s\n", targetStatus)
	for _, r := range rows {
		fmt.Fprintf(&sb, "%s|%d|%d|%d|%s|%s|%s|%s|%d\n", r.Serial, r.serialID, r.currentWoID, r.rowVersion, r.CurrentStatus, r.Action, r.TargetStatus, r.TargetWo, boolInt(r.hasRelatedJob))
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// flowTransition 决定状态变更写入的流水形态：撤销/恢复沿用 MES 已有的 revoke / create 约定，其余用 status。
type flowTransition struct {
	FlowType   string
	FromStatus string
	ToStatus   string
	Reverses   bool
}

func transitionFor(oldStatus, newStatus string, prevFlowID int64, prevFlowType string) flowTransition {
	upNew := strings.ToUpper(newStatus)
	if upNew == "REVOKE" {
		return flowTransition{FlowType: "revoke", FromStatus: oldStatus, ToStatus: "revoke"}
	}
	if strings.EqualFold(oldStatus, "REVOKE") && upNew == "CREATED" {
		return flowTransition{
			FlowType:   "create",
			FromStatus: "revoke",
			ToStatus:   "CREATED",
			Reverses:   prevFlowID > 0 && strings.EqualFold(prevFlowType, "revoke"),
		}
	}
	return flowTransition{FlowType: "status", FromStatus: oldStatus, ToStatus: strings.ToUpper(newStatus)}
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

func loadTarget(ctx context.Context, conn *pgx.Conn, tenant int64, woNo string) (*targetInfo, error) {
	var t targetInfo
	err := conn.QueryRow(ctx, `SELECT w.id, w.wo_no, COALESCE(w.wo_status,''), COALESCE(w.need_serial_label,'0'), COALESCE(w.plan_qty::text,'')
FROM smom.pmc_wo w WHERE w.tenant_id=$1 AND w.wo_no=$2 AND w.deleted=0 ORDER BY w.id DESC LIMIT 1`, tenant, woNo).
		Scan(&t.WoID, &t.WoNo, &t.WoStatus, &t.NeedSerialLabel, &t.PlanQty)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("目标工单 %s 不存在或已删除", woNo)
	}
	if err != nil {
		return nil, fmt.Errorf("查询目标工单失败：%s", dbx.FriendlyErr(err))
	}
	var releaseQty string
	err = conn.QueryRow(ctx, `SELECT id, COALESCE(release_status,''), COALESCE(release_qty::text,'')
FROM smom.pmc_wo_release_log WHERE tenant_id=$1 AND wo_id=$2 AND deleted=0 ORDER BY id DESC LIMIT 1`, tenant, t.WoID).
		Scan(&t.ReleaseID, &t.ReleaseStatus, &releaseQty)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("目标工单 %s 尚无下达记录，请先下达后再迁移", woNo)
	}
	if err != nil {
		return nil, fmt.Errorf("查询目标工单下达记录失败：%s", dbx.FriendlyErr(err))
	}
	if !strings.EqualFold(t.ReleaseStatus, "RELEASED") {
		return nil, fmt.Errorf("目标工单 %s 最新下达状态为 %s，仅支持已下达（RELEASED）的工单", woNo, t.ReleaseStatus)
	}
	return &t, nil
}

func loadSerials(ctx context.Context, conn *pgx.Conn, tenant int64, barcodes []string) (map[string]*dbSerial, error) {
	args := append([]any{tenant}, stringArgs(barcodes)...)
	query := fmt.Sprintf(`SELECT id, serial_no, COALESCE(wo_id,0), COALESCE(wo_no,''), COALESCE(current_status,''),
 COALESCE(current_process_id,0), COALESCE(task_id,0), COALESCE(row_version,0), COALESCE(is_locked,0)
FROM smom.mes_serial_no WHERE tenant_id=$1 AND serial_no IN (%s) AND deleted=0`, argHolders(2, len(barcodes)))
	rows, err := conn.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询条码失败：%s", dbx.FriendlyErr(err))
	}
	defer rows.Close()
	out := make(map[string]*dbSerial, len(barcodes))
	for rows.Next() {
		var s dbSerial
		if err := rows.Scan(&s.ID, &s.SerialNo, &s.WoID, &s.WoNo, &s.CurrentStatus, &s.CurrentProcessID, &s.TaskID, &s.RowVersion, &s.IsLocked); err != nil {
			return nil, fmt.Errorf("读取条码数据失败：%s", dbx.FriendlyErr(err))
		}
		copy := s
		out[s.SerialNo] = &copy
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取条码数据失败：%s", dbx.FriendlyErr(err))
	}
	return out, nil
}

func assessWithConn(ctx context.Context, conn *pgx.Conn, tenant int64, targetWo, targetStatus string, barcodes []string) (assessment, error) {
	var a assessment
	if targetWo != "" {
		t, err := loadTarget(ctx, conn, tenant, targetWo)
		if err != nil {
			return a, err
		}
		a.Target = t
	}
	found, err := loadSerials(ctx, conn, tenant, barcodes)
	if err != nil {
		return a, err
	}
	rows := make([]rowPlan, 0, len(barcodes))
	for _, serial := range barcodes {
		rows = append(rows, buildRow(serial, found[serial], a.Target, targetStatus))
	}
	a.Rows = rows
	a.Summary = summarize(rows)
	a.Warnings = []string{
		"迁移只更新 mes_serial_no、mes_serial_no_flow、sys_label_print_record 的归属，并把目标工单 need_serial_label 置为 '1'；不修改 mes_label_print_log、sys_label_print_task、mes_serial_no_sync，也不同步路线与任务。",
		"状态变更会修改 mes_serial_no.current_status，并在 mes_serial_no_flow 追加一条流水（原最后一条置为 is_last=0）。",
		"执行前会自动备份受影响行；执行结果与备份目录会显示在结果区。",
	}
	a.fingerprint = fingerprintOf(a.Target, targetStatus, rows)
	return a, nil
}

// ---------- HTTP 处理 ----------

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
	TargetWo string   `json:"targetWo"`
	Status   string   `json:"status"`
	Barcodes []string `json:"barcodes"`
}

func (s *server) preview(w http.ResponseWriter, r *http.Request) {
	cfg, ok := s.auth.Config(r)
	if !ok {
		smomclient.WriteError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
		return
	}
	var input previewRequest
	if err := smomclient.DecodeJSON(r.Body, &input, 256<<10); err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	barcodes, err := normalizeBarcodes(input.Barcodes)
	if err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	targetWo := strings.TrimSpace(input.TargetWo)
	targetStatus := strings.ToUpper(strings.TrimSpace(input.Status))
	if targetWo == "" && targetStatus == "" {
		smomclient.WriteError(w, http.StatusBadRequest, errors.New("请填写目标工单，或选择要更新的目标状态"))
		return
	}
	if targetStatus != "" && !allowedStatusSet[targetStatus] {
		smomclient.WriteError(w, http.StatusBadRequest, fmt.Errorf("不支持的目标状态：%s", targetStatus))
		return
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
	a, err := assessWithConn(ctx, conn, tenant, targetWo, targetStatus, barcodes)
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
		config: cfg, operator: op, targetWo: targetWo, targetState: targetStatus,
		barcodes: barcodes, assess: a, until: time.Now().Add(previewTTL),
	}
	s.mu.Unlock()
	smomclient.WriteJSON(w, http.StatusOK, map[string]any{
		"previewId": id,
		"operator":  op,
		"target":    a.Target,
		"rows":      a.Rows,
		"summary":   a.Summary,
		"warnings":  a.Warnings,
	})
}

type applyRequest struct {
	PreviewID string `json:"previewId"`
}

type applyResult struct {
	OK            bool   `json:"ok"`
	OpID          string `json:"opId"`
	BackupDir     string `json:"backupDir,omitempty"`
	Moved         int    `json:"moved"`
	StatusChanged int    `json:"statusChanged"`
	Skipped       int    `json:"skipped"`
	Invalid       int    `json:"invalid"`
	TargetWo      string `json:"targetWo,omitempty"`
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

	current, err := assessWithConn(ctx, conn, tenant, saved.targetWo, saved.targetState, saved.barcodes)
	if err != nil {
		smomclient.WriteError(w, http.StatusConflict, fmt.Errorf("执行前复核失败：%v", err))
		return
	}
	if current.fingerprint != saved.assess.fingerprint {
		smomclient.WriteError(w, http.StatusConflict, errors.New("预检后数据已变化，请重新预检"))
		return
	}
	var ready []rowPlan
	for _, row := range current.Rows {
		if row.Action == "move" || row.Action == "status" || row.Action == "move_status" {
			ready = append(ready, row)
		}
	}
	if len(ready) == 0 {
		smomclient.WriteError(w, http.StatusConflict, errors.New("没有可执行的条码：全部为跳过或无效"))
		return
	}

	// 开始执行前的备份：条码、流水、标签记录与目标工单都落 CSV。
	if err := os.MkdirAll(appdata.DirBackups, 0o755); err != nil {
		smomclient.WriteError(w, http.StatusInternalServerError, errors.New("无法创建备份目录"))
		return
	}
	backupDir, err := os.MkdirTemp(appdata.DirBackups, "serial-move-")
	if err != nil {
		smomclient.WriteError(w, http.StatusInternalServerError, errors.New("无法创建执行前备份目录"))
		return
	}
	inList := argHolders(2, len(saved.barcodes))
	serialArgs := append([]any{tenant}, stringArgs(saved.barcodes)...)
	backupRows := []model.Op{
		{Key: "serials", Label: "mes_serial_no", Kind: "select",
			SQL: fmt.Sprintf("SELECT * FROM smom.mes_serial_no WHERE tenant_id=$1 AND serial_no IN (%s) ORDER BY id", inList), Args: serialArgs},
		{Key: "serial-flows", Label: "mes_serial_no_flow", Kind: "select",
			SQL: fmt.Sprintf("SELECT * FROM smom.mes_serial_no_flow WHERE tenant_id=$1 AND serial_no IN (%s) ORDER BY id", inList), Args: serialArgs},
		{Key: "label-records", Label: "sys_label_print_record", Kind: "select",
			SQL: fmt.Sprintf("SELECT * FROM smom.sys_label_print_record WHERE tenant_id=$1 AND serial_number IN (%s) ORDER BY id", inList), Args: serialArgs},
	}
	if current.Target != nil {
		backupRows = append(backupRows, model.Op{Key: "target-wo", Label: "pmc_wo", Kind: "select",
			SQL: "SELECT * FROM smom.pmc_wo WHERE tenant_id=$1 AND id=$2", Args: []any{tenant, current.Target.WoID}})
	}
	if err := dbx.BackupRows(ctx, conn, backupRows, backupDir); err != nil {
		smomclient.WriteError(w, http.StatusInternalServerError, fmt.Errorf("执行前备份失败，已中止：%s", dbx.FriendlyErr(err)))
		return
	}

	started := time.Now()
	entry := audit.Entry{Op: "serial_move", OpID: smomclient.RandomID(16), WoNo: saved.targetWo,
		Operator: saved.operator.Name, KeepRows: len(ready), Steps: len(ready), BackupDir: backupDir}
	result := applyResult{OK: true, OpID: entry.OpID, BackupDir: backupDir, TargetWo: saved.targetWo,
		Skipped: current.Summary.Skipped, Invalid: current.Summary.Invalid}
	defer func() {
		entry.DurMs = time.Since(started).Milliseconds()
		if err := audit.Append(entry); err != nil {
			s.log.Printf("条码迁移流水保存失败：%v", err)
		}
	}()

	platform.ActiveJobs.Add(1)
	defer platform.ActiveJobs.Add(-1)
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		entry.Error = "无法开始数据库事务"
		result.OK = false
		smomclient.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": entry.Error, "ok": false, "backupDir": backupDir})
		return
	}
	defer tx.Rollback(ctx)
	fail := func(message string) {
		_ = tx.Rollback(ctx)
		entry.OK = false
		entry.Error = message
		result.OK = false
		smomclient.WriteJSON(w, http.StatusInternalServerError, map[string]any{
			"error": message, "ok": false, "backupDir": backupDir, "rolledBack": true,
		})
	}

	opIDStr := strconv.FormatInt(saved.operator.ID, 10)
	targetStatus := saved.targetState
	for _, row := range ready {
		move := current.Target != nil && row.currentWoID != current.Target.WoID
		statusChange := targetStatus != "" && row.CurrentStatus != targetStatus
		newWoID, newWoNo := row.currentWoID, row.CurrentWo
		if move {
			newWoID, newWoNo = current.Target.WoID, current.Target.WoNo
			if _, err := tx.Exec(ctx, `UPDATE smom.mes_serial_no_flow
SET wo_id=$3, wo_no=$4, updater=$5, update_time=now()
WHERE tenant_id=$1 AND serial_no=$2 AND wo_id=$6 AND deleted=0`,
				tenant, row.Serial, newWoID, newWoNo, opIDStr, row.currentWoID); err != nil {
				fail(fmt.Sprintf("条码 %s 流水归属更新失败：%s", row.Serial, dbx.FriendlyErr(err)))
				return
			}
			if _, err := tx.Exec(ctx, `UPDATE smom.sys_label_print_record
SET business_id=$3, business_no=$4, updater=$5, update_time=now()
WHERE tenant_id=$1 AND serial_number=$2 AND (business_id IS DISTINCT FROM $3 OR business_no IS DISTINCT FROM $4)`,
				tenant, row.Serial, newWoID, newWoNo, opIDStr); err != nil {
				fail(fmt.Sprintf("条码 %s 标签打印记录更新失败：%s", row.Serial, dbx.FriendlyErr(err)))
				return
			}
		}
		fields := []string{"row_version=COALESCE(row_version,0)+1", "updater=$3", "update_time=now()"}
		args := []any{row.serialID, row.rowVersion, opIDStr, tenant}
		add := func(v any) string {
			args = append(args, v)
			return "$" + strconv.Itoa(len(args))
		}
		if move {
			fields = append(fields, "wo_id="+add(newWoID), "wo_no="+add(newWoNo), "release_log_id="+add(current.Target.ReleaseID))
		}
		if statusChange {
			var prevID int64
			var prevType string
			err := tx.QueryRow(ctx, `SELECT id, flow_type FROM smom.mes_serial_no_flow
WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0 ORDER BY flow_seq DESC NULLS LAST, id DESC LIMIT 1`, tenant, row.Serial).Scan(&prevID, &prevType)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				fail(fmt.Sprintf("条码 %s 读取上一条流水失败：%s", row.Serial, dbx.FriendlyErr(err)))
				return
			}
			trans := transitionFor(row.CurrentStatus, targetStatus, prevID, prevType)
			if _, err := tx.Exec(ctx, `UPDATE smom.mes_serial_no_flow SET is_last=0, updater=$3, update_time=now()
WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0 AND is_last=1`, tenant, row.Serial, opIDStr); err != nil {
				fail(fmt.Sprintf("条码 %s 旧流水状态更新失败：%s", row.Serial, dbx.FriendlyErr(err)))
				return
			}
			var seq int32
			if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(flow_seq),0)+1 FROM smom.mes_serial_no_flow
WHERE tenant_id=$1 AND serial_no=$2 AND deleted=0`, tenant, row.Serial).Scan(&seq); err != nil {
				fail(fmt.Sprintf("条码 %s 计算流水序号失败：%s", row.Serial, dbx.FriendlyErr(err)))
				return
			}
			remark := fmt.Sprintf("工作台条码迁移：%s → %s；状态 %s → %s", row.CurrentWo, newWoNo, row.CurrentStatus, targetStatus)
			if !move {
				remark = fmt.Sprintf("工作台条码状态更新：%s → %s", row.CurrentStatus, targetStatus)
			}
			var prevArg, reverseArg any
			if prevID > 0 {
				prevArg = prevID
			}
			if trans.Reverses {
				reverseArg = prevID
			}
			var flowID int64
			if err := tx.QueryRow(ctx, `INSERT INTO smom.mes_serial_no_flow
(tenant_id, serial_no, serial_no_id, flow_seq, flow_type, wo_id, wo_no,
 from_status, to_status, operator_id, operator_name, operation_time, remark,
 creator, create_time, updater, update_time, deleted, is_last, row_version, previous_flow_id, reverses_flow_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,now(),$12,$13,now(),$13,now(),0,1,0,$14,$15)
RETURNING id`,
				tenant, row.Serial, row.serialID, seq, trans.FlowType, newWoID, newWoNo,
				trans.FromStatus, trans.ToStatus, saved.operator.ID, saved.operator.Name, remark,
				opIDStr, prevArg, reverseArg).Scan(&flowID); err != nil {
				fail(fmt.Sprintf("条码 %s 写入状态流水失败：%s", row.Serial, dbx.FriendlyErr(err)))
				return
			}
			fields = append(fields, "current_status="+add(targetStatus), "last_flow_id="+add(flowID), "last_flow_seq="+add(seq))
		}
		query := fmt.Sprintf("UPDATE smom.mes_serial_no SET %s WHERE tenant_id=$4 AND id=$1 AND COALESCE(row_version,0)=$2", strings.Join(fields, ", "))
		tag, err := tx.Exec(ctx, query, args...)
		if err != nil {
			fail(fmt.Sprintf("条码 %s 更新失败：%s", row.Serial, dbx.FriendlyErr(err)))
			return
		}
		if tag.RowsAffected() != 1 {
			fail(fmt.Sprintf("条码 %s 在执行期间已发生变化，已整体回滚，请重新预检", row.Serial))
			return
		}
		if move {
			result.Moved++
		}
		if statusChange {
			result.StatusChanged++
		}
	}
	if current.Target != nil && result.Moved > 0 {
		if _, err := tx.Exec(ctx, `UPDATE smom.pmc_wo SET need_serial_label='1', updater=$3, update_time=now()
WHERE tenant_id=$1 AND id=$2 AND COALESCE(need_serial_label,'0')<>'1'`, tenant, current.Target.WoID, opIDStr); err != nil {
			fail(fmt.Sprintf("目标工单标记更新失败：%s", dbx.FriendlyErr(err)))
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		entry.Error = "提交结果待确认，请重新预检核对"
		result.OK = false
		smomclient.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": entry.Error, "ok": false, "backupDir": backupDir})
		return
	}
	entry.OK = true
	entry.Result = fmt.Sprintf("迁移 %d 个，状态更新 %d 个，跳过 %d 个，无效 %d 个", result.Moved, result.StatusChanged, result.Skipped, result.Invalid)
	s.log.Printf("INFO serial_move op=%s target=%q status=%q moved=%d statusChanged=%d skipped=%d invalid=%d backup=%s",
		entry.OpID, saved.targetWo, saved.targetState, result.Moved, result.StatusChanged, result.Skipped, result.Invalid, backupDir)
	smomclient.WriteJSON(w, http.StatusOK, result)
}
