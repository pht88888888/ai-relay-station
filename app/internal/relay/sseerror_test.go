package relay

import "testing"

func TestSSEErrorMessage(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`{"error":{"message":"Your input exceeds the context window of this model.","type":"invalid_request_error"}}`, "Your input exceeds the context window of this model."},
		{`{"type":"error","error":{"type":"upstream_error","message":"rate limited"}}`, "rate limited"},
		{`{"type":"error","message":"bad request"}`, "bad request"},
		{`{"error":"internal error"}`, "internal error"},
		{`{"error":null}`, ""},
		{`{"choices":[{"delta":{"content":"normal text"}}]}`, ""},
		{`[DONE]`, ""},
		{`not json`, ""},
	}
	for _, c := range cases {
		if got := SSEErrorMessage([]byte(c.in)); got != c.want {
			t.Errorf("SSEErrorMessage(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
