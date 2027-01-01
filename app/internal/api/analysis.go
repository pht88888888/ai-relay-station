package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"relay/internal/store"
)

// 统计分析：Token 用量、性能（耗时/首字/成功率）、每亿 token 花费。
// 数据来自 log_hourly 预聚合表（后台每分钟刷新），几十万行日志也能毫秒级出图。

type analysisTotals struct {
	Requests      int64   `json:"requests"`
	Failed        int64   `json:"failed"`
	OK            int64   `json:"ok"`
	Prompt        int64   `json:"prompt_tokens"`
	Completion    int64   `json:"completion_tokens"`
	CacheRead     int64   `json:"cache_read_tokens"`
	CacheWrite    int64   `json:"cache_write_tokens"`
	Tokens        int64   `json:"tokens"`
	Cost          int64   `json:"cost"`
	CostPer100M   float64 `json:"cost_per_100m"`
	AvgDurationMs int64   `json:"avg_duration_ms"`
	AvgFirstMs    int64   `json:"avg_first_token_ms"`
	TokensPerSec  float64 `json:"tokens_per_sec"`
	P50Ms         int64   `json:"p50_ms"`
	P95Ms         int64   `json:"p95_ms"`
	OkRate        float64 `json:"ok_rate"`
}

type analysisBreakdown struct {
	Key           string  `json:"key"`
	Name          string  `json:"name"`
	Requests      int64   `json:"requests"`
	Failed        int64   `json:"failed"`
	Prompt        int64   `json:"prompt_tokens"`
	Completion    int64   `json:"completion_tokens"`
	CacheRead     int64   `json:"cache_read_tokens"`
	CacheWrite    int64   `json:"cache_write_tokens"`
	Tokens        int64   `json:"tokens"`
	Cost          int64   `json:"cost"`
	CostPer100M   float64 `json:"cost_per_100m"`
	ListPer100M   float64 `json:"list_per_100m"`
	AvgDurationMs int64   `json:"avg_duration_ms"`
	AvgFirstMs    int64   `json:"avg_first_token_ms"`
	P50Ms         int64   `json:"p50_ms"`
	P95Ms         int64   `json:"p95_ms"`
	TokensPerSec  float64 `json:"tokens_per_sec"`
	OkRate        float64 `json:"ok_rate"`
	InputPrice    float64 `json:"input_price"`
	OutputPrice   float64 `json:"output_price"`
}

type analysisDay struct {
	T          int64 `json:"t"`
	Requests   int64 `json:"requests"`
	Failed     int64 `json:"failed"`
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
	CacheRead  int64 `json:"cache_read_tokens"`
	Cost       int64 `json:"cost"`
	Tokens     int64 `json:"tokens"`
}

// 延迟分布：按秒分桶，>=300s 归入最后一桶
const latBucketCap = 300

type aggAcc struct {
	requests, failed, prompt, completion, cacheRead, cacheWrite, cost int64
	okCnt, okTokens, okDur, frtSum, frtCnt                            int64
	hist                                                              map[int64]int64
}

func newAcc() *aggAcc { return &aggAcc{hist: map[int64]int64{}} }

func (a *aggAcc) add(r store.HourlyRow) {
	a.requests += r.Requests
	a.failed += r.Failed
	a.prompt += r.Prompt
	a.completion += r.Completion
	a.cacheRead += r.CacheRead
	a.cacheWrite += r.CacheWrite
	a.cost += r.Cost
	a.okCnt += r.OKCount
	a.okTokens += r.OKTokens
	a.okDur += r.OKDurSum
	a.frtSum += r.FirstSum
	a.frtCnt += r.FirstCount
	for k, v := range r.LatencyHist {
		a.hist[k] += v
	}
}

