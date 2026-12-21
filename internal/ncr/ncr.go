package ncr

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
)

const (
	confirmText      = "确认创建不良品并提交返工处置"
	recordRootName   = "logs"
	runStatusFile    = "run-status.json"
	eventLogFile     = "events.ndjson"
	legacyRecordRoot = "运行记录"
	legacyStatusFile = "运行状态.json"
)

var vietnamLocation = time.FixedZone("UTC+7", 7*60*60)
var errNoEmployeeMapping = errors.New("当前账号没有唯一绑定员工")

//go:embed web/index.html web/status.html web/i18n.js
var webFiles embed.FS

type apiEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

type tokenRequest struct {
	Refresh bool `json:"refresh,omitempty"`
}

type operatorInfo struct {
	UserID       int64  `json:"userId"`
	EmployeeID   int64  `json:"employeeId"`
	EmployeeCode string `json:"employeeCode,omitempty"`
	EmployeeName string `json:"employeeName"`
	Mapped       bool   `json:"mapped"`
}

type scanRequest struct {
	Barcode string `json:"barcode"`
}

type defectOption struct {
	ID           int64  `json:"id"`
	Code         string `json:"code"`
	Name         string `json:"name"`
	CategoryID   int64  `json:"categoryId,omitempty"`
	CategoryName string `json:"categoryName,omitempty"`
	UsedCount    int    `json:"usedCount"`
}

type routeOption struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

type previewRequest struct {
	Barcodes   string  `json:"barcodes"`
	DefectIDs  []int64 `json:"defectIds"`
	RouteID    int64   `json:"routeId"`
	DisposerID int64   `json:"disposerId"`
}

type barcodePreview struct {
	Barcode                string `json:"barcode"`
	MaterialCode           string `json:"materialCode"`
	MaterialName           string `json:"materialName,omitempty"`
	WorkshopID             int64  `json:"workshopId,omitempty"`
	UnitID                 int64  `json:"unitId,omitempty"`
	ExistingNCRID          int64  `json:"existingNcrId,omitempty"`
	ExistingNCRNo          string `json:"existingNcrNo,omitempty"`
	ExistingDefectCode     string `json:"existingDefectCode,omitempty"`
	ExistingDefectName     string `json:"existingDefectName,omitempty"`
	PreviousCompletedNCRID int64  `json:"previousCompletedNcrId,omitempty"`
}

type preview struct {
	ID           string           `json:"id"`
	CreatedAt    time.Time        `json:"createdAt"`
	Barcodes     []string         `json:"barcodes"`
	Rows         []barcodePreview `json:"rows"`
	Defects      []defectOption   `json:"defects"`
	RouteID      int64            `json:"routeId"`
	RouteCode    string           `json:"routeCode"`
	RouteName    string           `json:"routeName"`
	DisposerID   int64            `json:"disposerId"`
	DisposerCode string           `json:"disposerCode"`
	DisposerName string           `json:"disposerName"`
	token        string
	config       smomauth.Config
}

type applyRequest struct {
	PreviewID string `json:"previewId"`
	Confirm   string `json:"confirm"`
}

type runResult struct {
	RunID        string    `json:"runId"`
	Status       string    `json:"status"`
	Stage        string    `json:"stage"`
	Barcodes     []string  `json:"barcodes"`
	Items        []runItem `json:"items"`
	DisposalID   int64     `json:"disposalId,omitempty"`
	DisposalNo   string    `json:"disposalNo,omitempty"`
	DisposerID   int64     `json:"disposerId,omitempty"`
	DisposerCode string    `json:"disposerCode,omitempty"`
	DisposerName string    `json:"disposerName,omitempty"`
	Defect       string    `json:"defect"`
	Route        string    `json:"route"`
	Error        string    `json:"error,omitempty"`
	Hint         string    `json:"hint,omitempty"`
	RecordDir    string    `json:"recordDir,omitempty"`
	StartedAt    time.Time `json:"startedAt"`
	FinishedAt   time.Time `json:"finishedAt,omitempty"`
}

type runItem struct {
	Barcode      string `json:"barcode"`
	NCRProductID int64  `json:"ncrProductId,omitempty"`
	NCRNo        string `json:"ncrNo,omitempty"`
	Status       string `json:"status"`
}

type historyEntry struct {
	Status       string    `json:"status"`
	Stage        string    `json:"stage"`
	DisposalNo   string    `json:"disposalNo,omitempty"`
	DisposerID   int64     `json:"disposerId,omitempty"`
	DisposerCode string    `json:"disposerCode,omitempty"`
	DisposerName string    `json:"disposerName,omitempty"`
	Items        []runItem `json:"items"`
	Time         string    `json:"time"`
	sortTime     time.Time
}

type eventLogger struct {
	mu   sync.Mutex
	file *os.File
}

type server struct {
	client   *http.Client
	dataDir  string
	runMu    sync.Mutex
	mu       sync.Mutex
	previews map[string]*preview
}

type configKey struct{}

func session(ctx context.Context) smomauth.Config {
	return ctx.Value(configKey{}).(smomauth.Config)
}

func Handler(auth *smomauth.Store, client *http.Client, dataDir string) http.Handler {
	s := &server{client: client, dataDir: dataDir, previews: make(map[string]*preview)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", index)
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		servePage(w, "web/status.html")
	})
	mux.HandleFunc("GET /i18n.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, webFiles, "web/i18n.js")
	})
	mux.HandleFunc("POST /api/defects", s.defects)
	mux.HandleFunc("POST /api/routes", s.routes)
	mux.HandleFunc("POST /api/operator", s.operator)
	mux.HandleFunc("POST /api/employees", s.employees)
	mux.HandleFunc("POST /api/history", s.history)
	mux.HandleFunc("POST /api/scan", s.scan)
	mux.HandleFunc("POST /api/query", s.query)
	mux.Handle("POST /api/query/export25", auth.RequireVerified(http.HandlerFunc(export25)))
	desktop := newDesktop25(auth, dataDir)
	desktop.reader = s
	mux.Handle("POST /api/query/probe-policy", auth.RequireVerified(http.HandlerFunc(desktop.policy)))
	mux.Handle("POST /api/query/fast25", auth.RequireVerified(desktop))
	mux.HandleFunc("POST /api/preview", s.preview)
	mux.HandleFunc("POST /api/apply", s.apply)
	return auth.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg, ok := auth.Config(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, errors.New("请先登录 SMOM"))
			return
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), configKey{}, cfg)))
	}))
}

func (s *server) recordBases(ctx context.Context) (current, legacy string) {
	cfg := session(ctx)
	key := sha256.Sum256([]byte(cfg.BaseURL + "\n" + cfg.TenantID))
	account := hex.EncodeToString(key[:])
	return filepath.Join(s.dataDir, "logs", "rework", account), filepath.Join(s.dataDir, "ncr", account)
}

