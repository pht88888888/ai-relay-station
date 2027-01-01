package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"relay/internal/store"
)

const (
	siteTransferConfigPath     = "/mnt/data/relay/state/site_transfer.json"
	siteTransferCodePrefix     = "JLTR"
	siteTransferBodyLimit      = 64 << 10
	siteTransferMaxSkewSeconds = 300
)

type siteTransferConfig struct {
	Secret     string `json:"secret"`
	OldSiteURL string `json:"old_site_url"`
}

type oldSiteClaimRequest struct {
	Code            string `json:"code"`
	ClaimKey        string `json:"claim_key"`
	NewSiteUserID   int64  `json:"new_site_user_id"`
	NewSiteUsername string `json:"new_site_username"`
}

type oldSiteClaimError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type oldSiteClaimResponse struct {
	OK          bool               `json:"ok"`
	Amount      int64              `json:"amount"`
	OldUserID   int64              `json:"old_user_id"`
	OldUsername string             `json:"old_username"`
	Error       *oldSiteClaimError `json:"error"`
}

var siteTransferHTTPClient = &http.Client{Timeout: 20 * time.Second}

func (s *Server) loadSiteTransferConfig() (siteTransferConfig, error) {
	path := strings.TrimSpace(os.Getenv("RELAY_SITE_TRANSFER_FILE"))
	if path == "" {
		path = siteTransferConfigPath
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return siteTransferConfig{}, err
	}
	var cfg siteTransferConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return siteTransferConfig{}, err
	}
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if len(cfg.Secret) < 32 {
		return siteTransferConfig{}, errors.New("site transfer secret too short")
	}
	cfg.OldSiteURL = strings.TrimRight(strings.TrimSpace(cfg.OldSiteURL), "/")
	if cfg.OldSiteURL == "" {
		cfg.OldSiteURL = "https://api.jiulingssh.xyz"
	}
	return cfg, nil
}

func (s *Server) siteTransferClaimKey(userID int64, code string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("newsite:%d:%s", userID, code)))
	return hex.EncodeToString(sum[:])
}

func signSiteTransferBody(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(timestamp))
	_, _ = mac.Write([]byte("\n"))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// HandleSiteTransferRedeem 处理新站「兑换码」输入里的旧站转站码。
// 旧站 claim 成功后才给当前新站用户加余额；本地 code 唯一索引保证重试不重复入账。
func (s *Server) HandleSiteTransferRedeem(w http.ResponseWriter, r *http.Request, u *store.User, key string) {
	if u == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "未登录")
		return
	}
	cfg, err := s.loadSiteTransferConfig()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "transfer_unavailable", "转站服务暂不可用，请稍后再试")
		return
	}

	var existingUserID, existingAmount int64
	var existingOldUsername string
	err = s.App.Store().DB().QueryRow(
		`select user_id,amount,old_site_username from site_transfer_claims where code=?`, key).
		Scan(&existingUserID, &existingAmount, &existingOldUsername)
	if err == nil {
		if existingUserID != u.ID {
			writeErr(w, http.StatusConflict, "code_used", "该转站码已被其他账号使用")
			return
		}
		bal, _ := s.App.Balance(u.ID)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "amount": existingAmount, "amount_usd": float64(existingAmount) / 1e6,
			"balance": bal, "balance_usd": float64(bal) / 1e6,
			"source": "old_site", "old_username": existingOldUsername,
		})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusInternalServerError, "internal", "读取转站记录失败")
		return
	}

	claimKey := s.siteTransferClaimKey(u.ID, key)
	req := oldSiteClaimRequest{
		Code: key, ClaimKey: claimKey, NewSiteUserID: u.ID, NewSiteUsername: u.Username,
	}
	claim, status, err := s.claimOldSiteTransfer(r.Context(), cfg, req)
	if err != nil {
		if s.Log != nil {
			s.Log.Warn("旧站转站请求失败", "err", err)
		}
		writeErr(w, http.StatusBadGateway, "transfer_failed", "连接旧站失败，请稍后重试")
		return
	}
	if status != http.StatusOK || !claim.OK {
		code, typ, msg := siteTransferErrorMessage(status, claim)
		writeErr(w, code, typ, msg)
		return
	}
	if claim.Amount <= 0 {
		writeErr(w, http.StatusBadGateway, "transfer_failed", "旧站未返回有效金额，请稍后重试")
		return
	}

	tx, err := s.App.Store().WDB().Begin()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	defer tx.Rollback()

	var localUserID, localAmount int64
	var localOldUsername string
	err = tx.QueryRow(`select user_id,amount,old_site_username from site_transfer_claims where code=?`, key).
		Scan(&localUserID, &localAmount, &localOldUsername)
	if err == nil {
		_ = tx.Rollback()
		if localUserID != u.ID {
			writeErr(w, http.StatusConflict, "code_used", "该转站码已被其他账号使用")
			return
		}
		bal, _ := s.App.Balance(u.ID)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "amount": localAmount, "amount_usd": float64(localAmount) / 1e6,
			"balance": bal, "balance_usd": float64(bal) / 1e6,
			"source": "old_site", "old_username": localOldUsername,
		})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusInternalServerError, "internal", "读取转站记录失败")
		return
	}

	now := time.Now().Unix()
	if _, err := tx.Exec(`insert into site_transfer_claims
		(code,user_id,amount,old_site_user_id,old_site_username,claim_key,created_at,credited_at)
		values(?,?,?,?,?,?,?,?)`,
		key, u.ID, claim.Amount, claim.OldUserID, claim.OldUsername, claimKey, now, now); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "转站入账失败，请重试")
		return
	}
	if _, err := tx.Exec(`update users set balance=balance+? where id=?`, claim.Amount, u.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "转站入账失败，请重试")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "转站入账失败，请重试")
		return
	}
	_ = s.App.Reload()
	bal, _ := s.App.Balance(u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "amount": claim.Amount, "amount_usd": float64(claim.Amount) / 1e6,
		"balance": bal, "balance_usd": float64(bal) / 1e6,
		"source": "old_site", "old_username": claim.OldUsername,
	})
}

