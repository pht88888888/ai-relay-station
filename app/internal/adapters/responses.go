package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// ---------- OpenAI Responses API → Chat Completions ----------

type respRequest struct {
	Model           string          `json:"model"`
	Instructions    string          `json:"instructions"`
	Input           json.RawMessage `json:"input"`
	MaxOutputTokens int             `json:"max_output_tokens"`
	Stream          bool            `json:"stream"`
	Temperature     *float64        `json:"temperature"`
	TopP            *float64        `json:"top_p"`
	Tools           []respTool      `json:"tools"`
	ToolChoice      json.RawMessage `json:"tool_choice"`
	Reasoning       *struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
}

type respTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ResponsesToOpenAI 把 Responses 请求体转成 OpenAI Chat 请求体。
func ResponsesToOpenAI(body []byte, upstreamModel string) ([]byte, error) {
	var req respRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("解析 responses 请求失败: %w", err)
	}
	out := map[string]any{"model": upstreamModel}
	if req.Instructions != "" {
		out["messages"] = []map[string]any{{"role": "system", "content": req.Instructions}}
	}
	if req.MaxOutputTokens > 0 {
		out["max_tokens"] = req.MaxOutputTokens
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
	if req.Reasoning != nil && req.Reasoning.Effort != "" {
		out["reasoning_effort"] = req.Reasoning.Effort
	}

	msgs, _ := out["messages"].([]map[string]any)

	// input 可以是字符串，也可以是条目数组
	if len(req.Input) > 0 {
		var s string
		if err := json.Unmarshal(req.Input, &s); err == nil {
			msgs = append(msgs, map[string]any{"role": "user", "content": s})
		} else {
			var items []map[string]any
			if err := json.Unmarshal(req.Input, &items); err == nil {
				for _, it := range items {
					if m := convertInputItem(it); m != nil {
						// A Chat assistant turn owns every parallel call before the tool results.
						if calls, ok := m["tool_calls"].([]map[string]any); ok && len(msgs) > 0 {
							last := msgs[len(msgs)-1]
							if last["role"] == "assistant" {
								previous, _ := last["tool_calls"].([]map[string]any)
								last["tool_calls"] = append(previous, calls...)
								continue
							}
						}
						msgs = append(msgs, m)
					}
				}
			}
		}
	}
	out["messages"] = msgs

	if len(req.Tools) > 0 {
		var tools []map[string]any
		for _, t := range req.Tools {
			if t.Type != "" && t.Type != "function" {
				continue
			}
			params := t.Parameters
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
		if len(tools) > 0 {
			out["tools"] = tools
			if choice := responsesToolChoice(req.ToolChoice); choice != nil {
				out["tool_choice"] = choice
			}
		}
	}
	return json.Marshal(out)
}

// responsesToolChoice converts the Responses API choice shape to Chat Completions.
func responsesToolChoice(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		switch value {
		case "auto", "required", "none":
			return value
		default:
			return nil
		}
	}
	var choice struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &choice) != nil {
		return nil
	}
	switch choice.Type {
	case "auto", "required", "none":
		return choice.Type
	case "function":
		if choice.Name != "" {
			return map[string]any{"type": "function", "function": map[string]any{"name": choice.Name}}
		}
	}
	return nil
}

func convertInputItem(it map[string]any) map[string]any {
	typ, _ := it["type"].(string)
	switch typ {
	case "", "message":
		role, _ := it["role"].(string)
		if role == "" {
			role = "user"
		}
		if role == "developer" {
			role = "system"
		}
		content := convertResponsesContent(it["content"])
		return map[string]any{"role": role, "content": content}
	case "function_call_output":
		callID, _ := it["call_id"].(string)
		out, _ := it["output"].(string)
		return map[string]any{"role": "tool", "tool_call_id": callID, "content": out}
	case "function_call":
		// 历史里的工具调用，转成 assistant 的 tool_calls
		name, _ := it["name"].(string)
		args, _ := it["arguments"].(string)
		callID, _ := it["call_id"].(string)
		return map[string]any{
			"role": "assistant", "content": nil,
			"tool_calls": []map[string]any{{
				"id": callID, "type": "function",
				"function": map[string]any{"name": name, "arguments": args},
			}},
		}
	}
	return nil
}

