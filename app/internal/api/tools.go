package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"relay/internal/billing"
	"relay/internal/relay"
	"relay/internal/router"
	"relay/internal/store"
)

// DeepSeek 工具 API（OCR / TTS / ASR / 搜索 / 网页读取）——
// 官方把这几项放在 /v1/tools/* 的独立接口上，不作为「模型」暴露：
//   POST /v1/tools/search  {"query":...}          → {"results":[...]}
//   POST /v1/tools/fetch   {"url":...}            → {"title","content"}
//   POST /v1/tools/ocr     multipart file+purpose → 逐页识别结果 JSON
//   POST /v1/tools/tts     {"text":...}           → 音频流（wav/pcm）
//   POST /v1/tools/asr     multipart file         → {"text":...}
// 这里把请求原样转发上游（渠道里对应 deepseek-search/fetch/ocr/tts/asr 能力条目），
// 按量结算（search/fetch 按次、OCR 按页、ASR 按秒、TTS 按字），
// 日志 endpoint 记成工具路径、image_count 记计量单位数，便于和对话调用分开对账。

// toolSpec 描述一个工具能力：用哪个「能力模型」选渠道、请求体上限、响应类型。
type toolSpec struct {
	model  string // 能力模型名（渠道 models 里的一行），用于选路与计费
	limit  int64  // 请求体上限
	accept string // 期望的上游响应
	stream bool   // 响应是长流（TTS 音频 / OCR 逐步结果），边收边回
}

var toolSpecs = map[string]toolSpec{
	"/v1/tools/search": {model: "deepseek-search", limit: 1 << 20, accept: "application/json"},
	"/v1/tools/fetch":  {model: "deepseek-fetch", limit: 1 << 20, accept: "application/json"},
	"/v1/tools/ocr":    {model: "deepseek-ocr", limit: 110 << 20, accept: "application/json", stream: true},
	"/v1/tools/tts":    {model: "deepseek-tts", limit: 256 << 10, accept: "*/*", stream: true},
	"/v1/tools/asr":    {model: "deepseek-asr", limit: 12 << 20, accept: "application/json"},
}

// HandleTool 处理 /v1/tools/*：鉴权 → 原样转发上游 → 按量结算。
func (s *Server) HandleTool(w http.ResponseWriter, r *http.Request) {
	spec, ok := toolSpecs[r.URL.Path]
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "接口不存在："+r.URL.Path)
		return
	}
	rc := Req(r.Context())
	if rc == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "缺少请求上下文")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, spec.limit+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败")
		return
	}
	if int64(len(body)) > spec.limit {
		writeErr(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "请求体过大")
		return
	}
	ctype := r.Header.Get("Content-Type")
	if ctype == "" {
		ctype = "application/json"
	}

	start := time.Now()
	tried := map[int64]bool{}
	maxRetry := int(snapInt(s, "relay.max_retry", 1)) + 1
	var lastErr string

	for attempt := 0; attempt < maxRetry; attempt++ {
		cands := router.Pick(s.App, rc.Group, spec.model, tried)
		if len(cands) == 0 {
			if lastErr == "" {
				lastErr = "该分组未开通该工具能力"
			}
			break
		}
		cand := cands[0]

		upReq, err := relay.NewRawRequest(r.Context(), cand.Ch, r.URL.Path, ctype, body)
		if err != nil {
			lastErr = err.Error()
			tried[cand.Ch.Ch.ID] = true
			continue
		}
		upReq.Header.Set("Accept", spec.accept)
		client, err := s.Pool.Get(cand.Ch)
		if err != nil {
			lastErr = err.Error()
			tried[cand.Ch.Ch.ID] = true
			continue
		}
		resp, err := client.Do(upReq)
		if err != nil {
			lastErr = err.Error()
			if r.Context().Err() == nil {
				s.App.MarkFailure(cand.Ch.Ch.ID)
			}
			tried[cand.Ch.Ch.ID] = true
			continue
		}

		if resp.StatusCode >= 400 {
			errText := relay.ErrBody(resp.Body)
			resp.Body.Close()
			lastErr = errText
			if resp.StatusCode >= 500 || resp.StatusCode == 429 {
				s.App.MarkFailure(cand.Ch.Ch.ID)
				tried[cand.Ch.Ch.ID] = true
				continue
			}
			s.settle(rc, &cand, spec.model, spec.stream, billing.Usage{}, 0, start, store.LogStatusError, errText)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write([]byte(errText))
			return
		}

		frt := time.Since(start).Milliseconds()
		respCT := resp.Header.Get("Content-Type")
		if respCT == "" {
			respCT = "application/json"
		}

		if spec.stream {
			w.Header().Set("Content-Type", respCT)
			w.WriteHeader(resp.StatusCode)
			capture := &prefixWriter{limit: 256 << 10}
			_, copyErr := io.Copy(io.MultiWriter(w, capture), resp.Body)
			resp.Body.Close()
			errText := ""
			status := store.LogStatusSuccess
			if toolBodyIsError(capture.buf) {
				status = store.LogStatusError
				errText = string(bytes.TrimSpace(capture.buf))
			} else if copyErr != nil && r.Context().Err() == nil {
				errText = "读取上游响应失败: " + copyErr.Error()
			}
			usage := billing.Usage{ImageCount: toolUnits(spec.model, body, capture.buf)}
			s.settle(rc, &cand, spec.model, true, usage, frt, start, status, errText)
			s.App.MarkSuccess(cand.Ch.Ch.ID)
			return
		}

		data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		resp.Body.Close()
		if rerr != nil {
			lastErr = "读取上游响应失败"
			s.App.MarkFailure(cand.Ch.Ch.ID)
			tried[cand.Ch.Ch.ID] = true
			continue
		}
		status := store.LogStatusSuccess
		errText := ""
		if toolBodyIsError(data) {
			status = store.LogStatusError
			errText = string(bytes.TrimSpace(data))
		}
		w.Header().Set("Content-Type", respCT)
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(data)
		usage := billing.Usage{ImageCount: toolUnits(spec.model, body, data)}
		s.settle(rc, &cand, spec.model, false, usage, frt, start, status, errText)
		s.App.MarkSuccess(cand.Ch.Ch.ID)
		return
	}

	s.settle(rc, nil, spec.model, spec.stream, billing.Usage{}, 0, start, store.LogStatusError, lastErr)
	writeErr(w, http.StatusBadGateway, "upstream_error", publicErrText(lastErr, 502))
}

