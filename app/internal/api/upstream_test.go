package api

import (
	"net/http"
	"testing"
	"time"
)

func TestParseRetryAfter(t *testing.T) {
	cases := []struct {
		name string
		h    http.Header
		want time.Duration
	}{
		{"无头", http.Header{}, 0},
		{"秒数", http.Header{"Retry-After": {"7"}}, 7 * time.Second},
		{"HTTP 日期", http.Header{"Retry-After": {time.Now().Add(3 * time.Second).UTC().Format(http.TimeFormat)}}, 0},
		{"openai reset", http.Header{"X-Ratelimit-Reset-Requests": {"1m2s"}}, 62 * time.Second},
		{"非法值", http.Header{"Retry-After": {"soon"}}, 0},
	}
	for _, c := range cases {
		got := parseRetryAfter(c.h)
		if c.name == "HTTP 日期" {
			if got <= 0 || got > 4*time.Second {
				t.Fatalf("%s: got %v", c.name, got)
			}
			continue
		}
		if got != c.want {
			t.Fatalf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestClampCooldown(t *testing.T) {
	if got := clampCooldown(0); got != 60*time.Second {
		t.Fatalf("0 → %v", got)
	}
	if got := clampCooldown(10 * time.Millisecond); got != time.Second {
		t.Fatalf("过短应抬到 1s: %v", got)
	}
	if got := clampCooldown(time.Hour); got != 5*time.Minute {
		t.Fatalf("过长应压到 5min: %v", got)
	}
}

func TestConversationSeed(t *testing.T) {
	h := http.Header{}
	h.Set("Session_id", "abc")
	if got := conversationSeed(nil, h); got != "hdr:abc" {
		t.Fatalf("header seed: %q", got)
	}
	body := map[string]any{"prompt_cache_key": "pc-1", "metadata": map[string]any{"user_id": "u1"}}
	if got := conversationSeed(body, h); got != "pc:pc-1" {
		t.Fatalf("prompt_cache_key 优先: %q", got)
	}
	body = map[string]any{"metadata": map[string]any{"user_id": "u1"}}
	if got := conversationSeed(body, http.Header{}); got != "uid:u1" {
		t.Fatalf("metadata.user_id: %q", got)
	}
	if got := conversationSeed(map[string]any{}, http.Header{}); got != "" {
		t.Fatalf("无会话标识应为空: %q", got)
	}
}

func TestStickyStore(t *testing.T) {
	st := newStickyStore()
	key := stickyKeyFor(7, "gpt-6.2", "pc:abc")
	if key == "" {
		t.Fatal("key 不应为空")
	}
	if _, ok := st.get(key); ok {
		t.Fatal("未写入不应命中")
	}
	st.set(key, 42)
	if ch, ok := st.get(key); !ok || ch != 42 {
		t.Fatalf("命中失败: %v %v", ch, ok)
	}
	// 不同 token / 不同会话必须落在不同的键上
	if other := stickyKeyFor(8, "gpt-6.2", "pc:abc"); other == key {
		t.Fatal("不同 token 的键不应相同")
	}
	st.del(key)
	if _, ok := st.get(key); ok {
		t.Fatal("删除后仍命中")
	}

	// TTL 关闭后不再写入
	st.configure(0, 0)
	st.set(key, 43)
	if _, ok := st.get(key); ok {
		t.Fatal("TTL=0 时不应写入")
	}

	// 过期自动失效
	st.configure(20*time.Millisecond, 10)
	st.set(key, 44)
	time.Sleep(40 * time.Millisecond)
	if _, ok := st.get(key); ok {
		t.Fatal("过期后仍命中")
	}
}
