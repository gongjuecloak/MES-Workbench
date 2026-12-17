package customerlabel

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/smomauth"
	"smom-helper-workbench/internal/smomclient"
)

//go:embed web/index.html
var pages embed.FS

const api = "/mes/customer-label-link/"

type pair struct {
	Serial   string `json:"serialNo"`
	Customer string `json:"customerLabelNo"`
}

type result struct {
	pair
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type preview struct {
	config smomauth.Config
	rows   []result
	until  time.Time
}

type server struct {
	auth    *smomauth.Store
	client  *http.Client
	log     *log.Logger
	mu      sync.Mutex
	applyMu sync.Mutex
	pending map[string]preview
}

func Handler(auth *smomauth.Store, appLog *log.Logger, client *http.Client) http.Handler {
	s := &server{auth: auth, log: appLog, client: client, pending: make(map[string]preview)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, pages, "web/index.html")
	})
	mux.HandleFunc("POST /api/preview", s.preview)
	mux.HandleFunc("POST /api/apply", s.apply)
	return auth.Require(mux)
}

func (s *server) preview(w http.ResponseWriter, r *http.Request) {
	config, _ := s.auth.Config(r)
	var input struct {
		Pairs []pair `json:"pairs"`
	}
	if err := smomclient.DecodeJSON(r.Body, &input, 160<<10); err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	if len(input.Pairs) == 0 || len(input.Pairs) > 200 {
		smomclient.WriteError(w, http.StatusBadRequest, errors.New("每批请输入 1 至 200 对条码"))
		return
	}
	rows := make([]result, len(input.Pairs))
	for i, item := range input.Pairs {
		if r.Context().Err() != nil {
			return
		}
		item.Serial = strings.TrimSpace(item.Serial)
		item.Customer = strings.TrimSpace(item.Customer)
		if item.Serial == "" || item.Customer == "" || len(item.Serial) > 240 || len(item.Customer) > 240 {
			rows[i] = result{pair: item, Status: "invalid", Message: "厂内码或客户码为空或过长"}
			continue
		}
		rows[i] = s.check(r.Context(), config, item)
	}
	markDuplicates(rows)
	id, err := smomclient.RandomIDErr(18)
	if err != nil {
		smomclient.WriteError(w, http.StatusInternalServerError, errors.New("无法生成预检编号"))
		return
	}
	s.mu.Lock()
	for key, saved := range s.pending {
		if time.Now().After(saved.until) || saved.config == config {
			delete(s.pending, key)
		}
	}
	s.pending[id] = preview{config: config, rows: rows, until: time.Now().Add(10 * time.Minute)}
	s.mu.Unlock()
	smomclient.WriteJSON(w, http.StatusOK, map[string]any{"previewId": id, "rows": rows})
}

func markDuplicates(rows []result) {
	factory := make(map[string]int)
	customer := make(map[string]int)
	for _, row := range rows {
		if row.Status == "ready" {
			factory[row.Serial]++
			customer[row.Customer]++
		}
	}
	for i, row := range rows {
		if row.Status == "ready" && (factory[row.Serial] > 1 || customer[row.Customer] > 1) {
			rows[i].Status, rows[i].Message = "invalid", "本批厂内码或客户码重复"
		}
	}
}

