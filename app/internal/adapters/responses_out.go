package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// 这一组做的是「Chat Completions 客户端 → Responses 上游」的转换。
// 背景：某些账号池（如 bingshan 的 ChatGPT-Pro）原生协议是 /v1/responses，
// 走 /v1/chat/completions 时上游要先转协议，转换过程会把 prompt_cache_key
// 丢掉，缓存直接用不上（实测 75.8% vs 92.3%）。所以聊天请求直接按
// Responses 协议发出去，原样带上 prompt_cache_key。

type chatReq struct {
	Model               string          `json:"model"`
	Messages            []chatMsg       `json:"messages"`
	MaxTokens           *int            `json:"max_tokens"`
	MaxCompletionTokens *int            `json:"max_completion_tokens"`
	Temperature         *float64        `json:"temperature"`
	TopP                *float64        `json:"top_p"`
	Stream              bool            `json:"stream"`
	Tools               []chatTool      `json:"tools"`
	ToolChoice          json.RawMessage `json:"tool_choice"`
	ParallelToolCalls   *bool           `json:"parallel_tool_calls"`
	PromptCacheKey      string          `json:"prompt_cache_key"`
	User                string          `json:"user"`
	ResponseFormat      json.RawMessage `json:"response_format"`
	ReasoningEffort     string          `json:"reasoning_effort"`
	Seed                *int            `json:"seed"`
}

type chatMsg struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []chatToolCall  `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
	Name       string          `json:"name"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

// OpenAIToResponses 把 Chat Completions 请求体转成 Responses API 请求体。
func OpenAIToResponses(raw []byte, upstreamModel string) ([]byte, error) {
	var req chatReq
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("解析 chat 请求失败: %w", err)
	}
	if upstreamModel == "" {
		upstreamModel = req.Model
	}
	out := map[string]any{"model": upstreamModel}

	var instructions []string
	input := []map[string]any{}
	for _, m := range req.Messages {
		switch m.Role {
		case "system", "developer":
			if t := msgText(m.Content); t != "" {
				instructions = append(instructions, t)
			}
		case "assistant":
			if t := msgText(m.Content); t != "" {
				input = append(input, map[string]any{
					"type": "message", "role": "assistant",
					"content": []map[string]any{{"type": "output_text", "text": t}},
				})
			}
			for _, c := range m.ToolCalls {
				args := c.Function.Arguments
				if args == "" {
					args = "{}"
				}
				input = append(input, map[string]any{
					"type": "function_call", "call_id": c.ID,
					"name": c.Function.Name, "arguments": args,
				})
			}
		case "tool":
			input = append(input, map[string]any{
				"type": "function_call_output", "call_id": m.ToolCallID,
				"output": msgText(m.Content),
			})
		default: // user
			input = append(input, map[string]any{
				"type": "message", "role": "user",
				"content": msgContentParts(m.Content),
			})
		}
	}
	if len(instructions) > 0 {
		out["instructions"] = strings.Join(instructions, "\n\n")
	}
	if len(input) > 0 {
		out["input"] = input
	}
	if req.MaxCompletionTokens != nil && *req.MaxCompletionTokens > 0 {
		out["max_output_tokens"] = *req.MaxCompletionTokens
	} else if req.MaxTokens != nil && *req.MaxTokens > 0 {
		out["max_output_tokens"] = *req.MaxTokens
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if req.Stream {
		out["stream"] = true
	}
	if req.PromptCacheKey != "" {
		out["prompt_cache_key"] = req.PromptCacheKey
	}
	if req.ParallelToolCalls != nil {
		out["parallel_tool_calls"] = *req.ParallelToolCalls
	}
	if req.User != "" {
		out["user"] = req.User
	}
	if len(req.ResponseFormat) > 0 {
		var rf struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(req.ResponseFormat, &rf) == nil && rf.Type != "" && rf.Type != "text" {
			out["text"] = map[string]any{"format": req.ResponseFormat}
		}
	}
	if req.ReasoningEffort != "" {
		out["reasoning"] = map[string]any{"effort": req.ReasoningEffort}
	}
	if req.Seed != nil {
		out["seed"] = *req.Seed
	}
	if len(req.Tools) > 0 {
		tools := []map[string]any{}
		for _, t := range req.Tools {
			if t.Type != "" && t.Type != "function" {
				continue
			}
			params := t.Function.Parameters
			if len(params) == 0 {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			tools = append(tools, map[string]any{
				"type": "function", "name": t.Function.Name,
				"description": t.Function.Description, "parameters": params,
			})
		}
		if len(tools) > 0 {
			out["tools"] = tools
			if c := chatToolChoice(req.ToolChoice); c != nil {
				out["tool_choice"] = c
			}
		}
	}
	return json.Marshal(out)
}

// chatToolChoice 把 Chat 的 tool_choice 转成 Responses 形状。
func chatToolChoice(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		switch s {
		case "auto", "required", "none":
			return s
		}
		return nil
	}
	var v struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	switch v.Type {
	case "auto", "required", "none":
		return v.Type
	case "function":
		if v.Function.Name != "" {
			return map[string]any{"type": "function", "name": v.Function.Name}
		}
	}
	return nil
}

