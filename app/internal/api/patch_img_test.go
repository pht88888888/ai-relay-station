package api

import "testing"

func TestTrimImagesKeepsNewest(t *testing.T) {
	img := func() map[string]any {
		return map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:x"}}
	}
	mk := func(n int) map[string]any {
		parts := []any{map[string]any{"type": "text", "text": "看图"}}
		for i := 0; i < n; i++ {
			parts = append(parts, img())
		}
		return map[string]any{"role": "user", "content": parts}
	}
	parsed := map[string]any{"messages": []any{mk(15), mk(10)}}
	if d := trimImages(parsed, 20); d != 5 {
		t.Fatalf("应该丢 5 张，实际 %d", d)
	}
	msgs := parsed["messages"].([]any)
	first := msgs[0].(map[string]any)["content"].([]any)
	if len(first) != 11 { // 1 text + 10 images（丢了 5）
		t.Fatalf("第一条剩 %d 个 part", len(first))
	}
	second := msgs[1].(map[string]any)["content"].([]any)
	if len(second) != 11 {
		t.Fatalf("第二条剩 %d 个 part", len(second))
	}
}

func TestTrimImagesUnderLimitUntouched(t *testing.T) {
	parsed := map[string]any{"messages": []any{map[string]any{
		"role": "user",
		"content": []any{
			map[string]any{"type": "text", "text": "hi"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "u"}},
		},
	}}}
	if d := trimImages(parsed, 20); d != 0 {
		t.Fatalf("不该动，丢了 %d", d)
	}
}
