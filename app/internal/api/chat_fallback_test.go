package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// 请求里声明了工具且有不带必填参数的只读工具 → 优先注入它。
func TestPickFallbackToolPrefersSafeNoArg(t *testing.T) {
	body := []byte(`{"model":"m","tools":[
		{"type":"function","function":{"name":"bash","parameters":{"properties":{"command":{"type":"string"}},"required":["command"]}}},
		{"type":"function","function":{"name":"read_file","parameters":{"properties":{"path":{"type":"string"}},"required":["path"]}}},
		{"type":"function","function":{"name":"list_agents","parameters":{"properties":{},"required":[]}}}
	]}`)
	name, args := pickFallbackTool(body)
	if name != "list_agents" {
		t.Fatalf("应选 list_agents，实得 %q", name)
	}
	if args != "{}" {
		t.Errorf("无必填参数时 args 应为 {}，实得 %q", args)
	}
}

// 只有带必填参数的只读工具 → 必填项按类型填零值。
func TestPickFallbackToolFillsRequiredZero(t *testing.T) {
	body := []byte(`{"tools":[{"type":"function","function":{"name":"read_file",
		"parameters":{"properties":{"path":{"type":"string"},"limit":{"type":"integer"}},"required":["path","limit"]}}}]}`)
	name, args := pickFallbackTool(body)
	if name != "read_file" {
		t.Fatalf("应选 read_file，实得 %q", name)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(args), &got); err != nil {
		t.Fatalf("args 不是合法 JSON: %v", err)
	}
	if got["path"] != "" || got["limit"] != float64(0) {
		t.Errorf("必填项应填零值，实得 %s", args)
	}
}

// 没带工具 → 退化回纯文本兜底。
func TestPickFallbackToolNoTools(t *testing.T) {
	if name, _ := pickFallbackTool([]byte(`{"model":"m","messages":[]}`)); name != "" {
		t.Errorf("没工具时不应注入工具，实得 %q", name)
	}
}

// 上一轮注入的工具已经在请求里出现（工具结果）→ 不再注入工具，避免死循环。
func TestPickFallbackToolStopsLoop(t *testing.T) {
	body := []byte(`{"messages":[{"role":"tool","tool_call_id":"call_continue_abc123","content":"ok"}],
		"tools":[{"type":"function","function":{"name":"list_agents","parameters":{}}}]}`)
	if name, _ := pickFallbackTool(body); name != "" {
		t.Errorf("上一轮已注入过工具，应退化纯文本，实得 %q", name)
	}
}

// 注入工具调用时：delta 里带 tool_calls、finish_reason=tool_calls，且在 [DONE] 之前。
func TestOpenAIEmptyFallbackInjectsToolCall(t *testing.T) {
	raw, err := openAIEmptyFallback("req123456789abc", "deepseek-v4.1-flash", "list_agents", "{}")(true)
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}
	out := string(raw)
	if !strings.Contains(out, `"tool_calls"`) || !strings.Contains(out, `"name":"list_agents"`) {
		t.Fatalf("应包含工具调用，实得 %s", out)
	}
	if !strings.Contains(out, `"finish_reason":"tool_calls"`) {
		t.Errorf("finish_reason 应为 tool_calls，实得 %s", out)
	}
	if !strings.Contains(out, injectedCallPrefix) {
		t.Errorf("工具调用 id 应带 %s 前缀便于防循环，实得 %s", injectedCallPrefix, out)
	}
}

// 没有工具时注入纯文本 continue。
func TestOpenAIEmptyFallbackInjectsText(t *testing.T) {
	raw, err := openAIEmptyFallback("req1", "m", "", "")(true)
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}
	out := string(raw)
	if !strings.Contains(out, `"content":"continue"`) || strings.Contains(out, `"tool_calls"`) {
		t.Errorf("应只注入纯文本 continue，实得 %s", out)
	}
	if !strings.Contains(out, `"finish_reason":"stop"`) {
		t.Errorf("finish_reason 应为 stop，实得 %s", out)
	}
}

// 上游没发结束帧时，兜底要自己补 [DONE]。
func TestOpenAIEmptyFallbackAppendsDone(t *testing.T) {
	raw, _ := openAIEmptyFallback("req1", "m", "", "")(false)
	if !strings.HasSuffix(string(raw), "data: [DONE]\n\n") {
		t.Errorf("应补 [DONE]，实得 %s", raw)
	}
}

// 上游空流且没有 usage 时，返回错误帧而不是伪造成功，且不出金额。
func TestEmptyStreamErrorFrame(t *testing.T) {
	raw := string(emptyStreamError())
	if !strings.HasPrefix(raw, "data: {") || !strings.HasSuffix(raw, "data: [DONE]\n\n") {
		t.Fatalf("错误帧格式不对: %s", raw)
	}
	line := strings.TrimPrefix(strings.SplitN(raw, "\n", 2)[0], "data: ")
	var payload struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &payload); err != nil {
		t.Fatalf("错误帧不是合法 JSON: %v", err)
	}
	if payload.Error.Type != "upstream_error" || payload.Error.Message == "" {
		t.Errorf("错误字段不完整: %+v", payload.Error)
	}
}

// 服务端补 include_usage：缺的时候加上并标记为自己加的，客户端已经要了就不动。
func TestWithStreamUsage(t *testing.T) {
	in := []byte(`{"model":"m","stream":true,"messages":[]}`)
	out, added := withStreamUsage(in)
	if !added {
		t.Fatal("应付上 include_usage 并标记 added")
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("输出不是合法 JSON: %v", err)
	}
	opts, _ := m["stream_options"].(map[string]any)
	if opts["include_usage"] != true {
		t.Errorf("include_usage 应为 true，实得 %v", opts)
	}

	// 客户端已经要了：原样返回，不标记，避免把客户端要的帧过滤掉。
	client := []byte(`{"model":"m","stream":true,"stream_options":{"include_usage":true}}`)
	out2, added2 := withStreamUsage(client)
	if added2 || string(out2) != string(client) {
		t.Errorf("客户端已要 usage 时不应改动，added=%v out=%s", added2, out2)
	}

	// 客户端显式 false：改成 true，我们负责过滤。
	explicit := []byte(`{"model":"m","stream":true,"stream_options":{"include_usage":false}}`)
	out3, added3 := withStreamUsage(explicit)
	if !added3 || !strings.Contains(string(out3), `"include_usage":true`) {
		t.Errorf("显式 false 应改为 true，added=%v out=%s", added3, out3)
	}

	// 非法 JSON：原样返回。
	if out4, added4 := withStreamUsage([]byte("not json")); added4 || string(out4) != "not json" {
		t.Errorf("非法 JSON 应原样返回，out=%s added=%v", out4, added4)
	}
}
