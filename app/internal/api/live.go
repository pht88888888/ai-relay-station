package api

import (
	"net/http"
	"strconv"
	"time"
)

// 实时负载：RPM、在途请求、活跃用户数、近一小时的每分钟请求数。
// 日志是在请求结束时落库的，所以「正在处理」必须看内存计数，不能看日志。

type livePoint struct {
	T        int64 `json:"t"`        // 分钟起点
	Requests int64 `json:"requests"` // 该分钟完成的请求数
	Tokens   int64 `json:"tokens"`   // 该分钟消耗的 token（输入+输出）
}

// HandleLive GET /api/live?minutes=60
// 普通用户只看自己；管理员看全站（?scope=all 或管理员默认全站可用 scope=me）。
func (s *Server) HandleLive(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	if u == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "请先登录")
		return
	}
	admin := u.IsAdmin()
	scope := r.URL.Query().Get("scope")
	all := admin && scope != "me"

	minutes := 60
	if v := r.URL.Query().Get("minutes"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 5 && n <= 720 {
			minutes = n
		}
	}
	now := time.Now().Unix()
	since := now - int64(minutes)*60

	args := []any{since}
	where := " created_at >= ?"
	if !all {
		where += " and user_id = ?"
		args = append(args, u.ID)
	}
	db := s.App.Store().DB()

	var rpm1m, rpm5m, users5m, tokens5m, peak int64
	var tok1m, tok5m, tokIn5m, tokOut5m int64

	// 近 1 分钟与近 5 分钟完成量
	row := db.QueryRow(`select
		coalesce(sum(case when created_at >= ? then 1 else 0 end),0),
		count(*)
		from logs where`+where, append([]any{now - 60}, args...)...)
	_ = row.Scan(&rpm1m, &rpm5m)
	rpm5m = rpm5m / 5

	// 近 5 分钟活跃用户 / 密钥（全站视角才有意义，但用户视角也返回自己的）
	if all {
		_ = db.QueryRow(`select count(distinct user_id), count(distinct token_id)
			from logs where created_at >= ?`, now-300).Scan(&users5m, &tokens5m)
	} else {
		users5m = 1
		_ = db.QueryRow(`select count(distinct token_id) from logs where created_at >= ? and user_id = ?`,
			now-300, u.ID).Scan(&tokens5m)
	}

	// token 吞吐：近 1 分钟与近 5 分钟的输入/输出量
	tokWhere := " created_at >= ?"
	tokArgs := []any{now - 300}
	if !all {
		tokWhere += " and user_id = ?"
		tokArgs = append(tokArgs, u.ID)
	}
	_ = db.QueryRow(`select coalesce(sum(prompt_tokens),0), coalesce(sum(completion_tokens),0),
		coalesce(sum(case when created_at >= ? then prompt_tokens + completion_tokens else 0 end),0)
		from logs where`+tokWhere, append([]any{now - 60}, tokArgs...)...).Scan(&tokIn5m, &tokOut5m, &tok1m)
	tok5m = tokIn5m + tokOut5m

	// 每分钟曲线
	series := make([]livePoint, 0, minutes)
	rows, err := db.Query(`select (created_at/60)*60 t, count(*), coalesce(sum(prompt_tokens+completion_tokens),0)
		from logs where`+where+` group by t order by t`, args...)
	if err == nil {
		byMinute := map[int64]int64{}
		tokByMinute := map[int64]int64{}
		for rows.Next() {
			var t, n, tok int64
			if err := rows.Scan(&t, &n, &tok); err == nil {
				byMinute[t] = n
				tokByMinute[t] = tok
			}
		}
		rows.Close()
		start := (now / 60) * 60
		for t := start - int64(minutes-1)*60; t <= start; t += 60 {
			n := byMinute[t]
			if n > peak {
				peak = n
			}
			series = append(series, livePoint{T: t, Requests: n, Tokens: tokByMinute[t]})
		}
	}

	inflight := s.inflight.Load()
	if !all {
		inflight = s.UserInflight(u.ID)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"scope":        map[bool]string{true: "all", false: "me"}[all],
		"inflight":     inflight,        // 正在处理的请求数
		"active_users": s.ActiveUsers(), // 此刻有人在跑的用户数（全球）
		"rpm":          rpm1m,           // 最近 1 分钟完成数
		"rpm_avg5m":    rpm5m,           // 最近 5 分钟平均每分钟
		"rpm_peak":     peak,            // 区间内每分钟峰值
		"users_5m":     users5m,         // 近 5 分钟有调用的用户数
		"tokens_5m":    tokens5m,        // 近 5 分钟有调用的密钥数
		"tok_1m":       tok1m,           // 最近 1 分钟消耗 token（输入+输出）
		"tok_5m":       tok5m,           // 最近 5 分钟消耗 token
		"tok_in_5m":    tokIn5m,         // 最近 5 分钟输入 token
		"tok_out_5m":   tokOut5m,        // 最近 5 分钟输出 token
		"series":       series,
		"minutes":      minutes,
		"server_time":  now,
	})
}
