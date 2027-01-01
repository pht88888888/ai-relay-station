package relay

import (
	"bytes"
	"encoding/json"
	"strings"
)

// 有些上游（bingshan 的 DeepSeek 非官方号池等）不会把思考内容拆到
// reasoning_content，而是把 <thinking>…</thinking> 原样塞进正文里。
// 客户端看到的就是「思考内容暴露在正文」，DSH / Cherry / NextChat 这类
// 会渲染 reasoning_content 的客户端就表现成思考区块消失、正文里多出一大段。
//
// ThinkingSplitter 是一个流式状态机：遇到 <thinking> 之后的内容全部改投
// reasoning，遇到 </thinking> 再切回正文。标签可能被拆在两个 chunk 里，
// 所以保留「可能是标签前缀」的尾巴，等下一个 chunk 拼上再判断。
//
// 实战里还有第二种坏法：**闭合标签根本不来**，于是正文被整段吞进思考。
// 所以流式默认用 deferred 模式：思考内容先攒着不下发，见到闭合标签再一次性
// 吐出去；直到流结束都没闭合，就在 finish_reason/[DONE] 前把缓冲整段当正文
// 发掉——宁可思考露出来，也不能让答案消失。缓冲超过 maxDeferredThinking 仍
// 未闭合则直接改判正文，避免无限期静默。
const (
	thinkingOpenTag  = "<thinking"
	thinkingCloseTag = "</thinking"

	// maxDeferredThinking 是「先攒着」的上限（字节），超了就不再等闭合标签。
	maxDeferredThinking = 64 << 10
)

type ThinkingSplitter struct {
	in           bool
	justOpened   bool
	justClosed   bool
	wroteContent bool // 是否已经放过正文（用于判断标签是不是在回合开头）
	pending      string

	deferred  bool // 思考内容先缓冲
	closedNow bool // 本次 Feed 里刚见到闭合标签
	buf       strings.Builder
	overflow  bool // 缓冲超限，已改判为正文
}

func NewThinkingSplitter() *ThinkingSplitter { return &ThinkingSplitter{} }

// NewDeferredThinkingSplitter 用于流式：思考先攒着，闭合后再下发。
func NewDeferredThinkingSplitter() *ThinkingSplitter {
	return &ThinkingSplitter{deferred: true}
}

// SplitThinkingText 一次性拆分（非流式响应用）。
func SplitThinkingText(s string) (reasoning, content string) {
	reasoning, content, _ = SplitThinkingTextChecked(s)
	return reasoning, content
}

// SplitThinkingTextChecked 同 SplitThinkingText，但额外告诉调用方
// 思考块到底有没有闭合。没有闭合时调用方应原样返回正文，不能硬拆，
// 否则整段正文会被塞进 reasoning_content、客户端看不到答案。
func SplitThinkingTextChecked(s string) (reasoning, content string, closed bool) {
	sp := NewThinkingSplitter()
	reasoning, content = sp.Feed(s)
	if tail := sp.Flush(); tail != "" {
		if sp.in {
			reasoning += tail
		} else {
			content += tail
		}
	}
	return reasoning, content, !sp.in
}

// Feed 吃进一段正文，返回应该改投到 reasoning 的部分和仍然属于正文的部分。
func (t *ThinkingSplitter) Feed(s string) (reasoning, content string) {
	if t.justOpened || t.justClosed {
		t.justOpened, t.justClosed = false, false
		s = strings.TrimLeft(s, "\r\n")
	}
	t.pending += s
	var r, c strings.Builder
	for {
		if !t.in {
			i, skip := findOpenTag(t.pending, !t.wroteContent)
			if i < 0 {
				keep := partialSuffixLen(t.pending, thinkingOpenTag)
				if len(t.pending) > keep {
					c.WriteString(t.pending[:len(t.pending)-keep])
					t.wroteContent = true
				}
				t.pending = t.pending[len(t.pending)-keep:]
				break
			}
			if i > 0 {
				c.WriteString(t.pending[:i])
				t.wroteContent = true
			}
			t.pending = t.pending[i+skip:]
			t.in = true
			// 开标签后紧跟的换行属于排版，丢掉
			t.pending = strings.TrimLeft(t.pending, "\r\n")
			t.justOpened = t.pending == ""
			continue
		}
		j, skip := findCloseTag(t.pending)
		if j < 0 {
			keep := partialSuffixLen(t.pending, thinkingCloseTag)
			r.WriteString(t.pending[:len(t.pending)-keep])
			t.pending = t.pending[len(t.pending)-keep:]
			break
		}
		// 闭标签前一行的换行属于排版，丢掉
		seg := strings.TrimSuffix(t.pending[:j], "\r\n")
		seg = strings.TrimSuffix(seg, "\n")
		r.WriteString(seg)
		t.pending = t.pending[j+skip:]
		t.in = false
		t.closedNow = true
		t.pending = strings.TrimLeft(t.pending, "\r\n")
		t.justClosed = t.pending == ""
		continue
	}

	outR := r.String()
	if t.deferred {
		switch {
		case t.in && t.closedNow:
			// 同一段里开了又闭（罕见），直接放行
			outR = t.buf.String() + outR
			t.buf.Reset()
		case t.in:
			t.buf.WriteString(outR)
			outR = ""
			if t.buf.Len() > maxDeferredThinking {
				// 攒太久了还没闭合，直接改判正文，别让客户端干等
				t.overflow = true
				t.in = false
			}
		case t.closedNow:
			outR = t.buf.String() + outR
			t.buf.Reset()
		}
	}
	t.closedNow = false
	if t.overflow {
		// 超限后缓冲内容作为正文下发一次
		if s := t.buf.String(); s != "" {
			c.WriteString(s)
			t.buf.Reset()
		}
	}
	return outR, c.String()
}

