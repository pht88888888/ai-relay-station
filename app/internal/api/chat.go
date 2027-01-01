package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"relay/internal/adapters"
	"relay/internal/app"
	"relay/internal/billing"
	"relay/internal/relay"
	"relay/internal/router"
	"relay/internal/store"
)

const maxBodyBytes = 64 << 20 // 64MB

func readBody(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	return io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
}

// retiredGroupMsg 判断请求所用分组是否已经停用（快照里没有任何启用渠道服务它）。
// 停用时返回引导文案，让用户回官网改令牌分组，而不是只看到“上游暂时不可用”。
func (s *Server) retiredGroupMsg(group string) (string, bool) {
	const site = "https://api.jiuling.cloud"
	if snap := s.App.Snap(); snap != nil {
		for _, ch := range snap.Channels {
			if ch.Ch.Status == store.ChannelStatusEnabled && ch.GroupSet[group] {
				return "", false
			}
		}
	}
	return "API Key 所在分组「" + group + "」已停用，请登录官网 " + site + " → 令牌，把分组改成可用分组（如「0.8折DeepSeek」）后重试", true
}

// groupSupportsModel 判断分组下是否有任何渠道声明支持该模型（不看启停/熔断）。
// 用来区分「分组压根没这个模型」（应回 404）和「模型有但渠道全挂了」（才是 502）。
func (s *Server) groupSupportsModel(group, model string) bool {
	snap := s.App.Snap()
	if snap == nil {
		return true
	}
	for _, ch := range snap.Channels {
		if !ch.GroupSet[group] {
			continue
		}
		if ch.ModelSet[model] {
			return true
		}
		if ch.Ch.ModelMapping != "" {
			var m map[string]string
			if err := json.Unmarshal([]byte(ch.Ch.ModelMapping), &m); err == nil {
				if _, ok := m[model]; ok {
					return true
				}
			}
		}
	}
	return false
}

// routerModels 返回当前令牌可用模型（含 model_limits 过滤）。
func routerModels(s *Server, rc *ReqCtx) []string {
	all := router.AvailableModels(s.App, rc.Group)
	allow := map[string]bool{}
	limited := rc.Token != nil && rc.Token.ModelLimits != ""
	if limited {
		for _, m := range strings.Split(rc.Token.ModelLimits, ",") {
			if m = strings.TrimSpace(m); m != "" {
				allow[m] = true
			}
		}
	}
	out := all[:0]
	for _, m := range all {
		if limited && !allow[m] {
			continue
		}
		if accountModelBlocked(rc.User, m) {
			continue
		}
		out = append(out, m)
	}
	return dropLegacyModelAliases(out)
}

// legacyModelAliases 是 DeepSeek 官方文档里已经合并到新名的旧模型名。
// 同一个分组里新旧名都能路由时，列表只保留新名，避免「2 个模型」写出 3 行。
var legacyModelAliases = map[string]string{
	"deepseek-v4.1-flash": "deepseek-flash",
	"deepseek-v4-flash":   "deepseek-flash",
}

func dropLegacyModelAliases(names []string) []string {
	present := make(map[string]bool, len(names))
	for _, n := range names {
		present[n] = true
	}
	out := names[:0]
	for _, n := range names {
		if canon, ok := legacyModelAliases[n]; ok && present[canon] {
			continue
		}
		out = append(out, n)
	}
	return out
}

