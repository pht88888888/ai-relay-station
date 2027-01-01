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

// relayResponses 处理「客户端 chat 协议、上游 Responses 协议」的响应：
// 非流式转成 chat.completion，流式把 responses 事件实时转成 chat chunk。
// 这样上游能拿到原生 prompt_cache_key，缓存不会再因为转协议丢掉。
func (s *Server) relayResponses(w http.ResponseWriter, resp *http.Response, rc *ReqCtx, cand router.Candidate,
	model string, stream bool, start time.Time, reqBytes int, committed bool) (retry bool, sameOK bool) {
	defer resp.Body.Close()

	if !stream {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		if err != nil {
			s.App.MarkFailure(cand.Ch.Ch.ID)
			s.settle(rc, &cand, model, false, billing.Usage{}, 0, start, store.LogStatusError, "读取上游响应失败: "+err.Error())
			writeErr(w, http.StatusBadGateway, "upstream_error", "读取服务响应失败，请重试")
			return false, false
		}
		out, cerr := adapters.ResponsesToChatNonStream(body, model)
		if cerr != nil {
			s.settle(rc, &cand, model, false, billing.Usage{}, 0, start, store.LogStatusError, "上游响应解析失败: "+cerr.Error())
			writeErr(w, http.StatusBadGateway, "upstream_error", "服务响应解析失败，请重试")
			return false, false
		}
		sink, _, _ := relay.ParseUsageFromBody(out)
		if sink == nil || !sink.Found {
			s.Log.Warn("responses 响应缺少 usage，未计费", "req", rc.RequestID, "model", model)
			s.settle(rc, &cand, model, false, billing.Usage{}, 0, start, store.LogStatusError, "上游响应缺少 usage，未计费")
			writeErr(w, http.StatusBadGateway, "upstream_error", "服务响应缺少用量信息，请重试")
			return false, false
		}
		usage := billing.Usage{
			PromptTokens:     sink.PromptTokens,
			CompletionTokens: sink.CompletionTokens,
			CacheReadTokens:  sink.CacheReadTokens,
		}
		if !committed {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
		}
		_, _ = w.Write(out)
		s.settle(rc, &cand, model, false, usage, 0, start, store.LogStatusSuccess, "")
		return false, false
	}

	// 流式：SSE 头通常在选渠道前已用 commitSSE 发出，避免重复 WriteHeader。
	if !committed {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
	}
	flusher, _ := w.(http.Flusher)
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		}
	}
	flush()

	conv := adapters.NewChatStreamFromResponses(w, flush, model, "chatcmpl-"+rc.RequestID)
	firstAt := time.Time{}

	br := bufio.NewReaderSize(resp.Body, 32<<10)
	eventName := ""
	var readErr error
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimRight(line, "\r\n")
			switch {
			case bytes.HasPrefix(trimmed, []byte("event:")):
				eventName = strings.TrimSpace(string(trimmed[len("event:"):]))
			case bytes.HasPrefix(trimmed, []byte("data:")):
				data := bytes.TrimSpace(trimmed[len("data:"):])
				if eventName == "" && len(data) > 0 {
					var probe struct {
						Type string `json:"type"`
					}
					if json.Unmarshal(data, &probe) == nil {
						eventName = probe.Type
					}
				}
				if firstAt.IsZero() && strings.HasSuffix(eventName, ".delta") && !strings.Contains(eventName, "reasoning_summary_part") {
					firstAt = time.Now()
				}
				if werr := conv.Handle(eventName, data); werr != nil {
					readErr = werr
				}
				eventName = ""
			}
		}
		if err != nil {
			if err != io.EOF {
				readErr = err
			}
			break
		}
		if readErr != nil {
			break
		}
	}
	if readErr != nil {
		s.Log.Warn("responses 流转发中断", "req", rc.RequestID, "err", readErr)
	}

	inTok, outTok, cached := conv.Usage()
	usage := billing.Usage{PromptTokens: inTok, CompletionTokens: outTok, CacheReadTokens: cached}
	var frt int64
	if !firstAt.IsZero() {
		frt = firstAt.Sub(start).Milliseconds()
	}
	if inTok == 0 && outTok == 0 {
		if msg := conv.ErrorText(); msg != "" {
			// 上游显式报错（response.failed / error）：把错误帧发给客户端。
			_ = conv.Finish()
			s.settle(rc, &cand, model, true, billing.Usage{}, frt, start, store.LogStatusError, "上游流错误: "+msg)
			return false, false
		}
		if !conv.WroteContent() {
			// 上游 200 却一个字没吐就断流：先原渠道重试一次，再换渠道。
			s.Log.Warn("responses 流无正文、无 usage，换渠道重试", "req", rc.RequestID, "model", model, "channel", cand.Ch.Ch.Name)
			return true, true
		}
		// 已经给客户端吐过正文后被掐断：不要伪造 finish_reason/[DONE]，
		// 否则客户端会把半截答案当完整结果。让流自然结束，SDK 会识别为中断并重试。
		s.Log.Warn("responses 流中断（已输出正文、无 usage），不补结束帧", "req", rc.RequestID, "model", model)
		s.settle(rc, &cand, model, true, billing.Usage{}, frt, start, store.LogStatusError, "上游流中断（未完成），未计费")
		return false, false
	}
	_ = conv.Finish()
	s.settle(rc, &cand, model, true, usage, frt, start, store.LogStatusSuccess, "")
	return false, false
}

