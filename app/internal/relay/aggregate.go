package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// AggregateChatSSE 把 OpenAI Chat Completions 的 SSE 流聚合成一条非流式响应。
// 用于「客户端要非流式、上游必须走流式才能拿到正确 usage/cache」的渠道。
func AggregateChatSSE(raw []byte, fallbackModel string) ([]byte, bool, error) {
	type toolCallDelta struct {
		Index    int    `json:"index"`
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	type choiceDelta struct {
		Role             string          `json:"role"`
		Content          string          `json:"content"`
		ReasoningContent string          `json:"reasoning_content"`
		ToolCalls        []toolCallDelta `json:"tool_calls"`
	}
	type chunk struct {
		ID      string          `json:"id"`
		Created int64           `json:"created"`
		Model   string          `json:"model"`
		Usage   json.RawMessage `json:"usage"`
		Choices []struct {
			Index        int         `json:"index"`
			Delta        choiceDelta `json:"delta"`
			FinishReason *string     `json:"finish_reason"`
		} `json:"choices"`
	}
	type toolAcc struct {
		id, typ, name string
		args          string
	}
	type choiceAcc struct {
		role      string
		content   string
		reasoning string
		finish    string
		tools     map[int]*toolAcc
	}

	acc := map[int]*choiceAcc{}
	var id, model string
	var created int64
	var usage json.RawMessage
	for _, line := range bytes.Split(raw, []byte("\n")) {
		payload, ok := SSEPayload(line)
		if !ok || len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}
		var c chunk
		if err := json.Unmarshal(payload, &c); err != nil {
			continue
		}
		if id == "" && c.ID != "" {
			id = c.ID
		}
		if created == 0 && c.Created > 0 {
			created = c.Created
		}
		if model == "" && c.Model != "" {
			model = c.Model
		}
		if len(c.Usage) > 0 && string(c.Usage) != "null" {
			usage = c.Usage
		}
		for _, ch := range c.Choices {
			a := acc[ch.Index]
			if a == nil {
				a = &choiceAcc{tools: map[int]*toolAcc{}}
				acc[ch.Index] = a
			}
			if ch.Delta.Role != "" {
				a.role = ch.Delta.Role
			}
			a.content += ch.Delta.Content
			a.reasoning += ch.Delta.ReasoningContent
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				a.finish = *ch.FinishReason
			}
			for _, tc := range ch.Delta.ToolCalls {
				t := a.tools[tc.Index]
				if t == nil {
					t = &toolAcc{}
					a.tools[tc.Index] = t
				}
				if tc.ID != "" {
					t.id = tc.ID
				}
				if tc.Type != "" {
					t.typ = tc.Type
				}
				t.name += tc.Function.Name
				t.args += tc.Function.Arguments
			}
		}
	}
	if len(acc) == 0 {
		return nil, false, fmt.Errorf("SSE 中没有 choices")
	}
	indexes := make([]int, 0, len(acc))
	for i := range acc {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	choices := make([]map[string]any, 0, len(indexes))
	hasOutput := false
	for _, idx := range indexes {
		a := acc[idx]
		role := a.role
		if role == "" {
			role = "assistant"
		}
		msg := map[string]any{"role": role, "content": a.content}
		if a.reasoning != "" {
			msg["reasoning_content"] = a.reasoning
			hasOutput = true
		}
		if a.content != "" {
			hasOutput = true
		}
		if len(a.tools) > 0 {
			ti := make([]int, 0, len(a.tools))
			for i := range a.tools {
				ti = append(ti, i)
			}
			sort.Ints(ti)
			calls := make([]map[string]any, 0, len(ti))
			for _, i := range ti {
				t := a.tools[i]
				typ := t.typ
				if typ == "" {
					typ = "function"
				}
				calls = append(calls, map[string]any{
					"id": t.id, "type": typ,
					"function": map[string]any{"name": t.name, "arguments": t.args},
				})
			}
			msg["tool_calls"] = calls
			hasOutput = true
		}
		finish := a.finish
		if finish == "" {
			finish = "stop"
		}
		choices = append(choices, map[string]any{
			"index": idx, "message": msg, "finish_reason": finish,
		})
	}
	if created == 0 {
		created = time.Now().Unix()
	}
	if model == "" {
		model = fallbackModel
	}
	resp := map[string]any{
		"id": id, "object": "chat.completion", "created": created, "model": model,
		"choices": choices,
	}
	if len(usage) > 0 {
		resp["usage"] = usage
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return nil, false, err
	}
	return out, hasOutput, nil
}
