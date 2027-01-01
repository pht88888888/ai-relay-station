package relay

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"relay/internal/app"
)

// ClientPool 按「连接参数签名」缓存 HTTP 客户端，渠道配置变了才会重建。
type ClientPool struct {
	mu      sync.RWMutex
	clients map[string]*http.Client
}

func NewClientPool() *ClientPool {
	return &ClientPool{clients: map[string]*http.Client{}}
}

func (p *ClientPool) Get(ch *app.ChannelRuntime) (*http.Client, error) {
	sig := fmt.Sprintf("%d|%s|%d|%d", ch.Ch.ID, ch.Setting.Proxy, ch.Setting.H2Shards, ch.Setting.TimeoutSeconds)
	p.mu.RLock()
	c := p.clients[sig]
	p.mu.RUnlock()
	if c != nil {
		return c, nil
	}
	c, err := buildClient(ch)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.clients[sig] = c
	p.mu.Unlock()
	return c, nil
}

// H2PingSeconds 超过这个空闲时间没有收到任何帧就发 PING 探活；0 表示关闭。
// 丢包环境下这是把「半死连接」尽快剔除的关键：没有探活时只能等响应头超时（默认 300s）。
var H2PingSeconds = 15

// H2PingTimeout PING 没回应的等待上限，超时即关闭连接重连。
var H2PingTimeout = 15

func init() {
	if v := strings.TrimSpace(os.Getenv("RELAY_H2_PING_SECONDS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			H2PingSeconds = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("RELAY_H2_PING_TIMEOUT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			H2PingTimeout = n
		}
	}
}

func buildClient(ch *app.ChannelRuntime) (*http.Client, error) {
	shards := ch.Setting.H2Shards
	if shards <= 0 {
		shards = 1
	}
	if shards > 4 {
		// 分片是为了绕开单条 h2 连接的队头阻塞，不是越多越好：
		// 每条分片都是独立的 TCP+TLS，过量只增加握手与 fd 开销。
		shards = 4
	}
	timeout := ch.Setting.TimeoutSeconds
	if timeout <= 0 {
		timeout = 300
	}

	makeTransport := func() (*http.Transport, error) {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		tr := &http.Transport{
			DialContext:           dialer.DialContext,
			MaxIdleConns:          max(1, 256/shards),
			MaxIdleConnsPerHost:   max(1, 64/shards),
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			ForceAttemptHTTP2:     true,
			ResponseHeaderTimeout: time.Duration(timeout) * time.Second,
		}
		if H2PingSeconds > 0 {
			tr.HTTP2 = &http.HTTP2Config{
				SendPingTimeout: time.Duration(H2PingSeconds) * time.Second,
				PingTimeout:     time.Duration(H2PingTimeout) * time.Second,
			}
		}
		if ch.Setting.Proxy != "" {
			u, err := url.Parse(ch.Setting.Proxy)
			if err != nil {
				return nil, fmt.Errorf("代理地址非法: %w", err)
			}
			tr.Proxy = http.ProxyURL(u)
		}
		return tr, nil
	}

	if shards == 1 {
		tr, err := makeTransport()
		if err != nil {
			return nil, err
		}
		return &http.Client{Transport: tr, Timeout: 0}, nil
	}

	// 多条 h2 连接分摊请求：单条 h2 连接的多路复用会出现队头阻塞，
	// 尤其在上游丢包时，一条卡住的连接会拖慢共享它的所有请求。
	sharded := &shardedTransport{shards: make([]*http.Transport, 0, shards)}
	for i := 0; i < shards; i++ {
		tr, err := makeTransport()
		if err != nil {
			return nil, err
		}
		sharded.shards = append(sharded.shards, tr)
	}
	return &http.Client{Transport: sharded, Timeout: 0}, nil
}

// shardedTransport 按轮询把请求分到 N 个独立 transport（各自维持自己的 h2 连接）。
type shardedTransport struct {
	shards []*http.Transport
	ctr    atomic.Uint32
}

