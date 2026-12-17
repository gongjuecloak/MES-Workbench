package routeflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"

	"smom-helper-workbench/internal/smomauth"
)

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

type api struct {
	http *http.Client
	log  *log.Logger
}

func (a *api) do(ctx context.Context, config smomauth.Config, method, path string, body any) (json.RawMessage, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, config.BaseURL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+config.Token)
	req.Header.Set("tenant-id", config.TenantID)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var result envelope
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("SMOM 返回无法解析（HTTP %d）", response.StatusCode)
	}
	if response.StatusCode != http.StatusOK || result.Code != 0 {
		msg := strings.TrimSpace(result.Msg)
		if msg == "" {
			msg = response.Status
		}
		return nil, errors.New(msg)
	}
	return result.Data, nil
}

// node 是工艺路线上的一个工序节点。
type node struct {
	ID            int64  `json:"id"`
	RouteID       int64  `json:"routeId"`
	ProcessID     int64  `json:"processId"`
	ProcessSeq    int    `json:"processSeq"`
	ProcessCode   string `json:"processCode"`
	ProcessName   string `json:"processName"`
	PrevIDs       string `json:"prevProcessIds"`
	NextIDs       string `json:"nextProcessIds"`
	WorkstationID int64  `json:"workstationId"`
	ExecutionMode string `json:"executionMode"`
	TransferMode  string `json:"transferMode"`
	ReceiveMode   string `json:"receiveMode"`
	EnableReport  int    `json:"enableReport"`
	IsInspection  int    `json:"isInspection"`
}

type route struct {
	RouteID int64
	Nodes   []node
}

func loadRoute(ctx context.Context, a *api, config smomauth.Config, routeID int64) (route, error) {
	raw, err := a.do(ctx, config, http.MethodGet, fmt.Sprintf("/edm/route-process/list?routeId=%d", routeID), nil)
	if err != nil {
		return route{}, err
	}
	var nodes []node
	if err := json.Unmarshal(raw, &nodes); err != nil {
		return route{}, errors.New("SMOM 工艺路线响应无法解析")
	}
	// 接口返回的是无序数组，必须按 processSeq 排好再当链路用，
	// 否则推演和「是否越过目标工序」的判断都会错位。
	usable := make([]node, 0, len(nodes))
	for _, item := range nodes {
		if item.ProcessID > 0 {
			usable = append(usable, item)
		}
	}
	sort.SliceStable(usable, func(i, j int) bool {
		if usable[i].ProcessSeq != usable[j].ProcessSeq {
			return usable[i].ProcessSeq < usable[j].ProcessSeq
		}
		return usable[i].ID < usable[j].ID
	})
	return route{RouteID: routeID, Nodes: usable}, nil
}

// loadSerialState 只用扫码接口取条码实时状态与当前工序，不涉及具体工序校验，
// 用于 probe 无法给出导航、以及动作完成后重新定位时兜底。
func loadSerialState(ctx context.Context, a *api, config smomauth.Config, barcode string) (string, int64, bool) {
	raw, err := a.do(ctx, config, http.MethodGet, "/mes/serial-no/getDataByScanCode?scanCode="+urlEncode(barcode), nil)
	if err != nil {
		return "", 0, false
	}
	var wrapper struct {
		Serial struct {
			CurrentStatus    string `json:"currentStatus"`
			CurrentProcessID int64  `json:"currentProcessId"`
		} `json:"mesSerialNoRespVO"`
	}
	if json.Unmarshal(raw, &wrapper) != nil {
		return "", 0, false
	}
	status := strings.ToUpper(strings.TrimSpace(wrapper.Serial.CurrentStatus))
	if status == "" && wrapper.Serial.CurrentProcessID <= 0 {
		return "", 0, false
	}
	return status, wrapper.Serial.CurrentProcessID, true
}

// loadRouteIDs 拉取租户下全部路线编号，供全局工序索引兜底使用。
func loadRouteIDs(ctx context.Context, a *api, config smomauth.Config) ([]int64, error) {
	ids := make([]int64, 0, 64)
	for page := 1; page <= 20; page++ {
		raw, err := a.do(ctx, config, http.MethodGet,
			fmt.Sprintf("/edm/route/page?pageNo=%d&pageSize=100", page), nil)
		if err != nil {
			return nil, err
		}
		var result struct {
			List []struct {
				ID int64 `json:"id"`
			} `json:"list"`
			Total int `json:"total"`
		}
		if json.Unmarshal(raw, &result) != nil {
			return nil, errors.New("SMOM 路线分页响应无法解析")
		}
		for _, item := range result.List {
			if item.ID > 0 {
				ids = append(ids, item.ID)
			}
		}
		if len(result.List) == 0 || len(ids) >= result.Total {
			break
		}
	}
	return ids, nil
}

func (r route) byProcess(processID int64) *node {
	for i := range r.Nodes {
		if r.Nodes[i].ProcessID == processID {
			return &r.Nodes[i]
		}
	}
	return nil
}

