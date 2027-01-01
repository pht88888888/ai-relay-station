package api

import (
	"crypto/subtle"
	"database/sql"
	"net/http"
	"strings"
	"time"

	"relay/internal/auth"
	"relay/internal/store"
)

// HandlePasswordForgot 向已注册邮箱发送忘记密码验证码。
// 不论邮箱是否已注册，接口都返回同样的成功响应，避免泄露账号是否存在。
func (s *Server) HandlePasswordForgot(w http.ResponseWriter, r *http.Request) {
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
	var userID int64
	var status int
	err := db.QueryRow(`select id,status from users where lower(email)=? and email<>''`, email).Scan(&userID, &status)
	if err == sql.ErrNoRows {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if status == store.UserStatusDisabled {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	now := time.Now().Unix()
	var prevCreated int64
	err = db.QueryRow(`select created_at from password_reset_codes where email=? order by id desc limit 1`, email).Scan(&prevCreated)
	if err == nil && now-prevCreated < emailSendGap {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "发送过于频繁，请 60 秒后再试")
		return
	}
	if err != nil && err != sql.ErrNoRows {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	var hourly int
	if err := db.QueryRow(`select count(*) from password_reset_codes where email=? and created_at>?`, email, now-3600).Scan(&hourly); err != nil {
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
	if _, err := tx.Exec(`update password_reset_codes set used=1 where email=? and used=0`, email); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if _, err := tx.Exec(`insert into password_reset_codes(user_id,email,code_hash,created_at,expires_at) values(?,?,?,?,?)`,
		userID, email, emailCodeHash(email, code), now, now+emailCodeTTL); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if _, err := tx.Exec(`insert into mail_jobs(id,email,code,purpose,created_at) values(?,?,?,?,?)`,
		jobID, email, code, "reset", now); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandlePasswordReset 校验邮箱验证码并设置新密码；成功后注销该用户全部登录会话。
func (s *Server) HandlePasswordReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	email := normalizeEmail(req.Email)
	code := strings.TrimSpace(req.Code)
	if !validEmail(email) {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "邮箱格式不正确")
		return
	}
	if len(code) != 6 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请输入 6 位邮箱验证码")
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}

	codeID, userID, username, msg := s.verifyPasswordResetCode(email, code)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "invalid_code", msg)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "密码处理失败")
		return
	}
	db := s.App.Store()
	tx, err := db.WDB().Begin()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`update password_reset_codes set used=1 where id=? and used=0`, codeID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "重置失败")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		writeErr(w, http.StatusConflict, "invalid_code", "验证码已使用，请重新获取")
		return
	}
	res, err = tx.Exec(`update users set password=? where id=?`, hash, userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "重置失败")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		writeErr(w, http.StatusConflict, "invalid_code", "账号不存在，请重新获取验证码")
		return
	}
	if _, err := tx.Exec(`update password_reset_codes set used=1 where user_id=? and used=0`, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "重置失败")
		return
	}
	if _, err := tx.Exec(`delete from sessions where user_id=?`, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "重置失败")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "重置失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": username})
}

// verifyPasswordResetCode 校验最新一条未使用的重置验证码；失败时累加尝试次数。
// 同时校验用户当前邮箱仍是该地址，避免邮箱变更后旧邮箱仍可重置密码。
func (s *Server) verifyPasswordResetCode(email, code string) (id, userID int64, username, msg string) {
	now := time.Now().Unix()
	var expires, attempts int64
	var hash string
	err := s.App.Store().DB().QueryRow(`select c.id,c.user_id,u.username,c.code_hash,c.expires_at,c.attempts
		from password_reset_codes c join users u on u.id=c.user_id
		where c.email=? and c.used=0 and lower(u.email)=? order by c.id desc limit 1`, email, email).
		Scan(&id, &userID, &username, &hash, &expires, &attempts)
	if err != nil {
		return 0, 0, "", "验证码不存在或已失效，请重新获取"
	}
	if expires < now {
		return 0, 0, "", "验证码已过期，请重新获取"
	}
	if attempts >= 5 {
		return 0, 0, "", "验证码尝试次数过多，请重新获取"
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(emailCodeHash(email, code))) != 1 {
		_, _ = s.App.Store().WDB().Exec(`update password_reset_codes set attempts=attempts+1 where id=?`, id)
		return 0, 0, "", "邮箱验证码不正确"
	}
	return id, userID, username, ""
}