func index(w http.ResponseWriter, _ *http.Request) {
	servePage(w, "web/index.html")
}

func servePage(w http.ResponseWriter, path string) {
	b, err := webFiles.ReadFile(path)
	if err != nil {
		http.Error(w, "页面加载失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

func (s *server) defects(w http.ResponseWriter, r *http.Request) {
	token := session(r.Context()).Token
	raw, err := s.get(r.Context(), token, "/edm/defect-reason/list?"+url.Values{"status": {"1"}}.Encode())
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("缺陷明细读取失败：%w", err))
		return
	}
	categories := make(map[int64]string)
	if categoryRaw, categoryErr := s.get(r.Context(), token, "/edm/defect-cat/list"); categoryErr == nil {
		categories = parseDefectCategories(categoryRaw)
	}
	options, err := parseDefectOptions(raw, categories, nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, options)
}

func (s *server) routes(w http.ResponseWriter, r *http.Request) {
	token := session(r.Context()).Token
	raw, err := s.get(r.Context(), token, "/edm/route/page?"+url.Values{
		"pageNo": {"1"}, "pageSize": {"100"}, "routeType": {"REWORK"},
		"status": {"1"}, "publishStatus": {"1"}, "aprvStatus": {"3"},
	}.Encode())
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("返工路线读取失败：%w", err))
		return
	}
	items, err := objectList(raw)
	if err != nil {
		writeError(w, http.StatusBadGateway, errors.New("返工路线响应格式异常"))
		return
	}
	options := make([]routeOption, 0, len(items))
	for _, item := range items {
		if intValue(item, "id") <= 0 || !strings.EqualFold(stringValue(item, "routeType"), "REWORK") || stringValue(item, "status") != "1" || stringValue(item, "publishStatus") != "1" || stringValue(item, "aprvStatus") != "3" {
			continue
		}
		options = append(options, routeOption{ID: intValue(item, "id"), Code: stringValue(item, "routeCode", "code"), Name: stringValue(item, "routeName", "name")})
	}
	sort.Slice(options, func(i, j int) bool { return options[i].Code < options[j].Code })
	if len(options) == 0 {
		writeError(w, http.StatusConflict, errors.New("当前没有可用的已审批返工路线"))
		return
	}
	writeJSON(w, http.StatusOK, options)
}

func (s *server) operator(w http.ResponseWriter, r *http.Request) {
	token := session(r.Context()).Token
	operator, err := s.currentEmployee(r.Context(), token)
	if errors.Is(err, errNoEmployeeMapping) {
		writeJSON(w, http.StatusOK, operatorInfo{})
		return
	}
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, operator)
}

func (s *server) employees(w http.ResponseWriter, r *http.Request) {
	token := session(r.Context()).Token
	raw, err := s.get(r.Context(), token, "/mdm/emp/page?"+url.Values{
		"pageNo": {"1"}, "pageSize": {"1000"}, "status": {"1"},
	}.Encode())
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("有效员工读取失败：%w", err))
		return
	}
	items, err := objectList(raw)
	if err != nil {
		writeError(w, http.StatusBadGateway, errors.New("有效员工响应格式异常"))
		return
	}
	options := make([]operatorInfo, 0, len(items))
	for _, item := range items {
		id, name := intValue(item, "id", "employeeId"), stringValue(item, "empName", "employeeName", "name")
		if id > 0 && name != "" {
			options = append(options, operatorInfo{EmployeeID: id, EmployeeCode: stringValue(item, "empCode", "employeeCode"), EmployeeName: name})
		}
	}
	sort.Slice(options, func(i, j int) bool {
		if options[i].EmployeeCode == options[j].EmployeeCode {
			return options[i].EmployeeName < options[j].EmployeeName
		}
		return options[i].EmployeeCode < options[j].EmployeeCode
	})
	writeJSON(w, http.StatusOK, options)
}

func (s *server) history(w http.ResponseWriter, r *http.Request) {
	var input tokenRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	entries, err := loadHistory(s.recordBases(r.Context()))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if input.Refresh {
		s.refreshHistory(r.Context(), session(r.Context()).Token, entries)
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *server) refreshHistory(ctx context.Context, token string, entries []historyEntry) {
	var wait sync.WaitGroup
	limit := make(chan struct{}, 6)
	for entryIndex := range entries {
		for itemIndex := range entries[entryIndex].Items {
			entryIndex, itemIndex := entryIndex, itemIndex
			item := entries[entryIndex].Items[itemIndex]
			if item.NCRProductID <= 0 && item.Barcode == "" {
				continue
			}
			wait.Add(1)
			go func() {
				defer wait.Done()
				limit <- struct{}{}
				defer func() { <-limit }()

				var ncr map[string]any
				var err error
				if item.NCRProductID > 0 {
					raw, getErr := s.get(ctx, token, "/qms/ncr-product/get?"+url.Values{"id": {strconv.FormatInt(item.NCRProductID, 10)}}.Encode())
					if getErr == nil {
						ncr, err = asObject(raw)
					} else {
						err = getErr
					}
				} else {
					ncr, err = s.findNCR(ctx, token, item.Barcode)
				}
				if err != nil || ncr == nil {
					entries[entryIndex].Items[itemIndex].Status = item.Status + "（系统读取失败）"
					return
				}
				entries[entryIndex].Items[itemIndex].NCRProductID = intValue(ncr, "id")
				entries[entryIndex].Items[itemIndex].NCRNo = stringValue(ncr, "ncrNo", "ncrNumber", "ncrProductNo")
				entries[entryIndex].Items[itemIndex].Status = stringValue(ncr, "handlingStatusName", "handlingStatusLabel", "handlingStatus")
				if entries[entryIndex].Items[itemIndex].NCRNo == "" {
					entries[entryIndex].Items[itemIndex].NCRNo = "系统未返回单号"
				}
				if entries[entryIndex].Items[itemIndex].Status == "" {
					entries[entryIndex].Items[itemIndex].Status = "系统未返回状态"
				}
			}()
		}
	}
	wait.Wait()
}

func (s *server) scan(w http.ResponseWriter, r *http.Request) {
	var input scanRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	token := session(r.Context()).Token
	input.Barcode = strings.TrimSpace(input.Barcode)
	if token == "" || input.Barcode == "" || len(input.Barcode) > 100 || strings.IndexFunc(input.Barcode, func(r rune) bool { return r <= ' ' }) >= 0 {
		writeError(w, http.StatusBadRequest, errors.New("登录已失效或条码格式不正确"))
		return
	}
	row, err := s.inspectBarcode(r.Context(), token, input.Barcode)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, row)
}

