package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"relay/internal/store"
)

// 聚合结果短缓存：几十万行日志的 sum/group by 要几百毫秒，
// 同一用户在 30 秒内反复刷新页面（仪表盘 + 用量页）没必要重算。
type statCacheEntry struct {
	body    []byte
	expires time.Time
}

var (
	statCacheMu sync.Mutex
	statCache   = map[string]statCacheEntry{}
)

func statCacheGet(key string) ([]byte, bool) {
	statCacheMu.Lock()
	defer statCacheMu.Unlock()
	if e, ok := statCache[key]; ok && time.Now().Before(e.expires) {
		return e.body, true
	}
	return nil, false
}

func statCachePut(key string, body []byte) {
	statCacheMu.Lock()
	defer statCacheMu.Unlock()
	if len(statCache) > 512 {
		for k, v := range statCache {
			if time.Now().After(v.expires) {
				delete(statCache, k)
			}
		}
	}
	statCache[key] = statCacheEntry{body: body, expires: time.Now().Add(15 * time.Second)}
}

// 用量统计：把「拉一批日志在前端求和」换成服务端聚合。
// 日志表现在可能有几十万行（含从 old new-api 导入的历史），
// 前端只取十几条做「最近调用」列表，图表与合计全部走这里。

type statPoint struct {
	T        int64 `json:"t"`
	Requests int64 `json:"requests"`
	Cost     int64 `json:"cost"`
	Tokens   int64 `json:"tokens"`
}

type statTotals struct {
	Requests int64 `json:"requests"`
	Cost     int64 `json:"cost"`
	Tokens   int64 `json:"tokens"`
	Failed   int64 `json:"failed"`
}

// logFilters 构造日志查询的 where 子句（列表与统计共用，保证两处口径一致）。
// userID>0 只查该用户；==0 表示全站。
func logFilters(r *http.Request, userID int64) (string, []any) {
	q := r.URL.Query()
	where := " where 1=1"
	args := []any{}
	if userID > 0 {
		where += " and user_id=?"
		args = append(args, userID)
	}
	if v := strings.TrimSpace(q.Get("username")); v != "" {
		where += " and username like ?"
		args = append(args, "%"+v+"%")
	}
	if v := strings.TrimSpace(q.Get("model")); v != "" {
		where += " and model like ?"
		args = append(args, "%"+v+"%")
	}
	if v := q.Get("token_id"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			where += " and token_id=?"
			args = append(args, n)
		}
	}
	if v := q.Get("channel_id"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			where += " and channel_id=?"
			args = append(args, n)
		}
	}
	if v := q.Get("group"); v != "" {
		where += ` and "group"=?`
		args = append(args, v)
	}
	if v := q.Get("status"); v == "1" || v == "2" {
		where += " and status=?"
		args = append(args, v)
	}
	if v := q.Get("request_id"); v != "" {
		where += " and request_id=?"
		args = append(args, v)
	}
	if v := q.Get("start"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			where += " and created_at>=?"
			args = append(args, n)
		}
	}
	if v := q.Get("end"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			where += " and created_at<?"
			args = append(args, n)
		}
	}
	return where, args
}

// clientTZ 返回客户端时区偏移（秒，东为正）。前端传 tz=-(new Date().getTimezoneOffset())*60，
// 这样香港机器跑 UTC 也能按用户本地自然日分桶。
func clientTZ(r *http.Request) int64 {
	if v := r.URL.Query().Get("tz"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= -50400 && n <= 50400 {
			return n
		}
	}
	_, off := time.Now().Zone()
	return int64(off)
}

func totalsOf(db *store.Store, where string, args []any) statTotals {
	var t statTotals
	// 一次扫描同时得出「命中数 / 消费 / tokens / 失败数」，管理端成功率不用再扫一遍
	_ = db.DB().QueryRow(`select count(*), coalesce(sum(cost),0),
		coalesce(sum(prompt_tokens+completion_tokens),0),
		coalesce(sum(case when status<>1 then 1 else 0 end),0) from logs`+where, args...).
		Scan(&t.Requests, &t.Cost, &t.Tokens, &t.Failed)
	return t
}

