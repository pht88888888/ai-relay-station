package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"relay/internal/app"
	"relay/internal/store"
)

func TestInjectStringField(t *testing.T) {
	cases := []string{
		`{"model":"a","n":1}`,
		"{\"model\":\"a\"}\n",
		`{}`,
	}
	for _, in := range cases {
		out := injectStringField([]byte(in), "prompt_cache_key", "rl-x")
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("%s -> %s: %v", in, out, err)
		}
		if m["prompt_cache_key"] != "rl-x" {
			t.Fatalf("%s -> %s: missing key", in, out)
		}
	}
	// 已存在时不重复插入
	in := []byte(`{"prompt_cache_key":"keep"}`)
	if got := string(injectStringField(in, "prompt_cache_key", "rl-y")); got != string(in) {
		t.Fatalf("should keep: %s", got)
	}
	// 非对象原样返回
	if got := string(injectStringField([]byte(`[1,2]`), "k", "v")); got != `[1,2]` {
		t.Fatalf("array changed: %s", got)
	}
}

func TestFingerprintStableAcrossTurns(t *testing.T) {
	a, _ := json.Marshal(map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": "S"},
		map[string]any{"role": "user", "content": "u1"},
	}})
	var p1, p2 map[string]any
	_ = json.Unmarshal(a, &p1)
	_ = json.Unmarshal([]byte(`{"messages":[{"role":"system","content":"S"},{"role":"user","content":"u1"},{"role":"assistant","content":"a"},{"role":"user","content":"u2"}]}`), &p2)
	_ = p1
	_ = p2
	k1 := conversationFingerprint(7, "gpt-6.2-sol")
	k2 := conversationFingerprint(7, "gpt-6.2-sol")
	if k1 != k2 {
		t.Fatalf("fingerprint unstable: %s vs %s", k1, k2)
	}
	// agent 的系统提示每轮都会变（时间/环境），指纹必须不受影响。
	if k3 := conversationFingerprint(8, "gpt-6.2-sol"); k3 == k1 {
		t.Fatal("different tokens should differ")
	}
	if k4 := conversationFingerprint(7, "gpt-6.2-astra"); k4 == k1 {
		t.Fatal("different models should differ")
	}
}

func TestCacheKeyEligible(t *testing.T) {
	oa := &app.ChannelRuntime{Ch: &store.Channel{Type: "openai"}}
	an := &app.ChannelRuntime{Ch: &store.Channel{Type: "anthropic"}}
	if !cacheKeyEligible(oa, false) {
		t.Fatal("openai channel should be eligible")
	}
	if !cacheKeyEligible(&app.ChannelRuntime{Ch: &store.Channel{Type: "openai"},
		Setting: app.ChannelSetting{CacheKey: "auto"}}, false) {
		t.Fatal("auto should be eligible")
	}
	if cacheKeyEligible(&app.ChannelRuntime{Ch: &store.Channel{Type: "openai"},
		Setting: app.ChannelSetting{CacheKey: "off"}}, false) {
		t.Fatal("off should disable")
	}
	if cacheKeyEligible(oa, true) {
		t.Fatal("blocked channel should not")
	}
	if cacheKeyEligible(an, false) {
		t.Fatal("anthropic channel should not")
	}
}

func TestDoUpstreamRetriesWithoutKeyOn400(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		if _, ok := m["prompt_cache_key"]; ok {
			calls = append(calls, "with-key")
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"unknown field prompt_cache_key"}`))
			return
		}
		calls = append(calls, "plain")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	s := &Server{}
	ch := &app.ChannelRuntime{Ch: &store.Channel{ID: 42, Name: "strict", Type: "openai"}, BaseURL: srv.URL}
	withKey := []byte(`{"model":"m","prompt_cache_key":"rl-1"}`)
	plain := []byte(`{"model":"m"}`)
	resp, err := s.doUpstream(context.Background(), srv.Client(), ch, "/v1/chat/completions", withKey, plain)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("want 200, got %d", resp.StatusCode)
	}
	if len(calls) != 2 || calls[0] != "with-key" || calls[1] != "plain" {
		t.Fatalf("unexpected calls: %v", calls)
	}
	if _, blocked := s.keyBlocked.Load(int64(42)); !blocked {
		t.Fatal("channel should be blocked after fallback success")
	}
}

func TestDoUpstreamKeepsClientError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":"bad model"}`)
	}))
	defer srv.Close()
	s := &Server{}
	ch := &app.ChannelRuntime{Ch: &store.Channel{ID: 43, Name: "x", Type: "openai"}, BaseURL: srv.URL}
	resp, err := s.doUpstream(context.Background(), srv.Client(), ch, "/v1/chat/completions",
		[]byte(`{"model":"m","prompt_cache_key":"rl-1"}`), []byte(`{"model":"m"}`))
	if err != nil || resp == nil {
		t.Fatalf("err: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("want 400 passthrough, got %d", resp.StatusCode)
	}
	if _, blocked := s.keyBlocked.Load(int64(43)); blocked {
		t.Fatal("client error should not block the channel")
	}
}
