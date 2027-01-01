package api

import (
	"net/http"
	"strings"
	"time"

	"relay/internal/auth"
	"relay/internal/store"
)

// ---------- 渠道 ----------

func (s *Server) HandleAdminChannels(w http.ResponseWriter, r *http.Request) {
	rows, err := s.App.Store().DB().Query(
		`select id,name,type,base_url,api_key,models,"group",priority,weight,status,setting,created_at
		 from channels order by priority desc, id asc`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "查询失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var (
			id, priority, weight, status, created              int64
			name, typ, baseURL, apiKey, models, group, setting string
		)
		if err := rows.Scan(&id, &name, &typ, &baseURL, &apiKey, &models, &group, &priority, &weight,
			&status, &setting, &created); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id": id, "name": name, "type": typ, "base_url": baseURL,
			"api_key": maskKey(apiKey), "models": models, "group": group,
			"priority": priority, "weight": weight, "status": status,
			"setting": setting, "created_at": created,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func maskKey(k string) string {
	if len(k) <= 10 {
		return "****"
	}
	return k[:4] + "****" + k[len(k)-4:]
}

func (s *Server) HandleAdminChannelSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID       int64  `json:"id"`
		Name     string `json:"name"`
		Type     string `json:"type"`
		BaseURL  string `json:"base_url"`
		APIKey   string `json:"api_key"`
		Models   string `json:"models"`
		Group    string `json:"group"`
		Priority int64  `json:"priority"`
		Weight   int64  `json:"weight"`
		Status   int    `json:"status"`
		Setting  string `json:"setting"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.BaseURL) == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "名称和 BaseURL 必填")
		return
	}
	if req.Type == "" {
		req.Type = "openai"
	}
	if req.Setting == "" {
		req.Setting = "{}"
	}
	if req.Weight <= 0 {
		req.Weight = 1
	}
	now := time.Now().Unix()
	if req.ID > 0 {
		var oldKey string
		_ = s.App.Store().DB().QueryRow(`select api_key from channels where id=?`, req.ID).Scan(&oldKey)
		key := req.APIKey
		if key == "" || strings.Contains(key, "****") {
			key = oldKey
		}
		_, err := s.App.Store().WDB().Exec(
			`update channels set name=?,type=?,base_url=?,api_key=?,models=?,"group"=?,priority=?,weight=?,status=?,setting=? where id=?`,
			req.Name, req.Type, req.BaseURL, key, req.Models, req.Group, req.Priority, req.Weight,
			req.Status, req.Setting, req.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "保存失败: "+err.Error())
			return
		}
	} else {
		_, err := s.App.Store().WDB().Exec(
			`insert into channels(name,type,base_url,api_key,models,"group",priority,weight,status,setting,created_at)
			 values(?,?,?,?,?,?,?,?,?,?,?)`,
			req.Name, req.Type, req.BaseURL, req.APIKey, req.Models, req.Group, req.Priority, req.Weight,
			req.Status, req.Setting, now)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "创建失败: "+err.Error())
			return
		}
	}
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) HandleAdminChannelDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	_, err := s.App.Store().WDB().Exec(`delete from channels where id=?`, req.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "删除失败")
		return
	}
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- 模型定价 ----------

func (s *Server) HandleAdminModels(w http.ResponseWriter, r *http.Request) {
	rows, err := s.App.Store().DB().Query(
		`select name,display_name,input_price,output_price,cache_read_price,cache_write_price,
		 per_request_price,coalesce(tiers,''),enabled,coalesce(kind,'chat') from models order by name`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "查询失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var (
			name, display, tiers  string
			in, outP, cr, cw, per float64
			enabled               int
			kind                  string
		)
		if err := rows.Scan(&name, &display, &in, &outP, &cr, &cw, &per, &tiers, &enabled, &kind); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"name": name, "display_name": display,
			"input_price": in, "output_price": outP,
			"cache_read_price": cr, "cache_write_price": cw,
			"per_request_price": per, "tiers": tiers, "enabled": enabled, "kind": kind,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) HandleAdminModelSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name            string  `json:"name"`
		DisplayName     string  `json:"display_name"`
		InputPrice      float64 `json:"input_price"`
		OutputPrice     float64 `json:"output_price"`
		CacheReadPrice  float64 `json:"cache_read_price"`
		CacheWritePrice float64 `json:"cache_write_price"`
		PerRequestPrice float64 `json:"per_request_price"`
		Tiers           string  `json:"tiers"`
		Enabled         int     `json:"enabled"`
		Kind            string  `json:"kind"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "模型名必填")
		return
	}
	kind := strings.TrimSpace(req.Kind)
	switch kind {
	case "tool", "image": // 工具能力 / 只能走图片接口的模型
	default:
		kind = "chat"
	}
	_, err := s.App.Store().WDB().Exec(
		`insert into models(name,display_name,input_price,output_price,cache_read_price,cache_write_price,
		 per_request_price,tiers,enabled,kind) values(?,?,?,?,?,?,?,?,?,?)
		 on conflict(name) do update set display_name=excluded.display_name,
		 input_price=excluded.input_price, output_price=excluded.output_price,
		 cache_read_price=excluded.cache_read_price, cache_write_price=excluded.cache_write_price,
		 per_request_price=excluded.per_request_price, tiers=excluded.tiers, enabled=excluded.enabled,
		 kind=excluded.kind`,
		req.Name, req.DisplayName, req.InputPrice, req.OutputPrice, req.CacheReadPrice,
		req.CacheWritePrice, req.PerRequestPrice, req.Tiers, req.Enabled, kind)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存失败: "+err.Error())
		return
	}
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) HandleAdminModelDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	_, _ = s.App.Store().WDB().Exec(`delete from models where name=?`, req.Name)
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- 用户 ----------

