package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"relay/internal/auth"
	"relay/internal/store"
)

// ---------- 认证 ----------

func (s *Server) HandleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请输入用户名和密码")
		return
	}
	var id int64
	var hash string
	err := s.App.Store().DB().QueryRow(`select id,password from users where username=?`, req.Username).Scan(&id, &hash)
	if err != nil || !auth.VerifyPassword(req.Password, hash) {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "用户名或密码错误")
		return
	}
	snap := s.App.Snap()
	user := snap.Users[id]
	if user == nil || user.Status == store.UserStatusDisabled {
		writeErr(w, http.StatusForbidden, "user_banned", "账号已被禁用")
		return
	}
	_, _ = s.App.Store().WDB().Exec(`update users set last_login_at=? where id=?`, time.Now().Unix(), id)
	if err := s.newSession(w, r, id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建会话失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": userJSON(user, s)})
}

func (s *Server) HandleRegister(w http.ResponseWriter, r *http.Request) {
	if s.App.Snap().Option("register.enabled", "true") != "true" {
		writeErr(w, http.StatusForbidden, "register_disabled", "本站暂未开放注册")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Email    string `json:"email"`
		Code     string `json:"code"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	email := normalizeEmail(req.Email)
	code := strings.TrimSpace(req.Code)
	if len(req.Username) < 3 || len(req.Username) > 32 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "用户名需 3–32 个字符")
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if !validEmail(email) {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请输入有效的邮箱")
		return
	}
	if len(code) != 6 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请输入 6 位邮箱验证码")
		return
	}
	db := s.App.Store()
	var exists int
	if err := db.DB().QueryRow(`select count(*) from users where username=?`, req.Username).Scan(&exists); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if exists > 0 {
		writeErr(w, http.StatusConflict, "username_taken", "用户名已存在")
		return
	}
	if err := db.DB().QueryRow(`select count(*) from users where lower(email)=? and email<>''`, email).Scan(&exists); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	if exists > 0 {
		writeErr(w, http.StatusConflict, "email_taken", "该邮箱已被注册")
		return
	}
	codeID, msg := s.verifyEmailCode(email, code)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "invalid_code", msg)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "密码处理失败")
		return
	}
	now := time.Now().Unix()
	snap0 := s.App.Snap()
	defaultGroup := snap0.Option("default.group", "")
	// 注册赠送额度（µ$），0 表示不赠送
	gift, _ := strconv.ParseInt(snap0.Option("register.gift_quota", "0"), 10, 64)
	if gift < 0 {
		gift = 0
	}
	tx, err := db.WDB().Begin()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`update email_codes set used=1 where id=? and used=0`, codeID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "注册失败")
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		writeErr(w, http.StatusConflict, "invalid_code", "验证码已使用，请重新获取")
		return
	}
	res, err = tx.Exec(
		`insert into users(username,password,display_name,email,"group",aff_code,created_at,balance)
		 values(?,?,?,?,?,?,?,?)`,
		req.Username, hash, req.Username, email, defaultGroup, auth.RandomKey(4), now, gift)
	if err != nil {
		writeErr(w, http.StatusConflict, "username_taken", "用户名或邮箱已存在")
		return
	}
	id, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "注册失败")
		return
	}
	if err := s.newSession(w, r, id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建会话失败")
		return
	}
	_ = s.App.Reload()
	snap := s.App.Snap()
	writeJSON(w, http.StatusOK, map[string]any{"user": userJSON(snap.Users[id], s)})
}

func (s *Server) HandleLogout(w http.ResponseWriter, r *http.Request) {
	s.clearSession(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) HandleSelf(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"user": userJSON(u, s)})
}

// ---------- 仪表盘 ----------

func (s *Server) HandleDashboard(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	now := time.Now()
	tz := clientTZ(r)
	todayStart := ((now.Unix()+tz)/86400)*86400 - tz

	db := s.App.Store().DB()
	var todayReq, todayCost, totalReq int64
	var todayIn, todayOut int64
	_ = db.QueryRow(`select count(*), coalesce(sum(cost),0), coalesce(sum(prompt_tokens),0), coalesce(sum(completion_tokens),0)
		from logs where user_id=? and created_at>=?`,
		u.ID, todayStart).Scan(&todayReq, &todayCost, &todayIn, &todayOut)
	_ = db.QueryRow(`select count(*) from logs where user_id=?`, u.ID).Scan(&totalReq)

	var tokenCount int64
	_ = db.QueryRow(`select count(*) from tokens where user_id=?`, u.ID).Scan(&tokenCount)

	bal, _ := s.App.Balance(u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"balance":                 bal,
		"balance_usd":             float64(bal) / 1e6,
		"today_requests":          todayReq,
		"today_cost":              todayCost,
		"today_prompt_tokens":     todayIn,
		"today_completion_tokens": todayOut,
		"today_tokens":            todayIn + todayOut,
		"today_usd":               float64(todayCost) / 1e6,
		"total_requests":          totalReq,
		"token_count":             tokenCount,
		"used_balance":            u.UsedBalance,
	})
}

// ---------- 令牌 ----------

func (s *Server) HandleTokenList(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	rows, err := s.App.Store().DB().Query(
		`select id,user_id,key,name,status,quota,used_quota,unlimited,coalesce("group",''),model_limits,
		 allow_ips,expires_at,created_at,last_used_at from tokens where user_id=? order by id desc`, u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "查询失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var t store.Token
		var unl int
		if err := rows.Scan(&t.ID, &t.UserID, &t.Key, &t.Name, &t.Status, &t.Quota, &t.UsedQuota, &unl,
			&t.Group, &t.ModelLimits, &t.AllowIPs, &t.ExpiresAt, &t.CreatedAt, &t.LastUsedAt); err != nil {
			continue
		}
		out = append(out, tokenJSON(&t, unl != 0, s))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func tokenJSON(t *store.Token, unlimited bool, s *Server) map[string]any {
	remain := t.Quota
	if unlimited {
		remain = -1
	} else if q, ok := s.App.Quota(t.ID); ok {
		remain = q
	}
	return map[string]any{
		"id":           t.ID,
		"name":         t.Name,
		"key":          "sk-" + t.Key,
		"masked":       "sk-" + t.Key[:6] + "****" + t.Key[len(t.Key)-4:],
		"status":       t.Status,
		"quota":        t.Quota,
		"remain":       remain,
		"used_quota":   t.UsedQuota,
		"unlimited":    unlimited,
		"group":        t.Group,
		"model_limits": t.ModelLimits,
		"allow_ips":    t.AllowIPs,
		"expires_at":   t.ExpiresAt,
		"created_at":   t.CreatedAt,
		"last_used_at": t.LastUsedAt,
	}
}

// groupPickable 判断用户能否把手里的令牌切到某个分组：
// 空串表示跟随账户；其余必须是控制台里可见（listable）的分组，
// 避免普通用户用 API 直接写内部隐藏分组（0 倍率这类）薅成本。
// allowHidden 仅管理员为 true：隐藏分组（如管理员测试分组）管理员可以自己选。
func (s *Server) groupPickable(name string, allowHidden bool) bool {
	if name == "" {
		return true
	}
	g := s.App.Snap().Groups[name]
	return g != nil && (g.Listable || allowHidden)
}

func (s *Server) HandleTokenCreate(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	var req struct {
		Name        string `json:"name"`
		Quota       int64  `json:"quota"` // µ$
		Unlimited   bool   `json:"unlimited"`
		Group       string `json:"group"`
		ModelLimits string `json:"model_limits"`
		ExpiresAt   int64  `json:"expires_at"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = "默认令牌"
	}
	req.Group = strings.TrimSpace(req.Group)
	if !s.groupPickable(req.Group, u.IsAdmin()) {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "该分组不可用，请重新选择")
		return
	}
	key := auth.RandomKey(48)
	now := time.Now().Unix()
	res, err := s.App.Store().WDB().Exec(
		`insert into tokens(user_id,key,name,status,quota,used_quota,unlimited,"group",model_limits,expires_at,created_at)
		 values(?,?,?,1,?,0,?,?,?,?,?)`,
		u.ID, key, req.Name, req.Quota, boolToInt(req.Unlimited), req.Group, req.ModelLimits, req.ExpiresAt, now)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建失败")
		return
	}
	id, _ := res.LastInsertId()
	_ = s.App.Reload()
	snap := s.App.Snap()
	t := snap.TokensByID[id]
	writeJSON(w, http.StatusOK, map[string]any{"token": tokenJSON(t, t.Unlimited, s)})
}