func (s *server) preview(w http.ResponseWriter, r *http.Request) {
	var input previewRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	token := session(r.Context()).Token
	barcodes, err := normalizeBarcodes(input.Barcodes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if len(input.DefectIDs) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("没有设置缺陷代码，不允许提交"))
		return
	}
	if token == "" || input.RouteID <= 0 || input.DisposerID <= 0 || len(input.DefectIDs) > 20 {
		writeError(w, http.StatusBadRequest, errors.New("请先登录并选择处置人员、返工路线及 1 至 20 个缺陷"))
		return
	}

	ctx := r.Context()
	defectsRaw, err := s.get(ctx, token, "/edm/defect-reason/list?"+url.Values{"status": {"1"}}.Encode())
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("所选缺陷校验失败：%w", err))
		return
	}
	options, err := parseDefectOptions(defectsRaw, nil, nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	optionByID := make(map[int64]defectOption, len(options))
	for _, option := range options {
		optionByID[option.ID] = option
	}
	selected := make([]defectOption, 0, len(input.DefectIDs))
	selectedCodes := make(map[string]bool, len(input.DefectIDs))
	seen := make(map[int64]bool, len(input.DefectIDs))
	for _, id := range input.DefectIDs {
		option, ok := optionByID[id]
		if id <= 0 || !ok {
			writeError(w, http.StatusConflict, errors.New("所选缺陷已不存在或已停用，请重新选择"))
			return
		}
		if !seen[id] {
			selected = append(selected, option)
			selectedCodes[option.Code] = true
			seen[id] = true
		}
	}
	if len(selected) == 0 {
		writeError(w, http.StatusConflict, errors.New("所选缺陷已不存在或已停用，请重新选择"))
		return
	}

	routeRaw, err := s.get(ctx, token, "/edm/route/get?"+url.Values{"id": {strconv.FormatInt(input.RouteID, 10)}}.Encode())
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("返工路线校验失败：%w", err))
		return
	}
	route, err := asObject(routeRaw)
	if err != nil || intValue(route, "id") != input.RouteID {
		writeError(w, http.StatusConflict, errors.New("所选返工路线不存在或响应异常"))
		return
	}
	routeCode, routeName := stringValue(route, "routeCode", "code"), stringValue(route, "routeName", "name")
	routeLabel := strings.TrimSpace(routeCode + " " + routeName)
	if !strings.EqualFold(stringValue(route, "routeType"), "REWORK") {
		writeError(w, http.StatusConflict, fmt.Errorf("路线 %s 不是返工路线", routeLabel))
		return
	}
	if status := stringValue(route, "status"); status != "" && status != "1" {
		writeError(w, http.StatusConflict, fmt.Errorf("返工路线 %s 当前未启用", routeLabel))
		return
	}
	if status := stringValue(route, "publishStatus"); status != "" && status != "1" {
		writeError(w, http.StatusConflict, fmt.Errorf("返工路线 %s 当前未发布", routeLabel))
		return
	}
	if status := stringValue(route, "aprvStatus", "approvalStatus"); status != "" && status != "3" {
		writeError(w, http.StatusConflict, fmt.Errorf("返工路线 %s 当前未审批通过", routeLabel))
		return
	}
	routeWorkshopID := intValue(route, "applicableWorkshopId", "workshopId", "fromWorkshopId")

	rows := make([]barcodePreview, 0, len(barcodes))
	for _, barcode := range barcodes {
		row, err := s.inspectBarcode(ctx, token, barcode)
		if err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		if routeWorkshopID > 0 && row.WorkshopID > 0 && routeWorkshopID != row.WorkshopID {
			writeError(w, http.StatusConflict, fmt.Errorf("条码 %s 的车间 %d 与返工路线适用车间 %d 不一致", barcode, row.WorkshopID, routeWorkshopID))
			return
		}
		if row.ExistingNCRID > 0 && row.ExistingDefectCode != "" && !selectedCodes[row.ExistingDefectCode] {
			writeError(w, http.StatusConflict, fmt.Errorf("条码 %s 已有待处置 NCR，缺陷为 %s，当前多选中未包含该缺陷", barcode, row.ExistingDefectCode))
			return
		}
		rows = append(rows, row)
	}

	operator, err := s.currentEmployee(ctx, token)
	if err == nil && operator.EmployeeID != input.DisposerID {
		writeError(w, http.StatusConflict, errors.New("当前账号已绑定处置人员，不能选择其他人员"))
		return
	}
	if errors.Is(err, errNoEmployeeMapping) {
		operator, err = s.employeeByID(ctx, token, input.DisposerID)
	}
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}

	p := &preview{
		ID: randomHex(16), CreatedAt: time.Now(), Barcodes: barcodes, Rows: rows,
		Defects: selected,
		RouteID: input.RouteID, RouteCode: routeCode, RouteName: routeName,
		DisposerID: operator.EmployeeID, DisposerCode: operator.EmployeeCode, DisposerName: operator.EmployeeName, token: token, config: session(ctx),
	}
	s.mu.Lock()
	for id, old := range s.previews {
		if time.Since(old.CreatedAt) > 20*time.Minute {
			delete(s.previews, id)
		}
	}
	s.previews[p.ID] = p
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, p)
}

func (s *server) currentEmployee(ctx context.Context, token string) (operatorInfo, error) {
	profileRaw, err := s.get(ctx, token, "/system/user/profile/get")
	if err != nil {
		return operatorInfo{}, fmt.Errorf("当前用户查询失败：%w", err)
	}
	profile, err := asObject(profileRaw)
	if err != nil {
		return operatorInfo{}, errors.New("当前用户响应格式异常")
	}
	userID := intValue(profile, "id", "userId")
	if userID <= 0 {
		return operatorInfo{}, errors.New("当前用户没有有效用户 ID")
	}
	empRaw, err := s.get(ctx, token, "/mdm/emp/page?"+url.Values{"pageNo": {"1"}, "pageSize": {"2"}, "userId": {strconv.FormatInt(userID, 10)}}.Encode())
	if err != nil {
		return operatorInfo{}, fmt.Errorf("账号对应员工查询失败：%w", err)
	}
	employees, err := objectList(empRaw)
	if err != nil {
		return operatorInfo{}, errors.New("账号对应员工响应格式异常")
	}
	if len(employees) != 1 {
		return operatorInfo{}, errNoEmployeeMapping
	}
	employeeID := intValue(employees[0], "id", "employeeId")
	employeeName := stringValue(employees[0], "empName", "employeeName", "name")
	if employeeID <= 0 || employeeName == "" {
		return operatorInfo{}, errors.New("账号对应员工缺少有效员工 ID 或姓名")
	}
	return operatorInfo{
		UserID: userID, EmployeeID: employeeID,
		EmployeeCode: stringValue(employees[0], "empCode", "employeeCode"), EmployeeName: employeeName, Mapped: true,
	}, nil
}