// CloseUnclosed 在流结束/收到 finish_reason 时调用：如果思考块始终没闭合，
// 把攒着的内容当作正文吐出来，保证答案不会丢在 reasoning 里。
func (t *ThinkingSplitter) CloseUnclosed() string {
	if !t.in && !t.overflow {
		return ""
	}
	buf := t.buf.String()
	t.buf.Reset()
	t.in = false
	t.overflow = false
	return buf
}

// InThinking 报告当前是否还卡在未闭合的思考块里。
func (t *ThinkingSplitter) InThinking() bool { return t.in }

// Flush 把残留的「像标签前缀」的尾巴吐出来（流结束时调用）。
func (t *ThinkingSplitter) Flush() string {
	tail := t.pending
	t.pending = ""
	return tail
}

// findOpenTag 找开标签。上游常只吐 "<thinking" 就接正文（没有 ">"），
// 这种裸标签只在回合开头且后面确实还有正文时才算，避免误伤正常文本。
func findOpenTag(s string, atStart bool) (idx, skip int) {
	lower := strings.ToLower(s)
	i := strings.Index(lower, thinkingOpenTag)
	if i < 0 {
		return -1, 0
	}
	j := i + len(thinkingOpenTag)
	for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
		j++
	}
	bracket := j < len(s) && s[j] == '>'
	if bracket {
		j++
	}
	// 带 ">" 的标签在任何位置都认；裸标签（缺 ">"）只认回合开头且紧贴起点、
	// 且后面确实还有正文的那一个，否则正文里的 "<thinking 这词" 会被误判。
	if !bracket && (i > 0 || !atStart || j >= len(s)) {
		return -1, 0
	}
	return i, j - i
}

// findCloseTag 找闭标签，同样容忍缺 ">"。
func findCloseTag(s string) (idx, skip int) {
	lower := strings.ToLower(s)
	i := strings.Index(lower, thinkingCloseTag)
	if i < 0 {
		return -1, 0
	}
	j := i + len(thinkingCloseTag)
	for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
		j++
	}
	if j < len(s) && s[j] == '>' {
		j++
	} else if j >= len(s) {
		// 裸闭标签停在缓冲区末尾：可能下一个字节就是 ">"，先压住别急着结束
		return -1, 0
	}
	return i, j - i
}

// partialSuffixLen 返回 s 末尾与 tag 前缀重合的最大长度（含完整 tag）。
func partialSuffixLen(s, tag string) int {
	// 完整标签也要压住：裸标签（缺 ">"）后面可能紧跟正文，
	// 得等下一个字节来判断到底是不是标签。
	max := len(tag)
	if len(s) < max {
		max = len(s)
	}
	for k := max; k > 0; k-- {
		if strings.HasSuffix(s, tag[:k]) {
			return k
		}
	}
	return 0
}

// RewriteChatChunk 改写一条 SSE data 行：
// 正文里出现思考标签时，拆成「reasoning_content 帧 + 正文帧」。
// 返回 nil 表示这行不需要改写（原样透传）；返回空切片表示这行整帧丢弃。
func RewriteChatChunk(line []byte, sp *ThinkingSplitter) [][]byte {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return nil
	}
	payload := bytes.TrimSpace(line[len("data:"):])
	if len(payload) == 0 || payload[0] != '{' {
		return nil
	}
	var chunk map[string]any
	if err := json.Unmarshal(payload, &chunk); err != nil {
		return nil
	}
	choices, ok := chunk["choices"].([]any)
	if !ok || len(choices) == 0 {
		return nil
	}
	var out [][]byte
	changed := false
	for _, rawChoice := range choices {
		choice, ok := rawChoice.(map[string]any)
		if !ok {
			continue
		}
		delta, ok := choice["delta"].(map[string]any)
		if !ok {
			continue
		}
		text, _ := delta["content"].(string)
		if text == "" {
			continue
		}
		reasoning, rest := sp.Feed(text)
		if reasoning == "" && rest == text {
			continue
		}
		changed = true
		if reasoning != "" {
			out = append(out, rewriteChoice(chunk, choice, delta, map[string]any{"reasoning_content": reasoning}))
		}
		if rest != "" {
			out = append(out, rewriteChoice(chunk, choice, delta, map[string]any{"content": rest}))
		}
	}
	if !changed {
		return nil
	}
	if out == nil {
		return [][]byte{} // 整帧都是标签：丢掉，别把标签漏给客户端
	}
	return out
}

