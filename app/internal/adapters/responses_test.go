package adapters

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestResponsesStreamPreservesFunctionCalls(t *testing.T) {
	for _, text := range []bool{false, true} {
		name := "tool_only"
		if text {
			name = "text_then_tools"
		}
		t.Run(name, func(t *testing.T) {
			var wire bytes.Buffer
			s := NewResponsesStream(&wire, nil, "gpt-6.2-sol", "resp_test")
			chunks := []string{
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_","function":{"name":"look","arguments":"{\"q\":"}},{"index":1,"id":"call_other","function":{"name":"other","arguments":"{}"}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"lookup","function":{"name":"up","arguments":"\"ok\"}"}}]}}]}`,
				`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
				`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":5}}}`,
			}
			if text {
				chunks = append([]string{`{"choices":[{"delta":{"reasoning_content":"Checking"}}]}`, `{"choices":[{"delta":{"content":"One moment"}}]}`}, chunks...)
			}
			for _, chunk := range chunks {
				if err := s.Handle([]byte(chunk)); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Finish(); err != nil {
				t.Fatal(err)
			}
			type item struct {
				ID        string `json:"id"`
				Type      string `json:"type"`
				Name      string `json:"name"`
				CallID    string `json:"call_id"`
				Arguments string `json:"arguments"`
			}
			type event struct {
				Type      string `json:"type"`
				Sequence  int    `json:"sequence_number"`
				Index     int    `json:"output_index"`
				ItemID    string `json:"item_id"`
				Delta     string `json:"delta"`
				Arguments string `json:"arguments"`
				Item      item   `json:"item"`
				Response  struct {
					Output []item `json:"output"`
				} `json:"response"`
			}
			var output []item
			added, delta, done := map[int]item{}, map[int]string{}, map[int]item{}
			sequence := 0
			for _, line := range strings.Split(wire.String(), "\n") {
				payload, ok := strings.CutPrefix(line, "data: ")
				if !ok {
					continue
				}
				var e event
				if err := json.Unmarshal([]byte(payload), &e); err != nil {
					t.Fatal(err)
				}
				if e.Sequence != sequence {
					t.Fatalf("sequence got %d want %d", e.Sequence, sequence)
				}
				sequence++
				switch e.Type {
				case "response.output_item.added":
					added[e.Index] = e.Item
				case "response.function_call_arguments.delta":
					if added[e.Index].ID != e.ItemID {
						t.Fatalf("delta arrived before its item: %+v", e)
					}
					delta[e.Index] += e.Delta
				case "response.function_call_arguments.done":
					if added[e.Index].ID != e.ItemID || delta[e.Index] != e.Arguments {
						t.Fatalf("mismatched argument events: %+v", e)
					}
				case "response.output_item.done":
					done[e.Index] = e.Item
				case "response.completed":
					output = e.Response.Output
				}
			}
			start := 0
			if text {
				start = 2
			}
			if len(output) != start+2 {
				t.Fatalf("output: %+v", output)
			}
			for i, want := range []item{{Type: "function_call", CallID: "call_lookup", Name: "lookup", Arguments: `{"q":"ok"}`}, {Type: "function_call", CallID: "call_other", Name: "other", Arguments: `{}`}} {
				index := start + i
				want.ID = output[index].ID
				if want.ID == "" || output[index] != want || done[index] != want || delta[index] != want.Arguments {
					t.Fatalf("tool %d output %+v, done %+v, delta %q", index, output[index], done[index], delta[index])
				}
				want.Arguments = ""
				if added[index] != want {
					t.Fatalf("tool identity must be complete at start: %+v", added[index])
				}
			}
			if in, out := s.Usage(); in != 20 || out != 10 || s.CacheUsage() != 5 {
				t.Fatal("usage lost")
			}
		})
	}
}

func TestResponsesToolFollowup(t *testing.T) {
	converted, err := ResponsesToOpenAI([]byte(`{
		"input":[{"role":"user","content":"test"},
		{"type":"function_call","call_id":"one","name":"lookup","arguments":"{}"},
		{"type":"function_call","call_id":"two","name":"lookup","arguments":"{}"},
		{"type":"function_call_output","call_id":"one","output":"first"},
		{"type":"function_call_output","call_id":"two","output":"second"}],
		"tools":[{"type":"function","name":"lookup"}],"tool_choice":{"type":"function","name":"lookup"}}`), "model")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			ToolCalls  []struct {
				ID string `json:"id"`
			} `json:"tool_calls"`
		} `json:"messages"`
		Choice struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tool_choice"`
	}
	if err := json.Unmarshal(converted, &got); err != nil {
		t.Fatal(err)
	}
	m := got.Messages
	if len(m) != 4 || m[1].Role != "assistant" || len(m[1].ToolCalls) != 2 || m[1].ToolCalls[1].ID != "two" || m[2].ToolCallID != "one" || m[3].ToolCallID != "two" || got.Choice.Function.Name != "lookup" {
		t.Fatalf("tool history or selection lost: %s", converted)
	}
}
