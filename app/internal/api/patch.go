package api

import (
	"encoding/json"
	"strings"

	"relay/internal/app"
	"relay/internal/router"
	"relay/internal/store"
)

// normalizeBlockedModels 规范化账号级禁止模型列表：
// 逗号分隔、去重、统一小写；支持 `gpt-*` 这种结尾通配，拒绝空项外的非法通配。
func normalizeBlockedModels(raw string) (string, bool) {
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	for _, part := range strings.Split(raw, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p == "" {
			continue
		}
		if len(p) > 64 || strings.Count(p, "*") > 1 || strings.ContainsAny(p, " \t\r\n") {
			return "", false
		}
		if strings.Contains(p, "*") && !strings.HasSuffix(p, "*") {
			return "", false
		}
		if p == "*" {
			return "", false
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if len(out) > 100 {
			return "", false
		}
	}
	if len(strings.Join(out, ",")) > 2048 {
		return "", false
	}
	return strings.Join(out, ","), true
}

// accountModelBlocked 判断账号级禁止模型是否命中；仅结尾 `*` 表示前缀匹配。
func accountModelBlocked(u *store.User, model string) bool {
	if u == nil || u.BlockedModels == "" {
		return false
	}
	model = strings.ToLower(strings.TrimSpace(model))
	for _, pattern := range strings.Split(u.BlockedModels, ",") {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if pattern == "" {
			continue
		}
		if strings.HasSuffix(pattern, "*") {
			if strings.HasPrefix(model, strings.TrimSuffix(pattern, "*")) {
				return true
			}
			continue
		}
		if model == pattern {
			return true
		}
	}
	return false
}

// modelAllowed 判断令牌和账号是否允许该模型。账号级禁止优先于令牌白名单。
func (s *Server) modelAllowed(rc *ReqCtx, model string) bool {
	if rc == nil {
		return true
	}
	if accountModelBlocked(rc.User, model) {
		return false
	}
	if rc.Token == nil || rc.Token.ModelLimits == "" {
		return true
	}
	for _, m := range strings.Split(rc.Token.ModelLimits, ",") {
		if strings.TrimSpace(m) == model {
			return true
		}
	}
	return false
}

// modelForbiddenMessage 区分账号级禁止与令牌级白名单，便于前台和后台定位。
func modelForbiddenMessage(rc *ReqCtx, model string) string {
	if rc != nil && accountModelBlocked(rc.User, model) {
		return "当前账号已被禁止使用模型 " + model
	}
	return "该 API key 不允许使用模型 " + model
}

// imageOnlyModel 判断模型是否只能走图片接口（models.kind=image）。
// 这类模型在上游只认 /v1/images/*，用对话接口调用必然被上游 400 拒绝，
// 提前拦下并给出可读的中文提示，别把上游那句英文原样甩给用户。
func imageOnlyModel(snap *app.Snapshot, model string) bool {
	mr := snap.Models[model]
	return mr != nil && mr.Kind == "image"
}

// imageOnlyHint 生成「图片模型被拿去调对话接口」时的引导文案。
func imageOnlyHint(model, endpoint string) string {
	return "模型 " + model + " 是图片模型，上游不支持 " + endpoint +
		"；请改用 POST /v1/images/generations（JSON: {\"model\":\"" + model +
		"\",\"prompt\":\"...\"}），图生图/改图用 POST /v1/images/edits。"
}

// patchBody 按渠道配置改写请求体；没有改动时直接返回原字节，避免多余序列化。
func (s *Server) patchBody(parsed map[string]any, raw []byte, ch *app.ChannelRuntime, upstreamModel string) []byte {
	// 每次尝试都从原始请求体重新解析：同一个 parsed 会被多次重试复用，
	// 上一次改写后的值留在里面会让 changed=false，于是把「未改写」的 raw 发出去。
	// 典型事故：model_mapping 渠道重试时丢掉映射，上游回 404（2026-12-16 08:55 ch71）。
	// 顺便保证调用方的 parsed 不被就地修改，后续重试语义一致。
	if len(raw) > 0 {
		fresh := map[string]any{}
		if err := json.Unmarshal(raw, &fresh); err == nil {
			parsed = fresh
		}
	}
	changed := false

	if upstreamModel != "" {
		if cur, _ := parsed["model"].(string); cur != upstreamModel {
			parsed["model"] = upstreamModel
			changed = true
		}
	}

	sys := ch.Setting
	if sys.ReasoningDefault != "" {
		if _, ok := parsed["reasoning_effort"]; !ok {
			parsed["reasoning_effort"] = sys.ReasoningDefault
			changed = true
		}
	}

	// 客户端（DSH / pi-ai 等）习惯传 reasoning_effort:"none"/"minimal" 表示不思考，
	// 但 GPT-6 系上游只接受 low/medium/high/xhigh/max，透传必被 400
	//（2026-12-15 一天失败 42 次）。这里收敛到可用档位：渠道配了
	// reasoning_effort_default 就用它，否则统一用 high。
	effModel, _ := parsed["model"].(string)
	if effModel == "" {
		effModel = upstreamModel
	}
	if normalizeReasoningEffort(parsed, effModel, sys.ReasoningDefault) {
		changed = true
	}

	if sys.SystemRoleAlias != "" && !hasToolContext(parsed) {
		if rewriteRoles(parsed, sys.SystemRoleAlias) {
			changed = true
		}
	}

	if sys.MaxImages > 0 {
		if dropped := trimImages(parsed, sys.MaxImages); dropped > 0 {
			changed = true
		}
	}

	if !changed {
		return raw
	}
	out, err := json.Marshal(parsed)
	if err != nil {
		return raw
	}
	return out
}

// hasToolContext 判断请求是否处于工具调用上下文；这种时候绝不能改 role 名。
func hasToolContext(parsed map[string]any) bool {
	if _, ok := parsed["tools"]; ok {
		return true
	}
	if _, ok := parsed["functions"]; ok {
		return true
	}
	msgs, _ := parsed["messages"].([]any)
	for _, m := range msgs {
		mm, ok := m.(map[string]any)
		if !ok {
			continue
		}
		switch mm["role"] {
		case "tool", "function":
			return true
		}
		if _, ok := mm["tool_calls"]; ok {
			return true
		}
		if _, ok := mm["function_call"]; ok {
			return true
		}
	}
	return false
}

// rewriteRoles 把 system / developer 改成上游不认识的 role 名。
func rewriteRoles(parsed map[string]any, alias string) bool {
	changed := false
	msgs, _ := parsed["messages"].([]any)
	for _, m := range msgs {
		mm, ok := m.(map[string]any)
		if !ok {
			continue
		}
		if r, _ := mm["role"].(string); r == "system" || r == "developer" {
			mm["role"] = alias
			changed = true
		}
	}
	return changed
}

// isImagePart 判断 content 数组里的一个 part 是不是图片。
func isImagePart(part any) bool {
	m, ok := part.(map[string]any)
	if !ok {
		return false
	}
	t, _ := m["type"].(string)
	switch t {
	case "image_url", "image", "input_image":
		return true
	}
	return false
}

// trimImages 把历史裁到「最近 max 张图」。上游对单请求图片数有硬上限，
// 超了直接 400；丢掉更早的截图，比整条请求失败好。
func trimImages(parsed map[string]any, max int) int {
	msgs, _ := parsed["messages"].([]any)
	if len(msgs) == 0 || max <= 0 {
		return 0
	}
	total := 0
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		parts, _ := m["content"].([]any)
		for _, p := range parts {
			if isImagePart(p) {
				total++
			}
		}
	}
	need := total - max
	if need <= 0 {
		return 0
	}
	dropped := 0
	for _, raw := range msgs {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		parts, ok := m["content"].([]any)
		if !ok || len(parts) == 0 {
			continue
		}
		kept := make([]any, 0, len(parts))
		for _, p := range parts {
			if isImagePart(p) && dropped < need {
				dropped++
				continue
			}
			kept = append(kept, p)
		}
		if len(kept) != len(parts) {
			if len(kept) == 0 {
				m["content"] = ""
			} else {
				m["content"] = kept
			}
		}
	}
	return dropped
}

