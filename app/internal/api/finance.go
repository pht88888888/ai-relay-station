package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// 财务总览：给管理员一个固定的只看页面，不再每次手工拼两站收入、站长自用、
// 三家上游余额和用户卡余额。
//
// 口径与 ops/profit-report.py 保持一致：
//   - 收入 = 新站 + 旧站 logs.cost 合计（USD，logs 里是 µ$）；
//   - 净收入 = 收入 - 站长(user_id=1)自用；
//   - 上游成本 = Bingshan 主站 / Zhenghui / Claudex 三个账号当日账单（共用 key，
//     是整账号账单，与现有利润报表同口径）；
//   - 自用成本按「同上游 key 下本站日志的 base 用量占比」分摊；
//   - 用户卡余额 = 两站普通用户余额合计 - 三家上游账号余额合计；role=10 管理员余额不计入。
//
// 上游账单按 key 查询较慢，页面默认读 15 秒服务端缓存，点「刷新」强制实时查询。

const (
	financeDateLayout = "2006-01-02"
	financeOldDBEnv   = "RELAY_FINANCE_OLD_DB"
	financeOldDBPath  = "/opt/relay/data/relay.db"
	financeAdminRole  = 10
	financeAdminUser  = 1
)

var (
	financeTZ              = time.FixedZone("CST", 8*3600)
	financeProviderOrder   = []string{"bingshan", "zhenghui", "claudex"}
	financeProviderLabels  = map[string]string{"bingshan": "Bingshan 主站", "zhenghui": "Zhenghui", "claudex": "Claudex"}
	financeProviderAllowed = map[string]bool{"bingshan": true, "zhenghui": true, "claudex": true}
	financeGroupRe         = regexp.MustCompile(`\(组(\d+)\)`)
)

type financeSiteSnapshot struct {
	Key          string  `json:"key"`
	Name         string  `json:"name"`
	Requests     int64   `json:"requests"`
	GrossRevenue float64 `json:"gross_revenue"`
	BossRevenue  float64 `json:"boss_revenue"`
	NetRevenue   float64 `json:"net_revenue"`
	UserCount    int64   `json:"user_count"`
	UserBalance  float64 `json:"user_balance"`
	AdminBalance float64 `json:"admin_balance"`
	Error        string  `json:"error,omitempty"`
}

type financeUpstreamSnapshot struct {
	Provider  string  `json:"provider"`
	Name      string  `json:"name"`
	Balance   float64 `json:"balance"`
	BalanceOK bool    `json:"balance_ok"`
	TodayCost float64 `json:"today_cost"`
	CostOK    bool    `json:"cost_ok"`
	Error     string  `json:"error,omitempty"`
	UpdatedAt int64   `json:"updated_at"`
}

type financeOverview struct {
	Date                 string                    `json:"date"`
	AsOf                 int64                     `json:"as_of"`
	Sites                []financeSiteSnapshot     `json:"sites"`
	GrossRevenue         float64                   `json:"gross_revenue"`
	BossRevenue          float64                   `json:"boss_revenue"`
	NetRevenue           float64                   `json:"net_revenue"`
	GrossCost            float64                   `json:"gross_cost"`
	SelfCost             float64                   `json:"self_cost"`
	NetCost              float64                   `json:"net_cost"`
	GrossProfit          float64                   `json:"gross_profit"`
	NetProfit            float64                   `json:"net_profit"`
	Upstreams            []financeUpstreamSnapshot `json:"upstreams"`
	UpstreamBalanceTotal float64                   `json:"upstream_balance_total"`
	UserBalanceTotal     float64                   `json:"user_balance_total"`
	AdminBalanceTotal    float64                   `json:"admin_balance_total"`
	CardBalance          float64                   `json:"card_balance"`
	Complete             bool                      `json:"complete"`
	Warnings             []string                  `json:"warnings"`
}

type financeLogRow struct {
	ChannelID   int64
	ChannelName string
	Group       string
	Model       string
	Admin       bool
	Requests    int64
	Prompt      int64
	Completion  int64
	CacheRead   int64
	CacheWrite  int64
	CostMicro   int64
}

type financeChannel struct {
	ID      int64
	Name    string
	BaseURL string
	APIKey  string
}

