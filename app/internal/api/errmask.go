package api

import (
	"regexp"
	"strings"
)

// 上游地址 / IP:端口，出现在 net/http 的错误串里（`Post "https://host/path": ...`）。
var (
	upstreamURLRe = regexp.MustCompile(`https?://[^\s"'<>]+`)
	upstreamIPRe  = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)
	// 裸域名（Cloudflare 错误页会带 `"zone":"xxx.org"`）。
	upstreamHostRe = regexp.MustCompile(`(?i)\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:xyz|com|org|net|io|ai|cn|dev|top|cc)\b`)
	netErrRe       = regexp.MustCompile(`(?i)(net/http|dial tcp|tls handshake|context deadline exceeded|no such host|connection reset|broken pipe|i/o timeout|client\.timeout|connection lost|http2: client|\beof\b)`)
	// 上游 CDN / 网关的 HTML 错误页（Cloudflare 等）里的错误码。
	htmlErrCodeRe = regexp.MustCompile(`(?i)Error Code:\s*(\d{3})`)
)

// maskUpstreamErr 抹掉上游报错里的真实地址。
//
// Go 的 net/http 会把请求 URL 拼进错误串（`Post "https://bingshan.xyz/v1/chat/completions":
// net/http: TLS handshake timeout`），这些文本既会写进 logs.error（用户在自己的日志页能看到），
// 也会通过响应体返回给客户端 —— 等于把上游域名和接口路径公开了。
//
// 网络层错误统一换成可读中文（不带地址）；上游返回的业务错误（4xx/5xx 的 JSON）原样保留，
// 用户需要靠它判断是限流还是参数问题。
func maskUpstreamErr(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "上游暂无响应"
	}
	// 上游 CDN/网关会回整页 HTML（Cloudflare 502/504 等）。不要把整页 HTML 塞给客户端，
	// 否则用户会误以为是本站的报错，日志也很难读。只保留状态码。
	lower := strings.ToLower(s)
	if strings.Contains(lower, "<!doctype html") || strings.Contains(lower, "<html") {
		if m := htmlErrCodeRe.FindStringSubmatch(s); len(m) > 1 {
			return "上游返回 HTTP " + m[1] + " 错误页"
		}
		return "上游返回错误页"
	}
	if netErrRe.MatchString(s) {
		switch {
		case strings.Contains(s, "TLS handshake timeout"):
			return "连接上游超时（TLS 握手超时）"
		case strings.Contains(s, "context deadline exceeded"):
			return "上游响应超时"
		case strings.Contains(s, "connection reset"), strings.Contains(s, "broken pipe"):
			return "上游连接被重置"
		case strings.Contains(s, "i/o timeout"), strings.Contains(s, "Client.Timeout"):
			return "连接上游超时"
		case strings.Contains(s, "no such host"):
			return "上游域名解析失败"
		case strings.Contains(s, "EOF"), strings.Contains(s, "connection lost"), strings.Contains(s, "http2: client"):
			return "上游连接中断"
		default:
			return "上游连接失败"
		}
	}
	// 业务错误兜底：万一里面混进了 URL 或 IP，一并抹掉。
	s = upstreamURLRe.ReplaceAllString(s, "上游")
	s = upstreamIPRe.ReplaceAllString(s, "上游")
	s = upstreamHostRe.ReplaceAllString(s, "上游")
	return s
}
