package api

import "testing"

func TestNormalizeAdaptiveThinking(t *testing.T) {
	checkMissing := func(t *testing.T, body map[string]any, key string) {
		t.Helper()
		if _, ok := body[key]; ok {
			t.Fatalf("%s 应被移除: %#v", key, body[key])
		}
	}

	t.Run("disabled removed", func(t *testing.T) {
		body := map[string]any{
			"thinking": map[string]any{"type": "disabled"},
			"messages": []any{},
		}
		normalizeAdaptiveThinking(body, "claude-sonnet-5-6")
		checkMissing(t, body, "thinking")
	})

	t.Run("enabled becomes adaptive", func(t *testing.T) {
		body := map[string]any{"thinking": map[string]any{
			"type": "enabled", "budget_tokens": float64(1024), "display": "summarized",
		}}
		normalizeAdaptiveThinking(body, "claude-sonnet-5.6")
		th := body["thinking"].(map[string]any)
		if th["type"] != "adaptive" {
			t.Fatalf("type=%v", th["type"])
		}
		checkMissing(t, th, "budget_tokens")
		if th["display"] != "summarized" {
			t.Fatalf("display 丢失: %#v", th)
		}
	})

	t.Run("adaptive keeps effort", func(t *testing.T) {
		body := map[string]any{
			"thinking":      map[string]any{"type": "adaptive", "budget_tokens": float64(1)},
			"output_config": map[string]any{"effort": "high"},
		}
		normalizeAdaptiveThinking(body, "claude-sonnet-5-6")
		th := body["thinking"].(map[string]any)
		if th["type"] != "adaptive" {
			t.Fatalf("type=%v", th["type"])
		}
		checkMissing(t, th, "budget_tokens")
		if body["output_config"].(map[string]any)["effort"] != "high" {
			t.Fatal("output_config 被改动")
		}
	})

	t.Run("opus 5.5 old thinking rewritten", func(t *testing.T) {
		body := map[string]any{"thinking": map[string]any{
			"type": "enabled", "budget_tokens": float64(1024), "display": "summarized",
		}}
		normalizeAdaptiveThinking(body, "claude-opus-5-5")
		th := body["thinking"].(map[string]any)
		if th["type"] != "adaptive" {
			t.Fatalf("type=%v", th["type"])
		}
		checkMissing(t, th, "budget_tokens")
	})

	t.Run("opus 5.5 disabled removed", func(t *testing.T) {
		body := map[string]any{"thinking": map[string]any{"type": "disabled"}}
		normalizeAdaptiveThinking(body, "claude-opus-5.5")
		checkMissing(t, body, "thinking")
	})

	t.Run("other model untouched", func(t *testing.T) {
		body := map[string]any{"thinking": map[string]any{"type": "disabled"}}
		normalizeAdaptiveThinking(body, "claude-opus-5")
		if body["thinking"].(map[string]any)["type"] != "disabled" {
			t.Fatal("其他模型不应改写 thinking")
		}
	})
}
