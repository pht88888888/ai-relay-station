package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Bingshan 主站网页登录态（localStorage 的 auth_token + refresh_token）。
// 仅用于管理员在后台兑换充值码、查看主站余额；文件 0600，不进库、不进日志。
const (
	bingshanWebBaseURL     = "https://bingshan.xyz"
	bingshanWebSessionPath = "/mnt/data/relay/state/bingshan_web.json"
	bingshanWebMargin      = 60
)

var (
	bingshanWebMu       sync.Mutex
	bingshanWebBase     = bingshanWebBaseURL
	bingshanWebSessionF = bingshanWebSessionPath
	bingshanWebUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"
	bingshanWebClient   = &http.Client{Timeout: 20 * time.Second}
)

type bingshanWebSession struct {
	AuthToken    string `json:"auth_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    int64  `json:"expires_at"`
	Email        string `json:"email,omitempty"`
	UserID       int64  `json:"user_id,omitempty"`
	UpdatedAt    int64  `json:"updated_at"`
}

type bingshanWebStatus struct {
	Configured   bool   `json:"configured"`
	Email        string `json:"email,omitempty"`
	ExpiresAt    int64  `json:"expires_at,omitempty"`
	Valid        bool   `json:"valid"`
	CanRefresh   bool   `json:"can_refresh"`
	NeedsRefresh bool   `json:"needs_refresh"`
}

type bingshanWebClaims struct {
	Exp    int64  `json:"exp"`
	UserID int64  `json:"user_id"`
	Email  string `json:"email"`
}

type bingshanWebEnvelope struct {
	Code    json.RawMessage `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func bingshanWebEnvelopeOK(httpStatus int, code json.RawMessage) bool {
	if httpStatus != http.StatusOK {
		return false
	}
	c := strings.TrimSpace(string(code))
	return c == "0" || c == `"0"` || c == "200"
}

func decodeBingshanWebJWT(tok string) (bingshanWebClaims, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return bingshanWebClaims{}, fmt.Errorf("不是有效的登录 token")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return bingshanWebClaims{}, fmt.Errorf("解析登录 token 失败")
	}
	var c bingshanWebClaims
	if err := json.Unmarshal(raw, &c); err != nil {
		return bingshanWebClaims{}, fmt.Errorf("解析登录 token 失败")
	}
	if c.Exp <= 0 {
		return bingshanWebClaims{}, fmt.Errorf("登录 token 缺少有效期")
	}
	return c, nil
}

func loadBingshanWebSession(path string) (*bingshanWebSession, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var s bingshanWebSession
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("Bingshan 登录态文件格式错误")
	}
	if s.AuthToken != "" && (s.ExpiresAt == 0 || s.Email == "") {
		if c, err := decodeBingshanWebJWT(s.AuthToken); err == nil {
			if s.ExpiresAt == 0 {
				s.ExpiresAt = c.Exp
			}
			if s.Email == "" {
				s.Email = c.Email
			}
			if s.UserID == 0 {
				s.UserID = c.UserID
			}
		}
	}
	return &s, nil
}

func saveBingshanWebSession(path string, s *bingshanWebSession) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "bingshan_web-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func bingshanWebStatusNow(now int64) (bingshanWebStatus, error) {
	bingshanWebMu.Lock()
	defer bingshanWebMu.Unlock()
	s, err := loadBingshanWebSession(bingshanWebSessionF)
	if err != nil {
		return bingshanWebStatus{}, err
	}
	if s == nil {
		return bingshanWebStatus{}, nil
	}
	st := bingshanWebStatus{
		Configured: s.AuthToken != "" || s.RefreshToken != "",
		Email:      s.Email,
		ExpiresAt:  s.ExpiresAt,
		CanRefresh: s.RefreshToken != "",
	}
	st.Valid = s.AuthToken != "" && s.ExpiresAt > now
	st.NeedsRefresh = !st.Valid && st.CanRefresh
	return st, nil
}

