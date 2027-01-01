package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
	"sync"
	"sync/atomic"
	"time"

	"relay/internal/app"
	"relay/internal/auth"
	"relay/internal/billing"
	"relay/internal/relay"
	"relay/internal/store"
)

type Server struct {
	App  *app.App
	Pool *relay.ClientPool
	Log  *slog.Logger

	// inflight 是当前正在处理的请求数（蓝绿部署时用来判断旧槽位是否排空）。
	inflight atomic.Int64

	// keyBlocked 记录不接受 prompt_cache_key 的渠道（返回 400 的那种），
	// 命中后该渠道不再注入，避免每次都白跑一次重试。
	keyBlocked sync.Map

	// sticky 会话→渠道粘性（提升上游 prompt cache 命中率）。
	sticky *stickyStore

	// uinflight 按用户统计在途请求，用于「现在有多少人在用」。
	umu       sync.Mutex
	uinflight map[int64]*atomic.Int64

	// 分组 RPM 限流：group -> 最近一分钟内已放行请求的时间。
	rpmMu   sync.Mutex
	rpmHits map[string][]time.Time
}

func New(a *app.App) *Server {
	return &Server{
		App:       a,
		Pool:      relay.NewClientPool(),
		Log:       slog.Default(),
		uinflight: map[int64]*atomic.Int64{},
		rpmHits:   map[string][]time.Time{},
		sticky:    newStickyStore(),
	}
}

// userCounter 取（或建）某个用户的在途计数。
func (s *Server) userCounter(uid int64) *atomic.Int64 {
	s.umu.Lock()
	c := s.uinflight[uid]
	if c == nil {
		c = &atomic.Int64{}
		s.uinflight[uid] = c
	}
	s.umu.Unlock()
	return c
}

// UserInflight 某个用户当前在途请求数。
func (s *Server) UserInflight(uid int64) int64 {
	s.umu.Lock()
	c := s.uinflight[uid]
	s.umu.Unlock()
	if c == nil {
		return 0
	}
	return c.Load()
}

// ActiveUsers 当前有在途请求的用户数。
func (s *Server) ActiveUsers() int64 {
	s.umu.Lock()
	defer s.umu.Unlock()
	var n int64
	for _, c := range s.uinflight {
		if c.Load() > 0 {
			n++
		}
	}
	return n
}

type ctxKeyType struct{}

var ctxKey ctxKeyType

// ReqCtx 是单次数据面请求的上下文。
type ReqCtx struct {
	User       *store.User
	Token      *store.Token
	Group      string
	GroupRatio float64
	RequestID  string
	Start      time.Time
	IP         string
	UA         string
	Endpoint   string // 入站路径，如 /v1/chat/completions
}

func Req(c context.Context) *ReqCtx {
	v, _ := c.Value(ctxKey).(*ReqCtx)
	return v
}

// ---------- 错误响应 ----------

