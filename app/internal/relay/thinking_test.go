package relay

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSplitThinkingTextBasic(t *testing.T) {
	r, c := SplitThinkingText("前<thinking>想一下</thinking>后")
	if r != "想一下" || c != "前后" {
		t.Fatalf("r=%q c=%q", r, c)
	}
}

func TestSplitThinkingTextNoTag(t *testing.T) {
	r, c := SplitThinkingText("普通回答 <thinking 是标签")
	if r != "" || c != "普通回答 <thinking 是标签" {
		t.Fatalf("r=%q c=%q", r, c)
	}
}

func TestSplitThinkingStreamByteByByte(t *testing.T) {
	in := "开头<thinking>\n思考内容</thinking>\n正式回答"
	var r, c strings.Builder
	sp := NewThinkingSplitter()
	for i := 0; i < len(in); i++ {
		a, b := sp.Feed(in[i : i+1])
		r.WriteString(a)
		c.WriteString(b)
	}
	if a := sp.Flush(); a != "" {
		r.WriteString(a)
	}
	if got := r.String(); got != "思考内容" {
		t.Fatalf("reasoning=%q", got)
	}
	if got := c.String(); got != "开头正式回答" {
		t.Fatalf("content=%q", got)
	}
}

func TestSplitThinkingMultiBlock(t *testing.T) {
	r, c := SplitThinkingText("<thinking>甲</thinking>中间<thinking>乙</thinking>尾")
	if r != "甲乙" || c != "中间尾" {
		t.Fatalf("r=%q c=%q", r, c)
	}
}

func TestSplitThinkingBareTagAtStart(t *testing.T) {
	// 上游常见的坏格式：只有 "<thinking" 没有 ">"，正文直接接上
	r, c := SplitThinkingText("<thinkingRequest works. Let me check.</thinking>")
	if r != "Request works. Let me check." || c != "" {
		t.Fatalf("r=%q c=%q", r, c)
	}
}

func TestSplitThinkingLooseTagWithNewline(t *testing.T) {
	r, c := SplitThinkingText("<thinking\n想一下\n</thinking >\n答案")
	if r != "想一下" || c != "答案" {
		t.Fatalf("r=%q c=%q", r, c)
	}
}

func TestSplitThinkingBareTagMidTextIsNotTag(t *testing.T) {
	// 正文中间出现 "<thinking" 且没有 ">"，当普通文本
	in := "前面 the <thinking part of the prompt"
	if r, c := SplitThinkingText(in); r != "" || c != in {
		t.Fatalf("r=%q c=%q", r, c)
	}
}