// msgText 取消息里的纯文本（字符串或 [{type:text}] 数组）。
func msgText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Type == "text" || p.Type == "input_text" || p.Type == "output_text" {
				b.WriteString(p.Text)
			}
		}
		return b.String()
	}
	return ""
}

// msgContentParts 把用户消息内容转成 Responses 的内容块数组。
func msgContentParts(raw json.RawMessage) []map[string]any {
	out := []map[string]any{}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []map[string]any{{"type": "input_text", "text": s}}
	}
	var parts []map[string]any
	if json.Unmarshal(raw, &parts) == nil {
		for _, p := range parts {
			switch p["type"] {
			case "text", "input_text":
				text, _ := p["text"].(string)
				out = append(out, map[string]any{"type": "input_text", "text": text})
			case "image_url":
				if m, ok := p["image_url"].(map[string]any); ok {
					if url, _ := m["url"].(string); url != "" {
						out = append(out, map[string]any{"type": "input_image", "image_url": url})
					}
				}
			}
		}
	}
	if len(out) == 0 {
		out = append(out, map[string]any{"type": "input_text", "text": ""})
	}
	return out
}

// ---------- Responses 响应 → Chat 响应 ----------

type respUsage struct {
	InputTokens        int64 `json:"input_tokens"`
	OutputTokens       int64 `json:"output_tokens"`
	InputTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

type respOutputItem struct {
	Type      string          `json:"type"`
	Role      string          `json:"role"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Content   []respTextBlock `json:"content"`
}

type respTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type respResult struct {
	ID     string           `json:"id"`
	Model  string           `json:"model"`
	Status string           `json:"status"`
	Output []respOutputItem `json:"output"`
	Usage  *respUsage       `json:"usage"`
}

func (r *respResult) text() (string, []map[string]any) {
	var b strings.Builder
	tools := []map[string]any{}
	for _, it := range r.Output {
		switch it.Type {
		case "message":
			for _, c := range it.Content {
				if c.Type == "output_text" || c.Type == "text" {
					b.WriteString(c.Text)
				}
			}
		case "function_call":
			args := it.Arguments
			if args == "" {
				args = "{}"
			}
			tools = append(tools, map[string]any{
				"id": it.CallID, "type": "function",
				"function": map[string]any{"name": it.Name, "arguments": args},
			})
		}
	}
	return b.String(), tools
}

// ResponsesToChatNonStream 把 Responses 非流式响应转成 Chat Completions 响应。
func ResponsesToChatNonStream(raw []byte, fallbackModel string) ([]byte, error) {
	var r respResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("解析 responses 响应失败: %w", err)
	}
	text, tools := r.text()
	msg := map[string]any{"role": "assistant", "content": nil}
	if text != "" {
		msg["content"] = text
	}
	if len(tools) > 0 {
		msg["tool_calls"] = tools
	}
	finish := "stop"
	if len(tools) > 0 {
		finish = "tool_calls"
	}
	if r.Status == "incomplete" {
		finish = "length"
	}
	model := r.Model
	if model == "" {
		model = fallbackModel
	}
	usage := map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0}
	if r.Usage != nil {
		usage["prompt_tokens"] = r.Usage.InputTokens
		usage["completion_tokens"] = r.Usage.OutputTokens
		usage["total_tokens"] = r.Usage.InputTokens + r.Usage.OutputTokens
		usage["prompt_tokens_details"] = map[string]any{"cached_tokens": r.Usage.InputTokensDetails.CachedTokens}
	}
	out := map[string]any{
		"id":      r.ID,
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   usage,
	}
	return json.Marshal(out)
}

// ChatStreamFromResponses 把 Responses 的 SSE 事件实时转成 Chat 的 chunk 流。
type ChatStreamFromResponses struct {
	w        io.Writer
	flush    func()
	model    string
	id       string
	created  int64
	started  bool
	toolIdx  map[string]int
	nextTool int
	inTok    int64
	outTok   int64
	cached   int64
	finish   string
	errText  string
	// wroteContent 记录是否已经写过正文/思考/工具调用帧；
	// 流被打断时据此决定能否换渠道重试（还没写正文才可以无感重试）。
	wroteContent bool
}

func NewChatStreamFromResponses(w io.Writer, flush func(), model, id string) *ChatStreamFromResponses {
	return &ChatStreamFromResponses{w: w, flush: flush, model: model, id: id, created: time.Now().Unix(), toolIdx: map[string]int{}}
}

func (s *ChatStreamFromResponses) chunk(delta map[string]any, finish any) error {
	if finish == nil && len(delta) > 0 {
		s.wroteContent = true
	}
	c := map[string]any{
		"id": s.id, "object": "chat.completion.chunk", "created": s.created,
		"model": s.model, "choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
	}
	return s.write(c)
}

func (s *ChatStreamFromResponses) write(payload map[string]any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := s.w.Write([]byte("data: ")); err != nil {
		return err
	}
	if _, err := s.w.Write(b); err != nil {
		return err
	}
	if _, err := s.w.Write([]byte("\n\n")); err != nil {
		return err
	}
	if s.flush != nil {
		s.flush()
	}
	return nil
}

// Handle 处理一个 Responses 事件；未知事件直接忽略。
func (s *ChatStreamFromResponses) Handle(event string, data []byte) error {
	switch event {
	case "response.created":
		var v struct {
			Response struct {
				ID    string `json:"id"`
				Model string `json:"model"`
			} `json:"response"`
		}
		if json.Unmarshal(data, &v) == nil {
			if v.Response.ID != "" {
				s.id = v.Response.ID
			}
			if v.Response.Model != "" {
				s.model = v.Response.Model
			}
		}
	case "response.output_text.delta":
		var v struct {
			Delta string `json:"delta"`
		}
		if json.Unmarshal(data, &v) == nil && v.Delta != "" {
			if err := s.chunk(map[string]any{"content": v.Delta}, nil); err != nil {
				return err
			}
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		var v struct {
			Delta string `json:"delta"`
		}
		if json.Unmarshal(data, &v) == nil && v.Delta != "" {
			if err := s.chunk(map[string]any{"reasoning_content": v.Delta}, nil); err != nil {
				return err
			}
		}
	case "response.output_item.added":
		var v struct {
			Item struct {
				Type   string `json:"type"`
				ID     string `json:"id"`
				CallID string `json:"call_id"`
				Name   string `json:"name"`
			} `json:"item"`
		}
		if json.Unmarshal(data, &v) != nil {
			return nil
		}
		if v.Item.Type == "function_call" {
			idx := s.nextTool
			s.nextTool++
			s.toolIdx[v.Item.ID] = idx
			call := map[string]any{
				"index": idx, "id": v.Item.CallID, "type": "function",
				"function": map[string]any{"name": v.Item.Name, "arguments": ""},
			}
			if err := s.chunk(map[string]any{"tool_calls": []map[string]any{call}}, nil); err != nil {
				return err
			}
		}
	case "response.function_call_arguments.delta":
		var v struct {
			ItemID string `json:"item_id"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(data, &v) == nil && v.Delta != "" {
			idx, ok := s.toolIdx[v.ItemID]
			if !ok {
				idx = 0
			}
			call := map[string]any{"index": idx, "function": map[string]any{"arguments": v.Delta}}
			if err := s.chunk(map[string]any{"tool_calls": []map[string]any{call}}, nil); err != nil {
				return err
			}
		}
	case "response.completed":
		var v struct {
			Response struct {
				Usage respUsage `json:"usage"`
			} `json:"response"`
		}
		if json.Unmarshal(data, &v) == nil {
			s.inTok = v.Response.Usage.InputTokens
			s.outTok = v.Response.Usage.OutputTokens
			s.cached = v.Response.Usage.InputTokensDetails.CachedTokens
		}
	case "response.failed", "error":
		var v struct {
			Response struct {
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"response"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &v) == nil {
			if v.Error.Message != "" {
				s.errText = v.Error.Message
			} else if v.Response.Error.Message != "" {
				s.errText = v.Response.Error.Message
			}
		}
	}
	return nil
}

// Usage 返回累计用量。
func (s *ChatStreamFromResponses) Usage() (in, out, cached int64) {
	return s.inTok, s.outTok, s.cached
}

// WroteContent 表示已经给客户端写过正文/思考/工具调用帧。
func (s *ChatStreamFromResponses) WroteContent() bool { return s.wroteContent }

// ErrorText 是上游显式返回的错误（response.failed / error 事件）。
func (s *ChatStreamFromResponses) ErrorText() string { return s.errText }

// Finish 写结束 chunk、usage chunk 和 [DONE]。
func (s *ChatStreamFromResponses) Finish() error {
	if s.nextTool > 0 {
		s.finish = "tool_calls"
	} else {
		s.finish = "stop"
	}
	if s.errText != "" {
		payload := map[string]any{"error": map[string]any{"type": "upstream_error", "message": s.errText}}
		if err := s.write(payload); err != nil {
			return err
		}
	} else {
		if err := s.chunk(map[string]any{}, s.finish); err != nil {
			return err
		}
		usage := map[string]any{
			"prompt_tokens": s.inTok, "completion_tokens": s.outTok,
			"total_tokens":          s.inTok + s.outTok,
			"prompt_tokens_details": map[string]any{"cached_tokens": s.cached},
		}
		payload := map[string]any{
			"id": s.id, "object": "chat.completion.chunk", "created": s.created,
			"model": s.model, "choices": []map[string]any{}, "usage": usage,
		}
		if err := s.write(payload); err != nil {
			return err
		}
	}
	if _, err := s.w.Write([]byte("data: [DONE]\n\n")); err != nil {
		return err
	}
	if s.flush != nil {
		s.flush()
	}
	return nil
}