func setBingshanWebSession(authToken, refreshToken string) (bingshanWebStatus, error) {
	authToken = strings.TrimSpace(authToken)
	refreshToken = strings.TrimSpace(refreshToken)
	if authToken == "" {
		return bingshanWebStatus{}, fmt.Errorf("请粘贴 auth_token")
	}
	claims, err := decodeBingshanWebJWT(authToken)
	if err != nil {
		return bingshanWebStatus{}, err
	}
	bingshanWebMu.Lock()
	defer bingshanWebMu.Unlock()
	cur, err := loadBingshanWebSession(bingshanWebSessionF)
	if err != nil {
		return bingshanWebStatus{}, err
	}
	if refreshToken == "" && cur != nil {
		refreshToken = cur.RefreshToken
	}
	if refreshToken == "" {
		return bingshanWebStatus{}, fmt.Errorf("请粘贴 refresh_token，后台需要它自动续期")
	}
	s := &bingshanWebSession{
		AuthToken:    authToken,
		RefreshToken: refreshToken,
		ExpiresAt:    claims.Exp,
		Email:        claims.Email,
		UserID:       claims.UserID,
		UpdatedAt:    time.Now().Unix(),
	}
	if err := saveBingshanWebSession(bingshanWebSessionF, s); err != nil {
		return bingshanWebStatus{}, err
	}
	now := time.Now().Unix()
	return bingshanWebStatus{
		Configured: true, Email: s.Email, ExpiresAt: s.ExpiresAt,
		Valid: s.ExpiresAt > now, CanRefresh: true,
		NeedsRefresh: s.ExpiresAt <= now,
	}, nil
}