// isModelMissing 判断上游错误是不是「这条渠道没有这个模型」。
// 这类 4xx 应该换渠道重试（一折分组里常有一条渠道没这个模型），
// 而不是把 404 直接甩给用户。
func isModelMissing(errText string) bool {
	return strings.Contains(errText, `"model_not_found"`) ||
		strings.Contains(errText, "The requested model is not available") ||
		strings.Contains(errText, "is not available (available:")
}

// hasOtherCandidate 判断除了已试过的渠道外，还有没有能接这个模型的渠道。
func (s *Server) hasOtherCandidate(rc *ReqCtx, model string, tried map[int64]bool) bool {
	return len(router.Pick(s.App, rc.Group, model, tried)) > 0
}

// reasoningEffortUnsupported 列出上游 GPT-6 系不认的档位。
// 客户端常用它们表示「关掉思考」，直接透传会被上游 400 拒绝。
func reasoningEffortUnsupported(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "none", "minimal", "off", "disabled":
		return true
	}
	return false
}

// normalizeReasoningEffort 把上游不支持的 reasoning 档位改成可用档位。
// 只对 GPT-6 系生效（其它模型/渠道可能真的支持 none，别乱改）；
// def 是渠道级 reasoning_effort_default，配了就以它为准。
func normalizeReasoningEffort(parsed map[string]any, model, def string) bool {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "gpt-6") {
		return false
	}
	target := strings.TrimSpace(def)
	if target == "" {
		target = "high"
	}
	changed := false
	if v, ok := parsed["reasoning_effort"].(string); ok && reasoningEffortUnsupported(v) {
		parsed["reasoning_effort"] = target
		changed = true
	}
	// /v1/responses 用的是嵌套写法 reasoning:{effort:"none"}
	if r, ok := parsed["reasoning"].(map[string]any); ok {
		if v, ok := r["effort"].(string); ok && reasoningEffortUnsupported(v) {
			r["effort"] = target
			changed = true
		}
	}
	return changed
}