func (s *Server) HandleTokenUpdate(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	var req struct {
		ID          int64  `json:"id"`
		Name        string `json:"name"`
		Status      int    `json:"status"`
		Quota       int64  `json:"quota"`
		Unlimited   bool   `json:"unlimited"`
		Group       string `json:"group"`
		ModelLimits string `json:"model_limits"`
		ExpiresAt   int64  `json:"expires_at"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	req.Group = strings.TrimSpace(req.Group)
	var curGroup string
	if err := s.App.Store().DB().QueryRow(
		`select coalesce("group",'') from tokens where id=? and user_id=?`,
		req.ID, u.ID).Scan(&curGroup); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not_found", "令牌不存在")
		} else {
			writeErr(w, http.StatusInternalServerError, "internal", "更新失败")
		}
		return
	}
	if req.Group != curGroup && !s.groupPickable(req.Group, u.IsAdmin()) {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "该分组不可用，请重新选择")
		return
	}
	res, err := s.App.Store().WDB().Exec(
		`update tokens set name=?,status=?,quota=?,unlimited=?,"group"=?,model_limits=?,expires_at=?
		 where id=? and user_id=?`,
		req.Name, req.Status, req.Quota, boolToInt(req.Unlimited), req.Group, req.ModelLimits,
		req.ExpiresAt, req.ID, u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "更新失败")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, http.StatusNotFound, "not_found", "令牌不存在")
		return
	}
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) HandleTokenDelete(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	var req struct {
		ID int64 `json:"id"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	_, err := s.App.Store().WDB().Exec(`delete from tokens where id=? and user_id=?`, req.ID, u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "删除失败")
		return
	}
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- 日志 ----------

func (s *Server) HandleLogList(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	s.logList(w, r, u.ID, false)
}

func (s *Server) logList(w http.ResponseWriter, r *http.Request, userID int64, admin bool) {
	q := r.URL.Query()
	page := int(parseIntDefault(q.Get("page"), 1))
	size := int(parseIntDefault(q.Get("size"), 20))
	if size > 200 {
		size = 200
	}
	if page < 1 {
		page = 1
	}
	scope := userID
	if admin {
		scope = 0
	}
	where, args := logFilters(r, scope)

	var total int64
	_ = s.App.Store().DB().QueryRow("select count(*) from logs"+where, args...).Scan(&total)

	sqlArgs := append(append([]any{}, args...), size, (page-1)*size)
	rows, err := s.App.Store().DB().Query(
		`select id,request_id,user_id,username,token_id,token_name,channel_id,channel_name,model,
		 endpoint,"group",prompt_tokens,completion_tokens,cache_read_tokens,cache_write_tokens,image_count,
		 cost,is_stream,first_token_ms,duration_ms,status,error,ip,created_at
		 from logs`+where+` order by id desc limit ? offset ?`, sqlArgs...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "查询失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var (
			id, uid, tid, cid                              int64
			reqID, username, tokenName, channelName, model string
			endpoint, group, errText, ip                   string
			pt, ct, crt, cwt, imgCount, cost, frt, dur     int64
			isStream, status                               int
			created                                        int64
		)
		if err := rows.Scan(&id, &reqID, &uid, &username, &tid, &tokenName, &cid, &channelName, &model,
			&endpoint, &group, &pt, &ct, &crt, &cwt, &imgCount,
			&cost, &isStream, &frt, &dur, &status, &errText, &ip, &created); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id": id, "request_id": reqID, "user_id": uid, "username": username,
			"token_id": tid, "token_name": tokenName, "channel_id": cid, "channel_name": channelName,
			"model": model, "endpoint": endpoint, "group": group, "ip": ip,
			"prompt_tokens": pt, "completion_tokens": ct,
			"cache_read_tokens": crt, "cache_write_tokens": cwt, "image_count": imgCount, "cost": cost,
			"cost_usd": float64(cost) / 1e6, "is_stream": isStream, "first_token_ms": frt,
			"duration_ms": dur, "status": status, "error": errText, "created_at": created,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "total": total, "page": page, "size": size})
}