func TestRewriteChatChunkSplits(t *testing.T) {
	sp := NewThinkingSplitter()
	line := []byte(`data: {"id":"x","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"前<thinking>想</thinking>后"},"finish_reason":null}]}` + "\n")
	out := RewriteChatChunk(line, sp)
	if len(out) != 2 {
		t.Fatalf("want 2 frames, got %d: %q", len(out), out)
	}
	first := parseChunk(t, out[0])
	d1 := first["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
	if d1["reasoning_content"] != "想" {
		t.Fatalf("reasoning=%v", d1["reasoning_content"])
	}
	if _, ok := d1["content"]; ok {
		t.Fatalf("reasoning 帧不该带 content: %v", d1)
	}
	second := parseChunk(t, out[1])
	d2 := second["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
	if d2["content"] != "前后" {
		t.Fatalf("content=%v", d2["content"])
	}
}

func TestRewriteChatChunkTagOnlyFrameDropped(t *testing.T) {
	sp := NewThinkingSplitter()
	line := []byte(`data: {"choices":[{"index":0,"delta":{"content":"<thinking>"},"finish_reason":null}]}` + "\n")
	out := RewriteChatChunk(line, sp)
	if out == nil || len(out) != 0 {
		t.Fatalf("整帧是标签时应丢弃，got %q", out)
	}
	// 开标签之后就一直算思考，直到闭标签出现
	if r, c := sp.Feed("正文"); r != "正文" || c != "" {
		t.Fatalf("未闭合前应继续算思考，got r=%q c=%q", r, c)
	}
}

func TestRewriteChatChunkPlainPassThrough(t *testing.T) {
	sp := NewThinkingSplitter()
	line := []byte(`data: {"choices":[{"index":0,"delta":{"content":"正常文本"},"finish_reason":null}]}` + "\n")
	if out := RewriteChatChunk(line, sp); out != nil {
		t.Fatalf("无标签应原样透传，got %q", out)
	}
}

func TestRewriteChatBody(t *testing.T) {
	body := []byte(`{"id":"x","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"<thinking>想了</thinking>答案"},"finish_reason":"stop"}]}`)
	out := RewriteChatBody(body)
	if out == nil {
		t.Fatal("应该改写")
	}
	var root map[string]any
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	msg := root["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "答案" || msg["reasoning_content"] != "想了" {
		t.Fatalf("content=%v reasoning=%v", msg["content"], msg["reasoning_content"])
	}
}

func TestRewriteChatBodyNoTag(t *testing.T) {
	body := []byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"普通"},"finish_reason":"stop"}]}`)
	if out := RewriteChatBody(body); out != nil {
		t.Fatalf("无标签应返回 nil，got %s", out)
	}
}

func parseChunk(t *testing.T, b []byte) map[string]any {
	t.Helper()
	s := strings.TrimPrefix(string(b), "data: ")
	var v map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(s)), &v); err != nil {
		t.Fatalf("解析失败 %q: %v", b, err)
	}
	return v
}
func TestDeferredReleasesOnClose(t *testing.T) {
	sp := NewDeferredThinkingSplitter()
	r, c := sp.Feed("开头<thinking>思考A")
	if r != "" || c != "开头" {
		t.Fatalf("r=%q c=%q", r, c)
	}
	r, c = sp.Feed("思考B</thinking>正文")
	if r != "思考A思考B" || c != "正文" {
		t.Fatalf("r=%q c=%q", r, c)
	}
}

func TestDeferredUnclosedFallsBackToContent(t *testing.T) {
	sp := NewDeferredThinkingSplitter()
	if r, c := sp.Feed("<thinking>全是思考没有闭合"); r != "" || c != "" {
		t.Fatalf("r=%q c=%q", r, c)
	}
	if txt := sp.CloseUnclosed(); txt != "全是思考没有闭合" {
		t.Fatalf("兜底正文=%q", txt)
	}
	if sp.InThinking() {
		t.Fatal("兜底后不该仍在思考")
	}
}

func TestRewriteChatBodyUnclosedKeepsContent(t *testing.T) {
	// 没闭合：不拆思考，只剥掉开标签，正文完整保留
	body := []byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"<thinking>没闭合的思考正文全在里面"},"finish_reason":"stop"}]}`)
	out := RewriteChatBody(body)
	if out == nil {
		t.Fatal("应该剥掉标签")
	}
	var root map[string]any
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	msg := root["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "没闭合的思考正文全在里面" {
		t.Fatalf("content=%v", msg["content"])
	}
	if _, ok := msg["reasoning_content"]; ok {
		t.Fatal("没闭合时不该有 reasoning_content")
	}
}

func TestRewriteChatBodyUnclosedStripsOpenTag(t *testing.T) {
	body := []byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"前<thinking>没闭合的话"},"finish_reason":"stop"}]}`)
	out := RewriteChatBody(body)
	if out == nil {
		t.Fatal("应该改写成去掉标签的正文")
	}
	var root map[string]any
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	msg := root["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "前没闭合的话" {
		t.Fatalf("content=%v", msg["content"])
	}
	if _, ok := msg["reasoning_content"]; ok {
		t.Fatal("没闭合时不该写 reasoning_content")
	}
}
