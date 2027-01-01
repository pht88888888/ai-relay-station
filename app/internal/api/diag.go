package api

import (
	"context"
	"net/http"
	"sort"
	"time"

	"relay/internal/router"
)

// 普通用户的连通性自检：只看「你分组里能用的模型」通不通、多快，
// 不暴露渠道名、上游地址与任何密钥。
// POST /api/user/diag {"model": "可选，只测某个模型"}
func (s *Server) HandleUserDiag(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	if u == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "请先登录")
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	_ = jsonBody(r, &req)

	group := u.Group
	if group == "" {
		group = "default"
	}
	models := router.AvailableModels(s.App, group)
	if len(models) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"group": group, "models": []any{},
			"items": []any{}, "ok": 0, "total": 0,
			"message": "当前分组没有可用模型，请联系管理员",
		})
		return
	}
	if req.Model != "" {
		keep := models[:0]
		for _, m := range models {
			if m == req.Model {
				keep = append(keep, m)
			}
		}
		models = keep
	}
	if len(models) > 8 {
		models = models[:8]
	}

	// 每个模型取一个可用渠道探测 /v1/models，结果按模型聚合（用户视角不区分渠道）。
	type result struct {
		Model     string `json:"model"`
		OK        bool   `json:"ok"`
		Status    int    `json:"status"`
		LatencyMS int64  `json:"latency_ms"`
		Error     string `json:"error,omitempty"`
	}
	type probe struct {
		model string
		base  string
		key   string
		typ   string
	}
	seen := map[string]bool{}
	probes := []probe{}
	tried := map[int64]bool{}
	for _, m := range models {
		for _, c := range router.Pick(s.App, group, m, tried) {
			if seen[m] {
				break
			}
			seen[m] = true
			probes = append(probes, probe{model: m, base: c.Ch.Ch.BaseURL, key: c.Ch.Ch.APIKey, typ: c.Ch.Ch.Type})
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	ch := make(chan result, len(probes))
	sem := make(chan struct{}, 4)
	for _, p := range probes {
		go func(p probe) {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			res := probeUpstream(p.base, p.key, p.typ)
			out := result{Model: p.model}
			out.OK, _ = res["ok"].(bool)
			if v, ok := res["status"].(int); ok {
				out.Status = v
			}
			if v, ok := res["latency_ms"].(int64); ok {
				out.LatencyMS = v
			}
			if v, ok := res["error"].(string); ok {
				out.Error = v
			}
			ch <- out
		}(p)
	}

	items := make([]result, 0, len(probes))
	okCnt := 0
	for i := 0; i < len(probes); i++ {
		select {
		case it := <-ch:
			if it.OK {
				okCnt++
			}
			items = append(items, it)
		case <-ctx.Done():
			i = len(probes)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].OK != items[j].OK {
			return items[i].OK
		}
		return items[i].LatencyMS < items[j].LatencyMS
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"group":  group,
		"total":  len(probes),
		"ok":     okCnt,
		"items":  items,
		"models": models,
	})
}
