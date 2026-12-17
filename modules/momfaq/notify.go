package momfaq

// 变更通知：保存成功后把摘要 POST 到配置的 webhook（企业微信群机器人格式）。
// 配置文件 data/notify.json：
//   {"webhook": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxx", "enabled": true}
// 也可以是任意接收 {"msgtype":"text","text":{"content":...}} 的地址。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type NotifyConfig struct {
	Webhook string `json:"webhook"`
	Enabled bool   `json:"enabled"`
}

func loadNotify(dataDir string) *NotifyConfig {
	cfg := &NotifyConfig{}
	raw, err := os.ReadFile(filepath.Join(dataDir, "notify.json"))
	if err == nil {
		_ = json.Unmarshal(raw, cfg)
	}
	return cfg
}

// notifyWebhook 保存成功后异步推送，失败只写日志，绝不影响保存。
// events.go 里的 notifyChange 负责 SSE；本函数负责外部 webhook。
func (a *App) notifyWebhook(actor string) {
	cfg := a.notifyCfg
	if cfg == nil || !cfg.Enabled || strings.TrimSpace(cfg.Webhook) == "" {
		return
	}
	items, langs, _, _ := a.st.Stats()
	summary, err := a.st.Meta("savedAt")
	if err != nil {
		summary = ""
	}
	text := "MOM FAQ 已更新\n"
	if actor != "" {
		text += "操作人：" + actor + "\n"
	}
	text += "条目数：" + strconv.Itoa(items) + " · 语种数：" + strconv.Itoa(langs) + "\n"
	if summary != "" {
		text += "落盘时间：" + summary
	}
	go func() {
		payload, _ := json.Marshal(map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		})
		req, err := http.NewRequest(http.MethodPost, cfg.Webhook, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: 8 * time.Second}
		if resp, err := client.Do(req); err != nil {
			log.Printf("[notify] webhook 失败: %v", err)
		} else {
			resp.Body.Close()
			log.Printf("[notify] webhook 已推送 (%d)", resp.StatusCode)
		}
	}()
}
