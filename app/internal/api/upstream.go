package api

import (
	"context"
	"net/http"
	"relay/internal/app"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- 上游请求上下文与超时 ----------

// upstreamContext 给一次上游请求派生上下文：客户端断开后不立即取消，
// 而是留出 drain 时间把流读完，这样还能拿到 usage 正常计费
// （否则上游已经扣费、我们按 0 记，用户中途取消就没收入）。
func (s *Server) upstreamContext(r *http.Request) (context.Context, context.CancelFunc) {
	drainSec := snapInt(s, "relay.drain_seconds", 180)
	if drainSec <= 0 {
		drainSec = 180
	}
	// 总时限与排空窗口分开：长推理（如 max effort）一次可能超过 3 分钟，
	// 过去 180s 的总 deadline 会把正常的长回答从中间掐断（客户端看到半截 SSE）。
	// 默认给 15 分钟总时限；客户端断开后仍只多排空 drain_seconds。
	timeoutSec := snapInt(s, "relay.upstream_timeout_seconds", 900)
	if timeoutSec < drainSec {
		timeoutSec = drainSec
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Duration(timeoutSec)*time.Second)
	go func() {
		select {
		case <-r.Context().Done():
			t := time.NewTimer(time.Duration(drainSec) * time.Second)
			defer t.Stop()
			select {
			case <-t.C:
				cancel()
			case <-ctx.Done():
			}
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// streamIdleTimeout 是流式请求的「空闲超时」：上游在这么久内没有任何字节就断开重试。
func (s *Server) streamIdleTimeout() time.Duration {
	sec := snapInt(s, "relay.stream_idle_seconds", 180)
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}

// idleTimeoutFor 是单个渠道的空闲守卫时长：渠道设置了 timeout_seconds 就用它，
// 否则回落到全局 relay.stream_idle_seconds。慢思考的模型（Kimi 等）可以单独放大。
func (s *Server) idleTimeoutFor(ch *app.ChannelRuntime) time.Duration {
	if ch != nil && ch.Ch != nil && ch.Setting.TimeoutSeconds > 0 {
		return time.Duration(ch.Setting.TimeoutSeconds) * time.Second
	}
	return s.streamIdleTimeout()
}

// firstContentTimeout 是「上游响应头已到、却迟迟不吐正文」的容忍时限：
// 渠道设置里给了 first_content_timeout_seconds 就用它，否则用全局
// relay.first_content_timeout_seconds（默认 0=关闭这道保护，慢思考渠道会被误判）。
// 只给「已知会先发 role 帧再挂住」的渠道单独开：渠道设置 first_content_timeout_seconds。
func (s *Server) firstContentTimeout(ch *app.ChannelRuntime) time.Duration {
	sec := int64(0)
	if ch != nil && ch.Ch != nil && ch.Setting.FirstContentSeconds > 0 {
		sec = int64(ch.Setting.FirstContentSeconds)
	} else {
		sec = snapInt(s, "relay.first_content_timeout_seconds", 0)
	}
	if sec <= 0 {
		return 0
	}
	if sec < 5 {
		sec = 5
	}
	if sec > 300 {
		sec = 300
	}
	return time.Duration(sec) * time.Second
}

// firstByteTimeout 是「上游响应头已到、正文一个字都没有」的容忍时限。
// 超时后网关把这条渠道判失败、立刻换下一条（此时还没往客户端写正文，
// 所以对用户是无感的）。0 表示不启用该保护。
func (s *Server) firstByteTimeout() time.Duration {
	sec := snapInt(s, "relay.first_byte_timeout_seconds", 30)
	if sec <= 0 {
		return 0
	}
	if sec < 5 {
		sec = 5
	}
	if sec > 300 {
		sec = 300
	}
	return time.Duration(sec) * time.Second
}

// retryBackoff 是换渠道/重试前的退避时间（避免上游一抖动就瞬时空转）。
func (s *Server) retryBackoff() time.Duration {
	ms := snapInt(s, "relay.retry_backoff_ms", 300)
	if ms <= 0 {
		return 0
	}
	if ms > 5000 {
		ms = 5000
	}
	return time.Duration(ms) * time.Millisecond
}

// ---------- 429 / 限流冷却 ----------

// parseRetryAfter 从上游响应头里解析「多久之后可以再试」。
// 覆盖 OpenAI 的 retry-after / x-ratelimit-reset-*，以及 Anthropic 的同类头。
func parseRetryAfter(h http.Header) time.Duration {
	if h == nil {
		return 0
	}
	for _, k := range []string{"Retry-After", "retry-after"} {
		if v := strings.TrimSpace(h.Get(k)); v != "" {
			if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
				return time.Duration(secs) * time.Second
			}
			if t, err := http.ParseTime(v); err == nil {
				if d := time.Until(t); d > 0 {
					return d
				}
			}
		}
	}
	// x-ratelimit-reset-requests: 12ms / 1s / 6m0s
	for k, vs := range h {
		lk := strings.ToLower(k)
		if !strings.Contains(lk, "ratelimit-reset") {
			continue
		}
		for _, v := range vs {
			if d, err := time.ParseDuration(strings.TrimSpace(v)); err == nil && d > 0 {
				return d
			}
		}
	}
	return 0
}

// clampCooldown 把上游给的冷却时间压到合理区间：太短没意义，太长会把好渠道挂死。
func clampCooldown(d time.Duration) time.Duration {
	if d <= 0 {
		return 60 * time.Second
	}
	if d < time.Second {
		return time.Second
	}
	if d > 5*time.Minute {
		return 5 * time.Minute
	}
	return d
}

// ---------- 客户端头透传 ----------

// 这些头与会话粘性/prompt cache 亲和相关，必须透传给上游，否则上游账号池
// 会把同一会话散到不同账号，缓存命中率会从 90%+ 掉到 10% 左右。
var sessionHeaderNames = []string{
	"session_id", "session-id", "thread_id", "thread-id",
	"conversation_id", "conversation-id", "x-session-affinity",
	"originator", "x-app",
}

// applyPassHeaders 把客户端的会话类头复制到上游请求上（不改 Authorization）。
func applyPassHeaders(dst, src http.Header, anthropic bool) {
	if dst == nil || src == nil {
		return
	}
	for _, name := range sessionHeaderNames {
		if vs := src.Values(name); len(vs) > 0 {
			dst[http.CanonicalHeaderKey(name)] = append([]string(nil), vs...)
		}
	}
	for k, vs := range src {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-codex-") || strings.HasPrefix(lk, "x-stainless-") {
			dst[http.CanonicalHeaderKey(k)] = append([]string(nil), vs...)
			continue
		}
		if anthropic && (lk == "anthropic-beta" || lk == "anthropic-version") {
			dst[http.CanonicalHeaderKey(k)] = append([]string(nil), vs...)
		}
	}
}

// ---------- SSE 写入串行化与保活 ----------

// sseWriter 让 keepalive 心跳与正文写入共用一个锁，避免并发写坏 SSE 帧。
type sseWriter struct {
	http.ResponseWriter
	mu *sync.Mutex
}

func newSSEWriter(w http.ResponseWriter) (*sseWriter, *sync.Mutex) {
	mu := &sync.Mutex{}
	return &sseWriter{ResponseWriter: w, mu: mu}, mu
}

func (w *sseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ResponseWriter.Write(p)
}

func (w *sseWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap 让 http.ResponseController 之类能拿到底层 writer。
func (w *sseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// sseKeepAlive 在等待上游首字节期间定时发注释帧，避免 nginx/CF 因空闲断流。
type sseKeepAlive struct {
	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

func startSSEKeepAlive(w http.ResponseWriter, interval time.Duration, payload []byte) *sseKeepAlive {
	k := &sseKeepAlive{stopCh: make(chan struct{}), doneCh: make(chan struct{})}
	if interval <= 0 {
		close(k.doneCh)
		return k
	}
	go func() {
		defer close(k.doneCh)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-k.stopCh:
				return
			case <-t.C:
				if _, err := w.Write(payload); err != nil {
					return
				}
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
		}
	}()
	return k
}

func (k *sseKeepAlive) Stop() {
	if k == nil {
		return
	}
	k.stopOnce.Do(func() { close(k.stopCh) })
	<-k.doneCh
}

// beginSSE 提前把 SSE 响应头写出去（这样等待首字期间才能发心跳）。
func beginSSE(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// sseError 在流已经开始（头已发出）后的错误：只能补一个 error 帧，不能再改状态码。
func sseError(w http.ResponseWriter, msg string, anthropic bool) {
	if anthropic {
		_, _ = w.Write([]byte(`event: error
data: {"type":"error","error":{"type":"upstream_error","message":` + jsonQuote(msg) + `}}

`))
		return
	}
	_, _ = w.Write([]byte(`data: {"error":{"type":"upstream_error","message":` + jsonQuote(msg) + `}}

data: [DONE]

`))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func jsonQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// keepAlivePayload 是等待首字时发的注释帧，SSE 客户端会忽略。
var (
	keepAliveOpenAI    = []byte(": keep-alive\n\n")
	keepAliveAnthropic = []byte("event: ping\ndata: {\"type\":\"ping\"}\n\n")
)
