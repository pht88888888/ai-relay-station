package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"relay/internal/billing"
	"relay/internal/relay"
	"relay/internal/router"
	"relay/internal/store"
)

// HandleImages 处理图片生成，按张计费。
func (s *Server) HandleImages(w http.ResponseWriter, r *http.Request) {
	rc := Req(r.Context())
	body, err := readBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败")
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

	start := time.Now()
	tried := map[int64]bool{}
	maxRetry := int(snapInt(s, "relay.max_retry", 1)) + 1
	var lastErr string

	for attempt := 0; attempt < maxRetry; attempt++ {
		cands := router.Pick(s.App, rc.Group, model, tried)
		if len(cands) == 0 {
			if lastErr == "" {
				lastErr = "该分组下没有可用的图片渠道"
			}
			break
		}
		cand := cands[0]
		sendBody := s.patchBody(parsed, body, cand.Ch, cand.UpstreamModel)

		upReq, err := relay.NewRequest(r.Context(), cand.Ch, "/v1/images/generations", sendBody)
		if err != nil {
			lastErr = err.Error()
			tried[cand.Ch.Ch.ID] = true
			continue
		}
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
			s.settle(rc, &cand, model, false, billing.Usage{}, 0, start, store.LogStatusError, errText)
			writeErr(w, resp.StatusCode, "upstream_error", publicErrText(errText, resp.StatusCode))
			return
		}

		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		resp.Body.Close()
		if err != nil {
			lastErr = "读取上游响应失败"
			s.App.MarkFailure(cand.Ch.Ch.ID)
			tried[cand.Ch.Ch.ID] = true
			continue
		}

		n := imageCount(parsed, data)
		usage := billing.Usage{ImageCount: n}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		s.settle(rc, &cand, model, false, usage, 0, start, store.LogStatusSuccess, "")
		s.App.MarkSuccess(cand.Ch.Ch.ID)
		return
	}

	s.settle(rc, nil, model, false, billing.Usage{}, 0, start, store.LogStatusError, lastErr)
	writeErr(w, http.StatusBadGateway, "upstream_error", publicErrText(lastErr, 502))
}

// imageCount 优先数响应里的图片条数，取不到就看请求的 n。
func imageCount(parsed map[string]any, respBody []byte) int64 {
	return imageCountFromResponse(respBody, intFromAny(parsed["n"]))
}

// imageCountFromResponse 优先数响应里的图片条数，取不到就用兜底值。
func imageCountFromResponse(respBody []byte, fallback int64) int64 {
	var probe struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(respBody, &probe); err == nil && len(probe.Data) > 0 {
		return int64(len(probe.Data))
	}
	if fallback > 0 {
		return fallback
	}
	return 1
}

// HandleImageEdit 处理图生图（/v1/images/edits）与图片变体（/v1/images/variations）。
// 这两类请求是 multipart/form-data（带上传的图片文件），不能按 JSON 解析，
// 必须把原始请求体原样转发上游，仅在渠道有 model_mapping 时改写 model 字段。
func (s *Server) HandleImageEdit(w http.ResponseWriter, r *http.Request) {
	rc := Req(r.Context())
	ct := r.Header.Get("Content-Type")
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "读取请求体失败")
		return
	}
	if len(body) > maxBodyBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "请求体超过 64MB 上限")
		return
	}
	model, n, err := parseImageMultipart(body, ct)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if model == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "缺少 model 字段（multipart/form-data）")
		return
	}
	if !s.modelAllowed(rc, model) {
		writeErr(w, http.StatusForbidden, "model_forbidden", modelForbiddenMessage(rc, model))
		return
	}

	start := time.Now()
	tried := map[int64]bool{}
	maxRetry := int(snapInt(s, "relay.max_retry", 1)) + 1
	var lastErr string

	for attempt := 0; attempt < maxRetry; attempt++ {
		cands := router.Pick(s.App, rc.Group, model, tried)
		if len(cands) == 0 {
			if lastErr == "" {
				lastErr = "该分组下没有可用的图片渠道"
			}
			break
		}
		cand := cands[0]
		sendBody, sendCT := body, ct
		if cand.UpstreamModel != "" && cand.UpstreamModel != model {
			if nb, nct, ok := rewriteMultipartField(body, ct, "model", cand.UpstreamModel); ok {
				sendBody, sendCT = nb, nct
			}
		}

		upReq, err := relay.NewRawRequest(r.Context(), cand.Ch, r.URL.Path, sendCT, sendBody)
		if err != nil {
			lastErr = err.Error()
			tried[cand.Ch.Ch.ID] = true
			continue
		}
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
			s.settle(rc, &cand, model, false, billing.Usage{}, 0, start, store.LogStatusError, errText)
			writeErr(w, resp.StatusCode, "upstream_error", publicErrText(errText, resp.StatusCode))
			return
		}

		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		resp.Body.Close()
		if err != nil {
			lastErr = "读取上游响应失败"
			s.App.MarkFailure(cand.Ch.Ch.ID)
			tried[cand.Ch.Ch.ID] = true
			continue
		}

		usage := billing.Usage{ImageCount: imageCountFromResponse(data, n)}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		s.settle(rc, &cand, model, false, usage, 0, start, store.LogStatusSuccess, "")
		s.App.MarkSuccess(cand.Ch.Ch.ID)
		return
	}

	s.settle(rc, nil, model, false, billing.Usage{}, 0, start, store.LogStatusError, lastErr)
	writeErr(w, http.StatusBadGateway, "upstream_error", publicErrText(lastErr, 502))
}

// parseImageMultipart 从 multipart 请求体里取出 model 与 n，图片文件跳过不读入内存。
func parseImageMultipart(body []byte, contentType string) (string, int64, error) {
	mediatype, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.EqualFold(mediatype, "multipart/form-data") || params["boundary"] == "" {
		return "", 0, errors.New("请求体须为 multipart/form-data（图生图需要上传参考图）")
	}
	var model string
	var n int64
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, errors.New("解析 multipart 请求体失败")
		}
		switch part.FormName() {
		case "model":
			if b, rerr := io.ReadAll(io.LimitReader(part, 1024)); rerr == nil {
				model = strings.TrimSpace(string(b))
			}
		case "n":
			if b, rerr := io.ReadAll(io.LimitReader(part, 64)); rerr == nil {
				if v, cerr := strconv.Atoi(strings.TrimSpace(string(b))); cerr == nil && v > 0 {
					n = int64(v)
				}
			}
		default:
			_, _ = io.Copy(io.Discard, part)
		}
		_ = part.Close()
	}
	return model, n, nil
}

// rewriteMultipartField 用新值替换 multipart 里的一个普通字段，其余字段与文件原样保留。
func rewriteMultipartField(body []byte, contentType, field, value string) ([]byte, string, bool) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return nil, "", false
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	replaced := false
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", false
		}
		if part.FormName() == field {
			if err := mw.WriteField(field, value); err != nil {
				return nil, "", false
			}
			replaced = true
			_ = part.Close()
			continue
		}
		hdr := make(textproto.MIMEHeader, len(part.Header))
		for k, vv := range part.Header {
			hdr[k] = append([]string(nil), vv...)
		}
		dst, err := mw.CreatePart(hdr)
		if err != nil {
			return nil, "", false
		}
		if _, err := io.Copy(dst, part); err != nil {
			return nil, "", false
		}
		_ = part.Close()
	}
	if !replaced {
		return nil, "", false
	}
	if err := mw.Close(); err != nil {
		return nil, "", false
	}
	return buf.Bytes(), mw.FormDataContentType(), true
}
