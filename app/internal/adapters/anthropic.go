package adapters

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ---------- Anthropic Messages → OpenAI Chat ----------

type anthRequest struct {
	Model         string          `json:"model"`
	MaxTokens     int             `json:"max_tokens"`
	System        json.RawMessage `json:"system"`
	Messages      []anthMessage   `json:"messages"`
	Tools         []anthTool      `json:"tools"`
	ToolChoice    json.RawMessage `json:"tool_choice"`
	Stream        bool            `json:"stream"`
	Temperature   *float64        `json:"temperature"`
	TopP          *float64        `json:"top_p"`
	StopSequences []string        `json:"stop_sequences"`
}

type anthMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Source    *anthImageSrc   `json:"source,omitempty"`
}

type anthImageSrc struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
	URL       string `json:"url"`
}

// AnthropicToOpenAI 把 Anthropic Messages 请求体转成 OpenAI Chat 请求体。
func AnthropicToOpenAI(body []byte, upstreamModel string) ([]byte, error) {
	var req anthRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("解析 messages 请求失败: %w", err)
	}
	out := map[string]any{"model": upstreamModel}
	if req.MaxTokens > 0 {
		out["max_tokens"] = req.MaxTokens
	}
	if req.Stream {
		out["stream"] = true
		out["stream_options"] = map[string]any{"include_usage": true}
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if len(req.StopSequences) > 0 {
		out["stop"] = req.StopSequences
	}

	var msgs []map[string]any

	if sys := systemText(req.System); sys != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": sys})
	}

	for _, m := range req.Messages {
		blocks, isString, plain := decodeContent(m.Content)
		if isString {
			msgs = append(msgs, map[string]any{"role": m.Role, "content": plain})
			continue
		}
		switch m.Role {
		case "assistant":
			var textParts []string
			var toolCalls []map[string]any
			for _, b := range blocks {
				switch b.Type {
				case "text":
					textParts = append(textParts, b.Text)
				case "thinking":
					// 思考块不回传，避免上游拒绝
				case "tool_use":
					args := "{}"
					if len(b.Input) > 0 {
						args = string(b.Input)
					}
					toolCalls = append(toolCalls, map[string]any{
						"id": b.ID, "type": "function",
						"function": map[string]any{"name": b.Name, "arguments": args},
					})
				}
			}
			msg := map[string]any{"role": "assistant"}
			text := strings.Join(textParts, "")
			if text != "" {
				msg["content"] = text
			} else {
				msg["content"] = nil
			}
			if len(toolCalls) > 0 {
				msg["tool_calls"] = toolCalls
			}
			msgs = append(msgs, msg)
		default: // user
			var textParts []string
			var images []map[string]any
			var toolResults []map[string]any
			for _, b := range blocks {
				switch b.Type {
				case "text":
					textParts = append(textParts, b.Text)
				case "image":
					if b.Source != nil {
						url := b.Source.URL
						if url == "" && b.Source.Data != "" {
							url = "data:" + b.Source.MediaType + ";base64," + b.Source.Data
						}
						if url != "" {
							images = append(images, map[string]any{
								"type":      "image_url",
								"image_url": map[string]any{"url": url},
							})
						}
					}
				case "tool_result":
					content := toolResultText(b.Content)
					if b.IsError {
						content = "[error] " + content
					}
					toolResults = append(toolResults, map[string]any{
						"role": "tool", "tool_call_id": b.ToolUseID, "content": content,
					})
				}
			}
			msgs = append(msgs, toolResults...)
			text := strings.Join(textParts, "")
			if len(images) > 0 {
				parts := []map[string]any{}
				if text != "" {
					parts = append(parts, map[string]any{"type": "text", "text": text})
				}
				parts = append(parts, images...)
				msgs = append(msgs, map[string]any{"role": "user", "content": parts})
			} else if text != "" {
				msgs = append(msgs, map[string]any{"role": "user", "content": text})
			}
		}
	}
	out["messages"] = msgs

	if len(req.Tools) > 0 {
		var tools []map[string]any
		for _, t := range req.Tools {
			params := t.InputSchema
			if len(params) == 0 {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name": t.Name, "description": t.Description, "parameters": params,
				},
			})
		}
		out["tools"] = tools
		if tc := toolChoice(req.ToolChoice); tc != nil {
			out["tool_choice"] = tc
		}
	}

	return json.Marshal(out)
}

