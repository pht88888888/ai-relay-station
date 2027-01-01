package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"relay/internal/adapters"
	"relay/internal/billing"
	"relay/internal/relay"
	"relay/internal/router"
	"relay/internal/store"
)

// deltaWatcher 包一层 Writer，记录第一段正文增量到达的时间（首字延迟）。
type deltaWatcher struct {
	w       http.ResponseWriter
	firstAt time.Time
}

func (d *deltaWatcher) Header() http.Header { return d.w.Header() }

func (d *deltaWatcher) WriteHeader(code int) { d.w.WriteHeader(code) }

func (d *deltaWatcher) Flush() {
	if f, ok := d.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (d *deltaWatcher) Write(p []byte) (int, error) {
	if d.firstAt.IsZero() && (bytes.Contains(p, []byte(`"text_delta"`)) || bytes.Contains(p, []byte(`"input_json_delta"`))) {
		d.firstAt = time.Now()
	}
	return d.w.Write(p)
}

// HandleMessages 处理 Anthropic Messages API（Claude Code 等客户端）。
func (s *Server) HandleMessages(w http.ResponseWriter, r *http.Request) {
	rc := Req(r.Context())
	body, err := readBody(r)
	if err != nil {
		anthErr(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败")
		return
	}
	var probe struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		anthErr(w, http.StatusBadRequest, "invalid_request_error", "请求体不是合法 JSON")
		return
	}
	if probe.Model == "" {
		anthErr(w, http.StatusBadRequest, "invalid_request_error", "缺少 model 字段")
		return
	}
	// Anthropic 原生服务端搜索（web_search_20250305）：上游不支持，用站内搜索能力接管。
	if s.tryAnthropicServerSearch(w, r, rc, body, probe.Model) {
		return
	}
	if !s.modelAllowed(rc, probe.Model) {
		anthErr(w, http.StatusForbidden, "permission_error", modelForbiddenMessage(rc, probe.Model))
		return
	}
	if imageOnlyModel(s.App.Snap(), probe.Model) {
		anthErr(w, http.StatusBadRequest, "invalid_request_error", imageOnlyHint(probe.Model, "/v1/messages"))
		return
	}

	start := time.Now()
	tried := map[int64]bool{}
	sameRetried := map[int64]bool{}
	var retrySame *router.Candidate
	maxRetry := int(snapInt(s, "relay.max_retry", 2)) + 1
	var lastErr string

	seed := conversationSeed(parseBodyMap(body), r.Header)
	stickyKey := stickyKeyFor(rc.Token.ID, probe.Model, seed)
	s.configureSticky()
	committed := false
	commitSSE := func() {
		if committed || !probe.Stream {
			return
		}
		beginSSE(w)
		committed = true
	}
	upCtx, upCancel := s.upstreamContext(r)
	defer upCancel()
	backoff := s.retryBackoff()

	for attempt := 0; attempt < maxRetry; attempt++ {
		var cand router.Candidate
		if retrySame != nil {
			cand = *retrySame
			retrySame = nil
		} else {
			cands := s.pickCandidates(rc, probe.Model, tried, stickyKey)
			if len(cands) == 0 {
				if msg, retired := s.retiredGroupMsg(rc.Group); retired {
					if committed {
						sseError(w, msg, true)
					} else {
						anthErr(w, http.StatusForbidden, "permission_error", msg)
					}
					return
				}
				if !s.groupSupportsModel(rc.Group, probe.Model) {
					msg := "该分组不支持模型「" + probe.Model + "」，可用模型见 /v1/models"
					if committed {
						sseError(w, msg, true)
					} else {
						anthErr(w, http.StatusNotFound, "not_found_error", msg)
					}
					return
				}
				if lastErr == "" {
					lastErr = "没有可用渠道"
				}
				break
			}
			cand = cands[0]
		}

		// 上游本身就是 Anthropic 协议（type=anthropic）：原生透传，
		// 不要转成 OpenAI 再发，否则上游会以 cross_protocol_conversion_disabled 拒绝。
		if cand.Ch.Ch.Type == "anthropic" {
			if probe.Stream {
				commitSSE()
			}
			ok, retry := s.relayAnthropicNative(upCtx, w, rc, &cand, probe.Model, probe.Stream, body, start)
			if ok {
				s.App.MarkSuccess(cand.Ch.Ch.ID)
				if stickyKey != "" {
					s.sticky.set(stickyKey, cand.Ch.Ch.ID)
				}
				return
			}
			tried[cand.Ch.Ch.ID] = true
			if !retry {
				return
			}
			continue
		}

		oaBody, err := adapters.AnthropicToOpenAI(body, cand.UpstreamModel)
		if err != nil {
			anthErr(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		var parsed map[string]any
		_ = json.Unmarshal(oaBody, &parsed)
		oaBase := s.patchBody(parsed, oaBody, cand.Ch, cand.UpstreamModel)
		oaBody, injected := s.withCacheKey(rc, parsed, oaBase, cand.Ch, probe.Model)
		var oaPlain []byte
		if injected {
			oaPlain = oaBase
		}
		if probe.Stream {
			// 确保上游回 usage
			oaBody = forceStreamUsage(oaBody)
		}

		client, err := s.Pool.Get(cand.Ch)
		if err != nil {
			lastErr = err.Error()
			tried[cand.Ch.Ch.ID] = true
			continue
		}
		attCtx, attCancel, guard := relay.NewIdleGuard(upCtx, 0)
		if probe.Stream {
			attCtx, attCancel, guard = relay.NewIdleGuard(upCtx, s.idleTimeoutFor(cand.Ch))
			commitSSE()
		}
		var ka *sseKeepAlive
		if probe.Stream {
			ka = startSSEKeepAlive(w, 15*time.Second, keepAliveAnthropic)
		}
		resp, err := s.doUpstreamWithHeaders(attCtx, client, cand.Ch, "/v1/chat/completions", oaBody, oaPlain, r.Header)
		ka.Stop()
		if err != nil {
			attCancel()
			guard.Stop()
			lastErr = err.Error()
			s.App.MarkFailure(cand.Ch.Ch.ID)
			if !sameRetried[cand.Ch.Ch.ID] && attempt < maxRetry-1 {
				sameRetried[cand.Ch.Ch.ID] = true
				if backoff > 0 {
					time.Sleep(backoff)
				}
				retrySame = &cand
				continue
			}
			tried[cand.Ch.Ch.ID] = true
			continue
		}
		if guard.Expired() {
			lastErr = "上游首包超时"
		}
		if resp.StatusCode >= 400 {
			errText := relay.ErrBody(resp.Body)
			resp.Body.Close()
			attCancel()
			guard.Stop()
			lastErr = errText
			if resp.StatusCode == 429 {
				s.App.CoolDown(cand.Ch.Ch.ID, clampCooldown(parseRetryAfter(resp.Header)))
				tried[cand.Ch.Ch.ID] = true
				continue
			}
			if resp.StatusCode >= 500 {
				s.App.MarkFailure(cand.Ch.Ch.ID)
				tried[cand.Ch.Ch.ID] = true
				continue
			}

			if isModelMissing(errText) && attempt < maxRetry-1 {
				s.App.MarkFailure(cand.Ch.Ch.ID)
				tried[cand.Ch.Ch.ID] = true
				if s.hasOtherCandidate(rc, probe.Model, tried) {
					continue
				}
			}
			s.settle(rc, &cand, probe.Model, probe.Stream, billing.Usage{}, 0, start, store.LogStatusError, errText)
			anthErr(w, resp.StatusCode, "api_error", publicErrText(errText, resp.StatusCode))
			return
		}
		s.App.MarkSuccess(cand.Ch.Ch.ID)
		if stickyKey != "" {
			s.sticky.set(stickyKey, cand.Ch.Ch.ID)
		}
		resp.Body = guard.Wrap(resp.Body)

		if probe.Stream && strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
			s.streamAnthropic(w, resp, rc, &cand, probe.Model, start)
			return
		}

		oaRaw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		resp.Body.Close()
		if err != nil {
			lastErr = "读取上游响应失败"
			s.App.MarkFailure(cand.Ch.Ch.ID)
			tried[cand.Ch.Ch.ID] = true
			continue
		}
		if !cand.Ch.Setting.DisableThinking {
			if nb := relay.RewriteChatBody(oaRaw); nb != nil {
				oaRaw = nb
			}
		}
		anthBody, err := adapters.AnthropicNonStream(oaRaw, probe.Model)
		if err != nil {
			lastErr = "转换响应失败"
			s.App.MarkFailure(cand.Ch.Ch.ID)
			tried[cand.Ch.Ch.ID] = true
			continue
		}
		sink, _, _ := relay.ParseUsageFromBody(oaRaw)
		usage := billing.Usage{PromptTokens: sink.PromptTokens, CompletionTokens: sink.CompletionTokens,
			CacheReadTokens: sink.CacheReadTokens}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(anthBody)
		s.settle(rc, &cand, probe.Model, false, usage, 0, start, store.LogStatusSuccess, "")
		return
	}

	if stickyKey != "" {
		s.sticky.del(stickyKey)
	}
	s.settle(rc, nil, probe.Model, probe.Stream, billing.Usage{}, 0, start, store.LogStatusError, lastErr)
	if committed {
		sseError(w, publicErrText(lastErr, 502), true)
		return
	}
	anthErr(w, http.StatusBadGateway, "api_error", publicErrText(lastErr, 502))
}

// requiresAdaptiveThinking 标记只接受 adaptive thinking 的上游模型。
// 这些模型会拒绝旧版的 thinking.type=enabled/disabled；客户端仍按旧协议发送时，
// 网关在转发前做兼容改写，避免让用户改客户端。
func requiresAdaptiveThinking(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	switch m {
	case "claude-sonnet-5-6", "claude-sonnet-5.6", "claude-opus-5-5", "claude-opus-5.5":
		return true
	}
	return false
}

// normalizeAdaptiveThinking 把旧版 thinking 参数改写为上游接受的形态：
//   - disabled：直接删掉，这些模型不接受显式关闭；
//   - enabled：改成 adaptive 并去掉 budget_tokens；
//   - adaptive：仅去掉 budget_tokens（该模型不支持）。
//
// display、output_config 等其余字段原样保留。
func normalizeAdaptiveThinking(body map[string]any, model string) {
	if !requiresAdaptiveThinking(model) {
		return
	}
	raw, ok := body["thinking"]
	if !ok {
		return
	}
	thinking, ok := raw.(map[string]any)
	if !ok {
		delete(body, "thinking")
		return
	}
	typ, _ := thinking["type"].(string)
	switch typ {
	case "disabled":
		delete(body, "thinking")
	case "enabled":
		thinking["type"] = "adaptive"
		delete(thinking, "budget_tokens")
	case "adaptive":
		delete(thinking, "budget_tokens")
	default:
		// 未知类型不要原样透给只认 adaptive 的上游。
		delete(body, "thinking")
	}
}

// relayAnthropicNative 把 /v1/messages 请求原样转发给 Anthropic 协议上游。
// 返回 (是否已写回客户端, 是否值得换渠道重试)。
func (s *Server) relayAnthropicNative(ctx context.Context, w http.ResponseWriter, rc *ReqCtx, cand *router.Candidate,
	model string, stream bool, body []byte, start time.Time) (bool, bool) {

	// 改 model 字段（可能经过 model_mapping 变成上游模型名），并按需兼容
	// Sonnet 5.6 / Opus 5.5 的 adaptive thinking 要求；其余字段保持原样。
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		anthErr(w, http.StatusBadRequest, "invalid_request_error", "请求体不是合法 JSON")
		return true, false
	}
	m["model"] = cand.UpstreamModel
	normalizeAdaptiveThinking(m, cand.UpstreamModel)
	nb, err := json.Marshal(m)
	if err != nil {
		anthErr(w, http.StatusInternalServerError, "api_error", "序列化请求失败")
		return true, false
	}

	upReq, err := relay.NewAnthropicRequest(ctx, cand.Ch, "/v1/messages", nb)
	if err != nil {
		return false, true
	}
	client, err := s.Pool.Get(cand.Ch)
	if err != nil {
		s.App.MarkFailure(cand.Ch.Ch.ID)
		return false, true
	}
	resp, err := client.Do(upReq)
	if err != nil {
		s.App.MarkFailure(cand.Ch.Ch.ID)
		return false, true
	}

	if resp.StatusCode >= 400 {
		errText := relay.ErrBody(resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 500 || resp.StatusCode == 429 {
			s.App.MarkFailure(cand.Ch.Ch.ID)
			return false, true
		}
		s.settle(rc, cand, model, stream, billing.Usage{}, 0, start, store.LogStatusError, errText)
		anthErr(w, resp.StatusCode, "api_error", publicErrText(errText, resp.StatusCode))
		return true, false
	}
	s.App.MarkSuccess(cand.Ch.Ch.ID)

	// 流式：按行透传上游 SSE，顺带抽 usage。
	if stream && strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		sink := &relay.UsageSink{}
		dw := &deltaWatcher{w: w}
		_, _ = relay.CopySSE(dw, resp.Body, sink, nil)
		var frt int64
		if !dw.firstAt.IsZero() {
			frt = dw.firstAt.Sub(start).Milliseconds()
		}
		s.settle(rc, cand, model, true, billing.Usage{
			PromptTokens:       sink.PromptTokens,
			CompletionTokens:   sink.CompletionTokens,
			CacheReadTokens:    sink.CacheReadTokens,
			CacheWriteTokens:   sink.CacheWriteTokens,
			CacheWrite1hTokens: sink.CacheWrite1hTokens,
		}, frt, start, store.LogStatusSuccess, "")
		return true, false
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	resp.Body.Close()
	if err != nil {
		s.App.MarkFailure(cand.Ch.Ch.ID)
		return false, true
	}
	sink, _, _ := relay.ParseUsageFromBody(raw)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
	s.settle(rc, cand, model, false, billing.Usage{
		PromptTokens:       sink.PromptTokens,
		CompletionTokens:   sink.CompletionTokens,
		CacheReadTokens:    sink.CacheReadTokens,
		CacheWriteTokens:   sink.CacheWriteTokens,
		CacheWrite1hTokens: sink.CacheWrite1hTokens,
	}, 0, start, store.LogStatusSuccess, "")
	return true, false
}

func (s *Server) streamAnthropic(w http.ResponseWriter, resp *http.Response, rc *ReqCtx,
	cand *router.Candidate, model string, start time.Time) {
	defer resp.Body.Close()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		}
	}
	tr := adapters.NewAnthropicStream(w, flush, model, "msg_"+rc.RequestID)
	firstAt := time.Time{}
	// 正文里混进 <thinking>…</thinking> 的渠道，先搬到 reasoning_content，
	// 再由适配器转成 Anthropic 的 thinking 块。
	var sp *relay.ThinkingSplitter
	if !cand.Ch.Setting.DisableThinking {
		sp = relay.NewDeferredThinkingSplitter()
	}

	br := bufio.NewReaderSize(resp.Body, 32*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimRight(line, "\r\n")
			if bytes.HasPrefix(trimmed, []byte("data:")) {
				payload := bytes.TrimSpace(trimmed[len("data:"):])
				if !bytes.Equal(payload, []byte("[DONE]")) && len(payload) > 0 {
					if firstAt.IsZero() && bytes.Contains(payload, []byte(`"delta"`)) {
						firstAt = time.Now()
					}
					parts := [][]byte{payload}
					if sp != nil {
						if lines := relay.RewriteChatChunk(append([]byte("data: "), payload...), sp); lines != nil {
							parts = parts[:0]
							for _, ln := range lines {
								if p := bytes.TrimSpace(bytes.TrimPrefix(ln, []byte("data:"))); len(p) > 0 {
									parts = append(parts, p)
								}
							}
						} else if relay.IsTerminalPayload(payload) {
							if txt := sp.CloseUnclosed(); txt != "" {
								if f := relay.FlushThinkingFrame(txt); f != nil {
									if p := bytes.TrimSpace(bytes.TrimPrefix(f, []byte("data:"))); len(p) > 0 {
										parts = append([][]byte{p}, parts...)
									}
								}
							}
						}
					}
					stop := false
					for _, p := range parts {
						if herr := tr.Handle(p); herr != nil {
							stop = true
							break
						}
					}
					if stop {
						break
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	_ = tr.Finish()

	in, out := tr.Usage()
	cr, cw := tr.CacheUsage()
	usage := billing.Usage{PromptTokens: in, CompletionTokens: out, CacheReadTokens: cr, CacheWriteTokens: cw}
	var frt int64
	if !firstAt.IsZero() {
		frt = firstAt.Sub(start).Milliseconds()
	}
	s.settle(rc, cand, model, true, usage, frt, start, store.LogStatusSuccess, "")
}

// forceStreamUsage 给上游补 stream_options.include_usage。
func forceStreamUsage(body []byte) []byte {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	if _, ok := m["stream_options"]; ok {
		return body
	}
	m["stream_options"] = map[string]any{"include_usage": true}
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}

// anthErr 输出 Anthropic 形状的错误。
func anthErr(w http.ResponseWriter, status int, typ, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":  "error",
		"error": map[string]any{"type": typ, "message": msg},
	})
}

// HandleCountTokens 粗略估算 token 数（Anthropic 兼容）。
func (s *Server) HandleCountTokens(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		anthErr(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败")
		return
	}
	estimate := int64(len(body) / 4)
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": estimate})
}
