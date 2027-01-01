package store

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 日志按小时预聚合（rollup）。
//
// 目的：统计分析页要按模型/渠道汇总 tokens、金额、耗时、延迟分布，
// 直接在几十万行的 logs 上 group by 每次要几百毫秒到几秒。这里把
// 「小时 × 模型 × 渠道」的聚合结果落到 log_hourly，查询变成扫几千行。
//
// 一致性：log_hourly 是派生表，最近几小时由后台每分钟重算（覆盖写），
// 历史由首次启动时一次性回填。日志只增不改，所以重算幂等。

// HourlyRow 是 log_hourly 的一行。
type HourlyRow struct {
	Hour        int64
	Model       string
	ChannelID   int64
	Requests    int64
	Failed      int64
	Prompt      int64
	Completion  int64
	CacheRead   int64
	CacheWrite  int64
	Cost        int64
	OKCount     int64
	OKTokens    int64
	OKDurSum    int64
	FirstSum    int64
	FirstCount  int64
	LatencyHist map[int64]int64 // 秒 → 次数（仅成功请求）
}

// RefreshRollup 重算 hour >= fromHour 的聚合（整点对齐）。
func (s *Store) RefreshRollup(fromHour int64) error {
	fromHour = fromHour / 3600 * 3600
	db := s.DB()

	// 主聚合
	type key struct {
		hour  int64
		model string
		ch    int64
	}
	rows := map[key]*HourlyRow{}
	res, err := db.Query(`select created_at/3600*3600 h, model, channel_id,
		count(*),
		coalesce(sum(case when status<>1 then 1 else 0 end),0),
		coalesce(sum(prompt_tokens),0),
		coalesce(sum(completion_tokens),0),
		coalesce(sum(cache_read_tokens),0),
		coalesce(sum(cache_write_tokens),0),
		coalesce(sum(cost),0),
		coalesce(sum(case when status=1 then 1 else 0 end),0),
		coalesce(sum(case when status=1 then prompt_tokens+completion_tokens else 0 end),0),
		coalesce(sum(case when status=1 then duration_ms else 0 end),0),
		coalesce(sum(case when status=1 then first_token_ms else 0 end),0),
		coalesce(sum(case when status=1 and first_token_ms>0 then 1 else 0 end),0)
		from logs where created_at >= ? group by h, model, channel_id`, fromHour)
	if err != nil {
		return err
	}
	for res.Next() {
		r := &HourlyRow{LatencyHist: map[int64]int64{}}
		if err := res.Scan(&r.Hour, &r.Model, &r.ChannelID, &r.Requests, &r.Failed, &r.Prompt, &r.Completion,
			&r.CacheRead, &r.CacheWrite, &r.Cost, &r.OKCount, &r.OKTokens, &r.OKDurSum, &r.FirstSum, &r.FirstCount); err != nil {
			continue
		}
		rows[key{r.Hour, r.Model, r.ChannelID}] = r
	}
	res.Close()

	// 延迟分布（成功请求，按秒）
	lat, err := db.Query(`select created_at/3600*3600 h, model, channel_id,
		min(duration_ms/1000, 300) s, count(*)
		from logs where created_at >= ? and status=1 group by h, model, channel_id, s`, fromHour)
	if err == nil {
		for lat.Next() {
			var (
				h, ch, sec, n int64
				model         string
			)
			if err := lat.Scan(&h, &model, &ch, &sec, &n); err != nil {
				continue
			}
			if r := rows[key{h, model, ch}]; r != nil {
				r.LatencyHist[sec] += n
			}
		}
		lat.Close()
	}

	tx, err := s.WDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`delete from log_hourly where hour >= ?`, fromHour); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`insert or replace into log_hourly
		(hour, model, channel_id, requests, failed, prompt_tokens, completion_tokens,
		 cache_read_tokens, cache_write_tokens, cost, ok_cnt, ok_tokens, ok_dur_sum,
		 frt_sum, frt_cnt, lat_hist)
		values (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		hist := encodeHist(r.LatencyHist)
		if _, err := stmt.Exec(r.Hour, r.Model, r.ChannelID, r.Requests, r.Failed, r.Prompt, r.Completion,
			r.CacheRead, r.CacheWrite, r.Cost, r.OKCount, r.OKTokens, r.OKDurSum,
			r.FirstSum, r.FirstCount, hist); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func encodeHist(h map[int64]int64) string {
	if len(h) == 0 {
		return "{}"
	}
	keys := make([]int64, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	var b strings.Builder
	b.WriteString("{")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`"`)
		b.WriteString(strconv.FormatInt(k, 10))
		b.WriteString(`":`)
		b.WriteString(strconv.FormatInt(h[k], 10))
	}
	b.WriteString("}")
	return b.String()
}

// DecodeHist 解析 lat_hist。
func DecodeHist(s string) map[int64]int64 {
	out := map[int64]int64{}
	if s == "" || s == "{}" {
		return out
	}
	var m map[string]int64
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return out
	}
	for k, v := range m {
		if sec, err := strconv.ParseInt(k, 10, 64); err == nil {
			out[sec] = v
		}
	}
	return out
}

// HourlyRange 读出 [from, to) 的预聚合行。
func (s *Store) HourlyRange(from, to int64) ([]HourlyRow, error) {
	rows, err := s.DB().Query(`select hour, model, channel_id, requests, failed, prompt_tokens,
		completion_tokens, cache_read_tokens, cache_write_tokens, cost, ok_cnt, ok_tokens,
		ok_dur_sum, frt_sum, frt_cnt, lat_hist
		from log_hourly where hour >= ? and hour < ? order by hour`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HourlyRow{}
	for rows.Next() {
		var r HourlyRow
		var hist string
		if err := rows.Scan(&r.Hour, &r.Model, &r.ChannelID, &r.Requests, &r.Failed, &r.Prompt,
			&r.Completion, &r.CacheRead, &r.CacheWrite, &r.Cost, &r.OKCount, &r.OKTokens,
			&r.OKDurSum, &r.FirstSum, &r.FirstCount, &hist); err != nil {
			continue
		}
		r.LatencyHist = DecodeHist(hist)
		out = append(out, r)
	}
	return out, nil
}

// BackfillRollup 首次启动时把历史日志补进 log_hourly。用选项表打标记避免重复回填。
func (s *Store) BackfillRollup() error {
	var v string
	_ = s.DB().QueryRow(`select value from options where key='rollup.version'`).Scan(&v)
	if v == "1" {
		// 已回填过：只补最近 3 小时（进程可能停机过）
		return s.RefreshRollup(nowHour() - 3*3600)
	}
	if err := s.RefreshRollup(0); err != nil {
		return err
	}
	_, err := s.WDB().Exec(`insert into options(key, value) values('rollup.version','1')
		on conflict(key) do update set value='1'`)
	return err
}

// nowHour 当前 UTC 整点。
func nowHour() int64 { return time.Now().Unix() / 3600 * 3600 }
