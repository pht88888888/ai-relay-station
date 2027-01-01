package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"relay/internal/auth"
	"relay/internal/billing"
	"relay/internal/relay"
	"relay/internal/router"
	"relay/internal/store"
)

// Anthropic 原生服务端搜索工具（web_search_20250305）的兼容层。
//
// DeepSeek 官方的「服务端搜索」是 Anthropic Messages 接口上的原生工具，搜索结果由
// 上游直接注入响应；我们的上游（bingshan 等）并不支持这个原生工具，客户端把 Base URL
// 指向中转站会拿不到 web_search_result。这里用站内的 /v1/tools/search 能力替它执行，
// 再把结果包装成 Anthropic Messages 的 web_search_tool_result 块返回，按次计费。
//
// 只有「请求里全部工具都是 web_search_20250305、且不是流式」时才接管，其余请求原样走对话转发。

type anthSearchTool struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	MaxUses int    `json:"max_uses"`
}

type anthSearchRequest struct {
	Model    string `json:"model"`
	Stream   bool   `json:"stream"`
	Tools    []anthSearchTool
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

// tryAnthropicServerSearch 判断并接管服务端搜索请求；返回 true 表示已经处理完响应。
func (s *Server) tryAnthropicServerSearch(w http.ResponseWriter, r *http.Request, rc *ReqCtx, body []byte, model string) bool {
	var req struct {
		Stream   bool             `json:"stream"`
		Tools    []anthSearchTool `json:"tools"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return false
	}
	if req.Stream || len(req.Tools) == 0 {
		return false
	}
	for _, t := range req.Tools {
		if t.Type != "web_search_20250305" {
			return false
		}
	}
	query := searchQueryFromMessages(body)
	if query == "" {
		anthErr(w, http.StatusBadRequest, "invalid_request_error", "搜索请求缺少 query 文本")
		return true
	}

	start := time.Now()
	tried := map[int64]bool{}
	maxRetry := int(snapInt(s, "relay.max_retry", 1)) + 1
	searchBody, _ := json.Marshal(map[string]any{"query": query, "count": 10})
	var lastErr string

	for attempt := 0; attempt < maxRetry; attempt++ {
		cands := router.Pick(s.App, rc.Group, "deepseek-search", tried)
		if len(cands) == 0 {
			if lastErr == "" {
				lastErr = "该分组未开通网页搜索能力"
			}
			break
		}
		cand := cands[0]

		upReq, err := relay.NewRequest(r.Context(), cand.Ch, "/v1/tools/search", searchBody)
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
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		resp.Body.Close()
		if rerr != nil {
			lastErr = "读取搜索响应失败"
			s.App.MarkFailure(cand.Ch.Ch.ID)
			tried[cand.Ch.Ch.ID] = true
			continue
		}
		if resp.StatusCode >= 400 {
			lastErr = string(data)
			if resp.StatusCode >= 500 || resp.StatusCode == 429 {
				s.App.MarkFailure(cand.Ch.Ch.ID)
				tried[cand.Ch.Ch.ID] = true
				continue
			}
			s.settle(rc, &cand, "deepseek-search", false, billing.Usage{}, 0, start, store.LogStatusError, lastErr)
			anthErr(w, http.StatusBadGateway, "upstream_error", "搜索服务暂时不可用，请稍后重试")
			return true
		}
		items, perr := parseSearchResults(data)
		if perr != nil {
			lastErr = perr.Error()
			s.App.MarkFailure(cand.Ch.Ch.ID)
			tried[cand.Ch.Ch.ID] = true
			continue
		}
		frt := time.Since(start).Milliseconds()
		// 一次 Search API 调用就是一次搜索，按次计价。
		s.settle(rc, &cand, "deepseek-search", false, billing.Usage{ImageCount: 1}, frt, start, store.LogStatusSuccess, "")
		s.App.MarkSuccess(cand.Ch.Ch.ID)
		writeJSON(w, http.StatusOK, anthropicSearchResponse(model, items))
		return true
	}

	s.settle(rc, nil, "deepseek-search", false, billing.Usage{}, 0, start, store.LogStatusError, lastErr)
	anthErr(w, http.StatusBadGateway, "upstream_error", "搜索服务暂时不可用，请稍后重试")
	return true
}

// searchQueryFromMessages 取最后一条 user 文本作为搜索词；兼容 DSH 的
// "Perform a web search for the query: xxx" 提示前缀。
func searchQueryFromMessages(body []byte) string {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return ""
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if m.Role != "user" {
			continue
		}
		var text string
		if err := json.Unmarshal(m.Content, &text); err != nil {
			var blocks []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(m.Content, &blocks) != nil {
				continue
			}
			for _, b := range blocks {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					text = b.Text
					break
				}
			}
		}
		text = strings.TrimSpace(text)
		low := strings.ToLower(text)
		if idx := strings.Index(low, "query:"); idx >= 0 && strings.Contains(low[:idx], "web search") {
			text = strings.TrimSpace(text[idx+len("query:"):])
		}
		if text != "" {
			return text
		}
	}
	return ""
}

// parseSearchResults 把 /v1/tools/search 的 results 数组转成 Anthropic web_search_result 条目。
func parseSearchResults(data []byte) ([]map[string]any, error) {
	var resp struct {
		Error   json.RawMessage `json:"error"`
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Summary string `json:"summary"`
			Date    string `json:"date"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, err
	}
	if len(resp.Error) > 0 {
		return nil, &searchError{msg: string(resp.Error)}
	}
	items := make([]map[string]any, 0, len(resp.Results))
	for _, r := range resp.Results {
		if r.URL == "" {
			continue
		}
		item := map[string]any{"type": "web_search_result", "url": r.URL}
		if r.Title != "" {
			item["title"] = r.Title
		}
		if r.Summary != "" {
			item["snippet"] = r.Summary
		}
		if r.Date != "" {
			item["page_age"] = r.Date
		}
		items = append(items, item)
	}
	return items, nil
}

type searchError struct{ msg string }

func (e *searchError) Error() string { return e.msg }

// anthropicSearchResponse 组装 Anthropic Messages 响应，客户端从
// web_search_tool_result 块里读搜索结果。
func anthropicSearchResponse(model string, items []map[string]any) map[string]any {
	return map[string]any{
		"id":      "msg_" + auth.RandomHex(12),
		"type":    "message",
		"role":    "assistant",
		"model":   model,
		"content": []any{map[string]any{
			"type":        "web_search_tool_result",
			"tool_use_id": "srvtoolu_" + auth.RandomHex(8),
			"content":     items,
		}},
		"stop_reason":   "end_turn",
		"stop_sequence": nil,
		"usage":         map[string]any{"input_tokens": 0, "output_tokens": 0},
	}
}