func (s *Server) HandleAdminUsers(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	q := strings.TrimSpace(params.Get("q"))
	page := max(int64(1), parseIntDefault(params.Get("page"), 1))
	size := min(int64(100), max(int64(1), parseIntDefault(params.Get("size"), 10)))
	// Older console bundles request a list without pagination parameters.
	if !params.Has("page") && !params.Has("size") {
		size = 500
	}
	order := params.Get("sort")
	switch order {
	case "balance", "used_balance", "request_count", "created_at", "last_login_at":
	default:
		order = "created_at"
	}
	direction := " desc"
	if params.Get("dir") == "asc" {
		direction = " asc"
	}

	fail := func() { writeErr(w, http.StatusInternalServerError, "internal", "查询用户失败") }
	ctx := r.Context()
	tx, err := s.App.Store().DB().BeginTx(ctx, nil)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback()

	const matches = `instr(lower(username),lower(?)) > 0`
	var total, users, admins, banned, balance, used, requests int64
	err = tx.QueryRowContext(ctx, `select count(*), count(case when `+matches+` then 1 end),
		 count(case when role>=10 then 1 end), count(case when status=2 then 1 end),
		 coalesce(sum(balance),0), coalesce(sum(used_balance),0), coalesce(sum(request_count),0)
		 from users`, q).Scan(&users, &total, &admins, &banned, &balance, &used, &requests)
	if err != nil {
		fail()
		return
	}
	page = min(page, max(1, (total+size-1)/size))
	rows, err := tx.QueryContext(ctx,
		`select id,username,display_name,email,role,status,balance,used_balance,coalesce("group",''),
		 blocked_models,request_count,created_at,last_login_at from users where `+matches+
			` order by `+order+direction+`, id desc limit ? offset ?`, q, size, (page-1)*size)
	if err != nil {
		fail()
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var (
			id, role, status, bal, used, reqCount, created, lastLogin int64
			username, display, email, group, blockedModels            string
		)
		if err := rows.Scan(&id, &username, &display, &email, &role, &status, &bal, &used, &group,
			&blockedModels, &reqCount, &created, &lastLogin); err != nil {
			fail()
			return
		}
		out = append(out, map[string]any{
			"id": id, "username": username, "display_name": display, "email": email,
			"role": role, "status": status,
			"balance": bal, "balance_usd": float64(bal) / 1e6,
			"used_balance": used, "used_usd": float64(used) / 1e6,
			"group": group, "blocked_models": blockedModels, "request_count": reqCount,
			"created_at": created, "last_login_at": lastLogin,
		})
	}
	if err := rows.Err(); err != nil {
		fail()
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": out, "total": total, "page": page, "size": size,
		"stats": map[string]int64{
			"users": users, "admins": admins, "banned": banned,
			"balance": balance, "used_balance": used, "request_count": requests,
		},
	})
}