func bingshanWebRequest(ctx context.Context, method, path, token string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, bingshanWebBase+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", bingshanWebUA)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Origin", bingshanWebBase)
	req.Header.Set("Referer", bingshanWebBase+"/")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := bingshanWebClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("Bingshan 请求失败: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

func bingshanWebMessage(raw []byte, status int) string {
	var env struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(raw, &env) == nil && strings.TrimSpace(env.Message) != "" {
		return env.Message
	}
	return fmt.Sprintf("HTTP %d", status)
}

func refreshBingshanWebSessionLocked(ctx context.Context, s *bingshanWebSession, force bool) (*bingshanWebSession, error) {
	if s == nil {
		return nil, fmt.Errorf("Bingshan 主站登录态未配置")
	}
	if !force && s.AuthToken != "" && s.ExpiresAt > time.Now().Unix()+bingshanWebMargin {
		return s, nil
	}
	if s.RefreshToken == "" {
		return nil, fmt.Errorf("Bingshan 主站登录态没有 refresh_token，请更新登录态")
	}
	status, raw, err := bingshanWebRequest(ctx, http.MethodPost, "/api/v1/auth/refresh", "", map[string]any{"refresh_token": s.RefreshToken})
	if err != nil {
		return nil, err
	}
	var env bingshanWebEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return nil, fmt.Errorf("Bingshan 登录态刷新响应解析失败（HTTP %d）", status)
	}
	if !bingshanWebEnvelopeOK(status, env.Code) {
		return nil, fmt.Errorf("Bingshan 登录态刷新失败：%s", bingshanWebMessage(raw, status))
	}
	var data struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		UserID       int64  `json:"user_id"`
		UserIDCamel  int64  `json:"userID"`
		Email        string `json:"email"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil || data.AccessToken == "" {
		return nil, fmt.Errorf("Bingshan 登录态刷新响应缺少新 token")
	}
	claims, _ := decodeBingshanWebJWT(data.AccessToken)
	expires := data.ExpiresIn
	if expires <= 0 {
		expires = claims.Exp - time.Now().Unix()
	}
	if expires < 0 {
		expires = 0
	}
	s.AuthToken = data.AccessToken
	if data.RefreshToken != "" {
		s.RefreshToken = data.RefreshToken
	}
	s.ExpiresAt = time.Now().Unix() + expires
	if s.Email == "" {
		s.Email = data.Email
	}
	if s.Email == "" {
		s.Email = claims.Email
	}
	if s.UserID == 0 {
		s.UserID = data.UserID
		if s.UserID == 0 {
			s.UserID = data.UserIDCamel
		}
		if s.UserID == 0 {
			s.UserID = claims.UserID
		}
	}
	s.UpdatedAt = time.Now().Unix()
	if err := saveBingshanWebSession(bingshanWebSessionF, s); err != nil {
		return nil, err
	}
	return s, nil
}

func bingshanWebAccessTokenLocked(ctx context.Context, force bool) (string, error) {
	s, err := loadBingshanWebSession(bingshanWebSessionF)
	if err != nil {
		return "", err
	}
	if s == nil {
		return "", fmt.Errorf("Bingshan 主站登录态未配置")
	}
	if !force && s.AuthToken != "" && s.ExpiresAt > time.Now().Unix()+bingshanWebMargin {
		return s.AuthToken, nil
	}
	if s.RefreshToken == "" {
		return "", fmt.Errorf("Bingshan 主站登录态已过期，请更新登录态")
	}
	s, err = refreshBingshanWebSessionLocked(ctx, s, true)
	if err != nil {
		return "", err
	}
	return s.AuthToken, nil
}

func bingshanWebMe(ctx context.Context, token string) (float64, error) {
	status, raw, err := bingshanWebRequest(ctx, http.MethodGet, "/api/v1/auth/me", token, nil)
	if err != nil {
		return 0, err
	}
	var env bingshanWebEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return 0, fmt.Errorf("Bingshan 账户信息解析失败（HTTP %d）", status)
	}
	if !bingshanWebEnvelopeOK(status, env.Code) {
		return 0, fmt.Errorf("Bingshan 账户信息查询失败：%s", bingshanWebMessage(raw, status))
	}
	var d struct {
		Balance float64 `json:"balance"`
	}
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return 0, fmt.Errorf("Bingshan 账户余额解析失败")
	}
	return d.Balance, nil
}

func bingshanWebRedeemCode(ctx context.Context, token, code string) error {
	status, raw, err := bingshanWebRequest(ctx, http.MethodPost, "/api/v1/redeem", token, map[string]any{"code": code})
	if err != nil {
		return err
	}
	var env bingshanWebEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return fmt.Errorf("Bingshan 兑换响应解析失败（HTTP %d）", status)
	}
	if !bingshanWebEnvelopeOK(status, env.Code) {
		return fmt.Errorf("Bingshan 兑换失败：%s", bingshanWebMessage(raw, status))
	}
	return nil
}

type bingshanRedeemResult struct {
	Balance float64 `json:"balance"`
	Message string  `json:"message"`
}

func bingshanWebRedeem(ctx context.Context, code string) (bingshanRedeemResult, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return bingshanRedeemResult{}, fmt.Errorf("请输入兑换码")
	}
	bingshanWebMu.Lock()
	token, err := bingshanWebAccessTokenLocked(ctx, false)
	bingshanWebMu.Unlock()
	if err != nil {
		return bingshanRedeemResult{}, err
	}
	if err := bingshanWebRedeemCode(ctx, token, code); err != nil {
		// 页面登录态被提前失效时，强制刷新后重试一次。
		bingshanWebMu.Lock()
		newToken, rerr := bingshanWebAccessTokenLocked(ctx, true)
		bingshanWebMu.Unlock()
		if rerr != nil {
			return bingshanRedeemResult{}, err
		}
		if err := bingshanWebRedeemCode(ctx, newToken, code); err != nil {
			return bingshanRedeemResult{}, err
		}
		token = newToken
	}
	balance, _ := bingshanWebMe(ctx, token)
	return bingshanRedeemResult{Balance: balance, Message: "兑换成功"}, nil
}

// HandleAdminBingshanSessionStatus GET /api/admin/upstream-bingshan/session
func (s *Server) HandleAdminBingshanSessionStatus(w http.ResponseWriter, r *http.Request) {
	st, err := bingshanWebStatusNow(time.Now().Unix())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": st})
}

// HandleAdminBingshanSessionSave POST /api/admin/upstream-bingshan/session
func (s *Server) HandleAdminBingshanSessionSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AuthToken    string `json:"auth_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	st, err := setBingshanWebSession(req.AuthToken, req.RefreshToken)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": st})
}

// HandleAdminBingshanSessionRefresh POST /api/admin/upstream-bingshan/session/refresh
func (s *Server) HandleAdminBingshanSessionRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	bingshanWebMu.Lock()
	cur, err := loadBingshanWebSession(bingshanWebSessionF)
	if err == nil {
		_, err = refreshBingshanWebSessionLocked(ctx, cur, true)
	}
	bingshanWebMu.Unlock()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	st, _ := bingshanWebStatusNow(time.Now().Unix())
	writeJSON(w, http.StatusOK, map[string]any{"data": st})
}

// HandleAdminBingshanRedeem POST /api/admin/upstream-bingshan/redeem
func (s *Server) HandleAdminBingshanRedeem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	res, err := bingshanWebRedeem(ctx, req.Code)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": res})
}
