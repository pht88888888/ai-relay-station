package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"relay/internal/app"
	"relay/internal/store"
)

// 码支付的异步通知实际发送 GET；路由只注册 POST 时会落到 /api/ 的 404。
func TestMapayNotifyAcceptsGET(t *testing.T) {
	t.Setenv("RELAY_MAPAY_FILE", filepath.Join(t.TempDir(), "missing.json"))
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/payment/mapay/notify", nil)
	New(nil).Routes().ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET notify route status = %d, want %d; body=%s", rr.Code, http.StatusServiceUnavailable, rr.Body.String())
	}
}

func TestSettleTopupAcceptsProviderFeeButCreditsLocalOrder(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.WDB().Exec(`insert into users(id,username,password) values(1,'u','x')`); err != nil {
		t.Fatal(err)
	}
	const order = "JL00000000000000000000000000000001"
	if _, err := st.WDB().Exec(`insert into topups(id,user_id,cents,micros,method,created_at,status)
		values(?,1,1000,10000000,'alipay',1,'pending')`, order); err != nil {
		t.Fatal(err)
	}
	s := New(app.New(st))

	// 码支付查单可能多出 0.01 元（实付 10.01），仍应结算本地 10 元订单。
	ok, err := s.settleTopup(order, "trade-1", "alipay", 1001)
	if err != nil || !ok {
		t.Fatalf("settleTopup = (%v,%v), want (true,nil)", ok, err)
	}
	var balance int64
	var status, trade string
	if err := st.DB().QueryRow(`select balance from users where id=1`).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`select status,trade_no from topups where id=?`, order).Scan(&status, &trade); err != nil {
		t.Fatal(err)
	}
	if balance != 10000000 || status != "paid" || trade != "trade-1" {
		t.Fatalf("balance=%d status=%s trade=%s", balance, status, trade)
	}

	// 重复通知保持幂等。
	if ok, err := s.settleTopup(order, "trade-1", "alipay", 1001); err != nil || ok {
		t.Fatalf("duplicate settleTopup = (%v,%v), want (false,nil)", ok, err)
	}
	if err := st.DB().QueryRow(`select balance from users where id=1`).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if balance != 10000000 {
		t.Fatalf("duplicate changed balance to %d", balance)
	}
}

func TestExtractWxpayCode(t *testing.T) {
	cases := []struct{ note, want string }{
		{"JL12345678", "JL12345678"},
		{"订单 jl12345678 付款", "JL12345678"},
		{"付款留言：JL-12345678", "JL12345678"},
		{"jiuling", ""},
		{"JL1234567", ""},
		{"JL123456789", ""},
	}
	for _, tc := range cases {
		if got := extractWxpayCode(tc.note); got != tc.want {
			t.Errorf("extractWxpayCode(%q) = %q, want %q", tc.note, got, tc.want)
		}
	}
}

func signWxpayNotify(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(ts))
	_, _ = mac.Write([]byte("\n"))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func wxpayNotifyRequest(t *testing.T, url, secret string, ts int64, body []byte) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	tsText := strconv.FormatInt(ts, 10)
	req.Header.Set("X-JL-Timestamp", tsText)
	req.Header.Set("X-JL-Signature", signWxpayNotify(secret, tsText, body))
	return req
}

