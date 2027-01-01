package billing

import (
	"encoding/json"
	"testing"
	"time"

	"relay/internal/app"
	"relay/internal/store"
)

func mkModel(t *testing.T, m store.Model) *app.ModelRuntime {
	t.Helper()
	mr := &app.ModelRuntime{Model: &m}
	if m.Tiers != "" {
		if err := json.Unmarshal([]byte(m.Tiers), &mr.Tiers); err != nil {
			t.Fatalf("tiers: %v", err)
		}
	}
	if m.TimeTiers != "" {
		var raw []store.TimeTier
		if err := json.Unmarshal([]byte(m.TimeTiers), &raw); err != nil {
			t.Fatalf("time_tiers: %v", err)
		}
		mr.TimeTiers = app.ParseTimeTiersForTest(raw)
	}
	return mr
}

// 周三 10:00（峰时）与周三 21:00（谷时）
var (
	peakTime    = time.Date(2026, 11, 25, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	offPeakTime = time.Date(2026, 11, 25, 21, 0, 0, 0, time.FixedZone("CST", 8*3600))
	sundayNoon  = time.Date(2026, 11, 29, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
)

func TestDeepSeekPeakOffPeak(t *testing.T) {
	m := mkModel(t, store.Model{
		Name: "deepseek-v4.1-flash",
		// 迁移自 new-api 的谷时表达式：p*1 + cr*0.02 + c*4
		InputPrice: 1, OutputPrice: 4, CacheReadPrice: 0.02, CacheWritePrice: 1,
		TimeTiers: `[{"weekdays":[1,2,3,4,5],"start":"09:00","end":"12:00","multiplier":2},
		             {"weekdays":[1,2,3,4,5],"start":"14:00","end":"18:00","multiplier":2}]`,
	})
	u := Usage{PromptTokens: 1_000_000, CompletionTokens: 0}

	if got := CostAt(m, 1.0, u, offPeakTime); got != 1_000_000 {
		t.Errorf("谷时 1M 输入应为 1,000,000 µ$，实得 %d", got)
	}
	if got := CostAt(m, 1.0, u, peakTime); got != 2_000_000 {
		t.Errorf("峰时 1M 输入应为 2,000,000 µ$，实得 %d", got)
	}
	if got := CostAt(m, 1.0, u, sundayNoon); got != 1_000_000 {
		t.Errorf("周日不应峰时计价，应为 1,000,000 µ$，实得 %d", got)
	}
	// 分组倍率 0.08（0.8折DeepSeek）
	if got := CostAt(m, 0.08, u, offPeakTime); got != 80_000 {
		t.Errorf("乘分组倍率后应为 80,000 µ$，实得 %d", got)
	}
}

func TestLongContextTier(t *testing.T) {
	m := mkModel(t, store.Model{
		Name: "gpt-6",
		// 迁移自表达式：len<=272000 ? p*10+c*50+cr*1+cc*25 : p*20+c*75+cr*2+cc*25
		InputPrice: 10, OutputPrice: 50, CacheReadPrice: 1, CacheWritePrice: 25,
		Tiers: `[{"min":272000,"max":0,"input":20,"output":75,"cache_read":2,"cache_write":25}]`,
	})
	short := Usage{PromptTokens: 100_000, CompletionTokens: 10_000}
	if got := CostAt(m, 0.12, short, offPeakTime); got != 180_000 {
		// (100000*10 + 10000*50) * 0.12 = 1,500,000*0.12 = 180,000
		t.Errorf("短上下文成本应为 180,000 µ$，实得 %d", got)
	}

	long := Usage{PromptTokens: 300_000, CompletionTokens: 10_000}
	if got := CostAt(m, 0.12, long, offPeakTime); got != 810_000 {
		// (300000*20 + 10000*75) * 0.12 = 6,750,000*0.12 = 810,000
		t.Errorf("长上下文成本应为 810,000 µ$，实得 %d", got)
	}
}

func TestCacheReadDiscount(t *testing.T) {
	m := mkModel(t, store.Model{
		Name: "deepseek-v4.1-flash", InputPrice: 1, OutputPrice: 4, CacheReadPrice: 0.02,
	})
	// 100 万输入里 80 万命中缓存：0.2*1 + 0.8*0.02 = 0.216 USD
	u := Usage{PromptTokens: 1_000_000, CacheReadTokens: 800_000}
	if got := CostAt(m, 1.0, u, offPeakTime); got != 216_000 {
		t.Errorf("缓存折扣后应为 216,000 µ$，实得 %d", got)
	}
}

func TestPerRequestTier(t *testing.T) {
	m := mkModel(t, store.Model{
		Name: "gemini-4-argon", PerRequestPrice: 0.02986,
		Tiers: `[{"min":128000,"max":256000,"per_request":0.05972},
		         {"min":256000,"max":512000,"per_request":0.11944},
		         {"min":512000,"max":0,"per_request":0.23888}]`,
	})
	cases := []struct {
		length int64
		want   int64
	}{
		{10_000, 29_860},   // 第 1 档
		{200_000, 59_720},  // 第 2 档
		{400_000, 119_440}, // 第 3 档
		{900_000, 238_880}, // 第 4 档
	}
	for _, c := range cases {
		u := Usage{PromptTokens: c.length}
		if got := CostAt(m, 1.0, u, offPeakTime); got != c.want {
			t.Errorf("长度 %d 应按次收 %d µ$，实得 %d", c.length, c.want, got)
		}
	}
}

func TestImagePerRequest(t *testing.T) {
	m := mkModel(t, store.Model{Name: "gpt-image-2.6", PerRequestPrice: 0.1})
	if got := CostAt(m, 1.0, Usage{ImageCount: 3}, offPeakTime); got != 300_000 {
		t.Errorf("3 张图应为 300,000 µ$，实得 %d", got)
	}
}

// Anthropic 1h 缓存写入按 2×输入价收费，不能按 5m 写入价（会低于上游成本）。
func TestAnthropic1hCacheWritePrice(t *testing.T) {
	m := mkModel(t, store.Model{
		Name: "claude-sonnet-5-6", InputPrice: 2, OutputPrice: 10, CacheReadPrice: 0.1, CacheWritePrice: 2.5,
	})
	u := Usage{
		PromptTokens: 4, CompletionTokens: 18, CacheWriteTokens: 19556, CacheWrite1hTokens: 19556,
	}
	// (4*2 + 18*10 + 19556*4) * 0.5 = 39,206 µ$
	if got := CostAt(m, 0.5, u, offPeakTime); got != 39_206 {
		t.Errorf("1h 缓存写应收 39,206 µ$，实得 %d", got)
	}
	u.CacheWrite1hTokens = 0
	// 同为 19556 个 token，按 5m 写入价只收 (8+180+48890)*0.5 = 24,539 µ$
	if got := CostAt(m, 0.5, u, offPeakTime); got != 24_539 {
		t.Errorf("5m 缓存写应收 24,539 µ$，实得 %d", got)
	}
	// 混合 TTL：5m 1000 + 1h 1000，且 1h 数量超过总数时必须按总数夹紧。
	u = Usage{PromptTokens: 0, CacheWriteTokens: 2000, CacheWrite1hTokens: 1000}
	if got := CostAt(m, 1, u, offPeakTime); got != 6_500 {
		t.Errorf("混合缓存写应收 6,500 µ$，实得 %d", got)
	}
	u.CacheWrite1hTokens = 3000
	if got := CostAt(m, 1, u, offPeakTime); got != 8_000 {
		t.Errorf("1h 数量超过总数时应收 8,000 µ$，实得 %d", got)
	}
}

func TestNilModel(t *testing.T) {
	if got := CostAt(nil, 1, Usage{PromptTokens: 100}, offPeakTime); got != 0 {
		t.Errorf("未知模型应按 0 计费，实得 %d", got)
	}
}
