package adapters

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// chat 请求要能把 prompt_cache_key、工具、工具结果都搬进 Responses 请求。
func TestOpenAIToResponses(t *testing.T) {
	raw := []byte(`{
		"model":"gpt-6.2-astra","max_tokens":128,"stream":true,
		"prompt_cache_key":"rl-abc",
		"messages":[
			{"role":"system","content":"你是助手"},
			{"role":"user","content":"查天气"},
			{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"weather","arguments":"{\"city\":\"hk\"}"}}]},
			{"role":"tool","tool_call_id":"call_1","content":"晴"}
		],
		"tools":[{"type":"function","function":{"name":"weather","description":"天气","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}],
		"tool_choice":"auto"
	}`)
	out, err := OpenAIToResponses(raw, "gpt-6.2-astra-upstream")
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("json: %v", err)
	}
	if m["model"] != "gpt-6.2-astra-upstream" {
		t.Errorf("model 应换成上游模型，实得 %v", m["model"])
	}
	if m["prompt_cache_key"] != "rl-abc" {
		t.Errorf("prompt_cache_key 要透传，实得 %v", m["prompt_cache_key"])
	}
	if m["instructions"] != "你是助手" {
		t.Errorf("system 应进 instructions，实得 %v", m["instructions"])
	}
	if m["max_output_tokens"].(float64) != 128 {
		t.Errorf("max_tokens 应转 max_output_tokens")
	}
	input, _ := m["input"].([]any)
	if len(input) != 3 {
		t.Fatalf("input 条目数应为 3，实得 %d: %v", len(input), input)
	}
	if input[1].(map[string]any)["type"] != "function_call" {
		t.Errorf("assistant 的 tool_calls 应转 function_call: %v", input[1])
	}
	if input[2].(map[string]any)["type"] != "function_call_output" {
		t.Errorf("tool 消息应转 function_call_output: %v", input[2])
	}
	tools, _ := m["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "weather" {
		t.Errorf("工具应转成扁平结构: %v", m["tools"])
	}
	if _, ok := m["stream_options"]; ok {
		t.Error("responses 请求不该带 stream_options")
	}
}

// 非流式 responses 响应要转成 chat.completion，含 usage 与工具调用。
func TestResponsesToChatNonStream(t *testing.T) {
	raw := []byte(`{
		"id":"resp_1","model":"gpt-6.2-astra","status":"completed",
		"output":[
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"你好"}]},
			{"type":"function_call","call_id":"call_9","name":"weather","arguments":"{\"city\":\"hk\"}"}
		],
		"usage":{"input_tokens":120,"output_tokens":7,"input_tokens_details":{"cached_tokens":100}}
	}`)
	out, err := ResponsesToChatNonStream(raw, "fallback")
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	choice := m["choices"].([]any)[0].(map[string]any)
	msg := choice["message"].(map[string]any)
	if msg["content"] != "你好" {
		t.Errorf("正文应为 你好，实得 %v", msg["content"])
	}
	if choice["finish_reason"] != "tool_calls" {
		t.Errorf("有工具调用时 finish_reason 应为 tool_calls，实得 %v", choice["finish_reason"])
	}
	usage := m["usage"].(map[string]any)
	if usage["prompt_tokens"].(float64) != 120 || usage["completion_tokens"].(float64) != 7 {
		t.Errorf("usage 不对: %v", usage)
	}
	det := usage["prompt_tokens_details"].(map[string]any)
	if det["cached_tokens"].(float64) != 100 {
		t.Errorf("缓存 token 应透传: %v", det)
	}
}

// 流式事件要转成 chat chunk：正文、工具参数、结束帧、usage 帧、[DONE]。
func TestChatStreamFromResponses(t *testing.T) {
	var buf bytes.Buffer
	conv := NewChatStreamFromResponses(&buf, nil, "gpt-6.2-astra", "chatcmpl-x")
	events := []struct{ name, data string }{
		{"response.created", `{"response":{"id":"resp_7","model":"gpt-6.2-astra"}}`},
		{"response.output_text.delta", `{"delta":"你"}`},
		{"response.output_text.delta", `{"delta":"好"}`},
		{"response.output_item.added", `{"item":{"type":"function_call","id":"item_1","call_id":"call_1","name":"weather"}}`},
		{"response.function_call_arguments.delta", `{"item_id":"item_1","delta":"{\"city\":"}`},
		{"response.function_call_arguments.delta", `{"item_id":"item_1","delta":"\"hk\"}"}`},
		{"response.completed", `{"response":{"usage":{"input_tokens":50,"output_tokens":8,"input_tokens_details":{"cached_tokens":40}}}}`},
	}
	for _, e := range events {
		if err := conv.Handle(e.name, []byte(e.data)); err != nil {
			t.Fatalf("handle %s: %v", e.name, err)
		}
	}
	if err := conv.Finish(); err != nil {
		t.Fatalf("finish: %v", err)
	}
	out := buf.String()
	for _, want := range []string{`"content":"你"`, `"content":"好"`, `"name":"weather"`, `"finish_reason":"tool_calls"`, `"prompt_tokens":50`, `"cached_tokens":40`, "data: [DONE]"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %s\n%s", want, out)
		}
	}
	in, o, c := conv.Usage()
	if in != 50 || o != 8 || c != 40 {
		t.Errorf("usage 统计不对: %d/%d/%d", in, o, c)
	}
}