func (s *server) employeeByID(ctx context.Context, token string, employeeID int64) (operatorInfo, error) {
	if employeeID <= 0 {
		return operatorInfo{}, errors.New("请选择处置人员")
	}
	raw, err := s.get(ctx, token, "/mdm/emp/get?"+url.Values{"id": {strconv.FormatInt(employeeID, 10)}}.Encode())
	if err != nil {
		return operatorInfo{}, fmt.Errorf("所选处置人员校验失败：%w", err)
	}
	employee, err := asObject(raw)
	if err != nil || intValue(employee, "id", "employeeId") != employeeID || stringValue(employee, "status") != "1" {
		return operatorInfo{}, errors.New("所选处置人员不存在或已停用，请重新选择")
	}
	name := stringValue(employee, "empName", "employeeName", "name")
	if name == "" {
		return operatorInfo{}, errors.New("所选处置人员缺少姓名")
	}
	return operatorInfo{EmployeeID: employeeID, EmployeeCode: stringValue(employee, "empCode", "employeeCode"), EmployeeName: name}, nil
}

func (s *server) inspectBarcode(ctx context.Context, token, barcode string) (barcodePreview, error) {
	serialRaw, err := s.get(ctx, token, "/mes/serial-no/getDataByScanCode?"+url.Values{"scanCode": {barcode}}.Encode())
	if err != nil {
		if barcodeNotFound(err) {
			return barcodePreview{}, fmt.Errorf("条码 %s 不存在或尚未导入 SMOM，请检查条码后重扫", barcode)
		}
		return barcodePreview{}, fmt.Errorf("条码 %s 查询失败：%w", barcode, err)
	}
	var serialData any
	if decodeRaw(serialRaw, &serialData) != nil {
		return barcodePreview{}, fmt.Errorf("条码 %s 响应格式异常", barcode)
	}
	row := barcodePreview{
		Barcode:      barcode,
		MaterialCode: anyString(findValue(serialData, []string{"materialCode", "productCode"}, 0)),
		MaterialName: anyString(findValue(serialData, []string{"materialName", "productName"}, 0)),
		WorkshopID:   anyInt(findValue(serialData, []string{"workshopId", "workShopId"}, 0)),
		UnitID:       anyInt(findValue(serialData, []string{"unitId"}, 0)),
	}
	if row.MaterialCode == "" {
		return barcodePreview{}, fmt.Errorf("条码 %s 已读取，但没有物料资料，请确认生产数据已导入 SMOM", barcode)
	}
	existing, err := s.findNCR(ctx, token, barcode)
	if err != nil {
		return barcodePreview{}, err
	}
	if existing != nil {
		ncrID := intValue(existing, "id")
		handlingStatus := stringValue(existing, "handlingStatus")
		disposalRaw, disposalErr := s.get(ctx, token, "/qms/ncr-disposal/page?"+url.Values{
			"ncrId": {strconv.FormatInt(ncrID, 10)}, "pageNo": {"1"}, "pageSize": {"100"},
		}.Encode())
		if disposalErr != nil {
			return barcodePreview{}, fmt.Errorf("条码 %s 的已有处置查询失败：%w", barcode, disposalErr)
		}
		disposals, disposalErr := objectList(disposalRaw)
		if disposalErr != nil {
			return barcodePreview{}, disposalErr
		}
		if len(disposals) > 0 && isCompletedNCR(existing) {
			row.PreviousCompletedNCRID = ncrID
			return row, nil
		}
		if len(disposals) > 0 {
			if handlingStatus == "" {
				handlingStatus = "未知"
			}
			return barcodePreview{}, fmt.Errorf("条码 %s 已有未完成的不良品处置，当前状态为 %s；完成后才能再次提交", barcode, handlingStatus)
		}
		if handlingStatus != "" && handlingStatus != "PENDING" {
			return barcodePreview{}, fmt.Errorf("条码 %s 的已有 NCR 状态为 %s，不能按待处置记录续办", barcode, handlingStatus)
		}
		row.ExistingNCRID = ncrID
		row.ExistingNCRNo = stringValue(existing, "ncrNo", "ncrNumber", "ncrProductNo")
		row.ExistingDefectCode = stringValue(existing, "defectCode")
		row.ExistingDefectName = stringValue(existing, "defectName")
		if row.UnitID <= 0 {
			row.UnitID = intValue(existing, "unitId")
		}
	}
	return row, nil
}

