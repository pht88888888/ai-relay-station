package api

import (
	"strings"
	"testing"
)

// 上游域名不能通过报错文案泄露给客户端 / 日志页。
func TestMaskUpstreamErr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			`Post "https://bingshan.xyz/v1/chat/completions": net/http: TLS handshake timeout`,
			"连接上游超时（TLS 握手超时）",
		},
		{
			`Get "https://hk.bingshan.xyz/v1/models": context deadline exceeded`,
			"上游响应超时",
		},
		{
			`dial tcp 154.37.152.89:443: i/o timeout`,
			"连接上游超时",
		},
		{
			`Post "https://bingshan.xyz/v1/chat/completions": EOF`,
			"上游连接中断",
		},
		{
			`{"error":{"message":"rate limited","type":"rate_limit_error"}}`,
			`{"error":{"message":"rate limited","type":"rate_limit_error"}}`,
		},
		{
			`<!DOCTYPE html><html><head><title>504 Gateway Time-out</title></head><body>网站请求超时 / 回源请求超时 Error Code: 504</body></html>`,
			"上游返回 HTTP 504 错误页",
		},
	}
	for _, c := range cases {
		got := maskUpstreamErr(c.in)
		if got != c.want {
			t.Fatalf("输入 %q\n  得到 %q\n  期望 %q", c.in, got, c.want)
		}
	}

	// 业务错误里混进地址也要抹掉。
	got := maskUpstreamErr(`upstream 502 from https://bingshan.xyz/v1/x`)
	if strings.Contains(got, "bingshan") {
		t.Fatalf("域名没被抹掉: %q", got)
	}
}
