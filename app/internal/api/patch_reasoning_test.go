package api

import "testing"

func TestNormalizeReasoningEffort(t *testing.T) {
	cases := []struct {
		name    string
		parsed  map[string]any
		model   string
		def     string
		want    any
		changed bool
	}{
		{"none→high", map[string]any{"reasoning_effort": "none"}, "gpt-6.3-astra", "", "high", true},
		{"minimal→high", map[string]any{"reasoning_effort": "minimal"}, "gpt-6.1-sol", "", "high", true},
		{"已有默认档", map[string]any{"reasoning_effort": "none"}, "gpt-6.3-astra", "medium", "medium", true},
		{"high 不动", map[string]any{"reasoning_effort": "high"}, "gpt-6.3-astra", "", "high", false},
		{"非 gpt-6 不动", map[string]any{"reasoning_effort": "none"}, "deepseek-flash", "", "none", false},
		{"responses 嵌套", map[string]any{"reasoning": map[string]any{"effort": "none"}}, "gpt-6.3-astra", "", "high", true},
	}
	for _, c := range cases {
		got := normalizeReasoningEffort(c.parsed, c.model, c.def)
		if got != c.changed {
			t.Fatalf("%s: changed=%v want %v", c.name, got, c.changed)
		}
		var v any
		if r, ok := c.parsed["reasoning"].(map[string]any); ok {
			v = r["effort"]
		} else {
			v = c.parsed["reasoning_effort"]
		}
		if v != c.want {
			t.Fatalf("%s: value=%v want %v", c.name, v, c.want)
		}
	}
}
