package relay

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Anthropic 原生流：input 在 message_start、output 在 message_delta，
// 必须合并而不是互相覆盖，否则计费会少一半。
func TestScanAnthropicStream(t *testing.T) {
	sink := &UsageSink{}
	lines := [][]byte{
		[]byte(`data: {"type":"message_start","message":{"usage":{"input_tokens":18,"cache_read_input_tokens":1500,"cache_creation_input_tokens":200,"cache_creation":{"ephemeral_5m_input_tokens":80,"ephemeral_1h_input_tokens":120},"output_tokens":1}}}`),
		[]byte(`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"你"}}`),
		[]byte(`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":61}}`),
		[]byte(`data: {"type":"message_stop"}`),
	}
	for _, l := range lines {
		sink.scan(l)
	}
	if sink.PromptTokens != 18 {
		t.Errorf("输入 tokens 应为 18，实得 %d", sink.PromptTokens)
	}
	if sink.CompletionTokens != 61 {
		t.Errorf("输出 tokens 应为 61，实得 %d", sink.CompletionTokens)
	}
	if sink.CacheReadTokens != 1500 {
		t.Errorf("缓存读应为 1500，实得 %d", sink.CacheReadTokens)
	}
	if sink.CacheWriteTokens != 200 {
		t.Errorf("缓存写应为 200，实得 %d", sink.CacheWriteTokens)
	}
	if sink.CacheWrite1hTokens != 120 {
		t.Errorf("1h 缓存写应为 120，实得 %d", sink.CacheWrite1hTokens)
	}
	if !sink.Found {
		t.Error("应当标记为已找到 usage")
	}
}

// 非流式 Anthropic 响应也必须拆出 1h 缓存写，否则会按 5m 价少收。
func TestParseUsageFromAnthropicBody1hCache(t *testing.T) {
	body := []byte(`{"id":"msg_1","type":"message","content":[{"type":"text","text":"收到"}],
		"usage":{"input_tokens":4,"cache_creation_input_tokens":19556,"cache_read_input_tokens":0,"output_tokens":18,
		"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":19556}}}`)
	sink, _, err := ParseUsageFromBody(body)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if sink.CacheWriteTokens != 19556 || sink.CacheWrite1hTokens != 19556 {
		t.Errorf("缓存写应为 19556/19556，实得 %d/%d", sink.CacheWriteTokens, sink.CacheWrite1hTokens)
	}
}

// OpenAI 流的 usage 只在最后一块出现，不能被前面的块清零。
func TestScanOpenAIStream(t *testing.T) {
	sink := &UsageSink{}
	for _, l := range [][]byte{
		[]byte(`data: {"choices":[{"delta":{"content":"你"},"finish_reason":null}]}`),
		[]byte(`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":null}`),
		[]byte(`data: {"choices":[],"usage":{"prompt_tokens":35,"completion_tokens":32,"prompt_tokens_details":{"cached_tokens":128}}}`),
		[]byte(`data: [DONE]`),
	} {
		sink.scan(l)
	}
	if sink.PromptTokens != 35 || sink.CompletionTokens != 32 {
		t.Errorf("应为 35/32，实得 %d/%d", sink.PromptTokens, sink.CompletionTokens)
	}
	if sink.CacheReadTokens != 128 {
		t.Errorf("缓存读应为 128，实得 %d", sink.CacheReadTokens)
	}
	if sink.finishReason != "stop" {
		t.Errorf("finish_reason 应为 stop，实得 %q", sink.finishReason)
	}
}

// 非流式 Anthropic 响应体里的 usage。
func TestParseUsageFromAnthropicBody(t *testing.T) {
	body := []byte(`{"id":"msg_1","type":"message","content":[{"type":"text","text":"收到"}],
		"usage":{"input_tokens":14,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":4}}`)
	sink, _, err := ParseUsageFromBody(body)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if sink.PromptTokens != 14 || sink.CompletionTokens != 4 {
		t.Errorf("应为 14/4，实得 %d/%d", sink.PromptTokens, sink.CompletionTokens)
	}
}