// HandleAdminUserDetail 单个用户档案 + 今日用量，给日志详情里的「点用户看资料」用。
func (s *Server) HandleAdminUserDetail(w http.ResponseWriter, r *http.Request) {
	id := parseIntDefault(r.URL.Query().Get("id"), 0)
	if id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid_param", "缺少用户 id")
		return
	}
	ctx := r.Context()
	db := s.App.Store().DB()

	var (
		username, display, email, group, blockedModels        string
		role, status, bal, used, reqCount, created, lastLogin int64
	)
	err := db.QueryRowContext(ctx,
		`select username,coalesce(display_name,''),coalesce(email,''),role,status,balance,used_balance,
			coalesce("group",''),blocked_models,request_count,created_at,last_login_at from users where id=?`, id).
		Scan(&username, &display, &email, &role, &status, &bal, &used, &group, &blockedModels, &reqCount, &created, &lastLogin)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "用户不存在")
		return
	}

	now := time.Now()
	tz := clientTZ(r)
	todayStart := ((now.Unix()+tz)/86400)*86400 - tz
	var todayReq, todayCost, todayIn, todayOut, tokenCount int64
	_ = db.QueryRowContext(ctx,
		`select count(*), coalesce(sum(cost),0), coalesce(sum(prompt_tokens),0), coalesce(sum(completion_tokens),0)
		 from logs where user_id=? and created_at>=?`, id, todayStart).
		Scan(&todayReq, &todayCost, &todayIn, &todayOut)
	_ = db.QueryRowContext(ctx, `select count(*) from tokens where user_id=?`, id).Scan(&tokenCount)

	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "username": username, "display_name": display, "email": email,
		"role": role, "status": status, "group": group, "blocked_models": blockedModels,
		"balance": bal, "balance_usd": float64(bal) / 1e6,
		"used_balance": used, "used_usd": float64(used) / 1e6,
		"request_count": reqCount, "token_count": tokenCount,
		"created_at": created, "last_login_at": lastLogin,
		"today_requests": todayReq, "today_cost": todayCost, "today_usd": float64(todayCost) / 1e6,
		"today_prompt_tokens": todayIn, "today_completion_tokens": todayOut, "today_tokens": todayIn + todayOut,
	})
}