func convertResponsesContent(v any) any {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []map[string]any
		for _, p := range c {
			pm, ok := p.(map[string]any)
			if !ok {
				continue
			}
			switch pm["type"] {
			case "input_text", "output_text", "text":
				if t, ok := pm["text"].(string); ok {
					parts = append(parts, map[string]any{"type": "text", "text": t})
				}
			case "input_image":
				if url, ok := pm["image_url"].(string); ok && url != "" {
					parts = append(parts, map[string]any{
						"type": "image_url", "image_url": map[string]any{"url": url},
					})
				}
			}
		}
		if len(parts) == 1 && parts[0]["type"] == "text" {
			return parts[0]["text"]
		}
		return parts
	}
	return ""
}

// ---------- OpenAI → Responses ----------

// ResponsesNonStream 把 OpenAI 非流式响应转成 Responses 形状。
func ResponsesNonStream(oaBody []byte, fallbackModel string) ([]byte, error) {
	var oa oaResponse
	if err := json.Unmarshal(oaBody, &oa); err != nil {
		return nil, err
	}
	if len(oa.Choices) == 0 {
		return nil, fmt.Errorf("上游未返回任何 choice")
	}
	msg := oa.Choices[0].Message
	model := oa.Model
	if model == "" {
		model = fallbackModel
	}

	var output []map[string]any
	var textParts []string
	if s, ok := msg.Content.(string); ok && s != "" {
		textParts = append(textParts, s)
	}
	if len(textParts) > 0 || len(msg.ToolCalls) == 0 {
		output = append(output, map[string]any{
			"id": "msg_" + oa.ID, "type": "message", "role": "assistant", "status": "completed",
			"content": []map[string]any{{
				"type": "output_text", "text": strings.Join(textParts, ""), "annotations": []any{},
			}},
		})
	}
	for _, tc := range msg.ToolCalls {
		output = append(output, map[string]any{
			"id": "fc_" + tc.ID, "type": "function_call", "status": "completed",
			"call_id": tc.ID, "name": tc.Function.Name, "arguments": tc.Function.Arguments,
		})
	}

	var in, out int64
	var cached int64
	if oa.Usage != nil {
		in, out = oa.Usage.PromptTokens, oa.Usage.CompletionTokens
		cached = oa.Usage.cached()
	}
	resp := map[string]any{
		"id":         "resp_" + oa.ID,
		"object":     "response",
		"created_at": time.Now().Unix(),
		"status":     "completed",
		"model":      model,
		"output":     output,
		"usage": map[string]any{
			"input_tokens": in, "input_tokens_details": map[string]any{"cached_tokens": cached},
			"output_tokens": out, "output_tokens_details": map[string]any{"reasoning_tokens": 0},
			"total_tokens": in + out,
		},
	}
	return json.Marshal(resp)
}

// ResponsesStream 把 OpenAI 流式 chunk 翻译成 Responses 事件。
type ResponsesStream struct {
	W     io.Writer
	Flush func()
	Model string
	ID    string

	started   bool
	createdAt int64

	reasoningOpen bool
	reasoningIdx  int
	reasoningBuf  strings.Builder

	msgOpen bool
	msgIdx  int
	textBuf strings.Builder

	output   []map[string]any
	tools    map[int]*responseToolCall
	toolList []*responseToolCall
	sequence int

	promptTok    int64
	outputTok    int64
	cacheReadTok int64
	finished     bool
}

type chatToolDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type responseToolCall struct {
	itemID    string
	callID    string
	name      string
	arguments strings.Builder
}

func NewResponsesStream(w io.Writer, flush func(), model, id string) *ResponsesStream {
	return &ResponsesStream{W: w, Flush: flush, Model: model, ID: id, createdAt: time.Now().Unix(),
		tools: make(map[int]*responseToolCall), output: []map[string]any{}}
}

func (s *ResponsesStream) event(name string, payload map[string]any) error {
	payload["sequence_number"] = s.sequence
	s.sequence++
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.W, "event: %s\ndata: %s\n\n", name, b); err != nil {
		return err
	}
	if s.Flush != nil {
		s.Flush()
	}
	return nil
}

func (s *ResponsesStream) baseResponse(status string) map[string]any {
	return map[string]any{
		"id": s.ID, "object": "response", "created_at": s.createdAt, "status": status,
		"model": s.Model, "output": []any{},
	}
}

