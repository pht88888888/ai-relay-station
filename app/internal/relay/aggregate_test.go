package relay

import (
	"encoding/json"
	"testing"
)

func TestAggregateChatSSEContentAndUsage(t *testing.T) {
	raw := []byte("" +
		"data: {\"id\":\"c1\",\"created\":123,\"model\":\"gemini-4-hydrogen\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Hel\"}}]}\n\n" +
		"data: {\"id\":\"c1\",\"created\":123,\"model\":\"gemini-4-hydrogen\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lo\"},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: {\"id\":\"c1\",\"created\":123,\"model\":\"gemini-4-hydrogen\",\"choices\":[],\"usage\":{\"prompt_tokens\":8762,\"completion_tokens\":2,\"total_tokens\":8764,\"prompt_tokens_details\":{\"cached_tokens\":8762}}}\n\n" +
		"data: [DONE]\n\n")
	out, has, err := AggregateChatSSE(raw, "fallback")
	if err != nil || !has {
		t.Fatalf("AggregateChatSSE: has=%v err=%v", has, err)
	}
	var resp struct {
		ID      string         `json:"id"`
		Model   string         `json:"model"`
		Object  string         `json:"object"`
		Usage   map[string]any `json:"usage"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
				Role    string `json:"role"`
			} `json:"message"`
			Finish string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ID != "c1" || resp.Model != "gemini-4-hydrogen" || resp.Object != "chat.completion" {
		t.Fatalf("unexpected header: %+v", resp)
	}
	if len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "Hello" || resp.Choices[0].Finish != "stop" {
		t.Fatalf("unexpected choices: %+v", resp.Choices)
	}
	// 再解一次原始 usage，确认缓存字段原样保留。
	var generic struct {
		Usage map[string]any `json:"usage"`
	}
	_ = json.Unmarshal(out, &generic)
	details, _ := generic.Usage["prompt_tokens_details"].(map[string]any)
	if details["cached_tokens"].(float64) != 8762 {
		t.Fatalf("cached_tokens lost: %+v", generic.Usage)
	}
}

func TestAggregateChatSSEToolCalls(t *testing.T) {
	raw := []byte("" +
		"data: {\"id\":\"c2\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"lookup\",\"arguments\":\"{\\\"q\\\":\"}}]}}]}\n\n" +
		"data: {\"id\":\"c2\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"ok\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n" +
		"data: [DONE]\n\n")
	out, has, err := AggregateChatSSE(raw, "m")
	if err != nil || !has {
		t.Fatalf("AggregateChatSSE: has=%v err=%v", has, err)
	}
	var resp struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("unexpected tool calls: %+v", resp)
	}
	tc := resp.Choices[0].Message.ToolCalls[0]
	if tc.ID != "call_1" || tc.Function.Name != "lookup" || tc.Function.Arguments != "{\"q\":\"ok\"}" {
		t.Fatalf("unexpected tool call: %+v", tc)
	}
}