// SSEErrorMessage 取 SSE data 帧里的上游错误消息。
// 兼容 OpenAI `{"error":{"message":...}}`、Responses/Anthropic `type=error` 和
// 顶层 `{"type":"error","message":...}`；正常 choices 帧返回空串。
func SSEErrorMessage(payload []byte) string {
	p := bytes.TrimSpace(payload)
	if len(p) == 0 || p[0] != '{' {
		return ""
	}
	var probe struct {
		Type    string          `json:"type"`
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(p, &probe) != nil {
		return ""
	}
	if len(probe.Error) > 0 {
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(probe.Error, &e) == nil && strings.TrimSpace(e.Message) != "" {
			return strings.TrimSpace(e.Message)
		}
		var s string
		if json.Unmarshal(probe.Error, &s) == nil && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if strings.EqualFold(strings.TrimSpace(probe.Type), "error") && strings.TrimSpace(probe.Message) != "" {
		return strings.TrimSpace(probe.Message)
	}
	return ""
}

// SSEPayload 取出 "data:" 后面的内容。
func SSEPayload(line []byte) ([]byte, bool) {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return nil, false
	}
	return bytes.TrimSpace(line[len("data:"):]), true
}

// IsTerminalPayload 判断这一帧是不是收尾（finish_reason 已给出或 [DONE]）。
func IsTerminalPayload(payload []byte) bool {
	p := bytes.TrimSpace(payload)
	if len(p) == 0 {
		return false
	}
	if bytes.Equal(p, []byte("[DONE]")) {
		return true
	}
	// 别用字节匹配：上游 JSON 冒号后可能带空格（`"finish_reason": "stop"`）
	var v struct {
		Choices []struct {
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(p, &v); err != nil {
		return false
	}
	for _, c := range v.Choices {
		if c.FinishReason != nil {
			return true
		}
	}
	return false
}

// FlushThinkingFrame 构造一条只带正文的 data 帧（用于思考块没闭合时的兜底）。
func FlushThinkingFrame(text string) []byte {
	if text == "" {
		return nil
	}
	b, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"content": text},
		}},
	})
	if err != nil {
		return nil
	}
	var buf bytes.Buffer
	buf.WriteString("data: ")
	buf.Write(b)
	buf.WriteString("\n")
	return buf.Bytes()
}

// rewriteChoice 复制一份 chunk，只替换这一条 choice 的 delta 内容。
func rewriteChoice(chunk map[string]any, choice map[string]any, oldDelta, patch map[string]any) []byte {
	newDelta := make(map[string]any, len(oldDelta))
	for k, v := range oldDelta {
		if k == "reasoning_content" || k == "content" {
			continue
		}
		newDelta[k] = v
	}
	for k, v := range patch {
		newDelta[k] = v
	}
	newChoice := make(map[string]any, len(choice))
	for k, v := range choice {
		newChoice[k] = v
	}
	newChoice["delta"] = newDelta
	newChunk := make(map[string]any, len(chunk))
	for k, v := range chunk {
		newChunk[k] = v
	}
	newChunk["choices"] = []any{newChoice}
	b, err := json.Marshal(newChunk)
	if err != nil {
		return nil
	}
	var buf bytes.Buffer
	buf.WriteString("data: ")
	buf.Write(b)
	buf.WriteString("\n")
	return buf.Bytes()
}

// RewriteChatBody 改写非流式 JSON 响应体：把 message/delta 里正文中的思考标签
// 拆到 reasoning_content。没闭合的思考块不拆（原样保留正文），没有标签返回 nil。
func RewriteChatBody(body []byte) []byte {
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	choices, ok := root["choices"].([]any)
	if !ok || len(choices) == 0 {
		return nil
	}
	changed := false
	for _, rawChoice := range choices {
		choice, ok := rawChoice.(map[string]any)
		if !ok {
			continue
		}
		for _, field := range []string{"message", "delta"} {
			msg, ok := choice[field].(map[string]any)
			if !ok {
				continue
			}
			text, _ := msg["content"].(string)
			if text == "" {
				continue
			}
			reasoning, rest, closed := SplitThinkingTextChecked(text)
			if reasoning == "" && rest == text {
				continue
			}
			if !closed {
				// 没有闭合标签：不拆思考，但把漏出来的开标签剥掉，正文原样保留
				changed = true
				msg["content"] = rest + reasoning
				continue
			}
			changed = true
			msg["content"] = rest
			if reasoning != "" {
				if prev, _ := msg["reasoning_content"].(string); prev != "" {
					reasoning = prev + reasoning
				}
				msg["reasoning_content"] = reasoning
			}
		}
	}
	if !changed {
		return nil
	}
	out, err := json.Marshal(root)
	if err != nil {
		return nil
	}
	return out
}
