package adapters

import "testing"

// DeepSeek 原生响应没有 prompt_tokens_details，只有 prompt_cache_hit_tokens，
// 转成 Anthropic usage 时也要带上 cache_read_input_tokens。
func TestOAUsageCachedDeepSeekHit(t *testing.T) {
	u := &oaUsage{PromptTokens: 100, CacheReadInputTokens: 0, PromptCacheHitTokens: 80}
	if got := u.cached(); got != 80 {
		t.Fatalf("cached 应为 80，实得 %d", got)
	}
	m := anthUsageMap(u)
	if m["cache_read_input_tokens"] != int64(80) {
		t.Fatalf("cache_read_input_tokens 应为 80，实得 %v", m["cache_read_input_tokens"])
	}
	if m["input_tokens"] != int64(20) {
		t.Fatalf("input_tokens 应为 20，实得 %v", m["input_tokens"])
	}
}