func normalizeBarcodes(input string) ([]string, error) {
	parts := strings.FieldsFunc(input, func(r rune) bool {
		return r == ',' || r == ';' || r == '，' || r == '；' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
	seen := make(map[string]bool, len(parts))
	barcodes := make([]string, 0, len(parts))
	for _, part := range parts {
		barcode := strings.TrimSpace(part)
		if barcode == "" || seen[barcode] {
			continue
		}
		if len(barcode) > 100 {
			return nil, fmt.Errorf("条码 %s 超过 100 个字符", barcode)
		}
		seen[barcode] = true
		barcodes = append(barcodes, barcode)
	}
	if len(barcodes) == 0 {
		return nil, errors.New("请至少输入一个条码")
	}
	if len(barcodes) > 200 {
		return nil, errors.New("单次最多处理 200 个条码")
	}
	return barcodes, nil
}

func (s *server) apply(w http.ResponseWriter, r *http.Request) {
	var input applyRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if input.Confirm != confirmText {
		writeError(w, http.StatusBadRequest, fmt.Errorf("请输入“%s”", confirmText))
		return
	}
	s.mu.Lock()
	p := s.previews[input.PreviewID]
	if p != nil && p.config == session(r.Context()) {
		delete(s.previews, input.PreviewID)
	} else {
		p = nil
	}
	s.mu.Unlock()
	if p == nil || time.Since(p.CreatedAt) > 20*time.Minute {
		writeError(w, http.StatusConflict, errors.New("预检不存在、已过期或已执行，请重新预检"))
		return
	}

	if !s.runMu.TryLock() {
		writeError(w, http.StatusConflict, errors.New("有一批返工处置正在执行，请稍后重新预检"))
		return
	}
	defer s.runMu.Unlock()

	result := &runResult{
		RunID: randomHex(12), Status: "执行中", Stage: "最终防重检查",
		Barcodes: append([]string(nil), p.Barcodes...), Items: make([]runItem, len(p.Barcodes)),
		DisposerID: p.DisposerID, DisposerCode: p.DisposerCode, DisposerName: p.DisposerName,
		Defect: defectSummary(p.Defects), Route: routeSummary(p), StartedAt: time.Now(),
	}
	for index, barcode := range p.Barcodes {
		result.Items[index] = runItem{Barcode: barcode, Status: "待执行"}
	}
	recordDir, _ := s.recordBases(r.Context())
	result.RecordDir = createRecordDir(recordDir, result)
	if result.RecordDir == "" {
		result.Status, result.Error, result.Hint = "已停止", "无法创建运行记录目录", "检查程序目录写入权限后重新预检；工具不会在缺少日志时执行写入。"
		result.FinishedAt = time.Now()
		writeJSON(w, http.StatusOK, result)
		return
	}
	logger := openEventLogger(result.RecordDir)
	if logger == nil {
		result.Status, result.Error, result.Hint = "已停止", "无法创建事件日志", "检查程序目录写入权限后重新预检；工具不会在缺少日志时执行写入。"
		result.FinishedAt = time.Now()
		saveRun(result)
		writeJSON(w, http.StatusOK, result)
		return
	}
	defer logger.close()
	logger.event("INFO", "run_started", map[string]any{"runId": result.RunID, "barcodes": p.Barcodes, "defects": p.Defects, "routeId": p.RouteID})
	if err := writeRecordFile(result.RecordDir, "execution-config.json", map[string]any{
		"barcodes": p.Barcodes, "defects": p.Defects,
		"reworkRoutingId": p.RouteID, "routeCode": p.RouteCode, "routeName": p.RouteName,
		"disposerId": p.DisposerID, "disposerCode": p.DisposerCode, "disposerName": p.DisposerName,
	}); err != nil {
		result.Status, result.Error, result.Hint = "已停止", err.Error(), "检查程序目录写入权限后重新预检；工具不会在缺少日志时执行写入。"
		result.FinishedAt = time.Now()
		saveRun(result)
		writeJSON(w, http.StatusOK, result)
		return
	}
	saveRun(result)
	if err := s.run(r.Context(), p, result, logger); err != nil {
		result.Status, result.Error, result.Hint = "已停止", safeError(err, p.token), errorHint(result, err)
		if logger != nil {
			logger.event("ERROR", "run_stopped", map[string]any{"stage": result.Stage, "error": result.Error})
		}
	} else {
		result.Status, result.Stage = "已完成", "返工处置已提交"
		if logger != nil {
			logger.event("INFO", "run_completed", map[string]any{"disposalId": result.DisposalID, "disposalNo": result.DisposalNo})
		}
	}
	result.FinishedAt = time.Now()
	saveRun(result)
	writeJSON(w, http.StatusOK, result)
}

func (s *server) run(ctx context.Context, p *preview, result *runResult, logger *eventLogger) error {
	if len(p.Rows) != len(p.Barcodes) {
		return errors.New("预检条码明细不完整，请重新扫码")
	}
	setStage(result, logger, "最终防重检查")
	newBarcodes := make([]string, 0, len(p.Barcodes))
	for index, barcode := range p.Barcodes {
		existing, err := s.findNCRLogged(ctx, p.token, barcode, logger)
		if err != nil {
			return err
		}
		if p.Rows[index].ExistingNCRID > 0 {
			if existing == nil || intValue(existing, "id") != p.Rows[index].ExistingNCRID {
				return fmt.Errorf("条码 %s 的待续办 NCR 已变化，请重新扫码核实", barcode)
			}
			result.Items[index].NCRProductID = p.Rows[index].ExistingNCRID
			result.Items[index].NCRNo = stringValue(existing, "ncrNo", "ncrNumber", "ncrProductNo")
			result.Items[index].Status = "继续已有不良品记录"
			continue
		}
		if existing != nil && !sameCompletedNCR(existing, p.Rows[index].PreviousCompletedNCRID) {
			return fmt.Errorf("条码 %s 在预检后出现了不良品记录 ID %d，已阻止重复创建", barcode, intValue(existing, "id"))
		}
		newBarcodes = append(newBarcodes, barcode)
	}

	now := time.Now().In(vietnamLocation)
	if len(newBarcodes) > 0 {
		createPayload := makeCreatePayload(p, newBarcodes, now)
		if err := writeRecordFile(result.RecordDir, "ncr-create-request.json", createPayload); err != nil {
			return err
		}
		setStage(result, logger, "批量创建不良品记录")
		if _, err := s.postLogged(ctx, p.token, "/qms/ncr-product/create", createPayload, logger); err != nil {
			return err
		}
	} else if err := writeRecordFile(result.RecordDir, "ncr-create-request.json", map[string]any{"skipped": true, "reason": "全部条码均为已有待处置 NCR"}); err != nil {
		return err
	}

	setStage(result, logger, "确认全部不良品记录")
	ncrIDs := make([]int64, 0, len(p.Barcodes))
	unitIDs := make([]int64, len(p.Barcodes))
	for index, barcode := range p.Barcodes {
		var ncr map[string]any
		var err error
		for attempt := 0; attempt < 8; attempt++ {
			ncr, err = s.findNCRLogged(ctx, p.token, barcode, logger)
			if err == nil && ncr != nil {
				break
			}
			time.Sleep(300 * time.Millisecond)
		}
		if err != nil {
			return err
		}
		if ncr == nil {
			return fmt.Errorf("创建接口返回成功，但未查询到条码 %s 的新不良品记录；禁止自动重试", barcode)
		}
		id := intValue(ncr, "id")
		if id <= 0 {
			return fmt.Errorf("条码 %s 的新不良品记录缺少有效 ID", barcode)
		}
		result.Items[index].NCRProductID = id
		result.Items[index].NCRNo = stringValue(ncr, "ncrNo", "ncrNumber", "ncrProductNo")
		if p.Rows[index].ExistingNCRID > 0 {
			result.Items[index].Status = "已有不良品记录待处置"
		} else {
			result.Items[index].Status = "不良品记录已创建"
		}
		unitIDs[index] = intValue(ncr, "unitId")
		if unitIDs[index] <= 0 {
			unitIDs[index] = p.Rows[index].UnitID
		}
		if unitIDs[index] <= 0 {
			fullRaw, fullErr := s.getLogged(ctx, p.token, "/qms/ncr-product/get?"+url.Values{"id": {strconv.FormatInt(id, 10)}}.Encode(), logger)
			if fullErr != nil {
				return fullErr
			}
			full, fullErr := asObject(fullRaw)
			if fullErr != nil {
				return fullErr
			}
			unitIDs[index] = intValue(full, "unitId")
		}
		ncrIDs = append(ncrIDs, id)
		saveRun(result)
	}
	if duplicateInt64(ncrIDs) {
		return errors.New("多个条码返回了重复的不良品记录 ID，禁止继续处置")
	}

	setStage(result, logger, "读取全部不合格范围")
	details := make([]map[string]any, 0, len(ncrIDs))
	for index, ncrID := range ncrIDs {
		scopeRaw, err := s.getLogged(ctx, p.token, "/qms/ncr-scope/list?"+url.Values{"ncrProductId": {strconv.FormatInt(ncrID, 10)}}.Encode(), logger)
		if err != nil {
			return err
		}
		scopes, err := objectList(scopeRaw)
		if err != nil || len(scopes) != 1 {
			return fmt.Errorf("条码 %s 期望 1 条不合格范围，实际为 %d 条", p.Barcodes[index], len(scopes))
		}
		scopeID := intValue(scopes[0], "id", "scopeId")
		unitID := intValue(scopes[0], "unitId")
		if unitID <= 0 {
			unitID = unitIDs[index]
		}
		if scopeID <= 0 || unitID <= 0 {
			return fmt.Errorf("条码 %s 缺少有效 scopeId 或单位 ID", p.Barcodes[index])
		}
		details = append(details, map[string]any{"ncrId": ncrID, "scopeId": scopeID, "disposalQty": 1, "unitId": unitID})
	}

	baseCheck := map[string]any{"ncrProductIds": ncrIDs}
	setStage(result, logger, "返工处置基础预检")
	if _, err := s.postLogged(ctx, p.token, "/qms/ncr-product/batch-disposal-check", baseCheck, logger); err != nil {
		return err
	}
	for index, barcode := range p.Barcodes {
		ncr, err := s.findNCRLogged(ctx, p.token, barcode, logger)
		if err != nil {
			return fmt.Errorf("基础预检后无法重新读取条码 %s 的 NCR：%w", barcode, err)
		}
		if ncr == nil {
			return fmt.Errorf("基础预检后无法重新读取条码 %s 的 NCR", barcode)
		}
		result.Items[index].NCRNo = stringValue(ncr, "ncrNo", "ncrNumber", "ncrProductNo")
		result.Items[index].Status = "返工处置预检通过"
	}
	saveRun(result)

	payload := makeDisposalPayload(ncrIDs, details, p.DisposerID, p.RouteID, now)
	if err := writeRecordFile(result.RecordDir, "rework-disposal-request.json", payload); err != nil {
		return err
	}
	setStage(result, logger, "返工处置完整预检")
	if _, err := s.postLogged(ctx, p.token, "/qms/ncr-product/batch-disposal-check", payload, logger); err != nil {
		return err
	}

	setStage(result, logger, "提交返工处置")
	if _, err := s.postLogged(ctx, p.token, "/qms/ncr-disposal/batch-create-with-details", payload, logger); err != nil {
		return err
	}

	setStage(result, logger, "核实返工处置")
	for index, ncrID := range ncrIDs {
		disposalRaw, err := s.getLogged(ctx, p.token, "/qms/ncr-disposal/page?"+url.Values{
			"ncrId": {strconv.FormatInt(ncrID, 10)}, "pageNo": {"1"}, "pageSize": {"100"},
		}.Encode(), logger)
		if err != nil {
			return err
		}
		disposals, err := objectList(disposalRaw)
		if err != nil {
			return err
		}
		var found map[string]any
		for _, item := range disposals {
			if strings.EqualFold(stringValue(item, "disposalType"), "REWORK") && intValue(item, "reworkRoutingId", "reworkRouteId", "routeId") == p.RouteID {
				found = item
				break
			}
		}
		if found == nil || intValue(found, "id") <= 0 {
			return fmt.Errorf("条码 %s 提交后未查询到 %s 返工处置；禁止自动重试", p.Barcodes[index], p.RouteCode)
		}
		if result.DisposalID == 0 {
			result.DisposalID = intValue(found, "id")
			result.DisposalNo = stringValue(found, "disposalNo", "disposalNumber")
		} else if result.DisposalID != intValue(found, "id") {
			return errors.New("批量条码回查到不同的返工处置单；禁止自动重试")
		}
		result.Items[index].Status = "返工处置已提交"
		saveRun(result)
	}
	return nil
}

func makeCreatePayload(p *preview, barcodes []string, now time.Time) map[string]any {
	defects := make([]map[string]any, 0, len(p.Defects))
	for _, defect := range p.Defects {
		defects = append(defects, map[string]any{"defectId": defect.ID, "defectDesc": "", "responsibleDeptId": nil, "responsiblePersonId": nil})
	}
	return map[string]any{
		"ncrType": "5", "sourceType": "OTHER", "defectQty": 1,
		"discoverDate": now.Format(time.RFC3339),
		"isIsolated":   "0", "isIdentified": "0",
		"serialNos": append([]string(nil), barcodes...),
		"defects":   defects,
	}
}

func defectSummary(defects []defectOption) string {
	labels := make([]string, 0, len(defects))
	for _, defect := range defects {
		labels = append(labels, strings.TrimSpace(defect.Code+" "+defect.Name))
	}
	return strings.Join(labels, "；")
}

func routeSummary(p *preview) string { return strings.TrimSpace(p.RouteCode + " " + p.RouteName) }

func makeDisposalPayload(ncrIDs []int64, details []map[string]any, disposerID, routeID int64, now time.Time) map[string]any {
	return map[string]any{
		"ncrProductIds": append([]int64(nil), ncrIDs...),
		"plans": []map[string]any{{
			"clientPlanId": randomUUID(), "disposalType": "REWORK", "approvalStatus": "1",
			"disposalDate": now.Format("2006-01-02T15:04:05"), "disposerId": disposerID,
			"disposalPlan": "", "remark": "", "reworkRoutingId": routeID,
			"detailList": append([]map[string]any(nil), details...),
		}},
	}
}

func (s *server) findNCR(ctx context.Context, token, barcode string) (map[string]any, error) {
	raw, err := s.get(ctx, token, "/qms/ncr-product/page?"+url.Values{
		"pageNo": {"1"}, "pageSize": {"10"}, "serialNo": {barcode},
	}.Encode())
	if err != nil {
		return nil, fmt.Errorf("不良品记录查询失败：%w", err)
	}
	return findNCRInResponse(raw, barcode)
}

func (s *server) findNCRLogged(ctx context.Context, token, barcode string, logger *eventLogger) (map[string]any, error) {
	raw, err := s.getLogged(ctx, token, "/qms/ncr-product/page?"+url.Values{
		"pageNo": {"1"}, "pageSize": {"10"}, "serialNo": {barcode},
	}.Encode(), logger)
	if err != nil {
		return nil, fmt.Errorf("不良品记录查询失败：%w", err)
	}
	return findNCRInResponse(raw, barcode)
}

func findNCRInResponse(raw json.RawMessage, barcode string) (map[string]any, error) {
	items, err := objectList(raw)
	if err != nil {
		return nil, err
	}
	var newest map[string]any
	for _, item := range items {
		matched := stringValue(item, "serialNo", "scanCode") == barcode
		serials := findValue(item, []string{"serialNos"}, 0)
		if !matched {
			list, ok := serials.([]any)
			if !ok {
				continue
			}
			for _, serial := range list {
				if anyString(serial) == barcode {
					matched = true
					break
				}
			}
		}
		if matched && (newest == nil || intValue(item, "id") > intValue(newest, "id")) {
			newest = item
		}
	}
	return newest, nil
}

func isCompletedNCR(ncr map[string]any) bool {
	switch strings.ToUpper(stringValue(ncr, "handlingStatus")) {
	case "COMPLETED", "CLOSED":
		return true
	default:
		return false
	}
}

func sameCompletedNCR(ncr map[string]any, expectedID int64) bool {
	return expectedID > 0 && intValue(ncr, "id") == expectedID && isCompletedNCR(ncr)
}

func (s *server) get(ctx context.Context, token, path string) (json.RawMessage, error) {
	return s.request(ctx, token, http.MethodGet, path, nil)
}

func (s *server) post(ctx context.Context, token, path string, body any) (json.RawMessage, error) {
	// Write requests are deliberately attempted exactly once.
	return s.request(ctx, token, http.MethodPost, path, body)
}

func (s *server) getLogged(ctx context.Context, token, path string, logger *eventLogger) (json.RawMessage, error) {
	return s.requestLogged(ctx, token, http.MethodGet, path, nil, logger)
}

func (s *server) postLogged(ctx context.Context, token, path string, body any, logger *eventLogger) (json.RawMessage, error) {
	return s.requestLogged(ctx, token, http.MethodPost, path, body, logger)
}

func (s *server) requestLogged(ctx context.Context, token, method, path string, body any, logger *eventLogger) (json.RawMessage, error) {
	started := time.Now()
	if logger != nil {
		logger.event("INFO", "api_request_started", map[string]any{"method": method, "path": path})
	}
	raw, err := s.request(ctx, token, method, path, body)
	if logger != nil {
		fields := map[string]any{"method": method, "path": path, "durationMs": time.Since(started).Milliseconds(), "success": err == nil}
		level := "INFO"
		if err != nil {
			level, fields["error"] = "ERROR", safeError(err, token)
		}
		logger.event(level, "api_request_finished", fields)
	}
	return raw, err
}

func (s *server) request(ctx context.Context, token, method, path string, body any) (json.RawMessage, error) {
	var payload io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, session(ctx).BaseURL+path, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("tenant-id", session(ctx).TenantID)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := s.client.Do(req)
	if err != nil {
		return nil, friendlyRequestError(err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		switch response.StatusCode {
		case http.StatusUnauthorized:
			if token == "" {
				return nil, errors.New("账号或密码错误，请重新输入")
			}
			return nil, errors.New("登录已失效，请退出后重新登录")
		case http.StatusForbidden:
			return nil, errors.New("当前账号没有执行此操作的权限，请联系管理员")
		case http.StatusNotFound:
			return nil, errors.New("SMOM 接口不存在或系统版本不匹配，请联系管理员")
		default:
			if response.StatusCode >= 500 {
				return nil, fmt.Errorf("SMOM 服务器异常（HTTP %d），请稍后重试或联系管理员", response.StatusCode)
			}
			return nil, fmt.Errorf("SMOM 请求失败（HTTP %d），请联系管理员", response.StatusCode)
		}
	}
	var envelope apiEnvelope
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("%s %s 返回格式异常", method, path)
	}
	if envelope.Code != 0 {
		if strings.TrimSpace(envelope.Msg) == "" {
			return nil, smomclient.NewBusinessError(envelope.Code, fmt.Sprintf("SMOM 拒绝操作（错误码 %d），请联系管理员", envelope.Code), response.StatusCode, path)
		}
		return nil, smomclient.NewBusinessError(envelope.Code, "SMOM 拒绝操作："+strings.TrimSpace(envelope.Msg), response.StatusCode, path)
	}
	return envelope.Data, nil
}

func friendlyRequestError(err error) error {
	if errors.Is(err, context.Canceled) {
		return errors.New("请求已取消，请重试")
	}
	var networkError net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkError) && networkError.Timeout() {
		return errors.New("连接 SMOM 超时，请检查公司内网或服务器状态后重试")
	}
	return errors.New("SMOM 服务器失联，请检查公司内网连接或联系系统管理员")
}

func barcodeNotFound(err error) bool {
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "接口不存在") || strings.Contains(message, "服务器") || strings.Contains(message, "超时") {
		return false
	}
	return strings.Contains(message, "条码不存在") || strings.Contains(message, "未找到") || strings.Contains(message, "未查询到") || strings.Contains(message, "无数据") || strings.Contains(message, "not found") || strings.Contains(message, "no data")
}

