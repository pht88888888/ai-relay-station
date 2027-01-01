package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

// 给管理员在后台直接给上游账号充值（zhenghui / Claudex）：生成支付二维码 / 链接。
// 走 /api/v1/payment/* 接口，登录与余额面板共用 /root/.upstream-creds.json。
// 下单只创建 30 分钟有效的待支付订单，不涉及扣款；真正支付在支付宝/微信侧完成。

type rechargeTokenCache struct {
	mu sync.Mutex
	m  map[string]rechargeTokenEntry
}

type rechargeTokenEntry struct {
	token string
	at    time.Time
}

var rechargeTokens = rechargeTokenCache{m: map[string]rechargeTokenEntry{}}

var rechargeProviders = map[string]string{
	"zhenghui": "zhenghui",
	"claudex":  "Claudex",
}

// HandleAdminUpstreamRechargeOptions GET /api/admin/upstream-recharge/options
func (s *Server) HandleAdminUpstreamRechargeOptions(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	if provider == "" {
		provider = "zhenghui"
	}
	if _, ok := rechargeProviders[provider]; !ok {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "不支持的充值渠道")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	tok, base, err := upstreamRechargeToken(ctx, provider, false)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	data, err := upstreamAPIGet(ctx, base, tok, "/api/v1/payment/checkout-info")
	if err != nil {
		writeErr(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	// 支付网关方：easypay 会把支付宝/微信都包在 checkout-info 的 methods 里
	type methodInfo struct {
		PaymentType string `json:"payment_type"`
		Currency    string `json:"currency"`
	}
	var out struct {
		Methods           map[string]methodInfo `json:"methods"`
		BalanceDisabled   bool                  `json:"balance_disabled"`
		RechargeFeeRate   float64               `json:"recharge_fee_rate"`
		RechargeCenter    bool                  `json:"recharge_center_enabled"`
		BalanceMultiplier float64               `json:"balance_recharge_multiplier"`
		GlobalMin         float64               `json:"global_min"`
		GlobalMax         float64               `json:"global_max"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		writeErr(w, http.StatusBadGateway, "upstream_error", "充值配置解析失败")
		return
	}
	// 金额上下限与下单超时在 /payment/config 里
	cfgRaw, err := upstreamAPIGet(ctx, base, tok, "/api/v1/payment/config")
	if err == nil {
		var cfg struct {
			MinAmount       float64  `json:"min_amount"`
			MaxAmount       float64  `json:"max_amount"`
			OrderTimeoutMin int      `json:"order_timeout_minutes"`
			RechargeFeeRate float64  `json:"recharge_fee_rate"`
			EnabledTypes    []string `json:"enabled_payment_types"`
		}
		if json.Unmarshal(cfgRaw, &cfg) == nil {
			if cfg.MinAmount > 0 {
				out.GlobalMin = cfg.MinAmount
			}
			if cfg.MaxAmount > 0 {
				out.GlobalMax = cfg.MaxAmount
			}
			if cfg.RechargeFeeRate > 0 {
				out.RechargeFeeRate = cfg.RechargeFeeRate
			}
		}
	}
	methods := make([]map[string]any, 0, len(out.Methods))
	labels := map[string]string{"alipay": "支付宝", "wxpay": "微信支付"}
	for k, m := range out.Methods {
		if k != "alipay" && k != "wxpay" {
			continue
		}
		methods = append(methods, map[string]any{"type": m.PaymentType, "label": labels[k], "currency": m.Currency})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{
		"methods":            methods,
		"min_amount":         out.GlobalMin,
		"max_amount":         out.GlobalMax,
		"fee_rate":           out.RechargeFeeRate,
		"balance_disabled":   out.BalanceDisabled,
		"recharge_center":    out.RechargeCenter,
		"balance_multiplier": out.BalanceMultiplier,
	}})
}

// HandleAdminUpstreamRechargeOrder POST /api/admin/upstream-recharge/order
// 请求：{"amount": 10, "payment_type": "alipay"|"wxpay"}
func (s *Server) HandleAdminUpstreamRechargeOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Amount      float64 `json:"amount"`
		PaymentType string  `json:"payment_type"`
		Provider    string  `json:"provider"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if req.Provider == "" {
		req.Provider = "zhenghui"
	}
	label, ok := rechargeProviders[req.Provider]
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "不支持的充值渠道")
		return
	}
	if req.Amount < 1 || req.Amount > 100000 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "充值金额需在 1–100000 之间")
		return
	}
	if req.PaymentType != "alipay" && req.PaymentType != "wxpay" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "不支持的支付方式")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tok, base, err := upstreamRechargeToken(ctx, req.Provider, false)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	body := map[string]any{
		"amount":         req.Amount,
		"payment_type":   req.PaymentType,
		"order_type":     "balance",
		"is_mobile":      false,
		"payment_source": "hosted_redirect",
		"return_url":     strings.TrimRight(base, "/") + "/payment/result",
	}
	raw, status, err := upstreamAPIPost(ctx, base, tok, "/api/v1/payment/orders", body)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	var resp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			OrderID     int64   `json:"order_id"`
			Amount      float64 `json:"amount"`
			PayAmount   float64 `json:"pay_amount"`
			FeeRate     float64 `json:"fee_rate"`
			Status      string  `json:"status"`
			PaymentType string  `json:"payment_type"`
			OutTradeNo  string  `json:"out_trade_no"`
			QRCode      string  `json:"qr_code"`
			PayURL      string  `json:"pay_url"`
			PaymentMode string  `json:"payment_mode"`
			ExpiresAt   string  `json:"expires_at"`
			ResumeToken string  `json:"resume_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		writeErr(w, http.StatusBadGateway, "upstream_error", fmt.Sprintf("下单响应解析失败（HTTP %d）", status))
		return
	}
	if resp.Code != 0 || resp.Data.OrderID == 0 {
		msg := resp.Message
		if msg == "" {
			msg = fmt.Sprintf("下单失败（HTTP %d）", status)
		}
		writeErr(w, http.StatusBadGateway, "upstream_error", label+" 下单失败："+msg)
		return
	}
	// 二维码内容优先用上游给的 qr_code（支付宝 https://qr.alipay.com/… / 微信 wxp://…），
	// 浏览器可打开的支付页链接单独放在 pay_url。旧 zhenghui 只有 pay_url 时回落。
	qrText := resp.Data.QRCode
	if qrText == "" {
		qrText = resp.Data.PayURL
	}
	payURL := resp.Data.PayURL
	if payURL == "" {
		payURL = qrText
	}
	qrImage := ""
	if qrText != "" {
		if png, err := qrcode.Encode(qrText, qrcode.Medium, 260); err == nil {
			qrImage = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{
		"order_id":     resp.Data.OrderID,
		"amount":       resp.Data.Amount,
		"pay_amount":   resp.Data.PayAmount,
		"fee_rate":     resp.Data.FeeRate,
		"status":       resp.Data.Status,
		"payment_type": resp.Data.PaymentType,
		"out_trade_no": resp.Data.OutTradeNo,
		"payment_mode": resp.Data.PaymentMode,
		"expires_at":   resp.Data.ExpiresAt,
		"qr_text":      qrText,
		"qr_image":     qrImage,
		"pay_url":      payURL,
		"provider":     req.Provider,
		"resume_token": resp.Data.ResumeToken,
	}})
}

// upstreamRechargeToken 读取对应上游凭据并登录，token 缓存 10 分钟。
func upstreamRechargeToken(ctx context.Context, provider string, force bool) (string, string, error) {
	if provider == "claudex" {
		creds, err := loadUpstreamCreds()
		if err != nil {
			return "", "", err
		}
		c, ok := creds[provider]
		if !ok {
			return "", "", fmt.Errorf("凭据文件里没有 %s", provider)
		}
		tok, err := claudexWebAccessToken(ctx, force)
		if err != nil {
			return "", "", err
		}
		return tok, strings.TrimRight(c.Base, "/"), nil
	}
	rechargeTokens.mu.Lock()
	if e, ok := rechargeTokens.m[provider]; ok && !force && e.token != "" && time.Since(e.at) < 10*time.Minute {
		rechargeTokens.mu.Unlock()
		creds, err := loadUpstreamCreds()
		if err != nil {
			return "", "", err
		}
		c, ok := creds[provider]
		if !ok {
			return "", "", fmt.Errorf("凭据文件里没有 %s", provider)
		}
		return e.token, strings.TrimRight(c.Base, "/"), nil
	}
	rechargeTokens.mu.Unlock()

	creds, err := loadUpstreamCreds()
	if err != nil {
		return "", "", err
	}
	c, ok := creds[provider]
	if !ok {
		return "", "", fmt.Errorf("凭据文件里没有 %s", provider)
	}
	base := strings.TrimRight(c.Base, "/")
	email := c.Email
	if email == "" {
		email = c.Username
	}
	tok, err := upstreamLogin(ctx, base+"/api/v1/auth/login",
		map[string]any{"username": email, "email": email, "password": c.Password})
	if err != nil {
		return "", "", err
	}
	rechargeTokens.mu.Lock()
	rechargeTokens.m[provider] = rechargeTokenEntry{token: tok, at: time.Now()}
	rechargeTokens.mu.Unlock()
	return tok, base, nil
}

func loadUpstreamCreds() (map[string]upstreamCred, error) {
	raw, err := os.ReadFile(upstreamCredsPath)
	if err != nil {
		return nil, fmt.Errorf("读取上游凭据失败: %v", err)
	}
	var creds map[string]upstreamCred
	if err := json.Unmarshal(raw, &creds); err != nil {
		return nil, fmt.Errorf("上游凭据格式错误")
	}
	if rawOld, err := os.ReadFile(balanceOldCredsPath); err == nil {
		var old map[string]upstreamCred
		if json.Unmarshal(rawOld, &old) == nil {
			if c, ok := old["bingshan"]; ok {
				creds["bingshan"] = c
			}
		}
	}
	return creds, nil
}

func upstreamAPIGet(ctx context.Context, base, token, path string) ([]byte, error) {
	raw, status, err := doUpstreamRequest(ctx, token, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("上游响应解析失败（HTTP %d）", status)
	}
	if status/100 != 2 || env.Code != 0 {
		msg := env.Message
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", status)
		}
		return nil, fmt.Errorf("上游返回错误：%s", msg)
	}
	return env.Data, nil
}

func upstreamAPIPost(ctx context.Context, base, token, path string, body any) ([]byte, int, error) {
	payload, _ := json.Marshal(body)
	return doUpstreamRequest(ctx, token, http.MethodPost, base+path, payload)
}

func doUpstreamRequest(ctx context.Context, token, method, url string, body []byte) ([]byte, int, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, 0, fmt.Errorf("构造上游请求失败")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := upstreamHTTPClient().Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("上游请求失败: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return raw, resp.StatusCode, nil
}