func (s *ResponsesStream) Handle(payload []byte) error {
	if !s.started {
		s.started = true
		if err := s.event("response.created", map[string]any{
			"type": "response.created", "response": s.baseResponse("in_progress"),
		}); err != nil {
			return err
		}
	}

	var chunk struct {
		Model   string `json:"model"`
		Choices []struct {
			Delta struct {
				Content          string          `json:"content"`
				ReasoningContent string          `json:"reasoning_content"`
				ToolCalls        []chatToolDelta `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
		Usage *oaUsage `json:"usage"`
	}
	if err := json.Unmarshal(payload, &chunk); err != nil {
		return nil
	}
	if chunk.Model != "" {
		s.Model = chunk.Model
	}
	if chunk.Usage != nil {
		s.promptTok = chunk.Usage.PromptTokens
		s.cacheReadTok = chunk.Usage.cached()
		s.outputTok = chunk.Usage.CompletionTokens
	}

	for _, ch := range chunk.Choices {
		if r := ch.Delta.ReasoningContent; r != "" {
			if err := s.openReasoning(); err != nil {
				return err
			}
			s.reasoningBuf.WriteString(r)
			if err := s.event("response.reasoning_summary_text.delta", map[string]any{
				"type": "response.reasoning_summary_text.delta", "item_id": "rs_" + s.ID,
				"output_index": s.reasoningIdx, "summary_index": 0, "delta": r,
			}); err != nil {
				return err
			}
		}
		if text := ch.Delta.Content; text != "" {
			if err := s.openMessage(); err != nil {
				return err
			}
			s.textBuf.WriteString(text)
			if err := s.event("response.output_text.delta", map[string]any{
				"type": "response.output_text.delta", "item_id": "msg_" + s.ID,
				"output_index": s.msgIdx, "content_index": 0, "delta": text,
			}); err != nil {
				return err
			}
		}
		for _, call := range ch.Delta.ToolCalls {
			if err := s.handleToolCall(call); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *ResponsesStream) handleToolCall(delta chatToolDelta) error {
	call := s.tools[delta.Index]
	if call == nil {
		if err := s.closeReasoning(); err != nil {
			return err
		}
		call = &responseToolCall{itemID: fmt.Sprintf("fc_%s_%d", s.ID, delta.Index)}
		s.tools[delta.Index] = call
		s.toolList = append(s.toolList, call)
	}
	call.callID += delta.ID
	call.name += delta.Function.Name
	call.arguments.WriteString(delta.Function.Arguments)
	return nil
}

func (call *responseToolCall) item(status, args string) map[string]any {
	callID := call.callID
	if callID == "" {
		callID = "call_" + call.itemID
	}
	return map[string]any{
		"type": "function_call", "id": call.itemID, "call_id": callID,
		"name": call.name, "arguments": args, "status": status,
	}
}

// Emit only after Chat finishes assembling metadata. Responses clients bind the
// tool name and call ID from output_item.added, before reading argument deltas.
func (s *ResponsesStream) finishToolCall(call *responseToolCall) error {
	index := len(s.output)
	if err := s.event("response.output_item.added", map[string]any{
		"type": "response.output_item.added", "output_index": index,
		"item": call.item("in_progress", ""),
	}); err != nil {
		return err
	}
	args := call.arguments.String()
	if args != "" {
		if err := s.event("response.function_call_arguments.delta", map[string]any{
			"type": "response.function_call_arguments.delta", "item_id": call.itemID,
			"output_index": index, "delta": args,
		}); err != nil {
			return err
		}
	}
	if err := s.event("response.function_call_arguments.done", map[string]any{
		"type": "response.function_call_arguments.done", "item_id": call.itemID,
		"output_index": index, "name": call.name, "arguments": args,
	}); err != nil {
		return err
	}
	item := call.item("completed", args)
	s.output = append(s.output, item)
	return s.event("response.output_item.done", map[string]any{
		"type": "response.output_item.done", "output_index": index, "item": item,
	})
}

func (s *ResponsesStream) openReasoning() error {
	if s.reasoningOpen {
		return nil
	}
	s.reasoningOpen = true
	s.reasoningIdx = len(s.output)
	s.output = append(s.output, nil)
	if err := s.event("response.output_item.added", map[string]any{
		"type": "response.output_item.added", "output_index": s.reasoningIdx,
		"item": map[string]any{"id": "rs_" + s.ID, "type": "reasoning", "summary": []any{}},
	}); err != nil {
		return err
	}
	return s.event("response.reasoning_summary_part.added", map[string]any{
		"type": "response.reasoning_summary_part.added", "item_id": "rs_" + s.ID,
		"output_index": s.reasoningIdx, "summary_index": 0,
		"part": map[string]any{"type": "summary_text", "text": ""},
	})
}

func (s *ResponsesStream) closeReasoning() error {
	if !s.reasoningOpen {
		return nil
	}
	s.reasoningOpen = false
	text := s.reasoningBuf.String()
	if err := s.event("response.reasoning_summary_text.done", map[string]any{
		"type": "response.reasoning_summary_text.done", "item_id": "rs_" + s.ID,
		"output_index": s.reasoningIdx, "summary_index": 0, "text": text,
	}); err != nil {
		return err
	}
	if err := s.event("response.reasoning_summary_part.done", map[string]any{
		"type": "response.reasoning_summary_part.done", "item_id": "rs_" + s.ID,
		"output_index": s.reasoningIdx, "summary_index": 0,
		"part": map[string]any{"type": "summary_text", "text": text},
	}); err != nil {
		return err
	}
	item := map[string]any{"id": "rs_" + s.ID, "type": "reasoning", "summary": []map[string]any{
		{"type": "summary_text", "text": text},
	}}
	s.output[s.reasoningIdx] = item
	return s.event("response.output_item.done", map[string]any{
		"type": "response.output_item.done", "output_index": s.reasoningIdx, "item": item,
	})
}

func (s *ResponsesStream) openMessage() error {
	if s.msgOpen {
		return nil
	}
	if err := s.closeReasoning(); err != nil {
		return err
	}
	s.msgOpen = true
	s.msgIdx = len(s.output)
	s.output = append(s.output, nil)
	if err := s.event("response.output_item.added", map[string]any{
		"type": "response.output_item.added", "output_index": s.msgIdx,
		"item": map[string]any{
			"id": "msg_" + s.ID, "type": "message", "role": "assistant",
			"status": "in_progress", "content": []any{},
		},
	}); err != nil {
		return err
	}
	return s.event("response.content_part.added", map[string]any{
		"type": "response.content_part.added", "item_id": "msg_" + s.ID,
		"output_index": s.msgIdx, "content_index": 0,
		"part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
	})
}

func (s *ResponsesStream) closeMessage() error {
	if !s.msgOpen {
		return nil
	}
	s.msgOpen = false
	text := s.textBuf.String()
	if err := s.event("response.output_text.done", map[string]any{
		"type": "response.output_text.done", "item_id": "msg_" + s.ID,
		"output_index": s.msgIdx, "content_index": 0, "text": text,
	}); err != nil {
		return err
	}
	if err := s.event("response.content_part.done", map[string]any{
		"type": "response.content_part.done", "item_id": "msg_" + s.ID,
		"output_index": s.msgIdx, "content_index": 0,
		"part": map[string]any{"type": "output_text", "text": text, "annotations": []any{}},
	}); err != nil {
		return err
	}
	item := map[string]any{
		"id": "msg_" + s.ID, "type": "message", "role": "assistant",
		"status": "completed", "content": []map[string]any{{
			"type": "output_text", "text": text, "annotations": []any{},
		}},
	}
	s.output[s.msgIdx] = item
	return s.event("response.output_item.done", map[string]any{
		"type": "response.output_item.done", "output_index": s.msgIdx, "item": item,
	})
}

func (s *ResponsesStream) Finish() error {
	if s.finished {
		return nil
	}
	s.finished = true
	if !s.started {
		if err := s.Handle([]byte("{}")); err != nil {
			return err
		}
	}
	if err := s.closeReasoning(); err != nil {
		return err
	}
	if err := s.closeMessage(); err != nil {
		return err
	}
	for _, call := range s.toolList {
		if err := s.finishToolCall(call); err != nil {
			return err
		}
	}
	final := s.baseResponse("completed")
	final["output"] = s.output
	final["usage"] = map[string]any{
		"input_tokens": s.promptTok, "input_tokens_details": map[string]any{"cached_tokens": s.cacheReadTok},
		"output_tokens": s.outputTok, "output_tokens_details": map[string]any{"reasoning_tokens": 0},
		"total_tokens": s.promptTok + s.outputTok,
	}
	return s.event("response.completed", map[string]any{"type": "response.completed", "response": final})
}

func (s *ResponsesStream) Usage() (in, out int64) { return s.promptTok, s.outputTok }

// CacheUsage 返回缓存命中的输入 token（结算用）。
func (s *ResponsesStream) CacheUsage() int64 { return s.cacheReadTok }
