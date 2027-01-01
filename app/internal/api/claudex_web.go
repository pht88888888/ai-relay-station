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

// Claudex 网页登录态（localStorage 的 auth_token + refresh_token）。
// Claudex 的密码登录已要求 Turnstile，API key 不能读 /api/v1/auth/me；
// 管理员余额/监控改用这份网页登录态，文件 0600，不进库/日志。
const (
	claudexWebBaseURL     = "https://claudex.org"
	claudexWebSessionPath = "/mnt/data/relay/state/claudex_web.json"
)

var (
	claudexWebMu       sync.Mutex
	claudexWebBase     = claudexWebBaseURL
	claudexWebSessionF = claudexWebSessionPath
	claudexWebUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"
	claudexWebClient   = &http.Client{Timeout: 20 * time.Second}
)

func claudexWebRequest(ctx context.Context, method, path, token string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, claudexWebBase+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", claudexWebUA)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Origin", claudexWebBase)
	req.Header.Set("Referer", claudexWebBase+"/")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := claudexWebClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("Claudex 请求失败: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

func claudexWebSessionConfigured() bool {
	claudexWebMu.Lock()
	defer claudexWebMu.Unlock()
	s, err := loadBingshanWebSession(claudexWebSessionF)
	return err == nil && s != nil && (s.AuthToken != "" || s.RefreshToken != "")
}

func claudexWebStatusNow(now int64) (bingshanWebStatus, error) {
	claudexWebMu.Lock()
	defer claudexWebMu.Unlock()
	s, err := loadBingshanWebSession(claudexWebSessionF)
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

func setClaudexWebSession(authToken, refreshToken string) (bingshanWebStatus, error) {
	authToken = strings.TrimSpace(authToken)
	refreshToken = strings.TrimSpace(refreshToken)
	if authToken == "" {
		return bingshanWebStatus{}, fmt.Errorf("请粘贴 auth_token")
	}
	claims, err := decodeBingshanWebJWT(authToken)
	if err != nil {
		return bingshanWebStatus{}, err
	}
	claudexWebMu.Lock()
	defer claudexWebMu.Unlock()
	cur, err := loadBingshanWebSession(claudexWebSessionF)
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
	if err := saveBingshanWebSession(claudexWebSessionF, s); err != nil {
		return bingshanWebStatus{}, err
	}
	now := time.Now().Unix()
	return bingshanWebStatus{
		Configured: true, Email: s.Email, ExpiresAt: s.ExpiresAt,
		Valid: s.ExpiresAt > now, CanRefresh: true,
		NeedsRefresh: s.ExpiresAt <= now,
	}, nil
}

func refreshClaudexWebSessionLocked(ctx context.Context, s *bingshanWebSession, force bool) (*bingshanWebSession, error) {
	if s == nil {
		return nil, fmt.Errorf("Claudex 登录态未配置")
	}
	if !force && s.AuthToken != "" && s.ExpiresAt > time.Now().Unix()+bingshanWebMargin {
		return s, nil
	}
	if s.RefreshToken == "" {
		return nil, fmt.Errorf("Claudex 登录态没有 refresh_token，请更新登录态")
	}
	status, raw, err := claudexWebRequest(ctx, http.MethodPost, "/api/v1/auth/refresh", "", map[string]any{"refresh_token": s.RefreshToken})
	if err != nil {
		return nil, err
	}
	var env bingshanWebEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return nil, fmt.Errorf("Claudex 登录态刷新响应解析失败（HTTP %d）", status)
	}
	if !bingshanWebEnvelopeOK(status, env.Code) {
		return nil, fmt.Errorf("Claudex 登录态刷新失败：%s", bingshanWebMessage(raw, status))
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
		return nil, fmt.Errorf("Claudex 登录态刷新响应缺少新 token")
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
	if err := saveBingshanWebSession(claudexWebSessionF, s); err != nil {
		return nil, err
	}
	return s, nil
}

func claudexWebAccessToken(ctx context.Context, force bool) (string, error) {
	claudexWebMu.Lock()
	defer claudexWebMu.Unlock()
	s, err := loadBingshanWebSession(claudexWebSessionF)
	if err != nil {
		return "", err
	}
	if s == nil {
		return "", fmt.Errorf("Claudex 登录态未配置")
	}
	if !force && s.AuthToken != "" && s.ExpiresAt > time.Now().Unix()+bingshanWebMargin {
		return s.AuthToken, nil
	}
	if s.RefreshToken == "" {
		return "", fmt.Errorf("Claudex 登录态已过期，请更新登录态")
	}
	s, err = refreshClaudexWebSessionLocked(ctx, s, true)
	if err != nil {
		return "", err
	}
	return s.AuthToken, nil
}

// HandleAdminClaudexSessionStatus GET /api/admin/upstream-claudex/session
func (s *Server) HandleAdminClaudexSessionStatus(w http.ResponseWriter, r *http.Request) {
	st, err := claudexWebStatusNow(time.Now().Unix())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": st})
}

// HandleAdminClaudexSessionSave POST /api/admin/upstream-claudex/session
func (s *Server) HandleAdminClaudexSessionSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AuthToken    string `json:"auth_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	st, err := setClaudexWebSession(req.AuthToken, req.RefreshToken)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": st})
}

// HandleAdminClaudexSessionRefresh POST /api/admin/upstream-claudex/session/refresh
func (s *Server) HandleAdminClaudexSessionRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	claudexWebMu.Lock()
	cur, err := loadBingshanWebSession(claudexWebSessionF)
	if err == nil {
		_, err = refreshClaudexWebSessionLocked(ctx, cur, true)
	}
	claudexWebMu.Unlock()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	st, _ := claudexWebStatusNow(time.Now().Unix())
	writeJSON(w, http.StatusOK, map[string]any{"data": st})
}
