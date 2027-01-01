package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"relay/internal/mapay"
)

const (
	minTopupCents   = 100
	maxTopupCents   = 20000
	dailyTopupCents = 50000
	microsPerCent   = 10000 // 1 元 = 1 美元额度（µ$ 数字口径）

	wxpayWatchConfigPath = "/mnt/data/relay/state/wxpay_watch.json"
	wxpayQRURL           = "/pay/wechat-appreciation.png"
)

var (
	topupOrderPattern = regexp.MustCompile(`^JL[0-9a-f]{32}$`)
	wxpayCodePattern  = regexp.MustCompile(`(?i)JL[-\s]?([0-9]{8})(?:[^0-9]|$)`)
)

type mapayConfig struct {
	PID    string `json:"pid"`
	Secret string `json:"secret"`
	Origin string `json:"origin"`
}

type wxpayWatchConfig struct {
	Secret string `json:"secret"`
}

func (s *Server) mapayClient() (*mapay.Client, error) {
	path := os.Getenv("RELAY_MAPAY_FILE")
	if path == "" {
		path = "/mnt/data/relay/state/mapay.json"
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg mapayConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, err
	}
	origin := cfg.Origin
	if origin == "" {
		origin = os.Getenv("RELAY_PUBLIC_ORIGIN")
	}
	if origin == "" {
		origin = "https://api.jiuling.cloud"
	}
	return mapay.New(cfg.PID, cfg.Secret, origin)
}

func (s *Server) wxpayWatchSecret() (string, error) {
	path := os.Getenv("RELAY_WXPAY_WATCH_FILE")
	if path == "" {
		path = wxpayWatchConfigPath
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var cfg wxpayWatchConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return "", err
	}
	secret := strings.TrimSpace(cfg.Secret)
	if len(secret) < 32 {
		return "", errors.New("wxpay watch secret too short")
	}
	return secret, nil
}

// HandlePaymentInfo 返回在线充值配置。支付宝走码支付，微信走赞赏码回调。
func (s *Server) HandlePaymentInfo(w http.ResponseWriter, r *http.Request) {
	enabled := false
	methods := []string{}
	if s.App.Snap().Option("payment.enabled", "true") == "true" {
		if _, err := s.mapayClient(); err == nil {
			methods = append(methods, "alipay")
		}
		if _, err := s.wxpayWatchSecret(); err == nil {
			methods = append(methods, "wxpay")
		}
		enabled = len(methods) > 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":        enabled,
		"methods":        methods,
		"minCents":       minTopupCents,
		"maxCents":       maxTopupCents,
		"dailyCents":     dailyTopupCents,
		"microsPerCent":  microsPerCent,
		"currency":       "CNY",
		"creditCurrency": "USD",
		"wxpayQr":        wxpayQRURL,
	})
}

func newTopupID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "JL" + hex.EncodeToString(buf), nil
}

func newWxpayCode() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	n := binary.BigEndian.Uint32(b[:]) % 100000000
	return fmt.Sprintf("JL%08d", n), nil
}