// 流正常结束但一个正文都没有：fallback 生成的正文必须出现在 [DONE] 之前。
func TestCopySSEFallbackInjectedBeforeDone(t *testing.T) {
	src := ": keepalive\n\ndata: {\"choices\":[{\"delta\":{\"role\":\"assistant\"},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	sink := &UsageSink{}
	rec := httptest.NewRecorder()
	var gotTerminator bool
	called := false
	_, err := CopySSE(rec, strings.NewReader(src), sink, func(sawTerminator bool) ([]byte, error) {
		called, gotTerminator = true, sawTerminator
		return []byte("data: {\"choices\":[{\"delta\":{\"content\":\"continue\"}}]}\n\n"), nil
	})
	if err != nil {
		t.Fatalf("拷贝失败: %v", err)
	}
	if !called {
		t.Fatal("空流必须触发 fallback")
	}
	if !gotTerminator {
		t.Error("上游已发 [DONE]，fallback 应收到 sawTerminator=true")
	}
	if sink.SawContent {
		t.Error("空流不应被标记为有正文")
	}
	out := rec.Body.String()
	iIn, iDone := strings.Index(out, "continue"), strings.Index(out, "[DONE]")
	if iIn < 0 || iDone < 0 || iIn > iDone {
		t.Errorf("注入内容应在 [DONE] 之前，iIn=%d iDone=%d out=%q", iIn, iDone, out)
	}
}

// 有正文的流必须原样透传，不能注入、不能改字节。
func TestCopySSEFallbackSkippedWhenContent(t *testing.T) {
	src := ": keepalive\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"你\"},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"
	sink := &UsageSink{}
	rec := httptest.NewRecorder()
	_, err := CopySSE(rec, strings.NewReader(src), sink, func(bool) ([]byte, error) {
		t.Fatal("有正文时不应触发 fallback")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("拷贝失败: %v", err)
	}
	if !sink.SawContent {
		t.Error("有正文的流应标记 SawContent")
	}
	if sink.PromptTokens != 10 || sink.CompletionTokens != 2 {
		t.Errorf("usage 应为 10/2，实得 %d/%d", sink.PromptTokens, sink.CompletionTokens)
	}
	if rec.Body.String() != src {
		t.Errorf("有正文时应原样透传，实得 %q", rec.Body.String())
	}
}

// 只有空 content（""）或只有思考，都不算正文。
func TestLineHasContent(t *testing.T) {
	cases := map[string]bool{
		`data: {"choices":[{"delta":{"content":""}}]}`:                                   false,
		`data: {"choices":[{"delta":{"content":"continue"}}]}`:                           true,
		`data: {"choices":[{"delta":{"reasoning_content":"想了半天"}}]}`:                     false,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0}]}}]}`:                     true,
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"你"}}`:  true,
		`data: {"type":"content_block_start","content_block":{"type":"text","text":""}}`: false,
	}
	for line, want := range cases {
		if got := lineHasContent([]byte(line)); got != want {
			t.Errorf("%s => %v，期望 %v", line, got, want)
		}
	}
}

// 只带 usage 的收尾帧要能被识别，正常正文帧和 [DONE] 不能误伤。
func TestUsageOnlyData(t *testing.T) {
	cases := map[string]bool{
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1}}\n":                true,
		"data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}],\"usage\":null}\n": false,
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3},\"x\":1}\n":        true,
		"data: [DONE]\n": false,
		"data: {\"error\":{\"message\":\"boom\"}}\n": false,
	}
	for line, want := range cases {
		if got := usageOnlyData([]byte(line)); got != want {
			t.Errorf("%q => %v, want %v", line, got, want)
		}
	}
}