func (s *Server) HandleAdminUserSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID            int64   `json:"id"`
		Username      string  `json:"username"`
		Password      string  `json:"password"`
		Group         string  `json:"group"`
		Status        int     `json:"status"`
		Role          int     `json:"role"`
		Balance       *int64  `json:"balance"` // µ$，直接改写余额
		AddBal        *int64  `json:"add_balance"`
		BlockedModels *string `json:"blocked_models"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	blockedModels := ""
	if req.BlockedModels != nil {
		var ok bool
		blockedModels, ok = normalizeBlockedModels(*req.BlockedModels)
		if !ok {
			writeErr(w, http.StatusBadRequest, "invalid_request_error", "禁止模型格式不正确：逗号分隔，最多 100 项，仅支持如 gpt-* 的结尾通配")
			return
		}
	}
	now := time.Now().Unix()
	if req.ID == 0 {
		if req.Username == "" || req.Password == "" {
			writeErr(w, http.StatusBadRequest, "invalid_request_error", "用户名和密码必填")
			return
		}
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "密码处理失败")
			return
		}
		if req.Role == 0 {
			req.Role = 1
		}
		if req.Status == 0 {
			req.Status = 1
		}
		bal := int64(0)
		if req.Balance != nil {
			bal = *req.Balance
		}
		_, err = s.App.Store().WDB().Exec(
			`insert into users(username,password,display_name,role,status,balance,"group",aff_code,created_at,blocked_models)
			 values(?,?,?,?,?,?,?,?,?,?)`,
			req.Username, hash, req.Username, req.Role, req.Status, bal, req.Group, auth.RandomKey(4), now, blockedModels)
		if err != nil {
			writeErr(w, http.StatusConflict, "username_taken", "用户名已存在")
			return
		}
		_ = s.App.Reload()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	if req.Password != "" {
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "密码处理失败")
			return
		}
		_, _ = s.App.Store().WDB().Exec(`update users set password=? where id=?`, hash, req.ID)
	}
	if req.Group != "" || req.Status != 0 || req.Role != 0 {
		_, _ = s.App.Store().WDB().Exec(
			`update users set "group"=case when ?='' then "group" else ? end,
			 status=case when ?=0 then status else ? end,
			 role=case when ?=0 then role else ? end where id=?`,
			req.Group, req.Group, req.Status, req.Status, req.Role, req.Role, req.ID)
	}
	if req.BlockedModels != nil {
		_, _ = s.App.Store().WDB().Exec(`update users set blocked_models=? where id=?`, blockedModels, req.ID)
	}
	if req.Balance != nil {
		_, _ = s.App.Store().WDB().Exec(`update users set balance=? where id=?`, *req.Balance, req.ID)
	} else if req.AddBal != nil {
		_, _ = s.App.Store().WDB().Exec(`update users set balance=balance+? where id=?`, *req.AddBal, req.ID)
	}
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- 兑换码 ----------

func (s *Server) HandleAdminRedemptions(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	where := "where 1=1"
	args := []any{}
	if status != "" {
		where += " and status=?"
		args = append(args, status)
	}
	args = append(args, 500)
	rows, err := s.App.Store().DB().Query(
		`select id,key,amount,status,used_by,expires_at,created_at,redeemed_at
		 from redemptions `+where+` order by id desc limit ?`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "查询失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, amount, status, usedBy, expires, created, redeemed int64
		var key string
		if err := rows.Scan(&id, &key, &amount, &status, &usedBy, &expires, &created, &redeemed); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id": id, "key": key, "amount": amount, "amount_usd": float64(amount) / 1e6,
			"status": status, "used_by": usedBy, "expires_at": expires,
			"created_at": created, "redeemed_at": redeemed,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) HandleAdminRedeemCreate(w http.ResponseWriter, r *http.Request) {
	u := UserFrom(r.Context())
	var req struct {
		AmountUSD float64 `json:"amount_usd"`
		Count     int     `json:"count"`
		ExpiresAt int64   `json:"expires_at"`
		Name      string  `json:"name"`
	}
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	if req.AmountUSD <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "面额必须大于 0")
		return
	}
	if req.Count <= 0 {
		req.Count = 1
	}
	if req.Count > 500 {
		req.Count = 500
	}
	amount := int64(req.AmountUSD * 1e6)
	now := time.Now().Unix()
	keys := make([]string, 0, req.Count)
	tx, err := s.App.Store().WDB().Begin()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务繁忙")
		return
	}
	defer tx.Rollback()
	for i := 0; i < req.Count; i++ {
		key := auth.RandomHex(16)
		_, err := tx.Exec(
			`insert into redemptions(key,amount,status,name,created_by,expires_at,created_at)
			 values(?,?,1,?,?,?,?)`, key, amount, req.Name, u.ID, req.ExpiresAt, now)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "生成失败: "+err.Error())
			return
		}
		keys = append(keys, key)
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "生成失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys, "amount": amount})
}

// ---------- 选项 ----------

func (s *Server) HandleAdminOptions(w http.ResponseWriter, r *http.Request) {
	opts := s.App.Snap().Options
	writeJSON(w, http.StatusOK, map[string]any{"data": opts})
}

func (s *Server) HandleAdminOptionSave(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	if err := jsonBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "请求格式错误")
		return
	}
	for k, v := range req {
		if err := s.App.Store().SetOption(k, v); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "保存 "+k+" 失败")
			return
		}
	}
	_ = s.App.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- 日志（管理员视角） ----------

func (s *Server) HandleAdminLogs(w http.ResponseWriter, r *http.Request) {
	s.logList(w, r, 0, true)
}

var _ = store.LogStatusSuccess