// HandleCreateTopup 创建码支付订单并返回自动提交表单（目前只用于支付宝）。
func (s *Server) HandleCreateTopup(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	if s.App.Snap().Option("payment.enabled", "true") != "true" {
		writeErr(w, http.StatusServiceUnavailable, "payment_disabled", "当前暂未开放在线充值")
		return
	}
	client, err := s.mapayClient()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "payment_disabled", "当前暂未开放在线充值")
		return
	}
	var req struct {
		Cents  int64  `json:"cents"`
		Method string `json:"method"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if req.Method == "wxpay" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "微信支付请使用赞赏码入口")
		return
	}
	if req.Method != "alipay" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请选择支付宝支付")
		return
	}
	if req.Cents < minTopupCents || req.Cents > maxTopupCents {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "金额不在单笔充值范围内（1–200 元）")
		return
	}
	now := time.Now().Unix()
	dayStart := ((now+8*3600)/86400)*86400 - 8*3600
	db := s.App.Store().WDB()
	var today int64
	if err := db.QueryRow(`select coalesce(sum(cents),0) from topups where user_id=? and created_at>=?`, u.ID, dayStart).Scan(&today); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if today+req.Cents > dailyTopupCents {
		writeErr(w, http.StatusConflict, "limit_exceeded", "今日下单额度已用尽，请明天再试")
		return
	}
	id, err := newTopupID()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	micros := req.Cents * microsPerCent
	if _, err := db.Exec(`insert into topups(id,user_id,cents,micros,method,created_at) values(?,?,?,?,?,?)`,
		id, u.ID, req.Cents, micros, req.Method, now); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建订单失败")
		return
	}
	form, err := client.Form(id, req.Method, req.Cents)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建订单失败")
		return
	}
	fields := map[string]string{}
	for k := range form {
		fields[k] = form.Get(k)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "action": mapay.SubmitURL, "fields": fields})
}

// HandleCreateWxpayTopup 创建微信赞赏码订单，返回用于付款留言的短码。
func (s *Server) HandleCreateWxpayTopup(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	if s.App.Snap().Option("payment.enabled", "true") != "true" {
		writeErr(w, http.StatusServiceUnavailable, "payment_disabled", "当前暂未开放在线充值")
		return
	}
	if _, err := s.wxpayWatchSecret(); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "payment_disabled", "微信赞赏码暂不可用")
		return
	}
	var req struct {
		Cents int64 `json:"cents"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if req.Cents < minTopupCents || req.Cents > maxTopupCents {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "金额不在单笔充值范围内（1–200 元）")
		return
	}
	now := time.Now().Unix()
	dayStart := ((now+8*3600)/86400)*86400 - 8*3600
	db := s.App.Store().WDB()
	var today int64
	if err := db.QueryRow(`select coalesce(sum(cents),0) from topups where user_id=? and created_at>=?`, u.ID, dayStart).Scan(&today); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if today+req.Cents > dailyTopupCents {
		writeErr(w, http.StatusConflict, "limit_exceeded", "今日下单额度已用尽，请明天再试")
		return
	}
	id, err := newTopupID()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	micros := req.Cents * microsPerCent
	var code string
	for attempt := 0; attempt < 20; attempt++ {
		code, err = newWxpayCode()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
			return
		}
		_, err = db.Exec(`insert into topups(id,user_id,cents,micros,method,created_at,pay_code) values(?,?,?,?,?,?,?)`,
			id, u.ID, req.Cents, micros, "wxpay", now, code)
		if err == nil {
			break
		}
		// 短码极小概率碰撞；唯一索引冲突时换一个再试。
		if !strings.Contains(err.Error(), "pay_code") {
			break
		}
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建订单失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         id,
		"action":     "qr",
		"code":       code,
		"cents":      req.Cents,
		"micros":     micros,
		"qr_url":     wxpayQRURL,
		"created_at": now,
	})
}

