package api

import (
	"net/http"
	"time"
)

// Routes 组装全部路由。
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	ui := s.uiHandler()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		snap := s.App.Snap()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"version":     s.App.Version(),
			"channels":    len(snap.Channels),
			"models":      len(snap.Models),
			"tokens":      len(snap.Tokens),
			"loaded_at":   snap.LoadedAt.Unix(),
			"server_time": time.Now().Unix(),
			"inflight":    s.inflight.Load(),
			"cooldown":    len(s.App.CooldownChannels()),
		})
	})

	// 数据面与管理面统一计数；/healthz 自身不计，避免影响排空判断。
	// ---------- 数据面（Bearer / x-api-key） ----------
	data := func(h http.HandlerFunc) http.Handler { return s.cors(s.Auth(h)) }
	mux.Handle("POST /v1/chat/completions", data(s.HandleChatCompletions))
	mux.Handle("POST /v1/completions", data(s.HandleChatCompletions))
	mux.Handle("POST /v1/images/generations", data(s.HandleImages))
	mux.Handle("POST /v1/images/edits", data(s.HandleImageEdit))
	mux.Handle("POST /v1/images/variations", data(s.HandleImageEdit))
	mux.Handle("POST /v1/messages", data(s.HandleMessages))
	mux.Handle("POST /v1/messages/count_tokens", data(s.HandleCountTokens))
	mux.Handle("POST /v1/responses", data(s.HandleResponses))
	mux.Handle("GET /v1/models", data(s.HandleModels))
	// DeepSeek 标准工具接口：OCR / TTS / ASR / 搜索 / 网页读取
	for _, p := range []string{"/v1/tools/search", "/v1/tools/fetch", "/v1/tools/ocr", "/v1/tools/tts", "/v1/tools/asr"} {
		mux.Handle("POST "+p, data(s.HandleTool))
	}
	mux.Handle("GET /user/balance", data(s.HandleBalance))
	mux.Handle("GET /v1/user/balance", data(s.HandleBalance))
	mux.Handle("GET /v1/dashboard/billing/subscription", data(s.HandleBillingSubscription))
	mux.Handle("GET /v1/dashboard/billing/usage", data(s.HandleBillingUsage))

	// ---------- 控制面：公开 ----------
	mux.HandleFunc("POST /api/auth/login", s.HandleLogin)
	mux.HandleFunc("POST /api/auth/register", s.HandleRegister)
	mux.HandleFunc("POST /api/auth/password/forgot", s.HandlePasswordForgot)
	mux.HandleFunc("POST /api/auth/password/reset", s.HandlePasswordReset)
	mux.HandleFunc("POST /api/auth/email/send", s.HandleSendEmailCode)
	mux.HandleFunc("POST /_relay_mail/pull", s.HandleMailPull)
	mux.HandleFunc("POST /_relay_mail/ack", s.HandleMailAck)
	mux.HandleFunc("POST /api/auth/logout", s.HandleLogout)
	mux.HandleFunc("GET /api/site", s.HandlePublicSite)

	// ---------- 控制面：登录用户 ----------
	user := func(h http.HandlerFunc) http.Handler { return s.Session(h) }
	mux.Handle("GET /api/user/self", user(s.HandleSelf))
	mux.Handle("GET /api/user/dashboard", user(s.HandleDashboard))
	mux.Handle("GET /api/user/stats", user(s.HandleUserStats))
	mux.Handle("GET /api/user/usage/keys", user(s.HandleUserUsageByKey))
	mux.Handle("GET /api/token/list", user(s.HandleTokenList))
	mux.Handle("POST /api/token/create", user(s.HandleTokenCreate))
	mux.Handle("POST /api/token/update", user(s.HandleTokenUpdate))
	mux.Handle("POST /api/token/delete", user(s.HandleTokenDelete))
	mux.Handle("GET /api/log/list", user(s.HandleLogList))
	mux.Handle("POST /api/redeem", user(s.HandleRedeem))
	mux.Handle("GET /api/payment/info", user(s.HandlePaymentInfo))
	mux.Handle("POST /api/payment/mapay/create", user(s.HandleCreateTopup))
	mux.Handle("POST /api/payment/wxpay/create", user(s.HandleCreateWxpayTopup))
	mux.HandleFunc("POST /api/payment/wxpay/notify", s.HandleWxpayNotify)
	mux.Handle("GET /api/topup/list", user(s.HandleListTopups))
	mux.Handle("POST /api/topup/check", user(s.HandleCheckTopup))
	mux.HandleFunc("GET /api/payment/mapay/notify", s.HandleMapayNotify)
	mux.HandleFunc("POST /api/payment/mapay/notify", s.HandleMapayNotify)
	mux.HandleFunc("GET /api/payment/mapay/return", s.HandleMapayReturn)
	mux.Handle("GET /api/group/list", user(s.HandleGroupList))
	mux.Handle("GET /api/group/categories", user(s.HandleGroupCategories))
	mux.Handle("GET /api/model/market", user(s.HandleModelMarket))
	mux.Handle("GET /api/models", user(s.HandleModels))
	mux.Handle("GET /api/announcements", user(s.HandleAnnouncementList))
	mux.Handle("GET /api/live", user(s.HandleLive))
	mux.Handle("POST /api/user/diag", user(s.HandleUserDiag))
	mux.Handle("POST /api/announcements/read", user(s.HandleAnnouncementRead))

	// ---------- 控制面：管理员 ----------
	admin := func(h http.HandlerFunc) http.Handler { return s.Session(s.AdminOnly(h)) }
	mux.Handle("GET /api/admin/channels", admin(s.HandleAdminChannels))
	mux.Handle("POST /api/admin/channel/save", admin(s.HandleAdminChannelSave))
	mux.Handle("POST /api/admin/channel/delete", admin(s.HandleAdminChannelDelete))
	mux.Handle("GET /api/admin/models", admin(s.HandleAdminModels))
	mux.Handle("POST /api/admin/model/save", admin(s.HandleAdminModelSave))
	mux.Handle("POST /api/admin/model/delete", admin(s.HandleAdminModelDelete))
	mux.Handle("GET /api/admin/users", admin(s.HandleAdminUsers))
	mux.Handle("GET /api/admin/topups", admin(s.HandleAdminTopups))
	mux.Handle("POST /api/admin/topup/approve", admin(s.HandleAdminTopupApprove))
	mux.Handle("GET /api/admin/user", admin(s.HandleAdminUserDetail))
	mux.Handle("POST /api/admin/user/save", admin(s.HandleAdminUserSave))
	mux.Handle("GET /api/admin/redemptions", admin(s.HandleAdminRedemptions))
	mux.Handle("POST /api/admin/redeem/create", admin(s.HandleAdminRedeemCreate))
	mux.Handle("POST /api/admin/group/category/save", admin(s.HandleAdminGroupCategorySave))
	mux.Handle("POST /api/admin/group/save", admin(s.HandleAdminGroupSave))
	mux.Handle("GET /api/admin/announcements", admin(s.HandleAdminAnnouncementList))
	mux.Handle("POST /api/admin/announcement/save", admin(s.HandleAdminAnnouncementSave))
	mux.Handle("POST /api/admin/announcement/delete", admin(s.HandleAdminAnnouncementDelete))
	mux.Handle("GET /api/admin/options", admin(s.HandleAdminOptions))
	mux.Handle("POST /api/admin/option/save", admin(s.HandleAdminOptionSave))
	mux.Handle("GET /api/admin/logs", admin(s.HandleAdminLogs))
	mux.Handle("GET /api/admin/netprobe", admin(s.HandleAdminNetProbe))
	mux.Handle("GET /api/admin/relay-status", admin(s.HandleAdminRelayStatus))
	mux.Handle("GET /api/admin/stats", admin(s.HandleAdminStats))
	mux.Handle("GET /api/admin/live", admin(s.HandleLive))
	mux.Handle("GET /api/admin/analysis", admin(s.HandleAdminAnalysis))
	mux.Handle("GET /api/admin/finance-overview", admin(s.HandleAdminFinanceOverview))
	mux.Handle("POST /api/admin/channel/test", admin(s.HandleChannelTest))
	mux.Handle("GET /api/admin/site/test", admin(s.HandleSiteTest))
	mux.Handle("GET /api/admin/upstream-balance", admin(s.HandleAdminUpstreamBalance))
	mux.Handle("GET /api/admin/upstream-recharge/options", admin(s.HandleAdminUpstreamRechargeOptions))
	mux.Handle("POST /api/admin/upstream-recharge/order", admin(s.HandleAdminUpstreamRechargeOrder))
	mux.Handle("GET /api/admin/upstream-bingshan/session", admin(s.HandleAdminBingshanSessionStatus))
	mux.Handle("POST /api/admin/upstream-bingshan/session", admin(s.HandleAdminBingshanSessionSave))
	mux.Handle("POST /api/admin/upstream-bingshan/session/refresh", admin(s.HandleAdminBingshanSessionRefresh))
	mux.Handle("POST /api/admin/upstream-bingshan/redeem", admin(s.HandleAdminBingshanRedeem))
	mux.Handle("GET /api/admin/upstream-claudex/session", admin(s.HandleAdminClaudexSessionStatus))
	mux.Handle("POST /api/admin/upstream-claudex/session", admin(s.HandleAdminClaudexSessionSave))
	mux.Handle("POST /api/admin/upstream-claudex/session/refresh", admin(s.HandleAdminClaudexSessionRefresh))

	// ---------- 未登记的 API 路径：回 JSON 404，别让客户端拿到前端首页 HTML ----------
	apiNotFound := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not_found", "接口不存在："+r.URL.Path)
	})
	mux.Handle("/v1/", apiNotFound)
	mux.Handle("/api/", apiNotFound)

	// ---------- 前端静态资源（SPA） ----------
	mux.Handle("/", ui)

	return s.recoverMiddleware(s.countInflight(mux))
}

// countInflight 统计在途请求数，供 /healthz 暴露给蓝绿部署脚本判断排空。
func (s *Server) countInflight(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		s.inflight.Add(1)
		defer s.inflight.Add(-1)
		next.ServeHTTP(w, r)
	})
}

// cors 给数据面加宽松 CORS，浏览器端 SDK 才能直连。
func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers",
				"Authorization, Content-Type, x-api-key, anthropic-version, anthropic-beta")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Max-Age", "86400")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.Log.Error("panic in handler", "path", r.URL.Path, "panic", rec)
				writeErr(w, http.StatusInternalServerError, "internal", "服务内部错误")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