func (r route) byCode(code string) *node {
	code = strings.TrimSpace(code)
	for i := range r.Nodes {
		if strings.EqualFold(strings.TrimSpace(r.Nodes[i].ProcessCode), code) {
			return &r.Nodes[i]
		}
	}
	return nil
}

// byName 按工序显示名精确匹配节点。
func (r route) byName(name string) *node {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	for i := range r.Nodes {
		if strings.TrimSpace(r.Nodes[i].ProcessName) == name {
			return &r.Nodes[i]
		}
	}
	return nil
}

// next 返回链路里的下一个节点。路线里有并行分支时按 nextProcessIds 逐个尝试，
// 优先取与当前工序不同的那个。
func (r route) next(current node) *node {
	ids := strings.Split(current.NextIDs, ",")
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		for i := range r.Nodes {
			if fmt.Sprint(r.Nodes[i].ID) == id && r.Nodes[i].ProcessID != current.ProcessID {
				return &r.Nodes[i]
			}
		}
	}
	return nil
}

func (r route) indexOf(n *node) int {
	if n == nil {
		return -1
	}
	for i := range r.Nodes {
		if r.Nodes[i].ID == n.ID {
			return i
		}
	}
	return -1
}

// serialInfo 只取导航需要的字段。
type serialInfo struct {
	SerialNo         string `json:"serialNo"`
	RouteID          int64  `json:"routeId"`
	RouteProcessID   int64  `json:"routeProcessId"`
	CurrentProcessID int64  `json:"currentProcessId"`
	CurrentStatus    string `json:"currentStatus"`
	WoNo             string `json:"woNo"`
}

func loadSerial(ctx context.Context, a *api, config smomauth.Config, barcode string) (serialInfo, error) {
	raw, err := a.do(ctx, config, http.MethodGet, "/mes/serial-no/getDataByScanCode?scanCode="+urlEncode(barcode), nil)
	if err != nil {
		return serialInfo{}, err
	}
	var wrapper struct {
		Serial serialInfo `json:"mesSerialNoRespVO"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return serialInfo{}, errors.New("SMOM 条码数据无法解析")
	}
	if strings.TrimSpace(wrapper.Serial.SerialNo) == "" {
		return serialInfo{}, errors.New("SMOM 未返回该条码")
	}
	return wrapper.Serial, nil
}

// stations 返回 工位ID → 工位编码，报工接口用的是编码而不是 ID。
func loadStations(ctx context.Context, a *api, config smomauth.Config) (map[int64]string, string, error) {
	raw, err := a.do(ctx, config, http.MethodGet, "/system/auth/get-permission-info", nil)
	if err != nil {
		return nil, "", err
	}
	var info struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	if json.Unmarshal(raw, &info) != nil || info.User.ID <= 0 {
		return nil, "", errors.New("无法读取当前 SMOM 用户信息")
	}
	raw, err = a.do(ctx, config, http.MethodGet, fmt.Sprintf("/system/user-workstation/list?userId=%d", info.User.ID), nil)
	if err != nil {
		return nil, "", err
	}
	var items []struct {
		WorkstationID int64  `json:"workstationId"`
		StationCode   string `json:"stationCode"`
		IsDefault     int    `json:"isDefault"`
		Status        int    `json:"status"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil, "", errors.New("SMOM 工位响应无法解析")
	}
	byID := make(map[int64]string, len(items))
	fallback := ""
	for _, item := range items {
		if item.Status == 0 || strings.TrimSpace(item.StationCode) == "" {
			continue
		}
		byID[item.WorkstationID] = item.StationCode
		if fallback == "" || item.IsDefault == 1 {
			fallback = item.StationCode
		}
	}
	return byID, fallback, nil
}

type processOption struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// loadProcesses 汇总当前账号可作业的工序，供页面选择「最终工序」。
func loadProcesses(ctx context.Context, a *api, config smomauth.Config) ([]processOption, error) {
	queries := []string{
		"/mes/process-task/getReportableProcessList?processType=DISPATCH",
		"/mes/process-task/getReportableProcessList?processType=INSPECTION",
		"/mes/process-task/getReportableProcessList?transferType=TRANSFER_OUT",
		"/mes/process-task/getReportableProcessList?transferType=TRANSFER_IN",
	}
	seen := make(map[int64]bool)
	out := make([]processOption, 0, 64)
	for _, path := range queries {
		raw, err := a.do(ctx, config, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		var items []struct {
			ID          int64  `json:"id"`
			ProcessCode string `json:"processCode"`
			ProcessName string `json:"processName"`
		}
		if json.Unmarshal(raw, &items) != nil {
			return nil, errors.New("SMOM 工序响应无法解析")
		}
		for _, item := range items {
			if item.ID <= 0 || seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			out = append(out, processOption{ID: item.ID, Code: item.ProcessCode, Name: item.ProcessName})
		}
	}
	return out, nil
}

func urlEncode(value string) string {
	replacer := strings.NewReplacer("%", "%25", "&", "%26", "+", "%2B", "#", "%23", " ", "%20", "?", "%3F", "=", "%3D")
	return replacer.Replace(value)
}