// HandleChatCompletions 处理 OpenAI 兼容的对话补全。
func (s *Server) HandleChatCompletions(w http.ResponseWriter, r *http.Request) {
	rc := Req(r.Context())
	if rc == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "缺少请求上下文")
		return
	}

	body, err := readBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败: "+err.Error())
		return
	}

	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求体不是合法 JSON")
		return
	}
	model, _ := parsed["model"].(string)
	if model == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "缺少 model 字段")
		return
	}
	if !s.modelAllowed(rc, model) {
		writeErr(w, http.StatusForbidden, "model_forbidden", modelForbiddenMessage(rc, model))
		return
	}
	if imageOnlyModel(s.App.Snap(), model) {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", imageOnlyHint(model, "/v1/chat/completions"))
		return
	}
	stream, _ := parsed["stream"].(bool)
	if !stream {
		// 有些客户端把 stream 放成字符串
		if v, ok := parsed["stream"].(string); ok && v == "true" {
			stream = true
		}
	}

	start := time.Now()
	maxRetry := int(snapInt(s, "relay.max_retry", 2)) + 1
	tried := map[int64]bool{}
	sameRetried := map[int64]bool{}
	var retrySame *router.Candidate
	var lastErr string

	// 会话粘性：同一会话尽量固定在一条渠道上，保住上游 prompt cache。
	seed := conversationSeed(parsed, r.Header)
	stickyKey := stickyKeyFor(rc.Token.ID, model, seed)
	s.configureSticky()

	// 流式请求提前把 SSE 头写出去，这样等上游首字时才有资格发心跳，
	// 避免 nginx / Cloudflare 因长时间没有字节而断流。
	committed := false
	commitSSE := func() {
		if committed || !stream {
			return
		}
		beginSSE(w)
		committed = true
	}

	// 客户端断开后不立刻掐上游：留 drain 窗口把流读完，拿到 usage 才能正常计费。
	upCtx, upCancel := s.upstreamContext(r)
	defer upCancel()

	backoff := s.retryBackoff()

	for attempt := 0; attempt < maxRetry; attempt++ {
		var cand router.Candidate
		if retrySame != nil {
			cand = *retrySame
			retrySame = nil
		} else {
			cands := s.pickCandidates(rc, model, tried, stickyKey)
			if len(cands) == 0 {
				if msg, retired := s.retiredGroupMsg(rc.Group); retired {
					if committed {
						sseError(w, msg, false)
					} else {
						writeErr(w, http.StatusForbidden, "group_disabled", msg)
					}
					return
				}
				if !s.groupSupportsModel(rc.Group, model) {
					msg := "该分组不支持模型「" + model + "」，可用模型见 /v1/models"
					if committed {
						sseError(w, msg, false)
					} else {
						writeErr(w, http.StatusNotFound, "model_not_found", msg)
					}
					return
				}
				if lastErr == "" {
					lastErr = "该分组下没有可用渠道"
				}
				break
			}
			cand = cands[0]
		}

		isResp := strings.EqualFold(strings.TrimSpace(cand.Ch.Setting.Protocol), "responses")
		forceStream := cand.Ch.Setting.ForceStream && !stream && !isResp
		baseBody := s.patchBody(parsed, body, cand.Ch, cand.UpstreamModel)
		// 某些上游只有流式请求才返回正确的 usage/cache；非流式客户端也改发流式，
		// 网关收完再聚合成非流式响应。
		if forceStream {
			if nb, changed := withStreamTrue(baseBody); changed {
				baseBody = nb
			}
		}
		// 服务端自己补 include_usage：上游不回 usage 时旧逻辑只能用字节估算，
		// 补上以后按上游真实用量计费，客户端没主动要就把这一帧过滤掉。
		selfUsage := false
		if stream || forceStream {
			if nb, added := withStreamUsage(baseBody); added {
				baseBody, selfUsage = nb, true
			}
		}
		// 客户端没带 prompt_cache_key 时补一个稳定 key：上游多为账号池，没有 key 会被分散到
		// 不同账号，各自的 prompt cache 互不可见（实测命中率 10% vs 96%）。
		sendBody, injected := s.withCacheKey(rc, parsed, baseBody, cand.Ch, model)
		var plainBody []byte
		if injected {
			plainBody = baseBody
		}

		// 原生 Responses 渠道：请求按 responses 协议发出去，prompt_cache_key 才能透传。
		upstreamPath := "/v1/chat/completions"
		if isResp {
			rb, cerr := adapters.OpenAIToResponses(sendBody, cand.UpstreamModel)
			if cerr != nil {
				lastErr = cerr.Error()
				tried[cand.Ch.Ch.ID] = true
				continue
			}
			sendBody = rb
			if len(plainBody) > 0 {
				if pb, perr := adapters.OpenAIToResponses(plainBody, cand.UpstreamModel); perr == nil {
					plainBody = pb
				}
			}
			upstreamPath = "/v1/responses"
		}

		client, err := s.Pool.Get(cand.Ch)
		if err != nil {
			lastErr = err.Error()
			tried[cand.Ch.Ch.ID] = true
			continue
		}

		// 每次尝试独立一份可取消上下文 + 空闲守卫：上游吐了响应头之后挂住不动，
		// 只有空闲守卫能发现（ResponseHeaderTimeout 管不到这种情况）。
		attCtx, attCancel, guard := relay.NewIdleGuard(upCtx, s.idleTimeoutFor(cand.Ch))
		if stream {
			commitSSE()
		}
		var ka *sseKeepAlive
		if stream {
			payload := keepAliveOpenAI
			if cand.Ch.Ch.Type == "anthropic" {
				payload = keepAliveAnthropic
			}
			ka = startSSEKeepAlive(w, 15*time.Second, payload)
		}

		resp, err := s.doUpstreamWithHeaders(attCtx, client, cand.Ch, upstreamPath, sendBody, plainBody, r.Header)
		ka.Stop()
		if err != nil {
			attCancel()
			guard.Stop()
			lastErr = err.Error()
			clientGone := r.Context().Err() != nil
			if !clientGone {
				s.App.MarkFailure(cand.Ch.Ch.ID)
			}
			// 网络类瞬时错误先在原渠道重试一次：直接换渠道会丢掉 prompt cache 亲和，
			// 而且丢一个包就摘渠道会让整组跟着抖。
			if !clientGone && !sameRetried[cand.Ch.Ch.ID] && attempt < maxRetry-1 {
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

		// 上游返回错误且尚未向客户端写正文 → 可以换渠道重试
		if resp.StatusCode >= 400 {
			errText := relay.ErrBody(resp.Body)
			resp.Body.Close()
			attCancel()
			guard.Stop()
			lastErr = errText
			if resp.StatusCode == 429 {
				// 429 优先按上游给的 reset 时间冷却，别一律 60 秒盲等。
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
				// 「这条渠道没这个模型」不是请求的问题：换渠道再试，别把 404 甩给用户。
				s.App.MarkFailure(cand.Ch.Ch.ID)
				tried[cand.Ch.Ch.ID] = true
				if s.hasOtherCandidate(rc, model, tried) {
					continue
				}
			}
			// 4xx 是请求本身的问题，直接回给客户端
			s.settle(rc, &cand, model, stream, billing.Usage{}, 0, start, store.LogStatusError,
				"upstream "+itoa(resp.StatusCode)+": "+errText)
			if committed {
				sseError(w, publicErrText(errText, resp.StatusCode), false)
				return
			}
			writeErr(w, resp.StatusCode, "upstream_error", publicErrText(errText, resp.StatusCode))
			return
		}

		s.App.MarkSuccess(cand.Ch.Ch.ID)
		if stickyKey != "" {
			s.sticky.set(stickyKey, cand.Ch.Ch.ID)
		}
		resp.Body = guard.Wrap(resp.Body)
		if isResp {
			retry, sameOK := s.relayResponses(w, resp, rc, cand, model, stream, start, len(sendBody), committed)
			if retry {
				s.Log.Warn("上游流无正文，重试", "req", rc.RequestID, "model", model, "channel", cand.Ch.Ch.Name, "same", sameOK)
				if sameOK && !sameRetried[cand.Ch.Ch.ID] && attempt < maxRetry-1 {
					sameRetried[cand.Ch.Ch.ID] = true
					if backoff > 0 {
						time.Sleep(backoff)
					}
					retrySame = &cand
					continue
				}
				s.App.MarkFailure(cand.Ch.Ch.ID)
				tried[cand.Ch.Ch.ID] = true
				lastErr = "上游流没有正文（已换渠道重试）"
				continue
			}
			return
		}
		var fatalErr string
		retry, sameOK := s.relayOK(w, resp, rc, cand, model, stream, start, len(sendBody), body, selfUsage, committed, &fatalErr)
		if fatalErr != "" {
			// 上游明确判「输入超过上下文窗口」，换渠道也不会好，别再重试或回落。
			if stickyKey != "" {
				s.sticky.del(stickyKey)
			}
			s.Log.Warn("上游返回上下文超限，终止重试", "req", rc.RequestID, "model", model, "channel", cand.Ch.Ch.Name, "error", fatalErr)
			s.settle(rc, &cand, model, stream, billing.Usage{}, 0, start, store.LogStatusError,
				"upstream SSE error: "+fatalErr)
			msg := publicErrText(fatalErr, http.StatusBadRequest)
			if committed {
				sseError(w, msg, false)
			} else {
				writeErr(w, http.StatusBadRequest, "upstream_error", msg)
			}
			return
		}
		if retry {
			// 还没给客户端写出内容。空流先在原渠道重试一次（偶发抖动、保缓存亲和），
			// 首字节超时则直接换渠道。
			if sameOK && !sameRetried[cand.Ch.Ch.ID] && attempt < maxRetry-1 {
				sameRetried[cand.Ch.Ch.ID] = true
				if backoff > 0 {
					time.Sleep(backoff)
				}
				retrySame = &cand
				continue
			}
			s.App.MarkFailure(cand.Ch.Ch.ID)
			tried[cand.Ch.Ch.ID] = true
			lastErr = "上游空响应（已换渠道重试）"
			continue
		}
		return
	}

	if stickyKey != "" {
		s.sticky.del(stickyKey)
	}
	s.settle(rc, nil, model, stream, billing.Usage{}, 0, start, store.LogStatusError, lastErr)
	if committed {
		sseError(w, publicErrText(lastErr, 502), false)
		return
	}
	writeErr(w, http.StatusBadGateway, "upstream_error", publicErrText(lastErr, 502))
}

// configureSticky 让管理端选项里的粘性 TTL 生效。
func (s *Server) configureSticky() {
	sec := snapInt(s, "relay.sticky_seconds", 3600)
	if sec < 0 {
		sec = 0
	}
	if s.sticky == nil {
		return
	}
	if s.sticky.stats().TTLSec == sec {
		return
	}
	if sec == 0 {
		s.sticky.configure(0, 0)
		return
	}
	s.sticky.configure(time.Duration(sec)*time.Second, 100_000)
}

// pickCandidates 选渠道：优先取会话粘性绑定，没有可用粘性再走正常选路。
func (s *Server) pickCandidates(rc *ReqCtx, model string, tried map[int64]bool, stickyKey string) []router.Candidate {
	if stickyKey != "" && len(tried) == 0 {
		if chID, ok := s.sticky.get(stickyKey); ok {
			if cand, ok := router.CandidateByID(s.App, rc.Group, model, chID); ok && !s.App.InCooldown(chID) {
				return []router.Candidate{cand}
			}
			s.sticky.del(stickyKey)
		}
	}
	return router.Pick(s.App, rc.Group, model, tried)
}

// captureResponseWriter 给 relay.CopySSEFilter 用作内存缓冲：只收字节，不写响应头。
type captureResponseWriter struct{ buf bytes.Buffer }

func (c *captureResponseWriter) Header() http.Header         { return http.Header{} }
func (c *captureResponseWriter) WriteHeader(int)             {}
func (c *captureResponseWriter) Write(p []byte) (int, error) { return c.buf.Write(p) }

// relaySSEAsJSON 收集上游 SSE，聚合成非流式 chat.completion 返回给客户端。
func (s *Server) relaySSEAsJSON(w http.ResponseWriter, resp *http.Response, rc *ReqCtx,
	cand router.Candidate, model string, start time.Time) (bool, bool) {
	sink := &relay.UsageSink{}
	var cap captureResponseWriter
	_, err := relay.CopySSEFilter(&cap, resp.Body, sink, nil, nil)
	if err != nil && !errors.Is(err, context.Canceled) {
		s.Log.Warn("上游流读中断", "req", rc.RequestID, "model", model, "err", err)
	}
	if !sink.Found {
		s.Log.Warn("上游流缺少 usage，按空流重试", "req", rc.RequestID, "model", model, "bytes", cap.buf.Len())
		return true, true
	}
	out, hasOutput, err := relay.AggregateChatSSE(cap.buf.Bytes(), model)
	if err != nil {
		s.Log.Warn("上游流聚合失败", "req", rc.RequestID, "model", model, "err", err)
		return true, true
	}
	if !hasOutput {
		s.Log.Warn("上游流没有正文，换渠道重试", "req", rc.RequestID, "model", model)
		return true, true
	}
	if !cand.Ch.Setting.DisableThinking {
		if nb := relay.RewriteChatBody(out); nb != nil {
			out = nb
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
	usage := billing.Usage{
		PromptTokens:       sink.PromptTokens,
		CompletionTokens:   sink.CompletionTokens,
		CacheReadTokens:    sink.CacheReadTokens,
		CacheWriteTokens:   sink.CacheWriteTokens,
		CacheWrite1hTokens: sink.CacheWrite1hTokens,
	}
	s.settle(rc, &cand, model, false, usage, 0, start, store.LogStatusSuccess, "")
	return false, false
}

// relayOK 把上游成功响应转给客户端。
// retry=true 表示这条渠道在「还没往客户端写任何正文」之前就废了（首字节超时/空包），
// 调用方可以换渠道重试，用户无感。
// sameOK=true 表示这种失败像是偶发（空流），值得先在原渠道重试一次再换渠道：
// 空流往往是上游一次性的抖动，换渠道反而丢缓存、还可能撞上另一条坏渠道。
func (s *Server) relayOK(w http.ResponseWriter, resp *http.Response, rc *ReqCtx, cand router.Candidate,
	model string, stream bool, start time.Time, reqBytes int, reqBody []byte, stripUsage bool, committed bool,
	fatalErr *string) (bool, bool) {
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	isSSE := strings.Contains(ct, "text/event-stream")

	// 非流式客户端遇到上游 SSE（force_stream 渠道）：这里收完整条流再聚合返回 JSON。
	if !stream && isSSE {
		return s.relaySSEAsJSON(w, resp, rc, cand, model, start)
	}

	if stream && isSSE {
		if !committed {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			w.Header().Set("X-Accel-Buffering", "no")
			w.WriteHeader(http.StatusOK)
		}

		sink := &relay.UsageSink{StripUsageChunk: stripUsage}
		// 上游有时用 200 SSE 帧回「上下文超限」（没有 choices，也没有 usage）。
		// 这种帧若按空流处理，会先写进客户端再重试/换渠道，最后只剩 context canceled。
		// 识别后吞掉该帧，交给调用方直接结束并返回明确的中文提示。
		var upstreamContextErr string
		// 首字节守卫：上游头回来了却一个字节不吐（特殊渠道卡死常见），
		// 30s 就判失败换渠道，别让用户干等 180s。
		startup := relay.NewStartupGuard(resp.Body, s.firstByteTimeout(), s.firstContentTimeout(cand.Ch))
		fbTool, fbArgs := pickFallbackTool(reqBody)
		// 兜底注入放在 CopySSE 内部完成，保证顺序在结束帧之前。
		// 有 usage 才补「继续」内容；连 usage 都没有说明上游啥也没干，直接报错。
		inject := func(sawTerm bool) ([]byte, error) {
			if !sink.Found {
				// 交给外层：还没写出内容，可以换渠道重试；真的没渠道了再报错。
				return nil, nil
			}
			return openAIEmptyFallback(rc.RequestID, model, fbTool, fbArgs)(sawTerm)
		}
		// 正文里混进 <thinking>…</thinking> 的渠道（bingshan DeepSeek 非官方等），
		// 在网关这里搬进 reasoning_content，客户端才认得是思考而不是正文。
		// 渠道可用 disable_thinking_filter 单独关掉。
		var filter relay.LineFilter
		if !cand.Ch.Setting.DisableThinking {
			sp := relay.NewDeferredThinkingSplitter()
			filter = func(line []byte) [][]byte {
				if out := relay.RewriteChatChunk(line, sp); out != nil {
					return out
				}
				if payload, ok := relay.SSEPayload(line); ok && relay.IsTerminalPayload(payload) {
					if txt := sp.CloseUnclosed(); txt != "" {
						// 思考块始终没闭合：整段当正文吐出去，别让答案消失
						return [][]byte{relay.FlushThinkingFrame(txt)}
					}
				}
				return nil
			}
		}
		// 包一层：收到第一帧正文就拆掉内容时钟；其余交给原来的人类可读过滤器。
		lineFilter := func(line []byte) [][]byte {
			if !sink.SawContent && !sink.Found {
				if payload, ok := relay.SSEPayload(line); ok {
					if msg := relay.SSEErrorMessage(payload); msg != "" && isContextWindowErr(msg) {
						upstreamContextErr = msg
						return [][]byte{} // 吞掉错误帧，别在决定重试后还把它透给客户端
					}
				}
			}
			if !startup.SawContent() && relay.LineHasContent(line) {
				startup.DisarmContent()
			}
			if filter != nil {
				return filter(line)
			}
			return nil
		}
		written, err := relay.CopySSEFilter(w, startup, sink, inject, lineFilter)
		startup.Stop()
		if startup.Expired() && !sink.SawContent && !sink.Found {
			// 内容一个字都没写出去（最多一帧 role），换渠道对用户无感。
			s.Log.Warn("上游首字节超时，换渠道重试", "req", rc.RequestID, "model", model, "channel", cand.Ch.Ch.Name)
			s.App.MarkFailure(cand.Ch.Ch.ID)
			return true, false
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			s.Log.Warn("stream copy interrupted", "req", rc.RequestID, "err", err)
		}
		usage := billing.Usage{
			PromptTokens:       sink.PromptTokens,
			CompletionTokens:   sink.CompletionTokens,
			CacheReadTokens:    sink.CacheReadTokens,
			CacheWriteTokens:   sink.CacheWriteTokens,
			CacheWrite1hTokens: sink.CacheWrite1hTokens,
		}
		var frt int64
		if !sink.FirstAt.IsZero() {
			frt = sink.FirstAt.Sub(start).Milliseconds()
		}
		if !sink.SawContent && !sink.Found {
			if upstreamContextErr != "" {
				if fatalErr != nil {
					*fatalErr = upstreamContextErr
				}
				return false, false
			}
			{
				// 空流（最多写了 role 帧）：换渠道重试。
				s.Log.Warn("上游返回空流，先原渠道重试一次", "req", rc.RequestID, "model", model, "channel", cand.Ch.Ch.Name, "bytes", written)
				return true, true
			}
			// 上游空流：没正文也没用量，判失败、不计费。
			s.Log.Warn("上游返回空流（无正文、无 usage），已判失败且不计费", "req", rc.RequestID, "model", model, "bytes", written)
			s.settle(rc, &cand, model, true, billing.Usage{}, 0, start, store.LogStatusError,
				"上游返回空流（无正文、无 usage），未计费")
			return false, false
		}
		if !sink.SawContent {
			s.Log.Warn("上游流没有正文，已注入兜底内容", "req", rc.RequestID, "model", model, "tool", fbTool)
		} else if !sink.Found {
			if !sink.Terminated {
				// 有正文但既没结束帧也没有 usage：上游中途断流。
				// 不重新伪造结束帧，让客户端识别为流中断并重试。
				s.Log.Warn("上游流中途断开（无结束帧、无 usage）", "req", rc.RequestID, "model", model, "channel", cand.Ch.Ch.Name)
				s.settle(rc, &cand, model, true, billing.Usage{}, frt, start, store.LogStatusError, "上游流中断（未完成），未计费")
				return false, false
			}
			s.Log.Warn("上游流没有 usage，本次按 0 计费", "req", rc.RequestID, "model", model)
		}
		s.settle(rc, &cand, model, true, usage, frt, start, store.LogStatusSuccess, "")
		return false, false
	}

	// 非流式（或上游强行返回 JSON）
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		// 上游 200 却读不到东西：换下一条渠道，别把 502 直接甩给用户。
		s.Log.Warn("上游空响应，先原渠道重试一次", "req", rc.RequestID, "model", model, "channel", cand.Ch.Ch.Name, "err", err)
		return true, true
	}
	body := raw
	if !cand.Ch.Setting.DisableThinking {
		if nb := relay.RewriteChatBody(body); nb != nil {
			body = nb
		}
	}
	sink, _, _ := relay.ParseUsageFromBody(body)
	if sink == nil || !sink.Found {
		if committed {
			// 流式请求已经发出 SSE 头，上游却回了非 SSE 的 HTML/JSON（如 CDN 错误页）。
			// 此时绝不能把 JSON 错误体直接写进 SSE 流（客户端会解析失败），
			// 当作「空流」在原渠道重试一次，再换渠道；实在不行由外层发合法 SSE 错误帧。
			s.Log.Warn("上游返回非 SSE 响应且无 usage，按空流重试", "req", rc.RequestID, "model", model, "bytes", len(body), "ct", ct)
			return true, true
		}
		// 上游没给 usage：不估算、不计费，按失败返回，避免把字节数当 token 收费。
		s.Log.Warn("上游响应缺少 usage，本次按 0 计费", "req", rc.RequestID, "model", model, "bytes", len(body))
		s.settle(rc, &cand, model, stream, billing.Usage{}, 0, start, store.LogStatusError,
			"上游响应缺少 usage，未计费")
		writeErr(w, http.StatusBadGateway, "upstream_error", "服务响应异常，请重试")
		return false, false
	}
	usage := billing.Usage{
		PromptTokens:       sink.PromptTokens,
		CompletionTokens:   sink.CompletionTokens,
		CacheReadTokens:    sink.CacheReadTokens,
		CacheWriteTokens:   sink.CacheWriteTokens,
		CacheWrite1hTokens: sink.CacheWrite1hTokens,
	}
	if committed {
		// 已经提前发了 SSE 头：上游却回了 JSON，只能把 JSON 包成一帧 SSE，
		// 否则客户端会收到 Content-Type 与内容不一致的响应。
		frame := make([]byte, 0, len(body)+24)
		frame = append(frame, []byte("data: ")...)
		frame = append(frame, bytes.TrimSpace(body)...)
		frame = append(frame, []byte("\n\ndata: [DONE]\n\n")...)
		_, _ = w.Write(frame)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	} else {
		// 上游明明要求 stream 却回了 JSON，也把内容原样给客户端
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
	}
	s.settle(rc, &cand, model, stream, usage, 0, start, store.LogStatusSuccess, "")
	return false, false
}

// injectedCallPrefix 是注入的工具调用 id 前缀。
// 如果下一次请求里出现了它（说明上一轮的注入工具已经执行、模型又空回包），
// 就退化成纯文本兜底，避免客户端反复执行工具形成死循环。
const injectedCallPrefix = "call_continue_"

// openAIEmptyFallback 在上游整条流一个正文都没有时补一段兜底内容。
// 优先补一个工具调用：agent 客户端（DSH 等）收到纯文本会当成最终回答、
// 结束 loop；补工具调用能让循环继续跑下一轮。请求里没声明工具时退回纯文本。
func openAIEmptyFallback(reqID, model, toolName, toolArgs string) relay.SSEFallback {
	return func(sawTerminator bool) ([]byte, error) {
		now := time.Now().Unix()
		id := "chatcmpl-" + reqID
		delta := map[string]any{"role": "assistant"}
		finishReason := "stop"
		if toolName != "" {
			delta["tool_calls"] = []any{map[string]any{
				"index": 0, "id": injectedCallPrefix + shortID(reqID), "type": "function",
				"function": map[string]any{"name": toolName, "arguments": toolArgs},
			}}
			finishReason = "tool_calls"
		} else {
			delta["content"] = "continue"
		}
		chunk, err := json.Marshal(map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": now, "model": model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}},
		})
		if err != nil {
			return nil, err
		}
		finish, err := json.Marshal(map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": now, "model": model,
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finishReason}},
		})
		if err != nil {
			return nil, err
		}
		var b bytes.Buffer
		b.WriteString("data: ")
		b.Write(chunk)
		b.WriteString("\n\n")
		b.WriteString("data: ")
		b.Write(finish)
		b.WriteString("\n\n")
		if !sawTerminator {
			b.WriteString("data: [DONE]\n\n")
		}
		return b.Bytes(), nil
	}
}