type financePrice struct {
	Input      float64
	Output     float64
	CacheRead  float64
	CacheWrite float64
}

type financeSiteData struct {
	Summary  financeSiteSnapshot
	Logs     []financeLogRow
	Channels map[int64]financeChannel
	Prices   map[string]financePrice
	Err      error
}

type financeBucketKey struct {
	Provider string
	APIKey   string
}

type financeBucket struct {
	Base     float64
	SelfBase float64
	GroupID  int64
	HasGroup bool
}

type financeBucketInputs struct {
	Buckets          map[financeBucketKey]*financeBucket
	ProviderBase     map[string]float64
	ProviderSelfBase map[string]float64
	UnsupportedMicro int64
	UnknownMicro     int64
}

type financeProviderResult struct {
	Provider  string
	Balance   float64
	BalanceOK bool
	Cost      float64
	CostOK    bool
	KeyCosts  map[string]float64
	KeyError  bool
	Error     string
	UpdatedAt int64
}

type financeProviderKey struct {
	ID        int64  `json:"id"`
	Key       string `json:"key"`
	KeyPrefix string `json:"key_prefix"`
	GroupID   int64  `json:"group_id"`
}

// HandleAdminFinanceOverview GET /api/admin/finance-overview?date=2026-12-25&refresh=1
func (s *Server) HandleAdminFinanceOverview(w http.ResponseWriter, r *http.Request) {
	date := strings.TrimSpace(r.URL.Query().Get("date"))
	if date == "" {
		date = time.Now().In(financeTZ).Format(financeDateLayout)
	}
	start, end, err := financeDayBounds(date)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "日期格式应为 YYYY-MM-DD")
		return
	}

	refresh := r.URL.Query().Get("refresh") == "1"
	cacheKey := "finance-overview:" + date
	if !refresh {
		if body, ok := statCacheGet(cacheKey); ok {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(body)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	out := financeCompute(ctx, s.App.Store().DB(), financeOldDB(), date, start, end)
	body, err := json.Marshal(out)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "财务数据序列化失败")
		return
	}
	if out.Complete {
		statCachePut(cacheKey, body)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(body)
}

func financeDayBounds(date string) (int64, int64, error) {
	d, err := time.ParseInLocation(financeDateLayout, date, financeTZ)
	if err != nil {
		return 0, 0, err
	}
	start := d.Unix()
	return start, start + 86400, nil
}

func financeOldDB() string {
	if p := strings.TrimSpace(os.Getenv(financeOldDBEnv)); p != "" {
		return p
	}
	return financeOldDBPath
}