func systemText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []anthBlock
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func decodeContent(raw json.RawMessage) (blocks []anthBlock, isString bool, plain string) {
	if len(raw) == 0 {
		return nil, true, ""
	}
	if err := json.Unmarshal(raw, &plain); err == nil {
		return nil, true, plain
	}
	_ = json.Unmarshal(raw, &blocks)
	return blocks, false, ""
}

func toolResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []anthBlock
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(raw)
}

func toolChoice(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	switch m["type"] {
	case "auto":
		return "auto"
	case "any":
		return "required"
	case "none":
		return "none"
	case "tool":
		if name, ok := m["name"].(string); ok {
			return map[string]any{"type": "function", "function": map[string]any{"name": name}}
		}
	}
	return nil
}

// ---------- OpenAI → Anthropic ----------

type oaChoiceMessage struct {
	Role             string `json:"role"`
	Content          any    `json:"content"`
	ReasoningContent string `json:"reasoning_content"`
	ToolCalls        []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

type oaResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Message      oaChoiceMessage `json:"message"`
		FinishReason string          `json:"finish_reason"`
	} `json:"choices"`
	Usage *oaUsage `json:"usage"`
}

type oaUsage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	// 上游账号池的缓存命中/写入量，Anthropic 客户端看不到这两个数就会以为「全是新输入」。
	PromptTokensDetails *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	// DeepSeek 原生缓存字段：只有它，没有 prompt_tokens_details。
	PromptCacheHitTokens     int64 `json:"prompt_cache_hit_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
}

// cached 返回缓存命中的输入 token 数。
func (u *oaUsage) cached() int64 {
	if u == nil {
		return 0
	}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		return u.PromptTokensDetails.CachedTokens
	}
	if u.CacheReadInputTokens > 0 {
		return u.CacheReadInputTokens
	}
	return u.PromptCacheHitTokens
}

// anthUsageMap 生成 Anthropic 形状的 usage：input_tokens 只含「未命中缓存」的部分，
// 命中与写入单独列出（与 Anthropic 官方语义一致）。
func anthUsageMap(u *oaUsage) map[string]any {
	var in, out int64
	var cr, cw int64
	if u != nil {
		in, out = u.PromptTokens, u.CompletionTokens
		cr = u.cached()
		cw = u.CacheCreationInputTokens
	}
	uncached := in - cr
	if uncached < 0 {
		uncached = 0
	}
	m := map[string]any{"input_tokens": uncached, "output_tokens": out}
	if cr > 0 {
		m["cache_read_input_tokens"] = cr
	}
	if cw > 0 {
		m["cache_creation_input_tokens"] = cw
	}
	return m
}

// AnthropicNonStream 把 OpenAI 非流式响应转成 Anthropic Messages 响应。
func AnthropicNonStream(openaiBody []byte, fallbackModel string) ([]byte, error) {
	var oa oaResponse
	if err := json.Unmarshal(openaiBody, &oa); err != nil {
		return nil, err
	}
	if len(oa.Choices) == 0 {
		return nil, fmt.Errorf("上游未返回任何 choice")
	}
	msg := oa.Choices[0].Message
	var content []map[string]any
	if msg.ReasoningContent != "" {
		content = append(content, map[string]any{"type": "thinking", "thinking": msg.ReasoningContent, "signature": ""})
	}
	if s, ok := msg.Content.(string); ok && s != "" {
		content = append(content, map[string]any{"type": "text", "text": s})
	}
	for _, tc := range msg.ToolCalls {
		var input any = map[string]any{}
		if tc.Function.Arguments != "" {
			var v any
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &v); err == nil {
				input = v
			}
		}
		content = append(content, map[string]any{
			"type": "tool_use", "id": tc.ID, "name": tc.Function.Name, "input": input,
		})
	}
	if len(content) == 0 {
		content = append(content, map[string]any{"type": "text", "text": ""})
	}

	model := oa.Model
	if model == "" {
		model = fallbackModel
	}
	resp := map[string]any{
		"id":            "msg_" + oa.ID,
		"type":          "message",
		"role":          "assistant",
		"model":         model,
		"content":       content,
		"stop_reason":   anthStopReason(oa.Choices[0].FinishReason),
		"stop_sequence": nil,
		"usage":         anthUsageMap(oa.Usage),
	}
	return json.Marshal(resp)
}

func anthStopReason(fr string) string {
	switch fr {
	case "length":
		return "max_tokens"
	case "tool_calls", "function_call":
		return "tool_use"
	case "stop":
		return "end_turn"
	case "content_filter":
		return "end_turn"
	case "":
		return "end_turn"
	}
	return "end_turn"
}
