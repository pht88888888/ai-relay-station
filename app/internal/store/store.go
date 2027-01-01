package store

import (
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

//go:embed payments.sql
var paymentsSQL string

//go:embed site_transfer.sql
var siteTransferSQL string

type Store struct {
	db   *sql.DB // 读写池（读）
	w    *sql.DB // 单连接写库
	path string
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	db.SetConnMaxLifetime(time.Hour)
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping: %w", err)
	}
	w, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	if err := w.Ping(); err != nil {
		return nil, fmt.Errorf("ping write: %w", err)
	}
	s := &Store{db: db, w: w, path: path}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	if err := s.SeedGroupCategories(); err != nil {
		return nil, err
	}
	if err := s.classifyUnassignedOnce(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s.w != nil {
		_ = s.w.Close()
	}
	return s.db.Close()
}

func (s *Store) Path() string { return s.path }

func (s *Store) migrate() error {
	if _, err := s.w.Exec(schemaSQL); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if _, err := s.w.Exec(paymentsSQL); err != nil {
		return fmt.Errorf("migrate payments: %w", err)
	}
	if _, err := s.w.Exec(siteTransferSQL); err != nil {
		return fmt.Errorf("migrate site transfer: %w", err)
	}
	// 增量列：老库升级时补齐（已存在则忽略报错）
	alters := []string{
		`alter table models add column display_name TEXT NOT NULL DEFAULT ''`,
		`alter table models add column enabled INTEGER NOT NULL DEFAULT 1`,
		`alter table models add column time_tiers TEXT NOT NULL DEFAULT ''`,
		`alter table channels add column model_mapping TEXT NOT NULL DEFAULT ''`,
		`alter table channels add column tag TEXT NOT NULL DEFAULT ''`,
		`alter table channels add column balance REAL`,
		`alter table groups add column category TEXT NOT NULL DEFAULT ''`,
		`alter table groups add column rpm_limit INTEGER NOT NULL DEFAULT 0`,
		`alter table groups add column max_context_tokens INTEGER NOT NULL DEFAULT 0`,
		`alter table models add column kind TEXT NOT NULL DEFAULT 'chat'`,
		`alter table topups add column pay_code TEXT NOT NULL DEFAULT ''`,
		`alter table users add column blocked_models TEXT NOT NULL DEFAULT ''`,
	}
	for _, q := range alters {
		_, _ = s.w.Exec(q)
	}
	_, _ = s.w.Exec(`create unique index if not exists idx_topups_pay_code on topups(pay_code) where pay_code <> ''`)
	// DeepSeek 全家桶把 OCR/TTS/ASR/搜索/网页读取也当成「模型」挂在渠道里，
	// 用户侧看到一堆不属于对话的模型。这些能力有独立的工具接口，默认标成 tool 隐藏。
	_, _ = s.w.Exec(`update models set kind='tool' where kind='chat' and name in
		('deepseek-search','deepseek-fetch','deepseek-ocr','deepseek-tts','deepseek-asr')`)
	return nil
}

func (s *Store) DB() *sql.DB  { return s.db }
func (s *Store) WDB() *sql.DB { return s.w }

// ---------- 快照加载（全量、低频） ----------

func (s *Store) AllUsers() ([]User, error) {
	rows, err := s.db.Query(`select id,username,password,display_name,email,role,status,balance,used_balance,
		coalesce("group",''),blocked_models,aff_code,inviter_id,request_count,created_at,last_login_at from users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.Password, &u.DisplayName, &u.Email, &u.Role, &u.Status,
			&u.Balance, &u.UsedBalance, &u.Group, &u.BlockedModels, &u.AffCode, &u.InviterID, &u.RequestCount, &u.CreatedAt, &u.LastLoginAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) AllTokens() ([]Token, error) {
	rows, err := s.db.Query(`select id,user_id,key,name,status,quota,used_quota,unlimited,
		coalesce("group",''),model_limits,allow_ips,expires_at,created_at,last_used_at from tokens`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		var t Token
		var unl int
		if err := rows.Scan(&t.ID, &t.UserID, &t.Key, &t.Name, &t.Status, &t.Quota, &t.UsedQuota, &unl,
			&t.Group, &t.ModelLimits, &t.AllowIPs, &t.ExpiresAt, &t.CreatedAt, &t.LastUsedAt); err != nil {
			return nil, err
		}
		t.Unlimited = unl != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) AllChannels() ([]Channel, error) {
	rows, err := s.db.Query(`select id,name,type,base_url,api_key,models,coalesce("group",''),
		priority,weight,status,setting,model_mapping,tag,balance,created_at from channels`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var c Channel
		var bal sql.NullFloat64
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &c.BaseURL, &c.APIKey, &c.Models, &c.Group,
			&c.Priority, &c.Weight, &c.Status, &c.Setting, &c.ModelMapping, &c.Tag, &bal, &c.CreatedAt); err != nil {
			return nil, err
		}
		if bal.Valid {
			v := bal.Float64
			c.Balance = &v
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) AllModels() ([]Model, error) {
	rows, err := s.db.Query(`select name,input_price,output_price,cache_read_price,cache_write_price,
		per_request_price,tiers,time_tiers,display_name,description,enabled,
		coalesce(kind,'chat') from models`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Model
	for rows.Next() {
		var m Model
		if err := rows.Scan(&m.Name, &m.InputPrice, &m.OutputPrice, &m.CacheReadPrice, &m.CacheWritePrice,
			&m.PerRequestPrice, &m.Tiers, &m.TimeTiers, &m.DisplayName, &m.Description, &m.Enabled, &m.Kind); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) AllGroups() ([]Group, error) {
	rows, err := s.db.Query(`select name,display_name,ratio,listable,coalesce(category,''),rpm_limit,coalesce(max_context_tokens,0) from groups order by name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var g Group
		var l int
		if err := rows.Scan(&g.Name, &g.DisplayName, &g.Ratio, &l, &g.Category, &g.RPMLimit, &g.MaxContextTokens); err != nil {
			return nil, err
		}
		g.Listable = l != 0
		out = append(out, g)
	}
	return out, rows.Err()
}

// ---------- 分组分类 ----------

func (s *Store) AllGroupCategories() ([]GroupCategory, error) {
	rows, err := s.db.Query(`select name,display_name,description,icon,sort from group_categories order by sort,name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GroupCategory
	for rows.Next() {
		var c GroupCategory
		if err := rows.Scan(&c.Name, &c.DisplayName, &c.Description, &c.Icon, &c.Sort); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SaveGroupCategory 新增或更新一个分类。
func (s *Store) SaveGroupCategory(c GroupCategory) error {
	_, err := s.w.Exec(`insert into group_categories(name,display_name,description,icon,sort) values(?,?,?,?,?)
		on conflict(name) do update set display_name=excluded.display_name,description=excluded.description,
		icon=excluded.icon,sort=excluded.sort`,
		c.Name, c.DisplayName, c.Description, c.Icon, c.Sort)
	return err
}

// DeleteGroupCategory 删除分类，成员分组回到未分类。
func (s *Store) DeleteGroupCategory(name string) error {
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`delete from group_categories where name=?`, name); err != nil {
		return err
	}
	if _, err := tx.Exec(`update groups set category='' where category=?`, name); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveGroup 更新分组的展示层字段（name 是主键，不在这里改）。
func (s *Store) SaveGroup(g Group) error {
	listable := 0
	if g.Listable {
		listable = 1
	}
	res, err := s.w.Exec(`update groups set display_name=?,ratio=?,listable=?,category=?,rpm_limit=?,max_context_tokens=? where name=?`,
		g.DisplayName, g.Ratio, listable, g.Category, g.RPMLimit, g.MaxContextTokens, g.Name)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// CreateGroup 新建分组。与 SaveGroup 分开，避免更新路径凭错误的名字悄悄建组。
func (s *Store) CreateGroup(g Group) error {
	listable := 0
	if g.Listable {
		listable = 1
	}
	_, err := s.w.Exec(`insert into groups(name,display_name,ratio,listable,category,rpm_limit,max_context_tokens) values(?,?,?,?,?,?,?)`,
		g.Name, g.DisplayName, g.Ratio, listable, g.Category, g.RPMLimit, g.MaxContextTokens)
	return err
}

// SeedGroupCategories 首次启动时按分组名给出一套可用的默认分类，之后完全由管理端维护。
func (s *Store) SeedGroupCategories() error {
	var count int
	if err := s.db.QueryRow(`select count(1) from group_categories`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	defaults := []GroupCategory{
		{Name: "gpt", DisplayName: "GPT 系列", Description: "官方与第三方 GPT 通道", Icon: "💎", Sort: 10},
		{Name: "deepseek", DisplayName: "DeepSeek", Description: "官方直连与低价通道", Icon: "🚀", Sort: 20},
		{Name: "claude", DisplayName: "Claude", Description: "Claude 全系通道", Icon: "🧡", Sort: 30},
		{Name: "gemini", DisplayName: "Gemini", Description: "Gemini 按次计价", Icon: "🔮", Sort: 40},
		{Name: "grok", DisplayName: "Grok", Description: "Grok Ultra 号池", Icon: "⚡", Sort: 50},
		{Name: "image", DisplayName: "图像生成", Description: "按张计费的绘图模型", Icon: "🖼", Sort: 60},
		{Name: "other", DisplayName: "其他模型", Description: "Kimi、GLM、Qwen 等", Icon: "🧩", Sort: 70},
	}
	for _, c := range defaults {
		if err := s.SaveGroupCategory(c); err != nil {
			return err
		}
	}
	rows, err := s.db.Query(`select name from groups where coalesce(category,'')=''`)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range names {
		if _, err := s.w.Exec(`update groups set category=? where name=?`, guessCategory(n), n); err != nil {
			return err
		}
	}
	return nil
}

// classifyUnassignedOnce 处理「分类已播种、分组后到」的情形（例如从 new-api 迁库：
// 先 --init 建库播种分类，再跑迁移脚本导入分组）。只有在一个分组都没分类时才补，
// 避免管理端把分组特意留成「未分类」后被这里反复改回。
func (s *Store) classifyUnassignedOnce() error {
	var total, classified int
	if err := s.db.QueryRow(`select count(1),
		coalesce(sum(case when coalesce(category,'') <> '' then 1 else 0 end), 0)
		from groups`).Scan(&total, &classified); err != nil {
		return err
	}
	if total == 0 || classified > 0 {
		return nil
	}
	rows, err := s.db.Query(`select name from groups`)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range names {
		if _, err := s.w.Exec(`update groups set category=? where name=?`, guessCategory(n), n); err != nil {
			return err
		}
	}
	return nil
}

// guessCategory 只用于首次播种：按分组名里的关键词归类。
func guessCategory(name string) string {
	l := strings.ToLower(name)
	switch {
	case strings.Contains(l, "image") || strings.Contains(name, "🖼"):
		return "image"
	case strings.Contains(l, "claude"):
		return "claude"
	case strings.Contains(l, "deepseek"):
		return "deepseek"
	case strings.Contains(l, "gemini"):
		return "gemini"
	case strings.Contains(l, "grok"):
		return "grok"
	case strings.Contains(l, "gpt") || strings.Contains(l, "chatgpt") || strings.Contains(l, "o3"):
		return "gpt"
	default:
		return "other"
	}
}

func (s *Store) AllOptions() (map[string]string, error) {
	rows, err := s.db.Query(`select key,value from options`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// ---------- 批量结算 ----------

// Settle 是一条结算记录：写日志 + 扣令牌 + 扣用户。
type Settle struct {
	Log     LogRecord
	UserID  int64
	TokenID int64
	Cost    int64
}

// BatchSettle 在一个事务里写日志并扣额度。
func (s *Store) BatchSettle(items []Settle) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	logStmt, err := tx.Prepare(`insert into logs(request_id,user_id,username,token_id,token_name,channel_id,
		channel_name,model,endpoint,"group",prompt_tokens,completion_tokens,cache_read_tokens,
		cache_write_tokens,image_count,cost,is_stream,first_token_ms,duration_ms,status,error,ip,user_agent,created_at)
		values(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer logStmt.Close()

	tokStmt, err := tx.Prepare(`update tokens set used_quota=used_quota+?, last_used_at=? where id=?`)
	if err != nil {
		return err
	}
	defer tokStmt.Close()

	usrStmt, err := tx.Prepare(`update users set balance=balance-?, used_balance=used_balance+?, request_count=request_count+1 where id=?`)
	if err != nil {
		return err
	}
	defer usrStmt.Close()

	now := time.Now().Unix()
	for _, it := range items {
		l := it.Log
		created := l.CreatedAt
		if created == 0 {
			created = now
		}
		if _, err := logStmt.Exec(l.RequestID, l.UserID, l.Username, l.TokenID, l.TokenName, l.ChannelID,
			l.ChannelName, l.Model, l.Endpoint, l.Group, l.PromptTokens, l.CompletionTokens, l.CacheReadTokens,
			l.CacheWriteTokens, l.ImageCount, l.Cost, l.IsStream, l.FirstTokenMS, l.DurationMS, l.Status,
			l.Error, l.IP, l.UserAgent, created); err != nil {
			return err
		}
		if it.TokenID > 0 {
			if _, err := tokStmt.Exec(it.Cost, now, it.TokenID); err != nil {
				return err
			}
		}
		if it.UserID > 0 {
			if _, err := usrStmt.Exec(it.Cost, it.Cost, it.UserID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// ---------- 通用查询 ----------

func (s *Store) GetOptions(keys ...string) (map[string]string, error) {
	if len(keys) == 0 {
		return s.AllOptions()
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",")
	rows, err := s.db.Query(`select key,value from options where key in (`+ph+`)`, toAny(keys)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *Store) SetOption(key, value string) error {
	_, err := s.w.Exec(`insert into options(key,value) values(?,?) on conflict(key) do update set value=excluded.value`, key, value)
	return err
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, v := range ss {
		out[i] = v
	}
	return out
}
