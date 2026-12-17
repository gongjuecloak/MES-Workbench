// glue 是不依赖 GUI 工作台的命令行推进器：
// 把一批条码按 MES 的导航提示一路推到「胶合-接收」，逐条输出结果。
//
// 用法：
//
//	go run ./cmd/glue -file codes.txt -empcode EMP066
//
// 说明：MES 的报工与检验接口要求当前登录用户已有责任记录，
// 程序启动时会先用 -empcode 扫一次工号。
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"smom-helper-workbench/internal/routeflow"
	"smom-helper-workbench/internal/smomauth"
)

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

var httpClient = &http.Client{Timeout: 120 * time.Second}

func main() {
	var (
		file        = flag.String("file", "codes.txt", "条码清单文件，一行一个")
		target      = flag.Int64("target", 269, "目标工序 ID（269 = 胶合-接收 PROC-284）")
		baseURL     = flag.String("base", "http://192.168.30.31:48080/admin-api", "SMOM 网关地址")
		tenant      = flag.String("tenant", "1", "租户 ID")
		user        = flag.String("user", "zengxin", "SMOM 账号")
		pass        = flag.String("pass", "123456", "SMOM 密码")
		empCode     = flag.String("empcode", "EMP066", "责任人工号，用于生成 MES 责任记录")
		empID       = flag.Int64("emp", 111, "责任人员工 ID")
		empName     = flag.String("empname", "曾鑫", "责任人姓名")
		pieceID     = flag.Int64("piece", 9, "工种 ID")
		pieceName   = flag.String("piecename", "品檢員", "工种名称")
		workstation = flag.String("station", "WS003", "注册责任记录时使用的工位编码")
		probeProc   = flag.Int64("probeproc", 251, "注册责任记录时使用的工序 ID")
		concurrency = flag.Int("concurrency", 2, "并发数")
		out         = flag.String("out", "glue_result.json", "结果输出文件")
		only        = flag.String("only", "", "只跑指定条码（逗号分隔，调试用）")
	)
	flag.Parse()

	appLog := log.New(os.Stdout, "", log.LstdFlags)
	ctx := context.Background()

	config, err := login(ctx, *baseURL, *tenant, *user, *pass)
	if err != nil {
		appLog.Fatalf("登录失败：%v", err)
	}
	appLog.Printf("已登录 %s", *baseURL)

	if err := registerResponsibility(ctx, config, *empCode, *probeProc, *workstation); err != nil {
		appLog.Printf("WARN 责任记录注册失败（检验可能被 MES 拒绝）：%v", err)
	} else {
		appLog.Printf("责任记录已就绪：%s", *empCode)
	}

	codes, err := readCodes(*file, *only)
	if err != nil {
		appLog.Fatalf("读取条码失败：%v", err)
	}
	appLog.Printf("待推进 %d 条，目标工序 %d", len(codes), *target)

	runner := routeflow.NewRunner(ctx, httpClient, appLog, config)
	person := routeflow.Person{
		EmpID: *empID, EmpName: *empName,
		PieceID: *pieceID, PieceName: *pieceName,
	}

	results := make([]routeflow.Result, len(codes))
	queue := make(chan int)
	var wg sync.WaitGroup
	var done int
	var mu sync.Mutex
	for i := 0; i < *concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range queue {
				res := runner.RunOne(ctx, codes[idx], *target, person, false)
				results[idx] = res
				mu.Lock()
				done++
				appLog.Printf("[%d/%d] %-24s %-7s %-22s %s", done, len(codes), res.Barcode, res.Bucket, res.EndProcess, trim(res.Message, 70))
				mu.Unlock()
			}
		}()
	}
	for i := range codes {
		queue <- i
	}
	close(queue)
	wg.Wait()

	summary := map[string]int{}
	for _, res := range results {
		summary[res.Bucket]++
	}
	keys := make([]string, 0, len(summary))
	for k := range summary {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, summary[k]))
	}
	appLog.Printf("完成 %d 条：%s", len(results), strings.Join(parts, " "))

	payload, _ := json.MarshalIndent(results, "", " ")
	if err := os.WriteFile(*out, payload, 0o644); err != nil {
		appLog.Fatalf("写结果失败：%v", err)
	}
	appLog.Printf("结果已写入 %s", *out)
}

func login(ctx context.Context, baseURL, tenant, user, pass string) (smomauth.Config, error) {
	body, _ := json.Marshal(map[string]any{"username": user, "password": pass, "rememberMe": true})
	raw, err := request(ctx, http.MethodPost, baseURL+"/system/auth/login", tenant, "", body)
	if err != nil {
		return smomauth.Config{}, err
	}
	var data struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(raw, &data); err != nil || strings.TrimSpace(data.AccessToken) == "" {
		return smomauth.Config{}, errors.New("登录响应里没有令牌")
	}
	return smomauth.Config{BaseURL: baseURL, TenantID: tenant, Token: data.AccessToken}, nil
}

// registerResponsibility 用「报工扫码」通道把工号登记成 MES 责任记录，
// 否则检验与报工都会返回「未找到责任记录」。
func registerResponsibility(ctx context.Context, config smomauth.Config, empCode string, processID int64, station string) error {
	id, err := uuid()
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{
		"requestId": id, "scanCode": empCode,
		"processId": processID, "workstationCode": station,
	})
	raw, err := request(ctx, http.MethodPost, config.BaseURL+"/mes/serial-no/resolve-operation-scan", config.TenantID, config.Token, body)
	if err != nil {
		return err
	}
	var result struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(raw, &result)
	if result.Status != "RESPONSIBILITY_UPDATED" {
		return fmt.Errorf("MES 未把 %s 识别为责任人（status=%s）", empCode, result.Status)
	}
	return nil
}

func request(ctx context.Context, method, url, tenant, token string, body []byte) (json.RawMessage, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("tenant-id", tenant)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var result envelope
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("SMOM 返回无法解析（HTTP %d）", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || result.Code != 0 {
		msg := strings.TrimSpace(result.Msg)
		if msg == "" {
			msg = resp.Status
		}
		return nil, errors.New(msg)
	}
	return result.Data, nil
}

func readCodes(path, only string) ([]string, error) {
	if only != "" {
		parts := strings.Split(only, ",")
		out := make([]string, 0, len(parts))
		for _, item := range parts {
			if code := strings.TrimSpace(item); code != "" {
				out = append(out, code)
			}
		}
		return out, nil
	}
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	seen := make(map[string]bool)
	out := make([]string, 0, 512)
	scanner := bufio.NewScanner(fh)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		code := strings.TrimSpace(scanner.Text())
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	return out, scanner.Err()
}

func uuid() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	s := hex.EncodeToString(b)
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], nil
}

func trim(value string, limit int) string {
	value = strings.ReplaceAll(strings.TrimSpace(value), "\n", " ")
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}
