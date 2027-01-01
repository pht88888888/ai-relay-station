package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"relay/internal/store"
)

const sessionCookie = "relay_session"
const sessionTTL = 30 * 24 * time.Hour

type userCtxKey struct{}

func UserFrom(ctx context.Context) *store.User {
	u, _ := ctx.Value(userCtxKey{}).(*store.User)
	return u
}

func (s *Server) newSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	token := hex.EncodeToString(buf)
	now := time.Now()
	exp := now.Add(sessionTTL)
	_, err := s.App.Store().WDB().Exec(
		`insert into sessions(token,user_id,created_at,expires_at,ip,ua) values(?,?,?,?,?,?)`,
		token, userID, now.Unix(), exp.Unix(), clientIP(r), truncate(r.Header.Get("User-Agent"), 200))
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
	return nil
}

func (s *Server) clearSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_, _ = s.App.Store().WDB().Exec(`delete from sessions where token=?`, c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
	})
}

// Session 中间件：解析会话并注入用户。
func (s *Server) Session(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil || c.Value == "" {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "未登录")
			return
		}
		var userID int64
		var expires int64
		err = s.App.Store().DB().QueryRow(
			`select user_id,expires_at from sessions where token=?`, c.Value).Scan(&userID, &expires)
		if err != nil || time.Now().Unix() > expires {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "登录已过期，请重新登录")
			return
		}
		snap := s.App.Snap()
		user := snap.Users[userID]
		if user == nil || user.Status == store.UserStatusDisabled {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "账号不可用")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userCtxKey{}, user)))
	})
}

// AdminOnly 中间件：要求管理员。
func (s *Server) AdminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := UserFrom(r.Context())
		if u == nil || !u.IsAdmin() {
			writeErr(w, http.StatusForbidden, "forbidden", "需要管理员权限")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func jsonBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 8<<20))
	return dec.Decode(dst)
}

func userJSON(u *store.User, s *Server) map[string]any {
	bal, _ := s.App.Balance(u.ID)
	return map[string]any{
		"id":           u.ID,
		"username":     u.Username,
		"display_name": u.DisplayName,
		"email":        u.Email,
		"role":         u.Role,
		"status":       u.Status,
		"balance":      bal,
		"balance_usd":  float64(bal) / 1e6,
		"used_balance": u.UsedBalance,
		"group":        u.Group,
		"aff_code":     u.AffCode,
		"created_at":   u.CreatedAt,
		"is_admin":     u.IsAdmin(),
	}
}
