package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"relay/internal/app"
	"relay/internal/relay"
	"strings"
)

// cacheKeyEligible 判断这条请求是否值得自动补 prompt_cache_key。
//
// 现在对所有 OpenAI 协议渠道生效：账号池渠道（GPT/DeepSeek/Gemini 各路转售）
// 都按 key 做账号粘性，没有 key 就会在不同账号间漂移，各自的 prompt cache 互不可见。
// Anthropic 协议渠道不注入——它用 cache_control 表达缓存，多出来的字段反而可能被拒。
// 渠道可以在 setting 里写 {"cache_key":"off"} 单独关闭。
func cacheKeyEligible(ch *app.ChannelRuntime, blocked bool) bool {
	if ch == nil || ch.Ch == nil || ch.Ch.Type != "openai" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(ch.Setting.CacheKey)) {
	case "off", "false", "0", "no", "disable", "disabled":
		return false
	}
	return !blocked
}

// conversationFingerprint 由「令牌 + 模型」派生稳定指纹。
//
// 早先把对话头部（system prompt）也算进指纹，但 agent 的系统提示常带时间、环境、
// 工具清单等易变内容，每轮一变指纹就变；上游（bingshan 等池子）按 prompt_cache_key
// 选账号，指纹一变就换号，缓存整段作废（实测同一会话在账号 27/50 之间来回跳）。
// 账号粘性的优先级高于「不同对话分开」，所以这里只留令牌 + 模型。
func conversationFingerprint(tokenID int64, model string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		"relay-cache-v2",
		itoa64(tokenID),
		model,
	}, "\x00")))
	return "rl-" + hex.EncodeToString(sum[:8])
}

// withCacheKey 客户端没带 prompt_cache_key 时，补一个稳定的 key。
// 直接往原始 JSON 末尾插字段，保持其余字节不变（避免重新序列化改变 token 序列，反而打掉缓存）。
func (s *Server) withCacheKey(rc *ReqCtx, parsed map[string]any, raw []byte, ch *app.ChannelRuntime, model string) ([]byte, bool) {
	if rc == nil || rc.Token == nil || ch == nil || ch.Ch == nil {
		return raw, false
	}
	if _, ok := parsed["prompt_cache_key"]; ok {
		return raw, false
	}
	_, blocked := s.keyBlocked.Load(ch.Ch.ID)
	if !cacheKeyEligible(ch, blocked) {
		return raw, false
	}
	key := conversationFingerprint(rc.Token.ID, model)
	out := injectStringField(raw, "prompt_cache_key", key)
	if len(out) == len(raw) {
		return raw, false
	}
	slog.Debug("注入 prompt_cache_key", "key", key, "token", rc.Token.ID, "model", model, "channel", ch.Ch.ID)
	return out, true
}

// doUpstream 发上游请求；若自动补的 prompt_cache_key 让上游 400（个别 OpenAI 兼容实现
// 会对未知字段报错），去掉该字段重试一次，并记住该渠道以后不再注水。
func (s *Server) doUpstream(ctx context.Context, client *http.Client, ch *app.ChannelRuntime, path string, body, plain []byte) (*http.Response, error) {
	return s.doUpstreamWithHeaders(ctx, client, ch, path, body, plain, nil)
}

// doUpstreamWithHeaders 同 doUpstream，额外把客户端的会话类请求头透传给上游
//（session_id / thread_id / x-codex-* 等），这是上游账号池维持会话粘性的前提。
func (s *Server) doUpstreamWithHeaders(ctx context.Context, client *http.Client, ch *app.ChannelRuntime,
	path string, body, plain []byte, clientHeader http.Header) (*http.Response, error) {
	upReq, err := relay.NewRequest(ctx, ch, path, body)
	if err != nil {
		return nil, err
	}
	applyPassHeaders(upReq.Header, clientHeader, ch.Ch != nil && ch.Ch.Type == "anthropic")
	resp, err := client.Do(upReq)
	if err != nil || plain == nil || resp.StatusCode != 400 {
		return resp, err
	}
	// 4xx 不计费也不影响熔断，重试一次成本很低；plain 也 400 的话把它的响应原样返回。
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	retryReq, err := relay.NewRequest(ctx, ch, path, plain)
	if err != nil {
		return nil, err
	}
	applyPassHeaders(retryReq.Header, clientHeader, ch.Ch != nil && ch.Ch.Type == "anthropic")
	resp2, err := client.Do(retryReq)
	if err != nil {
		return nil, err
	}
	if resp2.StatusCode < 400 {
		s.keyBlocked.Store(ch.Ch.ID, true)
		slog.Info("该渠道不接受 prompt_cache_key，已对该渠道停用", "channel", ch.Ch.ID, "name", ch.Ch.Name)
	}
	return resp2, nil
}

// injectStringField 在顶层 JSON 对象末尾插入一个字符串字段，其余字节原样保留。
func injectStringField(raw []byte, name, val string) []byte {
	if strings.Contains(string(raw), `"`+name+`"`) {
		return raw
	}
	i := len(raw) - 1
	for i > 0 {
		switch raw[i] {
		case ' ', '\n', '\r', '\t':
			i--
			continue
		}
		break
	}
	if i <= 0 || raw[i] != '}' {
		return raw
	}
	body := strings.TrimSpace(string(raw[:i]))
	out := make([]byte, 0, len(raw)+len(name)+len(val)+8)
	out = append(out, raw[:i]...)
	if body != "" && body != "{" {
		out = append(out, ',')
	}
	out = append(out, '"')
	out = append(out, name...)
	out = append(out, '"', ':', '"')
	out = append(out, val...)
	out = append(out, '"')
	out = append(out, raw[i:]...)
	return out
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