// bucketsOf 按固定宽度分桶（3600=小时，86400=天），时区用服务器本地时区。
func bucketsOf(db *store.Store, where string, args []any, width int64, since int64, off int64) []statPoint {
	// (created_at + off) / width 得到本地时区的桶序号；再换回 epoch。
	q := `select ((created_at + ?) / ?) * ? - ? as b, count(*), coalesce(sum(cost),0),
		coalesce(sum(prompt_tokens+completion_tokens),0)
		from logs` + where + ` and created_at >= ? group by b order by b`
	qargs := append([]any{off, width, width, off}, args...)
	qargs = append(qargs, since)

	rows, err := db.DB().Query(q, qargs...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []statPoint{}
	for rows.Next() {
		var p statPoint
		if err := rows.Scan(&p.T, &p.Requests, &p.Cost, &p.Tokens); err != nil {
			continue
		}
		out = append(out, p)
	}
	return out
}

// HandleUserStats 个人用量统计。
// GET /api/user/stats?start=&end=&model=&token_id=&buckets=1
func (s *Server) HandleUserStats(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	s.writeStats(w, r, u.ID)
}

// HandleAdminStats 全站用量统计（同参数，可加 group/status 过滤）。
func (s *Server) HandleAdminStats(w http.ResponseWriter, r *http.Request) {
	s.writeStats(w, r, 0)
}

func (s *Server) writeStats(w http.ResponseWriter, r *http.Request, userID int64) {
	cacheKey := strconv.FormatInt(userID, 10) + "|" + r.URL.RawQuery
	if body, ok := statCacheGet(cacheKey); ok {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Stats-Cache", "hit")
		_, _ = w.Write(body)
		return
	}
	db := s.App.Store()
	where, args := logFilters(r, userID)

	tz := clientTZ(r)
	now := time.Now()
	// 客户端本地自然日零点
	todayStart := ((now.Unix()+tz)/86400)*86400 - tz

	resp := map[string]any{
		"buckets": map[string]any{},
	}

	resp["totals"] = totalsOf(db, where, args)
	{
		tw, ta := logFilters(r, userID)
		tw += " and created_at>=?"
		ta = append(ta, todayStart)
		resp["today"] = totalsOf(db, tw, ta)
	}

	// 成功/失败分布（管理端算成功率），来自同一次聚合，不再额外扫表
	if tot, ok := resp["totals"].(statTotals); ok {
		resp["by_status"] = map[string]int64{"1": tot.Requests - tot.Failed, "2": tot.Failed}
	}

	if r.URL.Query().Get("buckets") != "0" {
		days := int64(30)
		if v := r.URL.Query().Get("days"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n <= 365 {
				days = n
			}
		}
		daySince := todayStart - (days-1)*86400
		hourSince := ((now.Unix()+tz)/3600)*3600 - tz - 23*3600
		resp["buckets"] = map[string]any{
			"daily":  bucketsOf(db, where, args, 86400, daySince, tz),
			"hourly": bucketsOf(db, where, args, 3600, hourSince, tz),
			"days":   days,
			"today":  todayStart,
			"tz":     tz,
		}
	}
	if body, err := json.Marshal(resp); err == nil {
		statCachePut(cacheKey, body)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(body)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---------- 按密钥聚合 ----------

// usageKeyDay 是某把密钥在某个自然日的用量。
type usageKeyDay struct {
	Day        int64 `json:"day"`
	Requests   int64 `json:"requests"`
	Prompt     int64 `json:"prompt"`
	CacheRead  int64 `json:"cache_read"`
	Completion int64 `json:"completion"`
	Cost       int64 `json:"cost"`
}

// usageKey 是一把密钥在查询区间内的汇总 + 分日明细。
type usageKey struct {
	TokenID    int64         `json:"token_id"`
	Name       string        `json:"name"`
	Requests   int64         `json:"requests"`
	Prompt     int64         `json:"prompt"`
	CacheRead  int64         `json:"cache_read"`
	Completion int64         `json:"completion"`
	Cost       int64         `json:"cost"`
	Daily      []usageKeyDay `json:"daily"`
}

// HandleUserUsageByKey 按密钥 + 自然日聚合个人用量。
// 用量页的「按密钥」视图用它，避免前端拉几万条明细自己累加。
func (s *Server) HandleUserUsageByKey(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	q := r.URL.Query()
	tz := clientTZ(r)
	now := time.Now()

	days := int64(7)
	if v := q.Get("days"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n <= 90 {
			days = n
		}
	}
	today := ((now.Unix()+tz)/86400)*86400 - tz
	since := today - (days-1)*86400
	if v := q.Get("start"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n < since {
			since = ((n+tz)/86400)*86400 - tz
			days = (today-since)/86400 + 1
		}
	}

	where := " where user_id=?"
	args := []any{u.ID}
	if m := strings.TrimSpace(q.Get("model")); m != "" {
		where += " and model like ?"
		args = append(args, "%"+m+"%")
	}
	where += " and created_at>=?"
	args = append(args, since)

	db := s.App.Store()
	qargs := append([]any{tz, tz}, args...)
	rows, err := db.DB().Query(`select token_id, coalesce(token_name,''),
		((created_at+?)/86400)*86400-? as day,
		count(*), coalesce(sum(prompt_tokens),0), coalesce(sum(cache_read_tokens),0),
		coalesce(sum(completion_tokens),0), coalesce(sum(cost),0)
		from logs`+where+` group by 1,2,3 order by day`, qargs...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "统计失败，请稍后重试")
		return
	}
	defer rows.Close()

	byKey := map[int64]*usageKey{}
	order := []int64{}
	for rows.Next() {
		var (
			tokenID int64
			name    string
			day     usageKeyDay
		)
		if err := rows.Scan(&tokenID, &name, &day.Day, &day.Requests, &day.Prompt, &day.CacheRead, &day.Completion, &day.Cost); err != nil {
			continue
		}
		k := byKey[tokenID]
		if k == nil {
			k = &usageKey{TokenID: tokenID, Name: name}
			byKey[tokenID] = k
			order = append(order, tokenID)
		}
		if k.Name == "" {
			k.Name = name
		}
		k.Requests += day.Requests
		k.Prompt += day.Prompt
		k.CacheRead += day.CacheRead
		k.Completion += day.Completion
		k.Cost += day.Cost
		k.Daily = append(k.Daily, day)
	}

	out := make([]usageKey, 0, len(order))
	for _, id := range order {
		k := byKey[id]
		k.Daily = fillKeyDays(k.Daily, since, days)
		out = append(out, *k)
	}
	// 消费高的排前面
	sort.SliceStable(out, func(i, j int) bool { return out[i].Cost > out[j].Cost })

	writeJSON(w, http.StatusOK, map[string]any{
		"tz":    tz,
		"today": today,
		"since": since,
		"days":  days,
		"keys":  out,
	})
}

// fillKeyDays 把缺的日期补 0，前端画柱状图不用自己对齐。
func fillKeyDays(days []usageKeyDay, since int64, n int64) []usageKeyDay {
	have := make(map[int64]usageKeyDay, len(days))
	for _, d := range days {
		have[d.Day] = d
	}
	out := make([]usageKeyDay, 0, n)
	for i := int64(0); i < n; i++ {
		day := since + i*86400
		if d, ok := have[day]; ok {
			out = append(out, d)
		} else {
			out = append(out, usageKeyDay{Day: day})
		}
	}
	return out
}
