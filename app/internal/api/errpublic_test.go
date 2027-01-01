package api

import "testing"

func TestPublicErrText(t *testing.T) {
	cases := []struct {
		in   string
		st   int
		want string
	}{
		{`{"error":{"message":"No available channel for model deepseek-v4.1-flash-1017 under group 对接专用量大管饱分组 (distributor) (request id: 202612160116372116671808268d9d6Lj2motsW)","type":"new_api_error"}}`, 200, "服务繁忙，请稍后重试"},
		{`{"error":{"message":"The requested model is not available.","type":"model_not_found"}}`, 404, "模型暂不可用，请稍后重试"},
		{`{"error":{"message":"Request blocked by content policy","type":"invalid_request_error"}}`, 400, "内容未通过安全审核，请调整后重试"},
		{`{"error":{"message":"gpt-6.3-astra does not support reasoning effort \"none\"","type":"invalid_request_error"}}`, 400, "当前模型不支持该参数，请调整后重试"},
		{`{"error":{"message":"Rate limit exceeded","type":"rate_limit_error"}}`, 429, "请求过于频繁，请稍后重试"},
		{`{"error":{"message":"Your input exceeds the context window of this model. Please adjust your input and try again.","type":"invalid_request_error"}}`, 400, "请求内容过长，请精简后重试"},
		{"<html><body>502 Bad Gateway Error Code: 524</body></html>", 502, "服务繁忙，请稍后重试"},
		{`Post "https://up.example.com/v1/chat/completions": net/http: TLS handshake timeout`, 502, "请求超时，请稍后重试"},
		{`unexpected EOF`, 502, "服务连接中断，请稍后重试"},
		{``, 502, "服务繁忙，请稍后重试"},
	}
	for _, c := range cases {
		got := publicErrText(c.in, c.st)
		if got != c.want {
			t.Errorf("publicErrText(%q, %d) = %q, want %q", c.in, c.st, got, c.want)
		}
	}
}