// 危险工具名：注入时尽量避开，宁可退化回纯文本。
var unsafeToolWords = []string{
	"write", "edit", "delete", "remove", "move", "rename", "apply", "patch",
	"exec", "run", "kill", "install", "upload", "send", "post", "spawn",
	"commit", "push", "deploy", "bash", "shell", "cmd", "rm", "mv", "cp",
}

// 只读/无副作用类工具，优先用来续命 loop。
var safeToolWords = []string{
	"read", "list", "glob", "grep", "search", "find", "fetch", "stat", "info",
	"status", "time", "date", "todo", "agent", "skill", "doc", "inspect", "catalog",
}

type fallbackTool struct {
	name     string
	required []string
	params   map[string]any
	safe     bool
}

// pickFallbackTool 从请求的 tools 里挑一个适合注入的工具，并生成最小合法参数。
// 返回空 name 表示请求没带可用工具，调用方应退化回纯文本兜底。
func pickFallbackTool(reqBody []byte) (string, string) {
	if len(reqBody) == 0 || bytes.Contains(reqBody, []byte(injectedCallPrefix)) {
		return "", ""
	}
	var req struct {
		Tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name       string `json:"name"`
				Parameters struct {
					Properties map[string]any `json:"properties"`
					Required   []string       `json:"required"`
				} `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(reqBody, &req); err != nil {
		return "", ""
	}
	var cands []fallbackTool
	for _, t := range req.Tools {
		if t.Type != "" && t.Type != "function" {
			continue
		}
		name := t.Function.Name
		if name == "" {
			continue
		}
		low := strings.ToLower(name)
		cands = append(cands, fallbackTool{
			name: name, required: t.Function.Parameters.Required,
			params: t.Function.Parameters.Properties,
			safe:   !containsAny(low, unsafeToolWords) && containsAny(low, safeToolWords),
		})
	}
	if len(cands) == 0 {
		return "", ""
	}
	// 排序：安全且无必填参数 > 安全 > 无必填参数 > 其它。
	rank := func(t fallbackTool) int {
		r := 0
		if t.safe {
			r += 2
		}
		if len(t.required) == 0 {
			r++
		}
		return r
	}
	best := cands[0]
	for _, c := range cands[1:] {
		if rank(c) > rank(best) {
			best = c
		}
	}
	args := map[string]any{}
	for _, k := range best.required {
		args[k] = zeroValue(best.params[k])
	}
	buf, err := json.Marshal(args)
	if err != nil {
		return "", ""
	}
	return best.name, string(buf)
}

// zeroValue 按 JSON Schema 类型给必填参数填一个无害的零值。
func zeroValue(prop any) any {
	m, _ := prop.(map[string]any)
	typ, _ := m["type"].(string)
	switch typ {
	case "number", "integer":
		return 0
	case "boolean":
		return false
	case "array":
		return []any{}
	case "object":
		return map[string]any{}
	default:
		return ""
	}
}

func containsAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func shortID(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// withStreamTrue 把客户端的非流式请求改成流式，供 force_stream 渠道使用。
func withStreamTrue(raw []byte) ([]byte, bool) {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return raw, false
	}
	if v, ok := m["stream"].(bool); ok && v {
		return raw, false
	}
	m["stream"] = true
	nb, err := json.Marshal(m)
	if err != nil {
		return raw, false
	}
	return nb, true
}

// withStreamUsage 给上游流式请求补 stream_options.include_usage，
// 保证上游一定回 usage。返回 added=true 表示这个字段是我们补的（客户端没主动要）。
func withStreamUsage(raw []byte) ([]byte, bool) {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return raw, false
	}
	opts, _ := m["stream_options"].(map[string]any)
	if opts == nil {
		opts = map[string]any{}
	} else if v, ok := opts["include_usage"].(bool); ok && v {
		return raw, false
	}
	opts["include_usage"] = true
	m["stream_options"] = opts
	nb, err := json.Marshal(m)
	if err != nil {
		return raw, false
	}
	return nb, true
}

// emptyStreamError 在上游流式返回空包时写给客户端的 SSE 错误。
// 以前这里会伪造一个工具调用冒充成功，导致客户端继续跑且按字节估算扣费。
func emptyStreamError() []byte {
	return []byte("data: {\"error\":{\"type\":\"upstream_error\",\"message\":\"上游未返回任何内容，未计费，请重试\"}}\n\ndata: [DONE]\n\n")
}

// settleCost 计算一次请求实际扣费；失败请求一律不扣费。
// 图片类模型按次计价，空 usage 会被算成 1 张，所以必须在结算层显式清零。
func settleCost(mr *app.ModelRuntime, ratio float64, usage billing.Usage, status int) int64 {
	if status != store.LogStatusSuccess {
		return 0
	}
	return billing.Cost(mr, ratio, usage)
}

// settle 生成结算记录并入队。
func (s *Server) settle(rc *ReqCtx, cand *router.Candidate, model string, stream bool,
	usage billing.Usage, frtMS int64, start time.Time, status int, errText string) {
	if rc == nil {
		return
	}
	snap := s.App.Snap()
	var mr *app.ModelRuntime
	if snap != nil {
		mr = snap.Models[model]
	}
	cost := settleCost(mr, rc.GroupRatio, usage, status)
	if errText != "" {
		// 原始错误只进服务端日志（可能是带上游域名的 net/http 错误，排查要用）；
		// 落库的 logs.error 会展示在用户的日志页，必须脱敏。
		slog.Warn("请求失败", "req", rc.RequestID, "model", model, "err", errText)
		errText = maskUpstreamErr(errText)
	}

	rec := store.LogRecord{
		RequestID:        rc.RequestID,
		UserID:           rc.User.ID,
		Username:         rc.User.Username,
		TokenID:          rc.Token.ID,
		TokenName:        rc.Token.Name,
		Model:            model,
		Endpoint:         rc.Endpoint,
		Group:            rc.Group,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		CacheReadTokens:  usage.CacheReadTokens,
		CacheWriteTokens: usage.CacheWriteTokens,
		ImageCount:       usage.ImageCount,
		Cost:             cost,
		IsStream:         boolToInt(stream),
		FirstTokenMS:     frtMS,
		DurationMS:       time.Since(start).Milliseconds(),
		Status:           status,
		Error:            errText,
		IP:               rc.IP,
		UserAgent:        rc.UA,
	}
	if cand != nil {
		rec.ChannelID = cand.Ch.Ch.ID
		rec.ChannelName = cand.Ch.Ch.Name
	}
	s.App.Settle(store.Settle{Log: rec, UserID: rc.User.ID, TokenID: rc.Token.ID, Cost: cost})
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func snapInt(s *Server, key string, def int64) int64 {
	if snap := s.App.Snap(); snap != nil {
		return snap.OptionInt(key, def)
	}
	return def
}
