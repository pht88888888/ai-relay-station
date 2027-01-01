package api

import (
	"encoding/json"
	"strings"
	"testing"

	"relay/internal/app"
)

// 同一个 parsed 在重试里被复用，patchBody 必须每次都从 raw 重新解析，
// 否则第二次会以为「没变化」而把未改写的原始请求体发出去（model_mapping 丢失）。
func TestPatchBodyModelMappingAcrossRetries(t *testing.T) {
	raw := []byte(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	parsed := map[string]any{}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	s := &Server{}
	ch := &app.ChannelRuntime{Setting: app.ChannelSetting{}}
	for i := 1; i <= 3; i++ {
		out := s.patchBody(parsed, raw, ch, "deepseek-v4.1-flash-1017")
		if !strings.Contains(string(out), `"model":"deepseek-v4.1-flash-1017"`) {
			t.Fatalf("attempt %d: mapping lost, body=%s", i, out)
		}
	}
	if got, _ := parsed["model"].(string); got != "deepseek-v4.1-flash" {
		t.Fatalf("caller parsed was mutated: model=%q", got)
	}
}

func TestIsModelMissing(t *testing.T) {
	yes := []string{
		`{"error":{"message":"The requested model is not available.","type":"model_not_found"}}`,
		`{"error":{"message":"Model \"deepseek-v4.1-flash\" is not available (available: \"deepseek-v4.1-flash-1017\").","type":"model_not_found"}}`,
	}
	for _, y := range yes {
		if !isModelMissing(y) {
			t.Fatalf("want true for %s", y)
		}
	}
	if isModelMissing(`{"error":{"message":"Request blocked by content policy"}}`) {
		t.Fatal("content policy 不应判为模型缺失")
	}
}