func asObject(raw json.RawMessage) (map[string]any, error) {
	var value any
	if err := decodeRaw(raw, &value); err != nil {
		return nil, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("响应不是对象")
	}
	return object, nil
}

func objectList(raw json.RawMessage) ([]map[string]any, error) {
	var value any
	if err := decodeRaw(raw, &value); err != nil {
		return nil, err
	}
	if object, ok := value.(map[string]any); ok {
		for _, key := range []string{"list", "records", "rows"} {
			if list, exists := object[key]; exists {
				value = list
				break
			}
		}
	}
	items, ok := value.([]any)
	if !ok {
		return nil, errors.New("响应不是列表")
	}
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, errors.New("列表含非对象项")
		}
		result = append(result, object)
	}
	return result, nil
}

func parseDefectOptions(raw json.RawMessage, categories map[int64]string, usage map[string]int) ([]defectOption, error) {
	var value any
	if err := decodeRaw(raw, &value); err != nil {
		return nil, errors.New("缺陷清单格式异常")
	}
	seen := make(map[int64]bool)
	options := make([]defectOption, 0)
	var walk func(any)
	walk = func(node any) {
		switch typed := node.(type) {
		case map[string]any:
			id := anyInt(typed["id"])
			code := firstString(typed, "defectCode")
			name := firstString(typed, "defectName")
			english := firstString(typed, "defectEname")
			categoryID := anyInt(typed["defectCatId"])
			status := anyString(typed["status"])
			if id > 0 && code != "" && name != "" && !seen[id] && (status == "" || status == "1") {
				if english != "" && english != name {
					name += " " + english
				}
				seen[id] = true
				options = append(options, defectOption{
					ID: id, Code: code, Name: name, CategoryID: categoryID,
					CategoryName: categories[categoryID], UsedCount: usage[code],
				})
			}
			for _, child := range typed {
				walk(child)
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		}
	}
	walk(value)
	if len(options) == 0 {
		return nil, errors.New("缺陷清单为空或无法识别")
	}
	sort.Slice(options, func(i, j int) bool {
		return options[i].Code < options[j].Code || options[i].Code == options[j].Code && options[i].Name < options[j].Name
	})
	return options, nil
}

func parseDefectCategories(raw json.RawMessage) map[int64]string {
	var value any
	result := make(map[int64]string)
	if decodeRaw(raw, &value) != nil {
		return result
	}
	var walk func(any)
	walk = func(node any) {
		switch typed := node.(type) {
		case map[string]any:
			id := anyInt(typed["id"])
			name := firstString(typed, "catName")
			if id > 0 && name != "" {
				result[id] = name
			}
			for _, child := range typed {
				walk(child)
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		}
	}
	walk(value)
	return result
}

func countDefectUsage(raw json.RawMessage) map[string]int {
	result := make(map[string]int)
	items, err := objectList(raw)
	if err != nil {
		return result
	}
	for _, item := range items {
		if code := stringValue(item, "defectCode"); code != "" {
			result[code]++
		}
	}
	return result
}

func firstString(object map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := anyString(object[key]); value != "" {
			return value
		}
	}
	return ""
}

func duplicateInt64(values []int64) bool {
	seen := make(map[int64]bool, len(values))
	for _, value := range values {
		if seen[value] {
			return true
		}
		seen[value] = true
	}
	return false
}

func findValue(value any, keys []string, depth int) any {
	if value == nil || depth > 6 {
		return nil
	}
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range keys {
			if found, ok := typed[key]; ok && found != nil {
				return found
			}
		}
		remaining := make([]string, 0, len(typed))
		for key := range typed {
			remaining = append(remaining, key)
		}
		sort.Strings(remaining)
		for _, key := range remaining {
			if found := findValue(typed[key], keys, depth+1); found != nil {
				return found
			}
		}
	case []any:
		for _, item := range typed {
			if found := findValue(item, keys, depth+1); found != nil {
				return found
			}
		}
	}
	return nil
}