func (s *shardedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(s.shards) == 0 {
		return nil, fmt.Errorf("no transport shard")
	}
	i := int(s.ctr.Add(1)-1) % len(s.shards)
	return s.shards[i].RoundTrip(req)
}

func (s *shardedTransport) CloseIdleConnections() {
	for _, tr := range s.shards {
		tr.CloseIdleConnections()
	}
}

// UpstreamURL 拼出上游完整地址。
func UpstreamURL(baseURL, path string) string {
	baseURL = strings.TrimRight(baseURL, "/")
	path = "/" + strings.TrimLeft(path, "/")
	if strings.HasSuffix(baseURL, "/v1") {
		return baseURL + strings.TrimPrefix(path, "/v1")
	}
	return baseURL + path
}


// gzipThreshold 请求体超过此大小才 gzip 压缩后发上游。
// 长上下文 JSON 压缩率 5-10 倍，上传包数骤减，丢包重传对首字的影响随之缩小。
// 2026-12-27 实测 bingshan/zhenghui/claudex 三家上游均接受 Content-Encoding: gzip。
const gzipThreshold = 64 * 1024

// maybeGzip 大请求体压缩，返回（body, 是否压缩）。压缩失败或不划算则原样返回。
func maybeGzip(body []byte) ([]byte, bool) {
	if len(body) < gzipThreshold {
		return body, false
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return body, false
	}
	if _, err := zw.Write(body); err != nil {
		return body, false
	}
	if err := zw.Close(); err != nil {
		return body, false
	}
	if buf.Len() >= len(body) {
		return body, false
	}
	return buf.Bytes(), true
}

// NewRequest 构造转发到上游的请求。
func NewRequest(ctx context.Context, ch *app.ChannelRuntime, path string, body []byte) (*http.Request, error) {
	u := UpstreamURL(ch.BaseURL, path)
	body, gz := maybeGzip(body)
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if gz {
		req.Header.Set("Content-Encoding", "gzip")
	}
	req.Header.Set("Authorization", "Bearer "+ch.Ch.APIKey)
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.Header.Set("User-Agent", "relay/1.0")
	return req, nil
}

// NewAnthropicRequest 构造发往 Anthropic 协议上游的请求（/v1/messages）。
// 认证是 x-api-key，不是 Authorization；anthropic-version 必须带。
func NewAnthropicRequest(ctx context.Context, ch *app.ChannelRuntime, path string, body []byte) (*http.Request, error) {
	u := UpstreamURL(ch.BaseURL, path)
	body, gz := maybeGzip(body)
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if gz {
		req.Header.Set("Content-Encoding", "gzip")
	}
	req.Header.Set("x-api-key", ch.Ch.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.Header.Set("User-Agent", "relay/1.0")
	return req, nil
}

// NewRawRequest 构造原样转发到上游的请求（图片编辑/变体这类 multipart 请求）。
// 调用方负责给出原始 Content-Type（含 boundary），这里不做 JSON 化。
func NewRawRequest(ctx context.Context, ch *app.ChannelRuntime, path, contentType string, body []byte) (*http.Request, error) {
	u := UpstreamURL(ch.BaseURL, path)
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, rdr)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+ch.Ch.APIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "relay/1.0")
	return req, nil
}

// ---------- SSE 透传 ----------

// UsageSink 收上游流里出现的 usage 对象（可能多次出现，取最后一次）。
type UsageSink struct {
	PromptTokens     int64
	CompletionTokens int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	// Anthropic 的 1 小时缓存写入是 CacheWriteTokens 的子集，单独计费。
	CacheWrite1hTokens int64
	Found              bool
	SawContent         bool      // 流里出现过正文（content / text_delta / 工具调用）
	FirstAt            time.Time // 第一条 data 到达客户端的时刻
	// StripUsageChunk 为 true 时，把「只有 usage、没有 choices」的结尾帧丢掉不转发。
	// 服务端自己补的 include_usage 会用这个标志，避免客户端看到多出来的帧。
	StripUsageChunk bool
	// Terminated 表示上游已经发过结束帧（[DONE] / finish_reason）。
	// 没有结束帧就 EOF/超时说明被掐断，客户端需要知道这不是完整答案。
	Terminated   bool
	finishReason string
}

