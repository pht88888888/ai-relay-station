package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// 上游账号余额：给管理员看「上游还剩多少钱」。
// 凭据读 /root/.upstream-creds.json（600，与运维脚本共用），不写进库、不进仓库。
// 只展示实际配置了渠道的三家（bingshan / zhenghui / claudex），避免账号混淆。
const upstreamCredsPath = "/root/.upstream-creds.json"

type upstreamBalanceRow struct {
	Name      string  `json:"name"`
	Provider  string  `json:"provider"`
	Base      string  `json:"base"`
	Balance   float64 `json:"balance"`
	Error     string  `json:"error,omitempty"`
	UpdatedAt int64   `json:"updated_at"`
}

type upstreamCred struct {
	Base     string `json:"base"`
	Email    string `json:"email"`
	Username string `json:"username"`
	Password string `json:"password"`
}

var upstreamBalanceCache struct {
	mu    sync.Mutex
	at    time.Time
	rows  []upstreamBalanceRow
	atTop int64
}

var upstreamAccountOrder = []string{"bingshan", "zhenghui", "claudex"}

// 后台显示名；内部仍用凭据 key（zhenghui 行有充值按钮，名字不能改）。
func upstreamDisplayName(name string) string {
	switch name {
	case "bingshan":
		return "Bingshan 主站"
	case "bingshan_vip":
		return "Bingshan VIP"
	}
	return name
}

// HandleAdminUpstreamBalance GET /api/admin/upstream-balance?refresh=1
func (s *Server) HandleAdminUpstreamBalance(w http.ResponseWriter, r *http.Request) {
	refresh := r.URL.Query().Get("refresh") == "1"
	upstreamBalanceCache.mu.Lock()
	cached := upstreamBalanceCache.rows
	fresh := time.Since(upstreamBalanceCache.at) < 60*time.Second && len(cached) > 0
	upstreamBalanceCache.mu.Unlock()
	if fresh && !refresh {
		writeJSON(w, http.StatusOK, map[string]any{"data": cached, "cached": true})
		return
	}

	creds, err := loadUpstreamCreds()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取上游凭据失败")
		return
	}

	rows := make([]upstreamBalanceRow, len(upstreamAccountOrder))
	var wg sync.WaitGroup
	for i, name := range upstreamAccountOrder {
		c, ok := creds[name]
		if !ok {
			rows[i] = upstreamBalanceRow{Name: upstreamDisplayName(name), Provider: name, Error: "凭据文件里没有这家", UpdatedAt: time.Now().Unix()}
			continue
		}
		wg.Add(1)
		go func(i int, name string, c upstreamCred) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			bal, err := fetchUpstreamBalance(ctx, name, c)
			row := upstreamBalanceRow{Name: upstreamDisplayName(name), Provider: name, Base: strings.TrimRight(c.Base, "/"), UpdatedAt: time.Now().Unix()}
			if err != nil {
				row.Error = err.Error()
			} else {
				row.Balance = bal
			}
			rows[i] = row
		}(i, name, c)
	}
	wg.Wait()

	upstreamBalanceCache.mu.Lock()
	upstreamBalanceCache.rows = rows
	upstreamBalanceCache.at = time.Now()
	upstreamBalanceCache.atTop = time.Now().Unix()
	upstreamBalanceCache.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"data": rows, "cached": false})
}

func fetchUpstreamBalance(ctx context.Context, name string, c upstreamCred) (float64, error) {
	base := strings.TrimRight(c.Base, "/")
	email := c.Email
	if email == "" {
		email = c.Username
	}
	body := map[string]any{"username": email, "email": email, "password": c.Password}
	if name == "bingshan" {
		// bingshan 面板有 Turnstile，走 /ext/jiuling/v1 只读接口（与 ops/profit-report.py 一致）
		tok, err := upstreamLogin(ctx, base+"/ext/jiuling/v1/auth/token", body)
		if err != nil {
			return 0, err
		}
		return upstreamMe(ctx, base+"/ext/jiuling/v1/me", tok)
	}
	if name == "claudex" && claudexWebSessionConfigured() {
		tok, err := claudexWebAccessToken(ctx, false)
		if err != nil {
			return 0, err
		}
		bal, err := upstreamMe(ctx, base+"/api/v1/auth/me", tok)
		if err != nil {
			// 网页 token 可能被提前吊销；强制刷新后重试一次。
			tok, rerr := claudexWebAccessToken(ctx, true)
			if rerr != nil {
				return 0, err
			}
			return upstreamMe(ctx, base+"/api/v1/auth/me", tok)
		}
		return bal, nil
	}
	tok, err := upstreamLogin(ctx, base+"/api/v1/auth/login", body)
	if err != nil {
		if name == "claudex" {
			return 0, fmt.Errorf("Claudex 登录需要人机验证，需网页登录态")
		}
		return 0, err
	}
	return upstreamMe(ctx, base+"/api/v1/auth/me", tok)
}

// upstreamLogin POST 登录拿 access_token；错误信息截断上游响应，避免把凭据带出去。
func upstreamLogin(ctx context.Context, url string, body map[string]any) (string, error) {
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("构造登录请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := upstreamHTTPClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("登录请求失败: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("登录 HTTP %d", resp.StatusCode)
	}
	var out struct {
		Data struct {
			AccessToken string `json:"access_token"`
			Token       string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("登录响应解析失败")
	}
	if out.Data.AccessToken != "" {
		return out.Data.AccessToken, nil
	}
	if out.Data.Token != "" {
		return out.Data.Token, nil
	}
	return "", fmt.Errorf("登录响应里没有 token")
}

func upstreamMe(ctx context.Context, url, token string) (float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, fmt.Errorf("构造余额请求失败")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := upstreamHTTPClient().Do(req)
	if err != nil {
		return 0, fmt.Errorf("余额请求失败: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return 0, fmt.Errorf("余额 HTTP %d", resp.StatusCode)
	}
	var out struct {
		Data struct {
			Balance *float64 `json:"balance"`
			Quota   *float64 `json:"quota"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return 0, fmt.Errorf("余额响应解析失败")
	}
	if out.Data.Balance != nil {
		return *out.Data.Balance, nil
	}
	if out.Data.Quota != nil {
		// new-api 系按 quota / 500000 折算 USD
		return *out.Data.Quota / 500000, nil
	}
	return 0, fmt.Errorf("余额响应里没有 balance 字段")
}

var upstreamHTTPClient = func() *http.Client {
	return &http.Client{Timeout: 12 * time.Second}
}