// StripUsageChunk 打开时，usage-only 帧不转发给客户端，但 sink 仍然能拿到用量。
func TestCopySSEStripsUsageChunk(t *testing.T) {
	src := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n" +
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3}}\n\n" +
		"data: [DONE]\n\n"
	rec := httptest.NewRecorder()
	sink := &UsageSink{StripUsageChunk: true}
	if _, err := CopySSE(rec, strings.NewReader(src), sink, nil); err != nil {
		t.Fatalf("CopySSE: %v", err)
	}
	out := rec.Body.String()
	if strings.Contains(out, "\"usage\"") {
		t.Errorf("usage-only 帧不应转发给客户端，实得 %s", out)
	}
	if !strings.Contains(out, "data: [DONE]") {
		t.Errorf("结束帧应保留，实得 %s", out)
	}
	if !sink.Found || sink.PromptTokens != 12 || sink.CompletionTokens != 3 {
		t.Errorf("sink 应记到用量，实得 %+v", sink)
	}
}

// 上游被中途掐断时 ReadBytes 会把「没换行的半行」连错误一起返回；
// 绝不能把这半截 JSON 当 SSE 帧发给客户端，否则 SDK 会报 malformed server-sent event JSON。
func TestCopySSEDropsTruncatedTailLine(t *testing.T) {
	src := "data: {\"choices\":[{\"delta\":{\"content\":\"你\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"con"
	sink := &UsageSink{}
	rec := httptest.NewRecorder()
	if _, err := CopySSE(rec, strings.NewReader(src), sink, nil); err != nil {
		t.Fatalf("拷贝失败: %v", err)
	}
	want := "data: {\"choices\":[{\"delta\":{\"content\":\"你\"},\"finish_reason\":null}]}\n\n"
	if got := rec.Body.String(); got != want {
		t.Errorf("半截行不应被转发给客户端，实得 %q", got)
	}
	if !sink.SawContent {
		t.Error("完整帧的正文应被识别")
	}
	if sink.Terminated {
		t.Error("半截流不应被标记为已结束")
	}
}

// 完整结束帧（[DONE] 或 finish_reason）要标记 Terminated。
func TestCopySSEMarksTerminated(t *testing.T) {
	src := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	sink := &UsageSink{}
	rec := httptest.NewRecorder()
	if _, err := CopySSE(rec, strings.NewReader(src), sink, nil); err != nil {
		t.Fatalf("拷贝失败: %v", err)
	}
	if !sink.Terminated {
		t.Error("完整结束帧应标记 Terminated=true")
	}
}

// DeepSeek 只返回 prompt_cache_hit_tokens（没有 prompt_tokens_details）时，
// 缓存命中也要计入，否则会按全价新输入计费、0.1 组日志全是 0 缓存。
func TestScanOpenAIDeepSeekCacheHit(t *testing.T) {
	sink := &UsageSink{}
	for _, l := range [][]byte{
		[]byte(`data: {"choices":[],"usage":{"prompt_tokens":2739,"completion_tokens":4,"prompt_cache_hit_tokens":2688,"prompt_cache_miss_tokens":51}}`),
		[]byte(`data: [DONE]`),
	} {
		sink.scan(l)
	}
	if sink.CacheReadTokens != 2688 {
		t.Errorf("缓存读应为 2688，实得 %d", sink.CacheReadTokens)
	}
	if sink.PromptTokens != 2739 || sink.CompletionTokens != 4 {
		t.Errorf("应为 2739/4，实得 %d/%d", sink.PromptTokens, sink.CompletionTokens)
	}
}

// 非流式响应体同样支持 DeepSeek 的缓存字段。
func TestParseUsageDeepSeekCacheHitFromBody(t *testing.T) {
	body := []byte(`{"usage":{"prompt_tokens":100,"completion_tokens":5,"prompt_cache_hit_tokens":80,"prompt_cache_miss_tokens":20}}`)
	sink, _, err := ParseUsageFromBody(body)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if sink.CacheReadTokens != 80 {
		t.Errorf("缓存读应为 80，实得 %d", sink.CacheReadTokens)
	}
}
