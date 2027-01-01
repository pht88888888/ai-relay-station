package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay/internal/app"
	"relay/internal/auth"
	"relay/internal/store"
)

func TestPasswordResetFlow(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	oldHash, err := auth.HashPassword("oldpass123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WDB().Exec(`insert into users(id,username,password,email) values(1,'resetuser',?,'user@example.invalid')`, oldHash); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WDB().Exec(`insert into sessions(token,user_id,created_at,expires_at) values('reset-session',1,1,9999999999)`); err != nil {
		t.Fatal(err)
	}
	srv := New(app.New(st))
	forgot := func(email string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/password/forgot", strings.NewReader(`{"email":"`+email+`"}`))
		rr := httptest.NewRecorder()
		srv.HandlePasswordForgot(rr, req)
		return rr
	}
	reset := func(email, code, password string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"email": email, "code": code, "password": password})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/password/reset", strings.NewReader(string(body)))
		rr := httptest.NewRecorder()
		srv.HandlePasswordReset(rr, req)
		return rr
	}

	// 未注册邮箱返回同样的成功响应，不泄露账号是否存在，也不应写入邮件任务。
	rr := forgot("nobody@example.invalid")
	if rr.Code != http.StatusOK {
		t.Fatalf("unknown email status = %d, want %d; body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	var jobs int
	if err := st.DB().QueryRow(`select count(*) from mail_jobs`).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("unknown email created %d mail jobs", jobs)
	}

	rr = forgot("User@Example.Invalid")
	if rr.Code != http.StatusOK {
		t.Fatalf("forgot status = %d, want %d; body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	var code, purpose string
	if err := st.DB().QueryRow(`select code,purpose from mail_jobs where email='user@example.invalid' order by created_at desc limit 1`).Scan(&code, &purpose); err != nil {
		t.Fatal(err)
	}
	if purpose != "reset" || len(code) != 6 {
		t.Fatalf("mail job purpose=%q code=%q", purpose, code)
	}
	if rr = forgot("user@example.invalid"); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("immediate resend status = %d, want %d; body=%s", rr.Code, http.StatusTooManyRequests, rr.Body.String())
	}

	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	if rr = reset("user@example.invalid", wrong, "newpass456"); rr.Code != http.StatusBadRequest {
		t.Fatalf("wrong code status = %d, want %d; body=%s", rr.Code, http.StatusBadRequest, rr.Body.String())
	}
	var attempts int
	if err := st.DB().QueryRow(`select attempts from password_reset_codes where email='user@example.invalid' order by id desc limit 1`).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("attempts after wrong code = %d, want 1", attempts)
	}
	if rr = reset("user@example.invalid", code, "short"); rr.Code != http.StatusBadRequest {
		t.Fatalf("short password status = %d, want %d; body=%s", rr.Code, http.StatusBadRequest, rr.Body.String())
	}

	rr = reset("user@example.invalid", code, "newpass456")
	if rr.Code != http.StatusOK {
		t.Fatalf("reset status = %d, want %d; body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}
	var resp struct {
		OK       bool   `json:"ok"`
		Username string `json:"username"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Username != "resetuser" {
		t.Fatalf("reset response = %+v", resp)
	}
	var hash string
	if err := st.DB().QueryRow(`select password from users where id=1`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !auth.VerifyPassword("newpass456", hash) || auth.VerifyPassword("oldpass123", hash) {
		t.Fatal("password was not updated correctly")
	}
	var sessions int
	if err := st.DB().QueryRow(`select count(*) from sessions where user_id=1`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Fatalf("sessions after reset = %d, want 0", sessions)
	}
	var unused int
	if err := st.DB().QueryRow(`select count(*) from password_reset_codes where user_id=1 and used=0`).Scan(&unused); err != nil {
		t.Fatal(err)
	}
	if unused != 0 {
		t.Fatalf("unused reset codes after reset = %d, want 0", unused)
	}
	if rr = reset("user@example.invalid", code, "anotherpass"); rr.Code != http.StatusBadRequest {
		t.Fatalf("reused code status = %d, want %d; body=%s", rr.Code, http.StatusBadRequest, rr.Body.String())
	}
}

func TestPasswordResetCodeExpiresAndAttemptLimit(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hash, err := auth.HashPassword("oldpass123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WDB().Exec(`insert into users(id,username,password,email) values(1,'u',?,'u@example.invalid')`, hash); err != nil {
		t.Fatal(err)
	}
	srv := New(app.New(st))
	// 直接写入一条已过期验证码。
	if _, err := st.WDB().Exec(`insert into password_reset_codes(user_id,email,code_hash,created_at,expires_at) values(1,'u@example.invalid',?,1,0)`,
		emailCodeHash("u@example.invalid", "123456")); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/password/reset", strings.NewReader(`{"email":"u@example.invalid","code":"123456","password":"newpass456"}`))
	rr := httptest.NewRecorder()
	srv.HandlePasswordReset(rr, req)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "过期") {
		t.Fatalf("expired code status = %d, body=%s", rr.Code, rr.Body.String())
	}

	// 五次错误后，即使验证码正确也不能再使用。
	if _, err := st.WDB().Exec(`insert into password_reset_codes(user_id,email,code_hash,created_at,expires_at) values(1,'u@example.invalid',?,1,9999999999)`,
		emailCodeHash("u@example.invalid", "654321")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		req = httptest.NewRequest(http.MethodPost, "/api/auth/password/reset", strings.NewReader(`{"email":"u@example.invalid","code":"111111","password":"newpass456"}`))
		rr = httptest.NewRecorder()
		srv.HandlePasswordReset(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("wrong attempt %d status = %d, body=%s", i+1, rr.Code, rr.Body.String())
		}
	}
	req = httptest.NewRequest(http.MethodPost, "/api/auth/password/reset", strings.NewReader(`{"email":"u@example.invalid","code":"654321","password":"newpass456"}`))
	rr = httptest.NewRecorder()
	srv.HandlePasswordReset(rr, req)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "次数过多") {
		t.Fatalf("attempt-limited code status = %d, body=%s", rr.Code, rr.Body.String())
	}
}

func TestPasswordResetHourlyLimit(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hash, err := auth.HashPassword("oldpass123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WDB().Exec(`insert into users(id,username,password,email) values(1,'rateuser',?,'rate@example.invalid')`, hash); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for i := 0; i < 5; i++ {
		if _, err := st.WDB().Exec(`insert into password_reset_codes(user_id,email,code_hash,created_at,expires_at) values(1,'rate@example.invalid',?,?,?)`,
			emailCodeHash("rate@example.invalid", "123456"), now-1200+int64(i)*60, now+600); err != nil {
			t.Fatal(err)
		}
	}
	srv := New(app.New(st))
	req := httptest.NewRequest(http.MethodPost, "/api/auth/password/forgot", strings.NewReader(`{"email":"rate@example.invalid"}`))
	rr := httptest.NewRecorder()
	srv.HandlePasswordForgot(rr, req)
	if rr.Code != http.StatusTooManyRequests || !strings.Contains(rr.Body.String(), "次数过多") {
		t.Fatalf("hourly limit status = %d, body=%s", rr.Code, rr.Body.String())
	}
	var jobs int
	if err := st.DB().QueryRow(`select count(*) from mail_jobs`).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("hourly-limited request created %d mail jobs", jobs)
	}
}

func TestPasswordResetDisabledUserGetsGenericResponse(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hash, err := auth.HashPassword("oldpass123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WDB().Exec(`insert into users(id,username,password,email,status) values(1,'disabled',?,'disabled@example.invalid',?)`, hash, store.UserStatusDisabled); err != nil {
		t.Fatal(err)
	}
	srv := New(app.New(st))
	req := httptest.NewRequest(http.MethodPost, "/api/auth/password/forgot", strings.NewReader(`{"email":"disabled@example.invalid"}`))
	rr := httptest.NewRecorder()
	srv.HandlePasswordForgot(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"ok":true`) {
		t.Fatalf("disabled account status = %d, body=%s", rr.Code, rr.Body.String())
	}
	var jobs, codes int
	if err := st.DB().QueryRow(`select (select count(*) from mail_jobs),(select count(*) from password_reset_codes)`).Scan(&jobs, &codes); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 || codes != 0 {
		t.Fatalf("disabled account jobs=%d codes=%d, want 0/0", jobs, codes)
	}
}