// ---------- 兑换码 ----------

func (s *Server) HandleRedeem(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	var req struct {
		Key string `json:"key"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	key := strings.TrimSpace(req.Key)
	if key == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请输入兑换码")
		return
	}
	// 旧站余额转站码使用独立前缀；金额不固定，必须回调旧站按兑换时余额结算。
	if strings.HasPrefix(key, siteTransferCodePrefix) {
		s.HandleSiteTransferRedeem(w, r, u, key)
		return
	}

	tx, err := s.App.Store().WDB().Begin()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	defer tx.Rollback()

	var id, amount, status, expires int64
	err = tx.QueryRow(`select id,amount,status,expires_at from redemptions where key=?`, key).
		Scan(&id, &amount, &status, &expires)
	if err != nil {
		writeErr(w, http.StatusNotFound, "invalid_code", "兑换码不存在")
		return
	}
	if status == store.RedeemStatusUsed {
		writeErr(w, http.StatusConflict, "code_used", "该兑换码已被使用")
		return
	}
	if status != store.RedeemStatusAvailable {
		writeErr(w, http.StatusConflict, "code_disabled", "该兑换码已失效")
		return
	}
	if expires > 0 && time.Now().Unix() > expires {
		writeErr(w, http.StatusConflict, "code_expired", "该兑换码已过期")
		return
	}
	now := time.Now().Unix()
	if _, err := tx.Exec(`update redemptions set status=3, used_by=?, redeemed_at=? where id=? and status=1`,
		u.ID, now, id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "兑换失败")
		return
	}
	if _, err := tx.Exec(`update users set balance=balance+? where id=?`, amount, u.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "兑换失败")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "兑换失败")
		return
	}
	_ = s.App.Reload()
	bal, _ := s.App.Balance(u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "amount": amount, "amount_usd": float64(amount) / 1e6,
		"balance": bal, "balance_usd": float64(bal) / 1e6,
	})
}

// ---------- 分组 ----------

func parseIntDefault(s string, def int64) int64 {
	n := auth.ParseInt64(s)
	if n == 0 {
		return def
	}
	return n
}

var _ = sql.ErrNoRows