// prefixWriter 只保留前 limit 字节，用于事后再判断响应是不是错误对象。
type prefixWriter struct {
	buf   []byte
	limit int
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	if room := p.limit - len(p.buf); room > 0 {
		if len(b) > room {
			p.buf = append(p.buf, b[:room]...)
		} else {
			p.buf = append(p.buf, b...)
		}
	}
	return len(b), nil
}

// toolBodyIsError 判断响应体是不是 OpenAI 形状的错误对象（OCR 失败时 HTTP 仍是 200）。
func toolBodyIsError(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var probe struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		// 流式响应可能只截到了半截 JSON，退化成前缀判断。
		return bytes.HasPrefix(trimmed, []byte(`{"error"`))
	}
	return len(probe.Error) > 0
}

var (
	toolPageCountRe  = regexp.MustCompile(`"page_count"\s*:\s*(\d+)`)
	toolDurationMsRe = regexp.MustCompile(`"duration_ms"\s*:\s*(\d+)`)
)

// toolUnits 返回工具请求的计量单位数，乘 models.per_request_price（单位价）再乘分组倍率结算：
//   - deepseek-search / deepseek-fetch：按次，恒为 1
//   - deepseek-ocr：按页，取响应 page_count
//   - deepseek-asr：按秒，取响应 duration_ms 向上取整
//   - deepseek-tts：按字，取请求 text/input 的字符数（rune）
//
// 解析不到时回落为 1，避免免费调用；上游 2026-12-25 起五件套统一 0.4 倍率按量扣费，
// 本站单位价须覆盖上游实扣（见 docs/PRICING.md）。
func toolUnits(model string, reqBody, respBody []byte) int64 {
	switch model {
	case "deepseek-tts":
		var req struct {
			Text  string `json:"text"`
			Input string `json:"input"`
		}
		if err := json.Unmarshal(reqBody, &req); err == nil {
			text := req.Text
			if text == "" {
				text = req.Input
			}
			if n := int64(utf8.RuneCountInString(text)); n > 0 {
				return n
			}
		}
	case "deepseek-asr":
		if m := toolDurationMsRe.FindSubmatch(respBody); m != nil {
			if ms, err := strconv.ParseInt(string(m[1]), 10, 64); err == nil && ms > 0 {
				return (ms + 999) / 1000
			}
		}
	case "deepseek-ocr":
		if m := toolPageCountRe.FindSubmatch(respBody); m != nil {
			if n, err := strconv.ParseInt(string(m[1]), 10, 64); err == nil && n > 0 {
				return n
			}
		}
	}
	return 1
}