func percentile(hist map[int64]int64, total int64, p float64) int64 {
	if total <= 0 || len(hist) == 0 {
		return 0
	}
	target := int64(float64(total) * p)
	if target < 1 {
		target = 1
	}
	keys := make([]int64, 0, len(hist))
	for k := range hist {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var acc int64
	for _, k := range keys {
		acc += hist[k]
		if acc >= target {
			return k * 1000
		}
	}
	return latBucketCap * 1000
}

func (a *aggAcc) apply(t *analysisTotals) {
	t.Requests = a.requests
	t.Failed = a.failed
	t.OK = a.requests - a.failed
	t.Prompt = a.prompt
	t.Completion = a.completion
	t.CacheRead = a.cacheRead
	t.CacheWrite = a.cacheWrite
	t.Tokens = a.prompt + a.completion
	t.Cost = a.cost
	if t.Tokens > 0 {
		t.CostPer100M = float64(a.cost) / 1e6 / float64(t.Tokens) * 1e8
	}
	if a.okCnt > 0 {
		t.AvgDurationMs = a.okDur / a.okCnt
	}
	if a.frtCnt > 0 {
		t.AvgFirstMs = a.frtSum / a.frtCnt
	}
	if a.okDur > 0 {
		t.TokensPerSec = float64(a.okTokens) / (float64(a.okDur) / 1000)
	}
	if a.requests > 0 {
		t.OkRate = float64(a.requests-a.failed) / float64(a.requests) * 100
	}
	t.P50Ms = percentile(a.hist, a.okCnt, 0.50)
	t.P95Ms = percentile(a.hist, a.okCnt, 0.95)
}

// HandleAdminAnalysis GET /api/admin/analysis?start=&end=&model=&tz=
func (s *Server) HandleAdminAnalysis(w http.ResponseWriter, r *http.Request) {
	cacheKey := "analysis|" + r.URL.RawQuery
	if body, ok := statCacheGet(cacheKey); ok {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(body)
		return
	}
	tz := clientTZ(r)
	q := r.URL.Query()

	now := time.Now().Unix()
	to := ((now + tz) / 3600 * 3600) - tz + 3600 // 含当前小时
	var from int64
	if v := q.Get("start"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			from = ((n + tz) / 3600 * 3600) - tz
		}
	}
	if v := q.Get("end"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			to = ((n + tz) / 3600 * 3600) - tz + 3600
		}
	}
	model := strings.TrimSpace(q.Get("model"))

	rows, err := s.App.Store().HourlyRange(from, to)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "统计查询失败")
		return
	}

	models := map[string]*aggAcc{}
	channels := map[int64]*aggAcc{}
	days := map[int64]*aggAcc{}
	total := newAcc()
	for _, row := range rows {
		if model != "" && !strings.Contains(row.Model, model) {
			continue
		}
		total.add(row)
		if models[row.Model] == nil {
			models[row.Model] = newAcc()
		}
		models[row.Model].add(row)
		if channels[row.ChannelID] == nil {
			channels[row.ChannelID] = newAcc()
		}
		channels[row.ChannelID].add(row)
		dayKey := ((row.Hour+tz)/86400)*86400 - tz
		if days[dayKey] == nil {
			days[dayKey] = newAcc()
		}
		days[dayKey].add(row)
	}

	// 标价（$/M tokens）：用于对比实付价与牌价
	prices := map[string][2]float64{}
	if rs, err := s.App.Store().DB().Query(`select name, input_price, output_price from models`); err == nil {
		for rs.Next() {
			var n string
			var in, out float64
			if err := rs.Scan(&n, &in, &out); err == nil {
				prices[n] = [2]float64{in, out}
			}
		}
		rs.Close()
	}
	// 渠道名（日志里可能没存）
	channelNames := map[int64]string{}
	if rs, err := s.App.Store().DB().Query(`select id, name from channels`); err == nil {
		for rs.Next() {
			var id int64
			var name string
			if err := rs.Scan(&id, &name); err == nil {
				channelNames[id] = name
			}
		}
		rs.Close()
	}

	out := map[string]any{}
	tot := analysisTotals{}
	total.apply(&tot)
	out["totals"] = tot

	modelList := make([]analysisBreakdown, 0, len(models))
	for name, a := range models {
		b := analysisBreakdown{Key: name, Name: name}
		var t analysisTotals
		a.apply(&t)
		b.Requests, b.Failed = t.Requests, t.Failed
		b.Prompt, b.Completion, b.CacheRead, b.CacheWrite = a.prompt, a.completion, a.cacheRead, a.cacheWrite
		b.Tokens, b.Cost = t.Tokens, t.Cost
		b.CostPer100M, b.AvgDurationMs, b.AvgFirstMs = t.CostPer100M, t.AvgDurationMs, t.AvgFirstMs
		b.P50Ms, b.P95Ms, b.TokensPerSec, b.OkRate = t.P50Ms, t.P95Ms, t.TokensPerSec, t.OkRate
		if p, ok := prices[name]; ok {
			b.InputPrice, b.OutputPrice = p[0], p[1]
			if b.Tokens > 0 {
				b.ListPer100M = (float64(a.prompt)*p[0] + float64(a.completion)*p[1]) / 1e6 / float64(b.Tokens) * 1e8
			}
		}
		modelList = append(modelList, b)
	}
	sort.Slice(modelList, func(i, j int) bool { return modelList[i].Cost > modelList[j].Cost })
	out["models"] = modelList

	channelList := make([]analysisBreakdown, 0, len(channels))
	for id, a := range channels {
		b := analysisBreakdown{Key: strconv.FormatInt(id, 10), Name: channelNames[id]}
		if b.Name == "" {
			b.Name = "#" + b.Key
		}
		var t analysisTotals
		a.apply(&t)
		b.Requests, b.Failed = t.Requests, t.Failed
		b.Prompt, b.Completion, b.CacheRead, b.CacheWrite = a.prompt, a.completion, a.cacheRead, a.cacheWrite
		b.Tokens, b.Cost = t.Tokens, t.Cost
		b.CostPer100M, b.AvgDurationMs, b.AvgFirstMs = t.CostPer100M, t.AvgDurationMs, t.AvgFirstMs
		b.P95Ms, b.TokensPerSec, b.OkRate = t.P95Ms, t.TokensPerSec, t.OkRate
		channelList = append(channelList, b)
	}
	sort.Slice(channelList, func(i, j int) bool { return channelList[i].Requests > channelList[j].Requests })
	out["channels"] = channelList

	dayList := make([]analysisDay, 0, len(days))
	for t, a := range days {
		dayList = append(dayList, analysisDay{
			T: t, Requests: a.requests, Failed: a.failed, Prompt: a.prompt,
			Completion: a.completion, CacheRead: a.cacheRead, Cost: a.cost,
			Tokens: a.prompt + a.completion,
		})
	}
	sort.Slice(dayList, func(i, j int) bool { return dayList[i].T < dayList[j].T })
	out["daily"] = dayList

	hist := make([]map[string]int64, 0, len(total.hist))
	keys := make([]int64, 0, len(total.hist))
	for k := range total.hist {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, k := range keys {
		hist = append(hist, map[string]int64{"sec": k, "count": total.hist[k]})
	}
	out["latency_hist"] = hist
	out["range"] = map[string]int64{"from": from, "to": to, "tz": tz}

	if body, err := json.Marshal(out); err == nil {
		statCachePut(cacheKey, body)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(body)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------- 连通性检测 ----------

// HandleChannelTest 对一个渠道发起轻量上游探测（拉模型列表），返回耗时与状态。
// POST /api/admin/channel/test {"id": 12}
func (s *Server) HandleChannelTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
	}
	if err := jsonBody(r, &req); err != nil || req.ID <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "缺少渠道 id")
		return
	}
	var name, baseURL, apiKey, typ string
	if err := s.App.Store().DB().QueryRow(
		`select name, base_url, api_key, type from channels where id=?`, req.ID).
		Scan(&name, &baseURL, &apiKey, &typ); err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "渠道不存在")
		return
	}
	resp := probeUpstream(baseURL, apiKey, typ)
	resp["id"] = req.ID
	resp["name"] = name
	resp["base_url"] = baseURL
	writeJSON(w, http.StatusOK, resp)
}