func intValue(object map[string]any, keys ...string) int64 {
	return anyInt(findValue(object, keys, 0))
}

func stringValue(object map[string]any, keys ...string) string {
	return anyString(findValue(object, keys, 0))
}

func anyInt(value any) int64 {
	switch typed := value.(type) {
	case json.Number:
		result, _ := strconv.ParseInt(typed.String(), 10, 64)
		return result
	case float64:
		return int64(typed)
	case string:
		result, _ := strconv.ParseInt(typed, 10, 64)
		return result
	}
	return 0
}

func anyString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	}
	return ""
}

func decodeRaw(raw []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	return decoder.Decode(target)
}

func decodeJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 256<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("请求格式错误")
	}
	return nil
}

func randomHex(bytes int) string {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func randomUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func createRecordDir(baseDir string, result *runResult) string {
	dir := filepath.Join(baseDir, "NCR_"+time.Now().Format("20060102_150405")+"_"+result.RunID[:6])
	if os.MkdirAll(dir, 0700) != nil {
		return ""
	}
	return dir
}

func saveRun(result *runResult) {
	if result.RecordDir == "" {
		return
	}
	b, err := json.MarshalIndent(result, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(result.RecordDir, runStatusFile), b, 0600)
	}
}

func setStage(result *runResult, logger *eventLogger, stage string) {
	result.Stage = stage
	saveRun(result)
	if logger != nil {
		logger.event("INFO", "stage_changed", map[string]any{"stage": stage})
	}
}