// SSEFallback 生成一段补正文用的 SSE 字节。
// sawTerminator 表示上游已经发过结束帧（[DONE] / finish_reason），fallback 不必再造结束帧。
type SSEFallback func(sawTerminator bool) ([]byte, error)

// usageOnlyData 判断一行 SSE 是否只带 usage、没有 choices（include_usage 的收尾帧）。
func usageOnlyData(line []byte) bool {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return false
	}
	p := bytes.TrimSpace(line[len("data:"):])
	if len(p) == 0 || bytes.Equal(p, []byte("[DONE]")) {
		return false
	}
	var v struct {
		Usage   json.RawMessage   `json:"usage"`
		Choices []json.RawMessage `json:"choices"`
	}
	if json.Unmarshal(p, &v) != nil {
		return false
	}
	if len(v.Usage) == 0 || string(v.Usage) == "null" {
		return false
	}
	return len(v.Choices) == 0
}

// CopySSE 把上游的流按行透传给客户端，同时从 data 行里抽取 usage。
// fallback 非 nil 时：收尾段（finish / usage / [DONE]）会先缓冲，等整条流读完；
// 若全程没有任何正文，就先写入 fallback 生成的正文再放行收尾段，避免客户端
// 拿到「有流没正文」的空回合。
// 返回写入客户端的字节数。
func CopySSE(dst http.ResponseWriter, src io.Reader, sink *UsageSink, fallback SSEFallback) (int64, error) {
	return CopySSEFilter(dst, src, sink, fallback, nil)
}

// LineFilter 改写一条上游 SSE 行；返回 nil 表示原样透传，
// 返回多条时按 SSE 事件边界（空行）分隔写出。
type LineFilter func(line []byte) [][]byte

// CopySSEFilter 同 CopySSE，但允许对 data 行做改写（例如把正文里的
// <thinking> 段搬进 reasoning_content）。
func CopySSEFilter(dst http.ResponseWriter, src io.Reader, sink *UsageSink, fallback SSEFallback, filter LineFilter) (int64, error) {
	flusher, _ := dst.(http.Flusher)
	br := bufio.NewReaderSize(src, 32*1024)
	var written int64
	var tail [][]byte
	tailMode, terminated := false, false
	// 客户端断开后不再写，但继续把上游流读完：只有读完才能拿到 usage，
	// 否则上游已经扣了钱、我们却按 0 计费（用户中途取消时尤其常见）。
	dead := false
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		}
	}
	write := func(b []byte) error {
		if dead {
			return nil
		}
		n, werr := dst.Write(b)
		written += int64(n)
		flush()
		if werr != nil {
			dead = true
			return nil
		}
		return nil
	}
	for {
		line, err := br.ReadBytes('\n')
		// 上游被掐断时 ReadBytes 会把「没换行的半行」连同错误一起返回；
		// 这种半截 JSON 绝不能当 SSE 帧发给客户端，否则 SDK 会报
		// "malformed server-sent event JSON"。整行（有换行符）才转发。
		if err != nil && len(line) > 0 && line[len(line)-1] != '\n' {
			line = nil
		}
		if len(line) > 0 {
			if sink != nil && isTerminalSSELine(line) {
				sink.Terminated = true
			}
			if fallback != nil && !tailMode && isTerminalSSELine(line) {
				tailMode, terminated = true, true
			}
			if tailMode {
				tail = append(tail, line)
			} else if sink != nil && sink.StripUsageChunk && usageOnlyData(line) {
				// 只带 usage 的收尾帧不转发给客户端，但仍要扫进 sink 用于计费。
			} else if filter != nil && !tailMode && writeFiltered(write, filter, line) {
				// 已按改写后的帧写出，不再写原始行。
			} else if werr := write(line); werr != nil {
				return written, werr
			}
			if sink != nil && bytes.HasPrefix(line, []byte("data:")) {
				if sink.FirstAt.IsZero() {
					sink.FirstAt = time.Now()
				}
				sink.scan(line)
				if lineHasContent(line) {
					sink.SawContent = true
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return written, err
		}
	}
	if fallback != nil && sink != nil && !sink.SawContent {
		extra, ferr := fallback(terminated)
		if ferr != nil {
			return written, ferr
		}
		if len(extra) > 0 {
			if werr := write(extra); werr != nil {
				return written, werr
			}
		}
	}
	for _, line := range tail {
		if sink != nil && sink.StripUsageChunk && usageOnlyData(line) {
			continue
		}
		if werr := write(line); werr != nil {
			return written, werr
		}
	}
	return written, nil
}

// writeFiltered 用 filter 改写一行并写出。返回 false 表示不需要改写。
// 多条输出之间补一个空行，保证每条都是独立的 SSE 事件。
func writeFiltered(write func([]byte) error, filter LineFilter, line []byte) bool {
	lines := filter(line)
	if lines == nil {
		return false
	}
	for i, l := range lines {
		if i > 0 {
			if err := write([]byte("\n")); err != nil {
				return true
			}
		}
		if err := write(l); err != nil {
			return true
		}
	}
	return true
}

// isTerminalSSELine 判断是不是收尾段（finish_reason 已给出，或 [DONE]）。
func isTerminalSSELine(line []byte) bool {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return false
	}
	payload := bytes.TrimSpace(line[len("data:"):])
	if len(payload) == 0 {
		return false
	}
	if bytes.Equal(payload, []byte("[DONE]")) {
		return true
	}
	return bytes.Contains(payload, []byte(`"finish_reason":"`))
}