// HandleSiteTest 站点自身探测：验证进程与数据库可用。
// GET /api/admin/site/test
func (s *Server) HandleSiteTest(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var n int64
	errText := ""
	if err := s.App.Store().DB().QueryRow(`select count(*) from channels where status=1`).Scan(&n); err != nil {
		errText = err.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         errText == "",
		"latency_ms": time.Since(start).Milliseconds(),
		"channels":   n,
		"version":    s.App.Version(),
		"error":      errText,
	})
}

// probeUpstream 对上游发一个最轻的请求（GET /v1/models）测连通与延迟。
// 不消耗 token、不产生计费；超时 12 秒。
func probeUpstream(baseURL, apiKey, typ string) map[string]any {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return map[string]any{"ok": false, "error": "渠道没有配置 Base URL", "latency_ms": 0}
	}
	var target string
	if strings.HasSuffix(base, "/v1") {
		target = base + "/models"
	} else {
		target = base + "/v1/models"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error(), "latency_ms": 0}
	}
	key := strings.TrimSpace(apiKey)
	if i := strings.IndexByte(key, ','); i > 0 {
		key = key[:i]
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
		if strings.Contains(strings.ToLower(typ), "claude") || strings.Contains(strings.ToLower(typ), "anthropic") {
			req.Header.Set("x-api-key", key)
			req.Header.Set("anthropic-version", "2023-06-01")
		}
	}
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		msg := err.Error()
		if ctx.Err() != nil {
			msg = "请求超时（12 秒）"
		}
		return map[string]any{"ok": false, "error": msg, "latency_ms": latency, "target": target}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	out := map[string]any{
		"ok":         resp.StatusCode >= 200 && resp.StatusCode < 300,
		"status":     resp.StatusCode,
		"latency_ms": latency,
		"target":     target,
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && len(parsed.Data) > 0 {
		out["models"] = len(parsed.Data)
		out["sample"] = parsed.Data[0].ID
	}
	if resp.StatusCode >= 400 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 240 {
			snippet = snippet[:240]
		}
		out["error"] = "上游返回 " + strconv.Itoa(resp.StatusCode) + "：" + snippet
	}
	return out
}
