package momfaq

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// handleAI 是可插拔的 AI 助手：只有显式配置 MOMFAQ_AI_URL / MOMFAQ_AI_KEY 才启用。
// 兼容 OpenAI /v1/chat/completions 协议；不配置时不联网、不暴露任何 key。
func handleAI(w http.ResponseWriter, r *http.Request) {
	base := strings.TrimSpace(os.Getenv("MOMFAQ_AI_URL"))
	key := strings.TrimSpace(os.Getenv("MOMFAQ_AI_KEY"))
	if base == "" || key == "" {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "AI 未配置：设置环境变量 MOMFAQ_AI_URL 与 MOMFAQ_AI_KEY 后启用",
		})
		return
	}
	model := strings.TrimSpace(os.Getenv("MOMFAQ_AI_MODEL"))
	if model == "" {
		model = "gpt-4o-mini"
	}
	var body struct {
		Text string `json:"text"`
		Q    string `json:"q"`
		A    string `json:"a"`
		Mode string `json:"mode"`
		Lang string `json:"lang"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// 兼容两种调用：整段 text，或前端拆开的 q/a（编辑器就是后者）
	body.Text = strings.TrimSpace(body.Text)
	if body.Text == "" {
		body.Text = strings.TrimSpace(strings.Join([]string{strings.TrimSpace(body.Q), strings.TrimSpace(body.A)}, "\n\n"))
	}
	if body.Text == "" {
		writeErr(w, http.StatusBadRequest, "没有待处理的文本")
		return
	}

	var prompt string
	switch body.Mode {
	case "translate":
		prompt = "把下面的制造现场 FAQ 回答翻译成 " + body.Lang + "。只输出译文，不要解释，保留 Markdown 列表与图片引用。\n\n" + body.Text
	case "tags":
		prompt = "为下面的制造现场 FAQ 回答生成 3 到 5 个简短中文标签，用逗号分隔。只输出标签。\n\n" + body.Text
	case "title":
		prompt = "为下面的制造现场 FAQ 写一个更清晰的问题标题：一句话，不超过 40 字，直接描述现象或诉求，不要编号，不要解释。只输出标题。\n\n" + body.Text
	case "summary":
		prompt = "用 2 到 3 句话概括下面的制造现场 FAQ 要点，保留关键术语，只输出摘要。\n\n" + body.Text
	default:
		prompt = "把下面的制造现场 FAQ 回答整理成清晰的排查步骤：先写原因，再写 1-2-3 处理步骤。保留原有技术术语与图片引用，只输出 Markdown，不要解释。\n\n" + body.Text
	}

	payload, _ := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": "你是制造业 MES/MOM 现场支持文档助手，输出简洁准确。"},
			{"role": "user", "content": prompt},
		},
		"temperature": 0.2,
	})
	req, err := http.NewRequest(http.MethodPost, base, bytes.NewReader(payload))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "AI 服务不可用: "+err.Error())
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeErr(w, http.StatusBadGateway, "AI 服务返回 "+resp.Status+": "+string(raw[:min(len(raw), 300)]))
		return
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		writeErr(w, http.StatusBadGateway, "AI 返回格式无法解析")
		return
	}
	log.Printf("[ai] mode=%s model=%s chars=%d", body.Mode, model, len(body.Text))
	out := strings.TrimSpace(parsed.Choices[0].Message.Content)
	writeJSON(w, http.StatusOK, map[string]string{"suggestion": out, "text": out})
}