func writeRecordFile(dir, name string, value any) error {
	if dir == "" {
		return errors.New("运行记录目录为空")
	}
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("生成日志 %s 失败：%w", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
		return fmt.Errorf("写入日志 %s 失败：%w", name, err)
	}
	return nil
}

func loadHistory(current, legacy string) ([]historyEntry, error) {
	entries := make([]historyEntry, 0)
	for _, source := range []struct{ root, status string }{{current, runStatusFile}, {filepath.Join(legacy, recordRootName), runStatusFile}, {filepath.Join(legacy, legacyRecordRoot), legacyStatusFile}} {
		dirs, err := os.ReadDir(source.root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("历史记录读取失败：%w", err)
		}
		for _, dir := range dirs {
			if !dir.IsDir() {
				continue
			}
			file, err := os.Open(filepath.Join(source.root, dir.Name(), source.status))
			if err != nil {
				continue
			}
			var run runResult
			err = json.NewDecoder(io.LimitReader(file, 2<<20)).Decode(&run)
			_ = file.Close()
			if err != nil || len(run.Items) == 0 {
				continue
			}
			when := run.FinishedAt
			if when.IsZero() {
				when = run.StartedAt
			}
			entries = append(entries, historyEntry{
				Status: run.Status, Stage: run.Stage, DisposalNo: run.DisposalNo,
				DisposerID: run.DisposerID, DisposerCode: run.DisposerCode, DisposerName: run.DisposerName,
				Items: append([]runItem(nil), run.Items...), Time: when.Format("2006-01-02 15:04:05"), sortTime: when,
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].sortTime.After(entries[j].sortTime) })
	return entries, nil
}

func openEventLogger(dir string) *eventLogger {
	if dir == "" {
		return nil
	}
	file, err := os.OpenFile(filepath.Join(dir, eventLogFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil
	}
	return &eventLogger{file: file}
}

func (l *eventLogger) event(level, event string, fields map[string]any) {
	if l == nil || l.file == nil {
		return
	}
	row := map[string]any{"time": time.Now().Format(time.RFC3339Nano), "level": level, "event": event}
	for key, value := range fields {
		row[key] = value
	}
	b, err := json.Marshal(row)
	if err != nil {
		return
	}
	l.mu.Lock()
	_, _ = l.file.Write(append(b, '\n'))
	l.mu.Unlock()
}

func (l *eventLogger) close() {
	if l != nil && l.file != nil {
		_ = l.file.Close()
	}
}

func safeError(err error, token string) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	if token != "" {
		message = strings.ReplaceAll(message, token, "[令牌已隐藏]")
	}
	return message
}

func errorHint(result *runResult, err error) string {
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "401") || strings.Contains(message, "令牌"):
		return "登录已失效，请重新登录并重新预检。"
	case strings.Contains(message, "403") || strings.Contains(message, "权限"):
		return "当前账号缺少不良品或返工处置权限。"
	case strings.Contains(message, "禁止自动重试") || strings.Contains(result.Stage, "提交") || strings.Contains(result.Stage, "核实返工处置"):
		return "写接口结果可能不明确，请先到 SMOM 按条码核实，禁止直接重试。"
	case createdNCRIDs(result) != "":
		return fmt.Sprintf("不良品记录 %s 已创建；请到 SMOM 核实并人工完成剩余返工处置，禁止重新创建不良品记录。", createdNCRIDs(result))
	case strings.Contains(result.Stage, "创建"):
		return "创建结果可能不明确，请先到 SMOM 按条码核实，禁止直接重试。"
	default:
		return "查看运行记录中的阶段和错误；修正后重新预检。"
	}
}

func createdNCRIDs(result *runResult) string {
	ids := make([]string, 0, len(result.Items))
	for _, item := range result.Items {
		if item.NCRProductID > 0 {
			ids = append(ids, strconv.FormatInt(item.NCRProductID, 10))
		}
	}
	return strings.Join(ids, ",")
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