func (s *Server) settleTopup(order, trade, method string, cents int64) (bool, error) {
	tx, err := s.App.Store().WDB().Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var uid, uc, micros int64
	var um, status, utrade string
	err = tx.QueryRow(`select user_id,cents,micros,method,status,trade_no from topups where id=?`, order).
		Scan(&uid, &uc, &micros, &um, &status, &utrade)
	if err != nil {
		return false, err
	}
	// 码支付查单会把部分支付宝订单显示为多 0.01 元（通道附加额）；
	// 通知金额仍是订单金额。以本地订单金额为准，允许实付不低于订单金额。
	if um != method || cents < uc {
		return false, errors.New("order mismatch")
	}
	if status == "paid" {
		if trade != "" && utrade != "" && trade != utrade {
			return false, errors.New("trade mismatch")
		}
		return false, nil
	}
	if status != "pending" {
		return false, errors.New("order not payable")
	}
	now := time.Now().Unix()
	res, err := tx.Exec(`update topups set status='paid', trade_no=?, paid_at=? where id=? and status='pending'`,
		trade, now, order)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 1 {
		if _, err := tx.Exec(`update users set balance=balance+? where id=?`, micros, uid); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if n == 1 {
		_ = s.App.Reload()
	}
	return n == 1, nil
}

func extractWxpayCode(note string) string {
	m := wxpayCodePattern.FindStringSubmatch(strings.TrimSpace(note))
	if len(m) < 2 {
		return ""
	}
	return "JL" + m[1]
}

func verifyWxpayNotify(secret string, r *http.Request, body []byte) error {
	ts := strings.TrimSpace(r.Header.Get("X-JL-Timestamp"))
	sig := strings.TrimSpace(r.Header.Get("X-JL-Signature"))
	if ts == "" || sig == "" {
		return errors.New("missing signature")
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return errors.New("invalid timestamp")
	}
	now := time.Now().Unix()
	if unix < now-600 || unix > now+600 {
		return errors.New("expired timestamp")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(ts))
	_, _ = mac.Write([]byte("\n"))
	_, _ = mac.Write(body)
	expected := mac.Sum(nil)
	got, err := hex.DecodeString(sig)
	if err != nil || !hmac.Equal(got, expected) {
		return errors.New("invalid signature")
	}
	return nil
}

// HandleWxpayNotify 接收 XIAOPAN 电脑上的微信收款监听推送。
// 请求体必须包含 payer_note（付款留言）、amount_cents 和 trans_id，并按短码+金额匹配 pending 订单。
func (s *Server) HandleWxpayNotify(w http.ResponseWriter, r *http.Request) {
	secret, err := s.wxpayWatchSecret()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "payment_disabled", "微信收款回调未配置")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求读取失败")
		return
	}
	if err := verifyWxpayNotify(secret, r, body); err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "回调签名无效")
		return
	}
	var req struct {
		Paid        bool            `json:"paid"`
		AmountCents int64           `json:"amount_cents"`
		TransID     string          `json:"trans_id"`
		PayerNote   string          `json:"payer_note"`
		MsgID       json.RawMessage `json:"msgid"` // 收款机会传数字，兼容字符串
		Timestamp   int64           `json:"timestamp"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if !req.Paid || req.AmountCents <= 0 || strings.TrimSpace(req.TransID) == "" {
		writeErr(w, http.StatusUnprocessableEntity, "invalid_payment", "收款信息不完整")
		return
	}
	code := extractWxpayCode(req.PayerNote)
	if code == "" {
		writeErr(w, http.StatusUnprocessableEntity, "missing_code", "付款留言中没有订单短码")
		return
	}
	var id, method, status, trade string
	var cents int64
	err = s.App.Store().DB().QueryRow(`select id,cents,method,status,trade_no from topups where pay_code=?`, code).
		Scan(&id, &cents, &method, &status, &trade)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusUnprocessableEntity, "order_not_found", "没有找到对应订单")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if method != "wxpay" {
		writeErr(w, http.StatusUnprocessableEntity, "order_mismatch", "订单支付方式不匹配")
		return
	}
	if cents != req.AmountCents {
		writeErr(w, http.StatusUnprocessableEntity, "amount_mismatch", "付款金额与订单不一致")
		return
	}
	if status == "paid" {
		if trade != "" && trade != req.TransID {
			writeErr(w, http.StatusConflict, "trade_conflict", "订单已由其他收款记录入账")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "paid", "order_id": id})
		return
	}
	if status != "pending" {
		writeErr(w, http.StatusConflict, "order_not_payable", "订单当前不可入账")
		return
	}
	var other string
	err = s.App.Store().DB().QueryRow(`select id from topups where trade_no=? and trade_no<>'' and id<>? limit 1`, req.TransID, id).Scan(&other)
	if err == nil {
		writeErr(w, http.StatusConflict, "trade_conflict", "该收款记录已用于其他订单")
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if _, err := s.settleTopup(id, req.TransID, "wxpay", req.AmountCents); err != nil {
		writeErr(w, http.StatusConflict, "order_mismatch", "订单信息不一致")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "paid", "order_id": id})
}

// HandleMapayNotify 码支付异步通知：验签后按本地订单金额/方式幂等入账。
func (s *Server) HandleMapayNotify(w http.ResponseWriter, r *http.Request) {
	client, err := s.mapayClient()
	if err != nil {
		http.Error(w, "fail", http.StatusServiceUnavailable)
		return
	}
	rec, err := client.Verify(r)
	if err != nil {
		http.Error(w, "fail", http.StatusBadRequest)
		return
	}
	if _, err := s.settleTopup(rec.Order, rec.Trade, rec.Method, rec.Cents); err != nil {
		http.Error(w, "fail", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("success"))
}

// HandleMapayReturn 支付完成后浏览器跳转回站内充值页（不在这里入账）。
func (s *Server) HandleMapayReturn(w http.ResponseWriter, r *http.Request) {
	target := "/topup"
	if id := r.URL.Query().Get("out_trade_no"); topupOrderPattern.MatchString(id) {
		target = "/topup?order=" + id
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// HandleCheckTopup 主动向码支付查单，补足漏掉的异步通知。
func (s *Server) HandleCheckTopup(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	var req struct {
		ID string `json:"id"`
	}
	if err := jsonBody(r, &req); err != nil || !topupOrderPattern.MatchString(req.ID) {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "订单号错误")
		return
	}
	var cents int64
	var method, status, payCode string
	err := s.App.Store().DB().QueryRow(`select cents,method,status,pay_code from topups where id=? and user_id=?`, req.ID, u.ID).
		Scan(&cents, &method, &status, &payCode)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "订单不存在")
		return
	}
	if status == "paid" {
		writeJSON(w, http.StatusOK, map[string]any{"status": "paid"})
		return
	}
	if method == "wxpay" && payCode != "" {
		_, _ = s.App.Store().WDB().Exec(`update topups set checked_at=? where id=?`, time.Now().Unix(), req.ID)
		writeJSON(w, http.StatusOK, map[string]any{"status": "pending", "message": "微信赞赏码付款会自动匹配，请稍候"})
		return
	}
	client, err := s.mapayClient()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "payment_disabled", "当前暂未开放在线充值")
		return
	}
	rec, err := client.Query(r.Context(), req.ID)
	if errors.Is(err, mapay.ErrUnpaid) {
		_, _ = s.App.Store().WDB().Exec(`update topups set checked_at=? where id=?`, time.Now().Unix(), req.ID)
		writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "pending", "message": "查单暂时失败，请稍后再试"})
		return
	}
	if _, err := s.settleTopup(rec.Order, rec.Trade, rec.Method, rec.Cents); err != nil {
		writeErr(w, http.StatusConflict, "order_mismatch", "订单信息不一致，请联系管理员")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "paid"})
}

// HandleListTopups 当前用户最近的在线充值订单。
func (s *Server) HandleListTopups(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	rows, err := s.App.Store().DB().Query(`select id,cents,micros,method,status,created_at,paid_at,pay_code
		from topups where user_id=? order by created_at desc limit 50`, u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, method, status, payCode string
		var cents, micros, created, paid int64
		if err := rows.Scan(&id, &cents, &micros, &method, &status, &created, &paid, &payCode); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id": id, "cents": cents, "micros": micros, "method": method,
			"status": status, "created_at": created, "paid_at": paid, "pay_code": payCode,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// HandleAdminTopups 管理员查看最近订单，并带上人工审批审计信息。
func (s *Server) HandleAdminTopups(w http.ResponseWriter, r *http.Request) {
	rows, err := s.App.Store().DB().Query(`select t.id,u.id,u.username,t.cents,t.micros,t.method,t.status,t.created_at,t.paid_at,t.trade_no,t.pay_code,
		coalesce(a.admin_id,0),coalesce(a.admin_username,''),coalesce(a.note,''),coalesce(a.created_at,0)
		from topups t join users u on u.id=t.user_id
		left join topup_approvals a on a.topup_id=t.id
		order by t.created_at desc limit 200`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, username, method, status, trade, payCode, adminUsername, approvalNote string
		var userID, cents, micros, created, paid, approvedBy, approvedAt int64
		if err := rows.Scan(&id, &userID, &username, &cents, &micros, &method, &status, &created, &paid, &trade, &payCode,
			&approvedBy, &adminUsername, &approvalNote, &approvedAt); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id": id, "user_id": userID, "username": username, "cents": cents, "micros": micros, "method": method,
			"status": status, "created_at": created, "paid_at": paid, "trade_no": trade, "pay_code": payCode,
			"approved_by": approvedBy, "approved_by_username": adminUsername,
			"approval_note": approvalNote, "approved_at": approvedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// HandleAdminTopupApprove 管理员人工确认一笔 pending 订单已收款并入账。
// 仅管理员可调用；同一订单只入账一次，重复调用返回 already_paid。
func (s *Server) HandleAdminTopupApprove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID   string `json:"id"`
		Note string `json:"note"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "缺少订单号")
		return
	}
	note := strings.TrimSpace(req.Note)
	if len([]rune(note)) > 200 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "审批备注最多 200 字")
		return
	}
	admin := UserFrom(r.Context())
	if admin == nil || admin.Role < 10 {
		writeErr(w, http.StatusForbidden, "forbidden", "没有管理员权限")
		return
	}

	tx, err := s.App.Store().WDB().Begin()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	defer tx.Rollback()

	var uid, cents, micros int64
	var status string
	if err := tx.QueryRow(`select user_id,cents,micros,status from topups where id=?`, id).
		Scan(&uid, &cents, &micros, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not_found", "订单不存在")
		} else {
			writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		}
		return
	}
	if status == "paid" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "paid", "already_paid": true, "order_id": id})
		return
	}
	if status != "pending" {
		writeErr(w, http.StatusConflict, "order_not_payable", "订单当前不可入账")
		return
	}
	if note == "" {
		note = "管理员人工确认到账"
	}
	now := time.Now().Unix()
	manualTrade := fmt.Sprintf("manual-admin-%d-%s", admin.ID, id)
	res, err := tx.Exec(`update topups set status='paid', trade_no=?, paid_at=? where id=? and status='pending'`,
		manualTrade, now, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		writeErr(w, http.StatusConflict, "order_not_payable", "订单状态已变化，请刷新后重试")
		return
	}
	if _, err := tx.Exec(`insert into topup_approvals(topup_id,admin_id,admin_username,note,manual_trade_no,created_at)
		values(?,?,?,?,?,?)`, id, admin.ID, admin.Username, note, manualTrade, now); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "写入审批记录失败")
		return
	}
	if _, err := tx.Exec(`update users set balance=balance+? where id=?`, micros, uid); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "status": "paid", "order_id": id, "user_id": uid, "cents": cents, "micros": micros,
		"already_paid": false, "approved_by": admin.Username, "manual_trade_no": manualTrade,
	})
}
