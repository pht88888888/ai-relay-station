package api

import (
	"bufio"
	"bytes"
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

// HandleResponses 处理 OpenAI Responses API（DSH 等客户端）。
func (s *Server) HandleResponses(w http.ResponseWriter, r *http.Request) {
	rc := Req(r.Context())
	body, err := readBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败")
		return
	}
	var probe struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求体不是合法 JSON")
		return
	}
	if probe.Model == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "缺少 model 字段")
		return
	}
	if !s.modelAllowed(rc, probe.Model) {
		writeErr(w, http.StatusForbidden, "model_forbidden", modelForbiddenMessage(rc, probe.Model))
		return
	}
	if imageOnlyModel(s.App.Snap(), probe.Model) {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", imageOnlyHint(probe.Model, "/v1/responses"))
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
						sseError(w, msg, false)
					} else {
						writeErr(w, http.StatusForbidden, "group_disabled", msg)
					}
					return
				}
				if !s.groupSupportsModel(rc.Group, probe.Model) {
					msg := "该分组不支持模型「" + probe.Model + "」，可用模型见 /v1/models"
					if committed {
						sseError(w, msg, false)
					} else {
						writeErr(w, http.StatusNotFound, "model_not_found", msg)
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

		// 上游原生就是 Responses 的渠道：原样透传，不再绕 chat/completions。
		// 绕一圈会被上游转协议，prompt_cache_key 在转换里丢掉，缓存吃不到。
		if strings.EqualFold(strings.TrimSpace(cand.Ch.Setting.Protocol), "responses") {
			parsed := map[string]any{}
			_ = json.Unmarshal(body, &parsed)
			base := s.patchBody(parsed, body, cand.Ch, cand.UpstreamModel)
			sendBody, injected := s.withCacheKey(rc, parsed, base, cand.Ch, probe.Model)
			var plain []byte
			if injected {
				plain = base
			}
			client, cerr := s.Pool.Get(cand.Ch)
			if cerr != nil {
				lastErr = cerr.Error()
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
				ka = startSSEKeepAlive(w, 15*time.Second, keepAliveOpenAI)
			}
			resp, derr := s.doUpstreamWithHeaders(attCtx, client, cand.Ch, "/v1/responses", sendBody, plain, r.Header)
			ka.Stop()
			if derr != nil {
				attCancel()
				guard.Stop()
				lastErr = derr.Error()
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
				s.settle(rc, &cand, probe.Model, probe.Stream, billing.Usage{}, 0, start, store.LogStatusError,
					"upstream "+itoa(resp.StatusCode)+": "+errText)
				writeErr(w, resp.StatusCode, "upstream_error", publicErrText(errText, resp.StatusCode))
				return
			}
			s.App.MarkSuccess(cand.Ch.Ch.ID)
			if stickyKey != "" {
				s.sticky.set(stickyKey, cand.Ch.Ch.ID)
			}
			resp.Body = guard.Wrap(resp.Body)
			s.relayNativeResponses(w, resp, rc, &cand, probe.Model, probe.Stream, start)
			return
		}

		oaBody, err := adapters.ResponsesToOpenAI(body, cand.UpstreamModel)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_request_error", err.Error())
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
			ka = startSSEKeepAlive(w, 15*time.Second, keepAliveOpenAI)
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
			writeErr(w, resp.StatusCode, "upstream_error", publicErrText(errText, resp.StatusCode))
			return
		}
		s.App.MarkSuccess(cand.Ch.Ch.ID)
		if stickyKey != "" {
			s.sticky.set(stickyKey, cand.Ch.Ch.ID)
		}
		resp.Body = guard.Wrap(resp.Body)

		if probe.Stream && strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
			s.streamResponses(w, resp, rc, &cand, probe.Model, start)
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
		respBody, err := adapters.ResponsesNonStream(oaRaw, probe.Model)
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
		_, _ = w.Write(respBody)
		s.settle(rc, &cand, probe.Model, false, usage, 0, start, store.LogStatusSuccess, "")
		return
	}

	if stickyKey != "" {
		s.sticky.del(stickyKey)
	}
	s.settle(rc, nil, probe.Model, probe.Stream, billing.Usage{}, 0, start, store.LogStatusError, lastErr)
	if committed {
		sseError(w, publicErrText(lastErr, 502), false)
		return
	}
	writeErr(w, http.StatusBadGateway, "upstream_error", publicErrText(lastErr, 502))
}

func (s *Server) streamResponses(w http.ResponseWriter, resp *http.Response, rc *ReqCtx,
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
	tr := adapters.NewResponsesStream(w, flush, model, "resp_"+rc.RequestID)
	firstAt := time.Time{}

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
					if herr := tr.Handle(payload); herr != nil {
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
	var frt int64
	if !firstAt.IsZero() {
		frt = firstAt.Sub(start).Milliseconds()
	}
	s.settle(rc, cand, model, true, billing.Usage{PromptTokens: in, CompletionTokens: out,
		CacheReadTokens: tr.CacheUsage()}, frt, start, store.LogStatusSuccess, "")
}