func writeErr(w http.ResponseWriter, status int, typ, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{"message": msg, "type": typ, "code": typ},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("CF-Connecting-IP"); v != "" {
		return v
	}
	if v := r.Header.Get("X-Real-IP"); v != "" {
		return v
	}
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		parts := strings.Split(v, ",")
		return strings.TrimSpace(parts[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---------- 鉴权中间件 ----------

func (s *Server) Auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := auth.ParseBearer(r.Header.Get("Authorization"), r.Header.Get("x-api-key"))
		if key == "" {
			writeErr(w, http.StatusUnauthorized, "invalid_api_key", "缺少 API key（Authorization: Bearer sk-xxx）")
			return
		}
		snap := s.App.Snap()
		if snap == nil {
			writeErr(w, http.StatusServiceUnavailable, "server_busy", "服务正在初始化，请稍后重试")
			return
		}
		tok := snap.Tokens[key]
		if tok == nil {
			writeErr(w, http.StatusUnauthorized, "invalid_api_key", "无效的 API key")
			return
		}
		if tok.Status != store.TokenStatusEnabled {
			writeErr(w, http.StatusForbidden, "token_disabled", "该 API key 已被禁用")
			return
		}
		if tok.ExpiresAt > 0 && time.Now().Unix() > tok.ExpiresAt {
			writeErr(w, http.StatusForbidden, "token_expired", "该 API key 已过期")
			return
		}
		user := snap.Users[tok.UserID]
		if user == nil {
			writeErr(w, http.StatusUnauthorized, "invalid_api_key", "令牌所属用户不存在")
			return
		}
		if user.Status == store.UserStatusDisabled {
			writeErr(w, http.StatusForbidden, "user_banned", "账号已被封禁")
			return
		}

		// 分组：令牌指定优先，否则用用户的
		group := tok.Group
		if group == "" {
			group = user.Group
		}

		ratio := billing.GroupRatio(snap, group)

		if !tok.Unlimited {
			q, ok := s.App.Quota(tok.ID)
			if ok && q <= 0 {
				writeErr(w, http.StatusForbidden, "insufficient_quota", "该 API key 额度已用尽")
				return
			}
		}
		if bal, ok := s.App.Balance(user.ID); ok && bal <= 0 {
			writeErr(w, http.StatusForbidden, "insufficient_quota", "账户余额不足，请先充值")
			return
		}
		if tok.AllowIPs != "" && !ipAllowed(tok.AllowIPs, clientIP(r)) {
			writeErr(w, http.StatusForbidden, "ip_forbidden", "当前 IP 不在该 API key 的白名单内")
			return
		}

		// 分组上下文上限：估算 prompt token，超限直接拒绝（福利组防长上下文刷成本）。
		if rpmCountedPath(r.URL.Path) {
			if grp := snap.Groups[group]; grp != nil && grp.MaxContextTokens > 0 && r.Body != nil {
				body, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
				if err == nil {
					r.Body = io.NopCloser(bytes.NewReader(body))
					if est := estimatePromptTokens(body); est > int64(grp.MaxContextTokens) {
						writeErr(w, http.StatusBadRequest, "context_too_long",
							fmt.Sprintf("该分组上下文上限为 %d tokens，本次请求约 %d tokens，请缩短上下文或换其他分组", grp.MaxContextTokens, est))
						return
					}
				}
			}
		}

		// 分组 RPM 限流：只统计计费请求，不把 /v1/models、余额查询等算进去。
		if rpmCountedPath(r.URL.Path) {
			if grp := snap.Groups[group]; grp != nil && grp.RPMLimit > 0 {
				ok, retryAfter := s.allowGroupRPM(group, user.ID, grp.RPMLimit, time.Now())
				if !ok {
					secs := int(math.Ceil(retryAfter.Seconds()))
					if secs < 1 {
						secs = 1
					}
					w.Header().Set("Retry-After", strconv.Itoa(secs))
					writeErr(w, http.StatusTooManyRequests, "rate_limited",
						fmt.Sprintf("该分组请求过于频繁（每分钟最多 %d 次），请 %d 秒后重试", grp.RPMLimit, secs))
					return
				}
			}
		}

		rc := &ReqCtx{
			User:       user,
			Token:      tok,
			Group:      group,
			GroupRatio: ratio,
			RequestID:  auth.RandomHex(16),
			Start:      time.Now(),
			IP:         clientIP(r),
			UA:         truncate(r.Header.Get("User-Agent"), 200),
			Endpoint:   r.URL.Path,
		}
		ctx := context.WithValue(r.Context(), ctxKey, rc)
		cnt := s.userCounter(user.ID)
		cnt.Add(1)
		defer cnt.Add(-1)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func ipAllowed(list, ip string) bool {
	for _, part := range strings.Split(list, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == ip {
			return true
		}
		if strings.HasSuffix(part, "*") && strings.HasPrefix(ip, strings.TrimSuffix(part, "*")) {
			return true
		}
	}
	return false
}

// rpmCountedPath 标记会实际调用上游的计费接口。
// /v1/models、余额、账单、count_tokens 等不计入分组 RPM，避免客户端轮询误伤。
func rpmCountedPath(p string) bool {
	switch p {
	case "/v1/chat/completions", "/v1/completions",
		"/v1/images/generations", "/v1/images/edits", "/v1/images/variations",
		"/v1/messages", "/v1/responses":
		return true
	}
	return strings.HasPrefix(p, "/v1/tools/")
}

const groupRPMWindow = time.Minute

// allowGroupRPM 检查某个用户在该分组最近一分钟的请求数；允许则记录本次请求。
// 分组配置的是每个用户各自的上限，同一用户换令牌也共享同一份额度。
// 限流状态只保存在当前进程内存中，蓝绿切换时会从零开始。
func (s *Server) allowGroupRPM(group string, uid int64, limit int, now time.Time) (bool, time.Duration) {
	if limit <= 0 {
		return true, 0
	}
	s.rpmMu.Lock()
	defer s.rpmMu.Unlock()
	if s.rpmHits == nil {
		s.rpmHits = map[string][]time.Time{}
	}
	key := group + "\x00" + strconv.FormatInt(uid, 10)
	cutoff := now.Add(-groupRPMWindow)
	hits := s.rpmHits[key]
	i := 0
	for i < len(hits) && !hits[i].After(cutoff) {
		i++
	}
	if i > 0 {
		hits = append(hits[:0], hits[i:]...)
	}
	if len(hits) >= limit {
		retry := hits[0].Add(groupRPMWindow).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		s.rpmHits[key] = hits
		return false, retry
	}
	hits = append(hits, now)
	s.rpmHits[key] = hits
	return true, 0
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// ---------- 简单端点 ----------

// HandleModels 返回当前令牌可用的模型。
func (s *Server) HandleModels(w http.ResponseWriter, r *http.Request) {
	rc := Req(r.Context())
	snap := s.App.Snap()
	models := routerModels(s, rc)
	out := make([]map[string]any, 0, len(models))
	now := time.Now().Unix()
	for _, name := range models {
		// OCR/TTS/ASR/搜索/网页读取走 /v1/tools/*，不是对话模型，不在模型列表里出现。
		if mr := snap.Models[name]; mr != nil && mr.Kind == "tool" {
			continue
		}
		item := map[string]any{
			"id":       name,
			"object":   "model",
			"created":  now,
			"owned_by": "relay",
		}
		if mr := snap.Models[name]; mr != nil && mr.Description != "" {
			item["description"] = mr.Description
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": out})
}

// HandleBalance 实现 DeepSeek 兼容的余额查询。
func (s *Server) HandleBalance(w http.ResponseWriter, r *http.Request) {
	rc := Req(r.Context())
	bal, _ := s.App.Balance(rc.User.ID)
	remain := bal
	if !rc.Token.Unlimited {
		if q, ok := s.App.Quota(rc.Token.ID); ok && q < remain {
			remain = q
		}
	}
	if remain < 0 {
		remain = 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"is_available": remain > 0,
		"balance_infos": []map[string]any{{
			"currency":          "USD",
			"total_balance":     fmt.Sprintf("%.2f", float64(remain)/1e6),
			"granted_balance":   "0.00",
			"topped_up_balance": fmt.Sprintf("%.2f", float64(remain)/1e6),
		}},
	})
}

// HandleBillingSubscription 兼容老客户端的额度查询。
func (s *Server) HandleBillingSubscription(w http.ResponseWriter, r *http.Request) {
	rc := Req(r.Context())
	bal, _ := s.App.Balance(rc.User.ID)
	if bal < 0 {
		bal = 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object":                "billing_subscription",
		"has_payment_method":    true,
		"soft_limit_usd":        float64(bal) / 1e6,
		"hard_limit_usd":        float64(bal) / 1e6,
		"system_hard_limit_usd": float64(bal) / 1e6,
		"access_until":          time.Now().AddDate(1, 0, 0).Unix(),
	})
}

func (s *Server) HandleBillingUsage(w http.ResponseWriter, r *http.Request) {
	rc := Req(r.Context())
	used := rc.User.UsedBalance
	writeJSON(w, http.StatusOK, map[string]any{
		"object":      "list",
		"total_usage": float64(used) / 1e4, // 分（美元×100），与 OpenAI 兼容口径
	})
}

// ---------- 计费与结算 ----------

func microToUSD(v int64) float64 { return float64(v) / 1e6 }

func parseBody(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Body.Read(buf)
		if n > 0 {
			sb.Write(buf[:n])
		}
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			break
		}
	}
	return []byte(sb.String()), nil
}

func intFromAny(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// estimatePromptTokens 粗估请求体 token 数：CJK 字符按 1 token，其余按 4 字符 1 token。
// 图片 base64 不是文本 token：长 base64 串（data URL / Anthropic source.data）
// 每段按约 1000 视觉 token 计，避免多图请求被误判超上下文（2027-01-01 用户反馈）。
var longBase64Re = regexp.MustCompile(`[A-Za-z0-9+/=]{1000,}`)

func estimatePromptTokens(body []byte) int64 {
	body = longBase64Re.ReplaceAll(body, []byte(strings.Repeat("x", 4000)))
	var cjk, other int64
	for len(body) > 0 {
		r, size := utf8.DecodeRune(body)
		body = body[size:]
		if r >= 0x2E80 {
			cjk++
		} else {
			other++
		}
	}
	return cjk + other/4
}
