package billing

import (
	"math"
	"time"

	"relay/internal/app"
	"relay/internal/store"
)

// Usage 是计费所需的全部用量。
type Usage struct {
	PromptTokens     int64
	CompletionTokens int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	// CacheWrite1hTokens 是 CacheWriteTokens 中按 1 小时 TTL 写入的部分。
	// Anthropic 的 1h 写入单价是输入价的 2 倍，不能用默认 5m 写入价计费。
	CacheWrite1hTokens int64
	ImageCount         int64
}

// Total 返回用于分档判断的总长度。
func (u Usage) Total() int64 {
	return u.PromptTokens + u.CompletionTokens
}

// Cost 计算一次请求的成本，单位微美元（按当前时刻的峰谷价）。
func Cost(m *app.ModelRuntime, groupRatio float64, u Usage) int64 {
	return CostAt(m, groupRatio, u, time.Now())
}

// CostAt 与 Cost 相同，但可指定时刻，便于对账与测试。
// 口径：每个 token 的成本 = 价格($/M)，量纲正好是 µ$；再乘峰谷倍率与分组倍率，最后四舍五入。
func CostAt(m *app.ModelRuntime, groupRatio float64, u Usage, now time.Time) int64 {
	if m == nil {
		return 0
	}
	if groupRatio <= 0 {
		groupRatio = 1
	}

	timeMul := m.TimeMultiplier(now)
	if timeMul <= 0 {
		timeMul = 1
	}

	in, out, cr, cw := m.InputPrice, m.OutputPrice, m.CacheReadPrice, m.CacheWritePrice
	per := m.PerRequestPrice
	if t := pickTier(m.Tiers, u.Total()); t != nil {
		in, out, cr, cw = t.Input, t.Output, t.CacheRead, t.CacheWrite
		if t.PerRequest > 0 {
			per = t.PerRequest
		}
	}

	if per > 0 {
		n := u.ImageCount
		if n <= 0 {
			n = 1
		}
		return int64(math.Round(per * 1e6 * groupRatio * timeMul * float64(n)))
	}

	// 缓存命中部分不该再按全价收：prompt 里已含 cache read，扣掉后再按 input 计价。
	uncached := u.PromptTokens - u.CacheReadTokens
	if uncached < 0 {
		uncached = 0
	}

	cacheWrite1h := u.CacheWrite1hTokens
	if cacheWrite1h < 0 {
		cacheWrite1h = 0
	}
	if cacheWrite1h > u.CacheWriteTokens {
		cacheWrite1h = u.CacheWriteTokens
	}
	cacheWrite5m := u.CacheWriteTokens - cacheWrite1h
	// 1h 写入上游按输入价的 2 倍计费（5m 才是输入价的 1.25 倍）。
	// 这里按 2×输入价计费，并保证不低于已配置的缓存写价，避免任何情况下亏本。
	cw1h := 2 * in
	if cw1h < cw {
		cw1h = cw
	}

	sum := float64(uncached)*in +
		float64(u.CompletionTokens)*out +
		float64(u.CacheReadTokens)*cr +
		float64(cacheWrite5m)*cw +
		float64(cacheWrite1h)*cw1h

	cost := sum * groupRatio * timeMul
	if cost <= 0 {
		return 0
	}
	return int64(math.Round(cost))
}

func pickTier(ts []store.Tier, length int64) *store.Tier {
	for i := range ts {
		t := &ts[i]
		if length > t.Min && (t.Max <= 0 || length <= t.Max) {
			return t
		}
	}
	return nil
}

// GroupRatio 取分组倍率，缺失按 1 计（并在日志里可见）。
func GroupRatio(s *app.Snapshot, name string) float64 {
	if s == nil {
		return 1
	}
	if g, ok := s.Groups[name]; ok && g.Ratio > 0 {
		return g.Ratio
	}
	return 1
}