func (s *Server) claimOldSiteTransfer(ctx context.Context, cfg siteTransferConfig, req oldSiteClaimRequest) (oldSiteClaimResponse, int, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return oldSiteClaimResponse{}, 0, err
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		cfg.OldSiteURL+"/api/site-transfer/claim", bytes.NewReader(body))
	if err != nil {
		return oldSiteClaimResponse{}, 0, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-JL-Timestamp", timestamp)
	httpReq.Header.Set("X-JL-Signature", signSiteTransferBody(cfg.Secret, timestamp, body))

	resp, err := siteTransferHTTPClient.Do(httpReq)
	if err != nil {
		return oldSiteClaimResponse{}, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, siteTransferBodyLimit+1))
	if err != nil {
		return oldSiteClaimResponse{}, resp.StatusCode, err
	}
	if len(raw) > siteTransferBodyLimit {
		return oldSiteClaimResponse{}, resp.StatusCode, errors.New("old site response too large")
	}
	var out oldSiteClaimResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return oldSiteClaimResponse{}, resp.StatusCode, fmt.Errorf("decode old site response: %w", err)
	}
	return out, resp.StatusCode, nil
}

func siteTransferErrorMessage(status int, resp oldSiteClaimResponse) (int, string, string) {
	typ := ""
	msg := ""
	if resp.Error != nil {
		typ = resp.Error.Type
		msg = resp.Error.Message
	}
	switch typ {
	case "code_used":
		return http.StatusConflict, "code_used", "该转站码已被使用"
	case "code_invalid":
		return http.StatusGone, "code_invalid", "该转站码已失效"
	case "no_balance":
		return http.StatusConflict, "no_balance", "旧站当前余额为 0，无法转站"
	case "invalid_code":
		return http.StatusNotFound, "invalid_code", "转站码不存在"
	case "invalid_signature":
		return http.StatusBadGateway, "transfer_failed", "转站服务鉴权失败，请联系管理员"
	case "transfer_unavailable":
		return http.StatusServiceUnavailable, "transfer_unavailable", "旧站转站服务暂不可用，请稍后再试"
	}
	if status == http.StatusUnauthorized {
		return http.StatusBadGateway, "transfer_failed", "转站服务鉴权失败，请联系管理员"
	}
	if status == http.StatusServiceUnavailable {
		return http.StatusServiceUnavailable, "transfer_unavailable", "旧站转站服务暂不可用，请稍后再试"
	}
	if msg != "" && status >= 400 && status < 500 {
		return http.StatusBadGateway, "transfer_failed", msg
	}
	return http.StatusBadGateway, "transfer_failed", "旧站转站服务暂不可用，请稍后再试"
}
