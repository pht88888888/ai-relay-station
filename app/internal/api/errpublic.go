package api

import (
	"encoding/json"
	"strings"
)

// publicErrText 把上游返回的报错收敛成一句中文，给最终用户看。
//
// 原始报错（上游 JSON / HTML / 网络错误）里的渠道名、分组名、内部模型 id、请求 id、
// 地址都不该暴露给客户端；这些细节继续写进 logs.error（管理后台日志页可见），
// 对外只给一句能指导用户下一步的中文提示。
func publicErrText(errText string, status int) string {
	raw := strings.TrimSpace(errText)

	// 上游 JSON：{"error":{"message":..,"type":..}} / {"message":..}
	msg, typ := raw, ""
	var body struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
		Message string `json:"message"`
		Type    string `json:"type"`
	}
	if json.Unmarshal([]byte(raw), &body) == nil {
		typ = strings.ToLower(strings.TrimSpace(body.Error.Type + " " + body.Type))
		switch {
		case strings.TrimSpace(body.Error.Message) != "":
			msg = body.Error.Message
		case strings.TrimSpace(body.Message) != "":
			msg = body.Message
		}
	}
	low := strings.ToLower(msg + " " + typ)

	// 顺序有讲究：先匹配更具体的语义，再落到状态码兜底。
	switch {
	case errHasAny(low, "no available channel", "channel not found", "无可用渠道", "没有可用渠道", "无可用通道", "group_disabled", "group disabled"):
		return "服务繁忙，请稍后重试"
	case errHasAny(low, "content policy", "content_policy", "content filter", "safety", "blocked by", "审核", "违规", "unsafe"):
		return "内容未通过安全审核，请调整后重试"
	case errHasAny(low, "reasoning effort", "reasoning_effort", "does not support", "not supported", "unsupported"):
		return "当前模型不支持该参数，请调整后重试"
	case isContextWindowErr(low):
		return "请求内容过长，请精简后重试"
	case errHasAny(low, "model_not_found", "requested model is not available", "model not found", "unknown model", "no such model", "is not available", "model does not exist", "not found"):
		return "模型暂不可用，请稍后重试"
	case errHasAny(low, "insufficient", "quota", "余额不足", "额度不足"):
		return "额度不足，请联系管理员"
	case errHasAny(low, "rate limit", "too many requests", "ratelimit", "频率"):
		return "请求过于频繁，请稍后重试"
	case errHasAny(low, "invalid api key", "incorrect api key", "unauthorized", "authentication", "permission denied", "无效的 api key", "401", "403"):
		return "服务认证异常，请联系管理员"
	case errHasAny(low, "timeout", "timed out", "deadline exceeded", "超时"):
		return "请求超时，请稍后重试"
	case errHasAny(low, "service temporarily unavailable", "temporarily unavailable", "bad gateway", "gateway timeout", "overloaded", "internal server error", "502", "503", "504"):
		return "服务繁忙，请稍后重试"
	case errHasAny(low, "connection reset", "broken pipe", "connection lost", "eof", "connection refused", "no such host", "network"):
		return "服务连接中断，请稍后重试"
	}
	switch {
	case status == 400:
		return "请求参数有误，请检查后重试"
	case status == 404:
		return "模型或接口暂不可用，请稍后重试"
	case status == 429:
		return "请求过于频繁，请稍后重试"
	case status >= 500:
		return "服务繁忙，请稍后重试"
	}
	return "服务暂时不可用，请稍后重试"
}

// isContextWindowErr 判断上游报错是不是输入超过模型上下文窗口。
// 不同上游的措辞不一样（context window / context length / token limit），
// 这些都属于请求本身的问题，不能当渠道故障重试或回落。
func isContextWindowErr(s string) bool {
	low := strings.ToLower(s)
	return errHasAny(low, "context window", "context length", "context_length_exceeded",
		"maximum context", "token limit", "too long", "上下文过长", "上下文窗口")
}

func errHasAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