func TestWxpayNotifyCreditsOrderAndIsIdempotent(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.WDB().Exec(`insert into users(id,username,password) values(1,'u','x')`); err != nil {
		t.Fatal(err)
	}
	const order = "JL00000000000000000000000000000001"
	const code = "JL12345678"
	if _, err := st.WDB().Exec(`insert into topups(id,user_id,cents,micros,method,created_at,status,pay_code)
		values(?,1,1000,10000000,'wxpay',1,'pending',?)`, order, code); err != nil {
		t.Fatal(err)
	}
	secret := "test-wxpay-watch-secret-0123456789abcdef"
	cfg := filepath.Join(t.TempDir(), "wxpay_watch.json")
	if err := os.WriteFile(cfg, []byte(`{"secret":"`+secret+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELAY_WXPAY_WATCH_FILE", cfg)
	s := New(app.New(st))
	ts := time.Now().Unix()
	body := []byte(`{"paid":true,"amount":1.00,"amount_cents":1000,"trans_id":"trade-wx-1","payer_note":"订单 JL12345678 付款","msgid":1468595008535470198,"timestamp":` + strconv.FormatInt(ts, 10) + `}`)

	rr := httptest.NewRecorder()
	s.HandleWxpayNotify(rr, wxpayNotifyRequest(t, "/api/payment/wxpay/notify", secret, ts, body))
	if rr.Code != http.StatusOK {
		t.Fatalf("notify status = %d, body=%s", rr.Code, rr.Body.String())
	}
	var balance int64
	var status, trade string
	if err := st.DB().QueryRow(`select balance from users where id=1`).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`select status,trade_no from topups where id=?`, order).Scan(&status, &trade); err != nil {
		t.Fatal(err)
	}
	if balance != 10000000 || status != "paid" || trade != "trade-wx-1" {
		t.Fatalf("balance=%d status=%s trade=%s", balance, status, trade)
	}

	// 重复推送必须幂等。
	rr = httptest.NewRecorder()
	s.HandleWxpayNotify(rr, wxpayNotifyRequest(t, "/api/payment/wxpay/notify", secret, ts, body))
	if rr.Code != http.StatusOK {
		t.Fatalf("duplicate notify status = %d, body=%s", rr.Code, rr.Body.String())
	}
	if err := st.DB().QueryRow(`select balance from users where id=1`).Scan(&balance); err != nil {
		t.Fatal(err)
	}
	if balance != 10000000 {
		t.Fatalf("duplicate changed balance to %d", balance)
	}

	// 金额不一致不能入账。
	rr = httptest.NewRecorder()
	badAmount := []byte(`{"paid":true,"amount_cents":1001,"trans_id":"trade-wx-2","payer_note":"JL12345678","msgid":"m2"}`)
	s.HandleWxpayNotify(rr, wxpayNotifyRequest(t, "/api/payment/wxpay/notify", secret, ts, badAmount))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("amount mismatch status = %d, body=%s", rr.Code, rr.Body.String())
	}

	// 无关留言不能匹配到订单。
	rr = httptest.NewRecorder()
	noCode := []byte(`{"paid":true,"amount_cents":1000,"trans_id":"trade-wx-3","payer_note":"jiuling","msgid":"m3"}`)
	s.HandleWxpayNotify(rr, wxpayNotifyRequest(t, "/api/payment/wxpay/notify", secret, ts, noCode))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing code status = %d, body=%s", rr.Code, rr.Body.String())
	}

	// 已入账订单不能被另一个交易号重复匹配。
	rr = httptest.NewRecorder()
	otherTrade := []byte(`{"paid":true,"amount_cents":1000,"trans_id":"trade-wx-4","payer_note":"JL12345678","msgid":"m4"}`)
	s.HandleWxpayNotify(rr, wxpayNotifyRequest(t, "/api/payment/wxpay/notify", secret, ts, otherTrade))
	if rr.Code != http.StatusConflict {
		t.Fatalf("trade conflict status = %d, body=%s", rr.Code, rr.Body.String())
	}
}

func TestWxpayNotifyRejectsExpiredTimestampAndBadSignature(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	secret := "test-wxpay-watch-secret-0123456789abcdef"
	cfg := filepath.Join(t.TempDir(), "wxpay_watch.json")
	if err := os.WriteFile(cfg, []byte(`{"secret":"`+secret+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELAY_WXPAY_WATCH_FILE", cfg)
	s := New(app.New(st))
	body := []byte(`{"paid":true,"amount_cents":100,"trans_id":"t","payer_note":"JL12345678","msgid":"m"}`)
	old := time.Now().Add(-time.Hour).Unix()
	rr := httptest.NewRecorder()
	s.HandleWxpayNotify(rr, wxpayNotifyRequest(t, "/api/payment/wxpay/notify", secret, old, body))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expired status = %d, want 401", rr.Code)
	}
	req := wxpayNotifyRequest(t, "/api/payment/wxpay/notify", secret, time.Now().Unix(), body)
	req.Header.Set("X-JL-Signature", "deadbeef")
	rr = httptest.NewRecorder()
	s.HandleWxpayNotify(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature status = %d, want 401", rr.Code)
	}
}
