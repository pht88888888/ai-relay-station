package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

var emailPattern = regexp.MustCompile(`^[a-zA-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+$`)

const (
	emailCodeTTL     = 600
	emailSendGap     = 60
	emailHourlyLimit = 5
)

func normalizeEmail(v string) string { return strings.ToLower(strings.TrimSpace(v)) }

func validEmail(v string) bool {
	if len(v) > 254 {
		return false
	}
	at := strings.LastIndexByte(v, '@')
	if at <= 0 || at > 64 {
		return false
	}
	return emailPattern.MatchString(v)
}

func emailCodeHash(email, code string) string {
	h := sha256.Sum256([]byte(email + ":" + code))
	return hex.EncodeToString(h[:])
}

func randomDigits(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, v := range buf {
		b.WriteByte('0' + v%10)
	}
	return b.String(), nil
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// HandleSendEmailCode 发送注册邮箱验证码。登录不要求邮箱验证。
func (s *Server) HandleSendEmailCode(w http.ResponseWriter, r *http.Request) {
	if s.App.Snap().Option("register.enabled", "true") != "true" {
		writeErr(w, http.StatusForbidden, "register_disabled", "本站暂未开放注册")
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	email := normalizeEmail(req.Email)
	if !validEmail(email) {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "邮箱格式不正确")
		return
	}
	db := s.App.Store().DB()
	var exists int
	if err := db.QueryRow(`select count(*) from users where lower(email)=? and email<>''`, email).Scan(&exists); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if exists > 0 {
		writeErr(w, http.StatusConflict, "email_taken", "该邮箱已被注册")
		return
	}
	now := time.Now().Unix()
	var hourly int
	var prevCreated int64
	err := db.QueryRow(`select created_at from email_codes where email=? order by id desc limit 1`, email).Scan(&prevCreated)
	if err == nil && now-prevCreated < emailSendGap {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "发送过于频繁，请 60 秒后再试")
		return
	}
	if err != nil && err != sql.ErrNoRows {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if err := db.QueryRow(`select count(*) from email_codes where email=? and created_at>?`, email, now-3600).Scan(&hourly); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if hourly >= emailHourlyLimit {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "该邮箱今日获取验证码次数过多，请稍后再试")
		return
	}
	code, err := randomDigits(6)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "验证码生成失败")
		return
	}
	jobID, err := randomHex(16)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "验证码生成失败")
		return
	}
	tx, err := s.App.Store().WDB().Begin()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`update email_codes set used=1 where email=? and used=0`, email); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if _, err := tx.Exec(`insert into email_codes(email,code_hash,created_at,expires_at) values(?,?,?,?)`,
		email, emailCodeHash(email, code), now, now+emailCodeTTL); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if _, err := tx.Exec(`insert into mail_jobs(id,email,code,purpose,created_at) values(?,?,?,?,?)`,
		jobID, email, code, "register", now); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// verifyEmailCode 校验最新一条未使用验证码；失败时累加尝试次数。
func (s *Server) verifyEmailCode(email, code string) (int64, string) {
	now := time.Now().Unix()
	var id, expires, attempts int64
	var hash string
	err := s.App.Store().DB().QueryRow(`select id,code_hash,expires_at,attempts from email_codes
		where email=? and used=0 order by id desc limit 1`, email).Scan(&id, &hash, &expires, &attempts)
	if err != nil {
		return 0, "验证码不存在或已失效，请重新获取"
	}
	if expires < now {
		return 0, "验证码已过期，请重新获取"
	}
	if attempts >= 5 {
		return 0, "验证码尝试次数过多，请重新获取"
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(emailCodeHash(email, code))) != 1 {
		_, _ = s.App.Store().WDB().Exec(`update email_codes set attempts=attempts+1 where id=?`, id)
		return 0, "邮箱验证码不正确"
	}
	return id, ""
}

func mailToken() string {
	path := os.Getenv("RELAY_MAIL_TOKEN_FILE")
	if path == "" {
		path = "/mnt/data/relay/state/mail_token"
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (s *Server) mailAuthorized(r *http.Request) bool {
	tok := mailToken()
	if len(tok) < 32 {
		return false
	}
	auth := r.Header.Get("Authorization")
	want := "Bearer " + tok
	return subtle.ConstantTimeCompare([]byte(auth), []byte(want)) == 1
}

// HandleMailPull 供邮局工作进程拉取待发验证码邮件。
func (s *Server) HandleMailPull(w http.ResponseWriter, r *http.Request) {
	if !s.mailAuthorized(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	now := time.Now().Unix()
	db := s.App.Store()
	_, _ = db.WDB().Exec(`delete from mail_jobs where created_at<?`, now-86400)
	_, _ = db.WDB().Exec(`delete from email_codes where created_at<?`, now-86400)
	_, _ = db.WDB().Exec(`delete from password_reset_codes where created_at<?`, now-86400)
	var id, email, code, purpose string
	var created int64
	err := db.WDB().QueryRow(`select id,email,code,purpose,created_at from mail_jobs
		where claimed_until<=? order by created_at limit 1`, now).Scan(&id, &email, &code, &purpose, &created)
	if err == sql.ErrNoRows {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	deadline := now + 20
	if _, err := db.WDB().Exec(`update mail_jobs set claimed_until=? where id=?`, deadline, id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if created < now-86400 {
		_, _ = db.WDB().Exec(`delete from mail_jobs where id=?`, id)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ID": id, "Email": email, "Code": code, "Purpose": purpose, "Deadline": deadline,
	})
}

// HandleMailAck 邮局工作进程回执（无论是否发送成功都移除，避免无限重试）。
func (s *Server) HandleMailAck(w http.ResponseWriter, r *http.Request) {
	if !s.mailAuthorized(r) {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := jsonBody(r, &req); err != nil || req.ID == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if _, err := s.App.Store().WDB().Exec(`delete from mail_jobs where id=?`, req.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var _ = fmt.Sprintf