// lineHasContent 判断 data 行里有没有正文（OpenAI content / Anthropic text_delta / 工具调用）。
// reasoning_content 不算正文：只有思考没有回答同样是空回合。
// LineHasContent 判断一帧 SSE 是否带正文/思考/工具调用（空 role 帧不算）。
func LineHasContent(line []byte) bool { return lineHasContent(line) }

func lineHasContent(line []byte) bool {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return false
	}
	payload := bytes.TrimSpace(line[len("data:"):])
	if len(payload) == 0 || payload[0] != '{' {
		return false
	}
	// 结构化解，别用字节匹配：上游 JSON 里冒号后面可能带空格（`"content": "x"`），
	// 字节匹配会漏判，进而把正常的流当成空回合、注入兜底内容。
	var v struct {
		Choices []struct {
			Delta struct {
				Content   string            `json:"content"`
				Reasoning string            `json:"reasoning_content"`
				ToolCalls []json.RawMessage `json:"tool_calls"`
			} `json:"delta"`
			Text string `json:"text"`
		} `json:"choices"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	}
	if err := json.Unmarshal(payload, &v); err != nil {
		return false
	}
	for _, c := range v.Choices {
		if c.Delta.Content != "" || c.Text != "" || len(c.Delta.ToolCalls) > 0 {
			return true
		}
	}
	if v.Delta.Type == "text_delta" && v.Delta.Text != "" {
		return true
	}
	return false
}

func (u *UsageSink) scan(line []byte) {
	payload := bytes.TrimSpace(line[len("data:"):])
	if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return
	}
	// 快筛：不含 usage/finish_reason 的行直接跳过，避免反序列化开销。
	hasUsage := bytes.Contains(payload, []byte(`"usage"`))
	hasFinish := bytes.Contains(payload, []byte(`"finish_reason"`))
	if !hasUsage && !hasFinish {
		return
	}
	var probe struct {
		Choices []struct {
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage   *usageJSON `json:"usage"`
		Message *struct {
			Usage *usageJSON `json:"usage"`
		} `json:"message"` // Anthropic message_start
	}
	if err := json.Unmarshal(payload, &probe); err != nil {
		return
	}
	if probe.Message != nil && probe.Message.Usage != nil {
		u.applyUsage(probe.Message.Usage)
	}
	for _, c := range probe.Choices {
		if c.FinishReason != nil && *c.FinishReason != "" {
			u.finishReason = *c.FinishReason
		}
	}
	if probe.Usage != nil {
		u.applyUsage(probe.Usage)
	}
}

type usageJSON struct {
	InputTokens         int64 `json:"input_tokens"`  // Anthropic
	OutputTokens        int64 `json:"output_tokens"` // Anthropic
	PromptTokens        int64 `json:"prompt_tokens"`
	CompletionTokens    int64 `json:"completion_tokens"`
	TotalTokens         int64 `json:"total_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	// DeepSeek 原生字段（官方和 zg 的 1017 渠道只给这两个，不给 prompt_tokens_details）：
	// 之前只读 OpenAI 的 cached_tokens，导致缓存命中被当新输入计费、日志显示 0 缓存。
	PromptCacheHitTokens  int64 `json:"prompt_cache_hit_tokens"`
	PromptCacheMissTokens int64 `json:"prompt_cache_miss_tokens"`
	CacheReadInputTokens  int64 `json:"cache_read_input_tokens"`
	CacheCreationTokens   int64 `json:"cache_creation_input_tokens"`
	// Anthropic 的缓存写入明细；1h 写入单价高于默认 5m，必须分开计费。
	CacheCreation *struct {
		Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
		Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (u *UsageSink) applyUsage(x *usageJSON) {
	u.Found = true
	// 合并而不是覆盖：Anthropic 的 message_start 只给 input，message_delta 只给 output；
	// OpenAI 的部分上游也只在最后一块带 usage。
	if x.PromptTokens > 0 {
		u.PromptTokens = x.PromptTokens
	}
	if x.CompletionTokens > 0 {
		u.CompletionTokens = x.CompletionTokens
	}
	if x.InputTokens > 0 {
		u.PromptTokens = x.InputTokens
	}
	if x.OutputTokens > 0 {
		u.CompletionTokens = x.OutputTokens
	}
	if x.PromptTokensDetails != nil && x.PromptTokensDetails.CachedTokens > u.CacheReadTokens {
		u.CacheReadTokens = x.PromptTokensDetails.CachedTokens
	}
	if x.PromptCacheHitTokens > u.CacheReadTokens {
		u.CacheReadTokens = x.PromptCacheHitTokens
	}
	if x.CacheReadInputTokens > u.CacheReadTokens {
		u.CacheReadTokens = x.CacheReadInputTokens
	}
	if x.CacheCreationTokens > 0 {
		u.CacheWriteTokens = x.CacheCreationTokens
	}
	if x.CacheCreation != nil {
		u.CacheWrite1hTokens = x.CacheCreation.Ephemeral1hInputTokens
		if x.CacheCreationTokens <= 0 {
			u.CacheWriteTokens = x.CacheCreation.Ephemeral5mInputTokens + x.CacheCreation.Ephemeral1hInputTokens
		}
	}
}

// ParseUsageFromBody 解析非流式响应里的 usage。
func ParseUsageFromBody(body []byte) (*UsageSink, []byte, error) {
	var probe struct {
		Usage *usageJSON `json:"usage"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return nil, body, err
	}
	sink := &UsageSink{}
	if probe.Usage != nil {
		sink.applyUsage(probe.Usage)
	}
	return sink, body, nil
}

// CopyRaw 非流式原样回写。
func CopyRaw(dst http.ResponseWriter, src io.Reader) (int64, []byte, error) {
	body, err := io.ReadAll(src)
	if err != nil {
		return 0, nil, err
	}
	n, werr := dst.Write(body)
	return int64(n), body, werr
}

// ErrBody 读上游错误体（限长）。
func ErrBody(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 4096))
	return strings.TrimSpace(string(b))
}