// responsesUsageFromBody 从 Responses 响应（流式事件或非流式体）里取用量。
func responsesUsageFromBody(raw []byte) (billing.Usage, bool) {
	type u struct {
		InputTokens        int64 `json:"input_tokens"`
		OutputTokens       int64 `json:"output_tokens"`
		InputTokensDetails struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	}
	var v struct {
		Usage    u `json:"usage"`
		Response struct {
			Usage u `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return billing.Usage{}, false
	}
	usage := v.Usage
	if usage.InputTokens == 0 && usage.OutputTokens == 0 {
		usage = v.Response.Usage
	}
	if usage.InputTokens == 0 && usage.OutputTokens == 0 {
		return billing.Usage{}, false
	}
	return billing.Usage{
		PromptTokens:     usage.InputTokens,
		CompletionTokens: usage.OutputTokens,
		CacheReadTokens:  usage.InputTokensDetails.CachedTokens,
	}, true
}

// relayNativeResponses 原样转发上游 Responses 响应，只旁路扫描 usage 与首字时间。
func (s *Server) relayNativeResponses(w http.ResponseWriter, resp *http.Response, rc *ReqCtx, cand *router.Candidate,
	model string, stream bool, start time.Time) {
	defer resp.Body.Close()

	if !stream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		if err != nil {
			s.App.MarkFailure(cand.Ch.Ch.ID)
			s.settle(rc, cand, model, false, billing.Usage{}, 0, start, store.LogStatusError, "读取上游响应失败: "+err.Error())
			writeErr(w, http.StatusBadGateway, "upstream_error", "读取服务响应失败，请重试")
			return
		}
		usage, ok := responsesUsageFromBody(raw)
		if !ok {
			s.settle(rc, cand, model, false, billing.Usage{}, 0, start, store.LogStatusError, "上游响应缺少 usage，未计费")
			writeErr(w, http.StatusBadGateway, "upstream_error", "服务响应缺少用量信息，请重试")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		s.settle(rc, cand, model, false, usage, 0, start, store.LogStatusSuccess, "")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		}
	}
	flush()

	br := bufio.NewReaderSize(resp.Body, 32<<10)
	var firstAt time.Time
	var usage billing.Usage
	hasUsage := false
	upErr := ""
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			_, _ = w.Write(line)
			trimmed := bytes.TrimRight(line, "\r\n")
			if bytes.HasPrefix(trimmed, []byte("data:")) {
				payload := bytes.TrimSpace(trimmed[len("data:"):])
				if len(payload) > 0 && !bytes.Equal(payload, []byte("[DONE]")) {
					var probe struct {
						Type     string                   `json:"type"`
						Error    struct{ Message string } `json:"error"`
						Response struct {
							Error struct{ Message string } `json:"error"`
						} `json:"response"`
					}
					if json.Unmarshal(payload, &probe) == nil {
						switch probe.Type {
						case "response.output_text.delta", "response.function_call_arguments.delta",
							"response.reasoning_text.delta", "response.reasoning_summary_text.delta":
							if firstAt.IsZero() {
								firstAt = time.Now()
							}
						case "response.completed":
							if u, ok := responsesUsageFromBody(payload); ok {
								usage, hasUsage = u, true
							}
						case "response.failed", "error":
							if probe.Error.Message != "" {
								upErr = probe.Error.Message
							} else if probe.Response.Error.Message != "" {
								upErr = probe.Response.Error.Message
							}
						}
					}
				}
			}
			flush()
		}
		if err != nil {
			break
		}
	}

	var frt int64
	if !firstAt.IsZero() {
		frt = firstAt.Sub(start).Milliseconds()
	}
	if !hasUsage {
		s.Log.Warn("responses 透传流没有 usage，判失败且不计费", "req", rc.RequestID, "model", model)
		s.settle(rc, cand, model, true, billing.Usage{}, frt, start, store.LogStatusError, "上游流没有用量信息，未计费")
		return
	}
	status := store.LogStatusSuccess
	if upErr != "" {
		status = store.LogStatusError
	}
	s.settle(rc, cand, model, true, usage, frt, start, status, upErr)
}