func financeCompute(ctx context.Context, newDB *sql.DB, oldPath, date string, start, end int64) financeOverview {
	out := financeOverview{
		Date:      date,
		Sites:     []financeSiteSnapshot{},
		Upstreams: []financeUpstreamSnapshot{},
		Warnings:  []string{},
		Complete:  true,
	}
	newSite := financeReadSite(ctx, newDB, "new", "新站", start, end)
	oldSite := financeReadOldSite(ctx, oldPath, start, end)
	out.Sites = append(out.Sites, newSite.Summary, oldSite.Summary)

	for _, site := range out.Sites {
		out.GrossRevenue += site.GrossRevenue
		out.BossRevenue += site.BossRevenue
		out.NetRevenue += site.NetRevenue
		out.UserBalanceTotal += site.UserBalance
		out.AdminBalanceTotal += site.AdminBalance
		if site.Error != "" {
			out.Complete = false
		}
	}
	if newSite.Summary.Error != "" {
		out.Warnings = append(out.Warnings, "新站数据读取失败，收入与余额不完整")
	}
	if oldSite.Summary.Error != "" {
		out.Warnings = append(out.Warnings, "旧站数据读取失败，合并收入与余额不完整")
	}

	inputs := financeBuildBuckets([]financeSiteData{newSite, oldSite})
	if inputs.UnsupportedMicro > 0 {
		out.Complete = false
		out.Warnings = append(out.Warnings, fmt.Sprintf("有 %s 收入来自三家上游以外的渠道，未计入上游成本", financeMoney(inputs.UnsupportedMicro)))
	}
	if inputs.UnknownMicro > 0 {
		out.Complete = false
		out.Warnings = append(out.Warnings, fmt.Sprintf("有 %s 收入来自无法识别上游的日志（可能渠道已删除）", financeMoney(inputs.UnknownMicro)))
	}

	keysByProvider := map[string][]string{}
	groupHints := map[string]map[string]int64{}
	for key := range inputs.Buckets {
		if key.APIKey == "" {
			continue
		}
		keysByProvider[key.Provider] = append(keysByProvider[key.Provider], key.APIKey)
		if groupHints[key.Provider] == nil {
			groupHints[key.Provider] = map[string]int64{}
		}
		if b := inputs.Buckets[key]; b.HasGroup {
			groupHints[key.Provider][key.APIKey] = b.GroupID
		}
	}
	for provider := range keysByProvider {
		keysByProvider[provider] = financeUniqueStrings(keysByProvider[provider])
	}

	results := financeFetchProviders(ctx, date, keysByProvider, groupHints)
	byProvider := map[string]financeProviderResult{}
	failedBalances := []string{}
	failedCosts := []string{}
	now := time.Now().Unix()
	for _, res := range results {
		byProvider[res.Provider] = res
		row := financeUpstreamSnapshot{
			Provider:  res.Provider,
			Name:      financeProviderLabels[res.Provider],
			Balance:   res.Balance,
			BalanceOK: res.BalanceOK,
			TodayCost: res.Cost,
			CostOK:    res.CostOK,
			Error:     res.Error,
			UpdatedAt: res.UpdatedAt,
		}
		if row.UpdatedAt == 0 {
			row.UpdatedAt = now
		}
		out.Upstreams = append(out.Upstreams, row)
		if res.BalanceOK {
			out.UpstreamBalanceTotal += res.Balance
		} else {
			out.Complete = false
			failedBalances = append(failedBalances, row.Name)
		}
		if res.CostOK {
			out.GrossCost += res.Cost
		} else {
			out.Complete = false
			failedCosts = append(failedCosts, row.Name)
		}
	}
	if len(failedBalances) > 0 {
		out.Warnings = append(out.Warnings, "上游余额查询失败："+strings.Join(failedBalances, "、")+"，卡余额只含已查询成功的账号")
	}
	if len(failedCosts) > 0 {
		out.Warnings = append(out.Warnings, "上游当日成本查询失败："+strings.Join(failedCosts, "、")+"，利润与上游消耗不完整")
	}

	selfCost, selfIncomplete, selfWarnings := financeAllocateSelfCost(inputs, byProvider)
	out.SelfCost = selfCost
	out.Warnings = append(out.Warnings, selfWarnings...)
	if selfIncomplete {
		out.Complete = false
	}

	out.NetCost = out.GrossCost - out.SelfCost
	out.GrossProfit = out.GrossRevenue - out.GrossCost
	out.NetProfit = out.NetRevenue - out.NetCost
	out.CardBalance = out.UserBalanceTotal - out.UpstreamBalanceTotal
	out.AsOf = time.Now().Unix()
	if out.Sites == nil {
		out.Sites = []financeSiteSnapshot{}
	}
	if out.Upstreams == nil {
		out.Upstreams = []financeUpstreamSnapshot{}
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	return out
}

func financeReadOldSite(ctx context.Context, path string, start, end int64) financeSiteData {
	data := financeSiteData{
		Summary:  financeSiteSnapshot{Key: "old", Name: "旧站"},
		Channels: map[int64]financeChannel{},
		Prices:   map[string]financePrice{},
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		data.Summary.Error = "旧站数据读取失败"
		data.Err = err
		return data
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	if err := db.PingContext(ctx); err != nil {
		data.Summary.Error = "旧站数据读取失败"
		data.Err = err
		return data
	}
	return financeReadSite(ctx, db, "old", "旧站", start, end)
}

func financeReadSite(ctx context.Context, db *sql.DB, key, name string, start, end int64) financeSiteData {
	data := financeSiteData{
		Summary:  financeSiteSnapshot{Key: key, Name: name},
		Channels: map[int64]financeChannel{},
		Prices:   map[string]financePrice{},
	}
	logs, err := financeLoadLogs(ctx, db, start, end)
	if err != nil {
		data.Summary.Error = name + "数据读取失败"
		data.Err = err
		return data
	}
	channels, err := financeLoadChannels(ctx, db)
	if err != nil {
		data.Summary.Error = name + "数据读取失败"
		data.Err = err
		return data
	}
	prices, err := financeLoadPrices(ctx, db)
	if err != nil {
		data.Summary.Error = name + "数据读取失败"
		data.Err = err
		return data
	}
	data.Logs = logs
	data.Channels = channels
	data.Prices = prices

	var grossMicro, bossMicro, requests int64
	for _, row := range logs {
		grossMicro += row.CostMicro
		if row.Admin {
			bossMicro += row.CostMicro
		}
		requests += row.Requests
	}
	data.Summary.Requests = requests
	data.Summary.GrossRevenue = float64(grossMicro) / 1e6
	data.Summary.BossRevenue = float64(bossMicro) / 1e6
	data.Summary.NetRevenue = data.Summary.GrossRevenue - data.Summary.BossRevenue

	var userCount, userMicro, adminMicro int64
	if err := db.QueryRowContext(ctx, `
		select
			coalesce(sum(case when role=? then 0 else 1 end), 0),
			coalesce(sum(case when role=? then 0 else balance end), 0),
			coalesce(sum(case when role=? then balance else 0 end), 0)
		from users`, financeAdminRole, financeAdminRole, financeAdminRole,
	).Scan(&userCount, &userMicro, &adminMicro); err != nil {
		data.Summary.Error = name + "数据读取失败"
		data.Err = err
		return data
	}
	data.Summary.UserCount = userCount
	data.Summary.UserBalance = float64(userMicro) / 1e6
	data.Summary.AdminBalance = float64(adminMicro) / 1e6
	return data
}

func financeLoadLogs(ctx context.Context, db *sql.DB, start, end int64) ([]financeLogRow, error) {
	rows, err := db.QueryContext(ctx, `
		select
			coalesce(channel_id, 0),
			coalesce(channel_name, ''),
			coalesce("group", ''),
			coalesce(model, ''),
			case when user_id=? then 1 else 0 end,
			count(*),
			coalesce(sum(prompt_tokens), 0),
			coalesce(sum(completion_tokens), 0),
			coalesce(sum(cache_read_tokens), 0),
			coalesce(sum(cache_write_tokens), 0),
			coalesce(sum(cost), 0)
		from logs
		where created_at >= ? and created_at < ?
		group by 1, 2, 3, 4, 5`, financeAdminUser, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]financeLogRow, 0, 128)
	for rows.Next() {
		var r financeLogRow
		var admin int
		if err := rows.Scan(&r.ChannelID, &r.ChannelName, &r.Group, &r.Model, &admin,
			&r.Requests, &r.Prompt, &r.Completion, &r.CacheRead, &r.CacheWrite, &r.CostMicro); err != nil {
			return nil, err
		}
		r.Admin = admin == 1
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func financeLoadChannels(ctx context.Context, db *sql.DB) (map[int64]financeChannel, error) {
	rows, err := db.QueryContext(ctx, `select id, coalesce(name, ''), coalesce(base_url, ''), coalesce(api_key, '') from channels`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]financeChannel{}
	for rows.Next() {
		var c financeChannel
		if err := rows.Scan(&c.ID, &c.Name, &c.BaseURL, &c.APIKey); err != nil {
			return nil, err
		}
		out[c.ID] = c
	}
	return out, rows.Err()
}

func financeLoadPrices(ctx context.Context, db *sql.DB) (map[string]financePrice, error) {
	rows, err := db.QueryContext(ctx, `select name, coalesce(input_price,0), coalesce(output_price,0), coalesce(cache_read_price,0), coalesce(cache_write_price,0) from models`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]financePrice{}
	for rows.Next() {
		var name string
		var p financePrice
		if err := rows.Scan(&name, &p.Input, &p.Output, &p.CacheRead, &p.CacheWrite); err != nil {
			return nil, err
		}
		out[name] = p
	}
	return out, rows.Err()
}

func financeBuildBuckets(sites []financeSiteData) financeBucketInputs {
	in := financeBucketInputs{
		Buckets:          map[financeBucketKey]*financeBucket{},
		ProviderBase:     map[string]float64{},
		ProviderSelfBase: map[string]float64{},
	}
	for _, site := range sites {
		for _, row := range site.Logs {
			ch, hasChannel := site.Channels[row.ChannelID]
			provider := ""
			if hasChannel {
				provider = financeProviderOf(ch.BaseURL, ch.Name)
			} else {
				provider = financeProviderOf("", row.ChannelName)
			}
			if provider == "" {
				if row.CostMicro > 0 {
					in.UnknownMicro += row.CostMicro
				}
				continue
			}
			if !financeProviderAllowed[provider] {
				if row.CostMicro > 0 {
					in.UnsupportedMicro += row.CostMicro
				}
				continue
			}

			price, hasPrice := site.Prices[row.Model]
			base := financeLogBaseUSD(row, price, hasPrice)
			selfBase := 0.0
			if row.Admin {
				selfBase = base
			}
			in.ProviderBase[provider] += base
			in.ProviderSelfBase[provider] += selfBase

			apiKey := ""
			groupName := row.ChannelName
			if hasChannel {
				apiKey = ch.APIKey
				groupName = ch.Name
			}
			kb := financeBucketKey{Provider: provider, APIKey: apiKey}
			bucket := in.Buckets[kb]
			if bucket == nil {
				bucket = &financeBucket{}
				in.Buckets[kb] = bucket
			}
			bucket.Base += base
			bucket.SelfBase += selfBase
			if gid, ok := financeGroupIDFromName(groupName); ok && !bucket.HasGroup {
				bucket.GroupID = gid
				bucket.HasGroup = true
			}
		}
	}
	return in
}

func financeProviderOf(baseURL, channelName string) string {
	base := strings.ToLower(baseURL)
	if strings.Contains(base, "nb.vip.bingshan") {
		return "bingshan_vip"
	}
	if strings.Contains(base, "bingshan") {
		return "bingshan"
	}
	if strings.Contains(base, "claudex") {
		return "claudex"
	}
	if strings.Contains(base, "zhenghui") {
		return "zhenghui"
	}
	if strings.Contains(base, "niucodes") {
		return "niucodes"
	}
	if strings.Contains(base, "claudecodes") {
		return "claudecodes"
	}
	name := strings.ToLower(channelName)
	switch {
	case strings.HasPrefix(name, "bingshan"), strings.Contains(name, "·bingshan"):
		return "bingshan"
	case strings.HasPrefix(name, "claudex"):
		return "claudex"
	case strings.HasPrefix(name, "zhenghui"):
		return "zhenghui"
	case strings.HasPrefix(name, "niucodes"):
		return "niucodes"
	case strings.HasPrefix(name, "claudecodes"):
		return "claudecodes"
	}
	return ""
}

func financeGroupIDFromName(name string) (int64, bool) {
	m := financeGroupRe.FindStringSubmatch(name)
	if len(m) != 2 {
		return 0, false
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func financeLogBaseUSD(row financeLogRow, price financePrice, hasPrice bool) float64 {
	if hasPrice {
		uncached := row.Prompt - row.CacheRead
		if uncached < 0 {
			uncached = 0
		}
		base := (float64(uncached)*price.Input +
			float64(row.Completion)*price.Output +
			float64(row.CacheRead)*price.CacheRead +
			float64(row.CacheWrite)*price.CacheWrite) / 1e6
		if base > 0 {
			return base
		}
	}
	// 模型价格缺失（或整个分组的单价为 0）时退回实付金额，至少让同 key 的分摊有相对权重。
	return float64(row.CostMicro) / 1e6
}

func financeFetchProviders(ctx context.Context, date string, keysByProvider map[string][]string, groupHints map[string]map[string]int64) []financeProviderResult {
	creds, err := loadUpstreamCreds()
	if err != nil {
		out := make([]financeProviderResult, 0, len(financeProviderOrder))
		for _, provider := range financeProviderOrder {
			out = append(out, financeProviderResult{
				Provider:  provider,
				Error:     "读取上游凭据失败",
				UpdatedAt: time.Now().Unix(),
			})
		}
		return out
	}
	out := make([]financeProviderResult, len(financeProviderOrder))
	var wg sync.WaitGroup
	for i, provider := range financeProviderOrder {
		c, ok := creds[provider]
		if !ok {
			out[i] = financeProviderResult{
				Provider:  provider,
				Error:     "凭据文件里没有这家",
				UpdatedAt: time.Now().Unix(),
			}
			continue
		}
		wg.Add(1)
		go func(i int, provider string, c upstreamCred) {
			defer wg.Done()
			out[i] = financeFetchProvider(ctx, provider, c, date, keysByProvider[provider], groupHints[provider])
		}(i, provider, c)
	}
	wg.Wait()
	return out
}

func financeFetchProvider(ctx context.Context, provider string, c upstreamCred, date string, keys []string, hints map[string]int64) financeProviderResult {
	res := financeProviderResult{
		Provider:  provider,
		KeyCosts:  map[string]float64{},
		UpdatedAt: time.Now().Unix(),
	}
	base := strings.TrimRight(c.Base, "/")
	email := c.Email
	if email == "" {
		email = c.Username
	}
	body := map[string]any{"username": email, "email": email, "password": c.Password}

	token := ""
	var err error
	switch provider {
	case "bingshan":
		token, err = upstreamLogin(ctx, base+"/ext/jiuling/v1/auth/token", body)
	case "claudex":
		token, err = claudexWebAccessToken(ctx, false)
	default:
		token, err = upstreamLogin(ctx, base+"/api/v1/auth/login", body)
	}
	if err != nil {
		res.Error = "登录失败：" + err.Error()
		res.UpdatedAt = time.Now().Unix()
		return res
	}

	meURL := base + "/api/v1/auth/me"
	if provider == "bingshan" {
		meURL = base + "/ext/jiuling/v1/me"
	}
	balance, balErr := upstreamMe(ctx, meURL, token)
	if balErr != nil && provider == "claudex" {
		// 网页 token 可能被提前吊销；强制刷新后重试一次。
		if tok2, rerr := claudexWebAccessToken(ctx, true); rerr == nil {
			token = tok2
			balance, balErr = upstreamMe(ctx, meURL, token)
		}
	}
	if balErr != nil {
		res.Error = "余额查询失败：" + balErr.Error()
	} else {
		res.Balance = balance
		res.BalanceOK = true
	}

	cost, costErr := financeUsageCost(ctx, provider, base, token, date, "")
	if costErr != nil {
		if res.Error != "" {
			res.Error += "；"
		}
		res.Error += "当日成本查询失败：" + costErr.Error()
	} else {
		res.Cost = cost
		res.CostOK = true
	}

	if len(keys) > 0 {
		items, keyErr := financeFetchKeys(ctx, provider, base, token)
		if keyErr != nil {
			res.KeyError = true
		} else {
			idx := financeKeyIndexFor(items)
			cache := map[int64]float64{}
			failedIDs := map[int64]bool{}
			for _, apiKey := range keys {
				kid, ok := financeResolveKeyID(apiKey, hints[apiKey], idx)
				if !ok {
					res.KeyError = true
					continue
				}
				if cost, ok := cache[kid]; ok {
					res.KeyCosts[apiKey] = cost
					continue
				}
				if failedIDs[kid] {
					continue
				}
				cost, err := financeUsageCost(ctx, provider, base, token, date, strconv.FormatInt(kid, 10))
				if err != nil {
					res.KeyError = true
					failedIDs[kid] = true
					continue
				}
				cache[kid] = cost
				res.KeyCosts[apiKey] = cost
			}
		}
	}
	res.UpdatedAt = time.Now().Unix()
	return res
}

func financeFetchKeys(ctx context.Context, provider, base, token string) ([]financeProviderKey, error) {
	path := "/api/v1/keys?page_size=100"
	if provider == "bingshan" {
		path = "/ext/jiuling/v1/keys?page_size=100"
	}
	data, err := financeGetData(ctx, token, base+path)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []financeProviderKey `json:"items"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("API key 列表解析失败")
	}
	return out.Items, nil
}

type financeKeyIndex struct {
	Plain   map[string]int64
	Prefix  map[string]int64
	ByGroup map[int64][]int64
}

// financeKeyIndexFor 将上游 key 列表索引化；不打印 key，只用于匹配。
func financeKeyIndexFor(items []financeProviderKey) financeKeyIndex {
	idx := financeKeyIndex{
		Plain:   map[string]int64{},
		Prefix:  map[string]int64{},
		ByGroup: map[int64][]int64{},
	}
	for _, it := range items {
		if it.ID == 0 {
			continue
		}
		if it.Key != "" {
			if _, ok := idx.Plain[it.Key]; !ok {
				idx.Plain[it.Key] = it.ID
			}
		}
		if it.KeyPrefix != "" {
			if _, ok := idx.Prefix[it.KeyPrefix]; !ok {
				idx.Prefix[it.KeyPrefix] = it.ID
			}
		}
		if it.GroupID > 0 {
			idx.ByGroup[it.GroupID] = append(idx.ByGroup[it.GroupID], it.ID)
		}
	}
	return idx
}

func financeResolveKeyID(apiKey string, groupHint int64, idx financeKeyIndex) (int64, bool) {
	if id := idx.Plain[apiKey]; id != 0 {
		return id, true
	}
	if len(apiKey) >= 8 {
		if id := idx.Prefix[apiKey[:8]]; id != 0 {
			return id, true
		}
	}
	if groupHint > 0 {
		if ids := idx.ByGroup[groupHint]; len(ids) == 1 {
			return ids[0], true
		}
	}
	return 0, false
}

func financeAllocateSelfCost(inputs financeBucketInputs, results map[string]financeProviderResult) (float64, bool, []string) {
	selfCost := 0.0
	incomplete := false
	warnings := []string{}
	for _, provider := range financeProviderOrder {
		res, ok := results[provider]
		var failedBase, failedSelfBase float64
		for key, bucket := range inputs.Buckets {
			if key.Provider != provider {
				continue
			}
			kc, found := res.KeyCosts[key.APIKey]
			if key.APIKey == "" || !ok || !found {
				failedBase += bucket.Base
				failedSelfBase += bucket.SelfBase
				continue
			}
			if bucket.Base > 0 {
				selfCost += kc * bucket.SelfBase / bucket.Base
			}
		}
		if failedSelfBase > 0 {
			incomplete = true
			if denom := inputs.ProviderBase[provider]; denom > 0 && ok {
				selfCost += res.Cost * (failedSelfBase / denom)
			}
			warnings = append(warnings, financeProviderLabels[provider]+"部分渠道 key 未匹配，自用成本为估算值")
		}
	}
	return selfCost, incomplete, warnings
}

func financeUsageCost(ctx context.Context, provider, base, token, date, keyID string) (float64, error) {
	prefix := "/api/v1"
	if provider == "bingshan" {
		prefix = "/ext/jiuling/v1"
	}
	q := url.Values{}
	q.Set("start_date", date)
	q.Set("end_date", date)
	q.Set("timezone", "Asia/Shanghai")
	if keyID != "" {
		q.Set("api_key_id", keyID)
	}
	data, err := financeGetData(ctx, token, base+prefix+"/usage/stats?"+q.Encode())
	if err != nil {
		return 0, err
	}
	var out struct {
		TotalActualCost float64 `json:"total_actual_cost"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return 0, fmt.Errorf("用量账单解析失败")
	}
	return out.TotalActualCost, nil
}

func financeGetData(ctx context.Context, token, rawURL string) (json.RawMessage, error) {
	raw, status, err := doUpstreamRequest(ctx, token, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	var env struct {
		Code    *int            `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("上游响应解析失败（HTTP %d）", status)
	}
	if status/100 != 2 || (env.Code != nil && *env.Code != 0) {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", status)
		}
		return nil, fmt.Errorf("上游返回错误：%s", msg)
	}
	return env.Data, nil
}

func financeUniqueStrings(in []string) []string {
	if len(in) < 2 {
		return in
	}
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func financeMoney(micro int64) string {
	return fmt.Sprintf("$%.4f", float64(micro)/1e6)
}