func (s *server) check(ctx context.Context, config smomauth.Config, input pair) result {
	row := result{pair: input, Status: "invalid"}
	var factory struct {
		Serial   string `json:"serialNo"`
		Code     string `json:"code"`
		Customer string `json:"customerLabelNo"`
	}
	if err := s.lookup(ctx, config, http.MethodGet, "factory-label/"+url.PathEscape(input.Serial), nil, &factory); err != nil {
		row.Message = "厂内码查询失败：" + err.Error()
		return row
	}
	var customer struct {
		Customer    string `json:"customerLabelNo"`
		Code        string `json:"code"`
		Serial      string `json:"serialNo"`
		SerialID    int64  `json:"serialNoId"`
		Linked      bool   `json:"linked"`
		LinkStatus  string `json:"linkStatus"`
		LabelStatus string `json:"labelStatus"`
		Status      string `json:"status"`
	}
	if err := s.lookup(ctx, config, http.MethodPost, "customer-label", map[string]string{"customer": input.Customer}, &customer); err != nil {
		row.Message = "客户码查询失败：" + err.Error()
		return row
	}
	row.Serial = value(factory.Serial, factory.Code)
	row.Customer = value(customer.Customer, customer.Code)
	switch {
	case row.Serial == "" || row.Customer == "":
		row.pair = input
		row.Message = "MES 未返回有效条码"
	case factory.Customer == row.Customer && (customer.Serial == "" || customer.Serial == row.Serial):
		row.Status, row.Message = "linked", "这对条码已关联"
	case factory.Customer != "":
		row.Message = "厂内码已关联其他客户码"
	case customer.Linked || customer.SerialID != 0 || customer.Serial != "" || customer.LinkStatus == "LINKED" || customer.LinkStatus == "ACTIVE":
		row.Message = "客户码已关联厂内码"
	case value(customer.LabelStatus, customer.Status) != "" && value(customer.LabelStatus, customer.Status) != "PRINTED":
		row.Message = "客户码状态不可关联：" + value(customer.LabelStatus, customer.Status)
	default:
		row.Status = "ready"
	}
	return row
}

func value(first, second string) string {
	if first != "" {
		return first
	}
	return second
}

func (s *server) lookup(ctx context.Context, config smomauth.Config, method, path string, body, target any) error {
	raw, _, err := smomclient.Request(ctx, s.client, config, method, api+path, body)
	if err != nil {
		return errors.New(smomclient.SafeError(err, config.Token))
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return errors.New("MES 响应格式异常")
	}
	return nil
}

func (s *server) apply(w http.ResponseWriter, r *http.Request) {
	config, _ := s.auth.Config(r)
	var input struct {
		ID string `json:"previewId"`
	}
	if err := smomclient.DecodeJSON(r.Body, &input, 2048); err != nil {
		smomclient.WriteError(w, http.StatusBadRequest, err)
		return
	}
	if !s.applyMu.TryLock() {
		smomclient.WriteError(w, http.StatusConflict, errors.New("已有批次正在提交"))
		return
	}
	defer s.applyMu.Unlock()
	s.mu.Lock()
	saved, ok := s.pending[input.ID]
	if ok && saved.config == config {
		delete(s.pending, input.ID)
	} else {
		ok = false
	}
	s.mu.Unlock()
	if !ok || time.Now().After(saved.until) {
		smomclient.WriteError(w, http.StatusConflict, errors.New("预检已失效，请重新预检"))
		return
	}
	for i, row := range saved.rows {
		if r.Context().Err() != nil {
			return
		}
		if row.Status != "ready" {
			continue
		}
		current := s.check(r.Context(), config, row.pair)
		if current.Status != "ready" {
			saved.rows[i] = current
			continue
		}
		if current.pair != row.pair {
			saved.rows[i].Status, saved.rows[i].Message = "invalid", "条码解析结果已变化，请重新预检"
			continue
		}
		eventID, err := smomclient.RandomIDErr(16)
		if err != nil {
			saved.rows[i].Status, saved.rows[i].Message = "invalid", "无法生成扫码事件编号"
			continue
		}
		_, _, err = smomclient.Request(r.Context(), s.client, config, http.MethodPost, api+"link", map[string]string{
			"serialNo": row.Serial, "customerLabelNo": row.Customer, "scanEventId": eventID,
		})
		switch {
		case err == nil:
			row.Status, row.Message = "success", "关联成功"
		case smomclient.AsBusinessError(err) != nil:
			row.Status, row.Message = "invalid", smomclient.SafeError(err, config.Token)
		default:
			row.Status, row.Message = "unknown", fmt.Sprintf("提交结果待核对：%s。重新预检可查询现有绑定。", smomclient.SafeError(err, config.Token))
		}
		saved.rows[i] = row
		s.log.Printf("INFO customer_label_link scanEventId=%s serial=%q customer=%q status=%s", eventID, row.Serial, row.Customer, row.Status)
	}
	smomclient.WriteJSON(w, http.StatusOK, saved.rows)
}
