package app

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"relay/internal/store"
)

// 渠道的可解析配置，对应 channels.setting JSON。
type ChannelSetting struct {
	Proxy    string `json:"proxy"`
	H2Shards int    `json:"http2_connection_shards"`
	// Protocol 非空时指定上游协议：responses 表示该渠道走 /v1/responses
	//（ChatGPT-Pro 这类原生 Responses 的账号池，走 chat 会被转协议丢掉缓存 key）。
	Protocol       string `json:"protocol"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	// FirstContentSeconds 是「上游多久没吐正文就换渠道」的时限（0=用全局默认）。
	FirstContentSeconds int    `json:"first_content_timeout_seconds,omitempty"`
	DisableThinking     bool   `json:"disable_thinking_filter"`
	SystemRoleAlias     string `json:"system_role_alias"`
	ReasoningDefault    string `json:"reasoning_effort_default"`
	// CacheKey 控制是否自动补 prompt_cache_key：空=自动，off/false/0=关闭。
	CacheKey string `json:"cache_key"`
	// MaxImages 单请求最多带几张图（0=不限）。上游有硬上限的渠道设一下，
	// 超了会把最早的图丢掉，避免整条请求被 400。
	MaxImages int `json:"max_images,omitempty"`
	// ForceStream 让非流式客户端也取上游流式响应，再在网关聚合成非流式。
	// 某些上游（如 ZG 的 Gemini）只有流式请求才返回正确的 usage/cache 计费。
	ForceStream bool `json:"force_stream"`
}

type ChannelRuntime struct {
	Ch       *store.Channel
	ModelSet map[string]bool
	GroupSet map[string]bool
	Setting  ChannelSetting
	BaseURL  string
	Weight   int
	Priority int
	// 熔断状态（跨快照保留，放在 App 里）
}

type ModelRuntime struct {
	*store.Model
	Tiers     []store.Tier
	TimeTiers []timeTierParsed
}

// timeTierParsed 预解析过的峰谷时段，避免热路径反复解析字符串。
type timeTierParsed struct {
	weekdays   [8]bool // 索引 1..7
	startMin   int
	endMin     int
	multiplier float64
}

type Snapshot struct {
	Users       map[int64]*store.User
	Tokens      map[string]*store.Token // key -> token
	TokensByID  map[int64]*store.Token
	Channels    []*ChannelRuntime
	ChannelByID map[int64]*ChannelRuntime
	Models      map[string]*ModelRuntime
	Groups      map[string]*store.Group
	Categories  []store.GroupCategory
	Options     map[string]string
	LoadedAt    time.Time
}

// 每个分组+模型下的候选渠道，按 priority 降序预先分好桶。
type RouteKey struct {
	Group string
	Model string
}

type App struct {
	store *store.Store

	snap atomic.Pointer[Snapshot]

	mu       sync.RWMutex
	balances map[int64]*atomic.Int64 // userID -> µ$
	quotas   map[int64]*atomic.Int64 // tokenID -> 剩余 µ$

	settleCh chan store.Settle
	flushMu  sync.Mutex

	coolMu     sync.Mutex
	cooldown   map[int64]*coolState // channelID -> 熔断/冷却状态
	failStreak sync.Map             // channelID -> *atomic.Int32

	version  atomic.Int64
	reloadMu sync.Mutex
}

const settleBufSize = 8192

// probeLease 是一次半开探测的租约时长（变量便于测试压缩）。
var probeLease = 60 * time.Second

// coolState 是单条渠道的熔断状态。
type coolState struct {
	until      time.Time // 冷却到期时间；到期后进入「半开」待探测
	probing    bool      // 半开探测已有一个请求在试
	probeAt    time.Time // 探活开始时间；超过 probeLease 没结果就允许换一个请求探
	needsProbe bool      // 到期后需要先探活一次才恢复
}

func New(st *store.Store) *App {
	a := &App{
		store:    st,
		settleCh: make(chan store.Settle, settleBufSize),
		cooldown: map[int64]*coolState{},
	}
	return a
}

func (a *App) Store() *store.Store { return a.store }
func (a *App) Snap() *Snapshot     { return a.snap.Load() }
func (a *App) Version() int64      { return a.version.Load() }
func (a *App) BumpVersion()        { a.version.Add(1) }

// Reload 重新加载全部配置并重建内存余额。
// 先 flush 结算队列，保证 DB 里的余额是最新的，避免用旧值覆盖内存扣减。
func (a *App) Reload() error {
	a.reloadMu.Lock()
	defer a.reloadMu.Unlock()

	if err := a.Flush(); err != nil {
		return err
	}

	users, err := a.store.AllUsers()
	if err != nil {
		return err
	}
	tokens, err := a.store.AllTokens()
	if err != nil {
		return err
	}
	channels, err := a.store.AllChannels()
	if err != nil {
		return err
	}
	models, err := a.store.AllModels()
	if err != nil {
		return err
	}
	groups, err := a.store.AllGroups()
	if err != nil {
		return err
	}
	categories, err := a.store.AllGroupCategories()
	if err != nil {
		return err
	}
	options, err := a.store.AllOptions()
	if err != nil {
		return err
	}

	s := &Snapshot{
		Users:       make(map[int64]*store.User, len(users)),
		Tokens:      make(map[string]*store.Token, len(tokens)),
		TokensByID:  make(map[int64]*store.Token, len(tokens)),
		Models:      make(map[string]*ModelRuntime, len(models)),
		Groups:      make(map[string]*store.Group, len(groups)),
		Categories:  categories,
		Options:     options,
		LoadedAt:    time.Now(),
		ChannelByID: make(map[int64]*ChannelRuntime, len(channels)),
	}

	balances := make(map[int64]*atomic.Int64, len(users))
	quotas := make(map[int64]*atomic.Int64, len(tokens))

	for i := range users {
		u := &users[i]
		s.Users[u.ID] = u
		balances[u.ID] = newAtomic(u.Balance)
	}
	for i := range tokens {
		t := &tokens[i]
		u := s.Users[t.UserID]
		if u != nil {
			t.SetUserInfo(u.Username, u.Group)
		}
		s.Tokens[t.Key] = t
		s.TokensByID[t.ID] = t
		quotas[t.ID] = newAtomic(t.Quota)
	}
	for i := range models {
		m := &models[i]
		mr := &ModelRuntime{Model: m}
		if m.Tiers != "" {
			_ = json.Unmarshal([]byte(m.Tiers), &mr.Tiers)
			sortTiers(mr.Tiers)
		}
		if m.TimeTiers != "" {
			var raw []store.TimeTier
			if err := json.Unmarshal([]byte(m.TimeTiers), &raw); err == nil {
				mr.TimeTiers = parseTimeTiers(raw)
			}
		}
		s.Models[m.Name] = mr
	}
	for i := range groups {
		g := &groups[i]
		s.Groups[g.Name] = g
	}
	for i := range channels {
		c := &channels[i]
		cr := &ChannelRuntime{
			Ch:       c,
			ModelSet: splitSet(c.Models),
			GroupSet: splitSet(c.Group),
			BaseURL:  strings.TrimRight(c.BaseURL, "/"),
			Weight:   c.Weight,
			Priority: c.Priority,
		}
		if cr.Weight <= 0 {
			cr.Weight = 1
		}
		if c.Setting != "" {
			_ = json.Unmarshal([]byte(c.Setting), &cr.Setting)
		}
		s.Channels = append(s.Channels, cr)
		s.ChannelByID[c.ID] = cr
	}

	a.snap.Store(s)
	a.mu.Lock()
	a.balances = balances
	a.quotas = quotas
	a.mu.Unlock()
	a.version.Add(1)
	return nil
}

// Balance 返回用户当前余额（µ$）。
func (a *App) Balance(userID int64) (int64, bool) {
	a.mu.RLock()
	p := a.balances[userID]
	a.mu.RUnlock()
	if p == nil {
		return 0, false
	}
	return p.Load(), true
}

// Quota 返回令牌剩余额度（µ$）。
func (a *App) Quota(tokenID int64) (int64, bool) {
	a.mu.RLock()
	p := a.quotas[tokenID]
	a.mu.RUnlock()
	if p == nil {
		return 0, false
	}
	return p.Load(), true
}

func (a *App) setBalance(userID, v int64) {
	a.mu.RLock()
	p := a.balances[userID]
	a.mu.RUnlock()
	if p != nil {
		p.Store(v)
	}
}

func (a *App) setQuota(tokenID, v int64) {
	a.mu.RLock()
	p := a.quotas[tokenID]
	a.mu.RUnlock()
	if p != nil {
		p.Store(v)
	}
}

// ---------- 结算 ----------

// Settle 扣减内存额度并入队落库；用户在调用前已通过余额检查。
func (a *App) Settle(item store.Settle) {
	now := time.Now().Unix()
	if item.Log.CreatedAt == 0 {
		item.Log.CreatedAt = now
	}
	if item.UserID > 0 {
		a.mu.RLock()
		if p := a.balances[item.UserID]; p != nil {
			p.Add(-item.Cost)
		}
		a.mu.RUnlock()
	}
	if item.TokenID > 0 {
		a.mu.RLock()
		if p := a.quotas[item.TokenID]; p != nil {
			p.Add(-item.Cost)
		}
		a.mu.RUnlock()
	}
	select {
	case a.settleCh <- item:
	default:
		// 队列满：宁可丢日志也不能卡住请求，直接同步写一次
		a.flushMu.Lock()
		_ = a.store.BatchSettle([]store.Settle{item})
		a.flushMu.Unlock()
	}
}

func (a *App) Flush() error {
	a.flushMu.Lock()
	defer a.flushMu.Unlock()
	var batch []store.Settle
	for {
		select {
		case it := <-a.settleCh:
			batch = append(batch, it)
			if len(batch) >= 500 {
				if err := a.store.BatchSettle(batch); err != nil {
					return err
				}
				batch = batch[:0]
			}
		default:
			if len(batch) > 0 {
				if err := a.store.BatchSettle(batch); err != nil {
					return err
				}
			}
			return nil
		}
	}
}

// RunFlusher 周期性把结算队列刷进数据库。
func (a *App) RunFlusher(stop <-chan struct{}) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stop:
			_ = a.Flush()
			return
		case <-t.C:
			_ = a.Flush()
		}
	}
}

// ---------- 熔断 ----------

// InCooldown 判断渠道当前是否不可用。
//
// 冷却到期后不是立刻全面放量，而是进入半开：只放一个请求去探活，
// 其余请求继续视为冷却中，等探测结果决定恢复还是继续冷却。
func (a *App) InCooldown(channelID int64) bool {
	a.coolMu.Lock()
	defer a.coolMu.Unlock()
	st, ok := a.cooldown[channelID]
	if !ok {
		return false
	}
	now := time.Now()
	if now.Before(st.until) {
		return true
	}
	if !st.needsProbe {
		return false
	}
	// 探活租约：选路时会探测多条渠道，被选中的那条未必真的发出请求，
	// 如果一直占着 probing，渠道就永远恢复不了。所以探测超过 probeLease 未出结果，允许重新认领。
	if st.probing && now.Sub(st.probeAt) < probeLease {
		return true
	}
	st.probing = true
	st.probeAt = now
	return false
}

// CooldownChannels 返回当前处于熔断中的渠道 id（管理页展示用）。
func (a *App) CooldownChannels() []int64 {
	now := time.Now()
	a.coolMu.Lock()
	defer a.coolMu.Unlock()
	out := make([]int64, 0, len(a.cooldown))
	for id, st := range a.cooldown {
		if now.Before(st.until) || st.probing {
			out = append(out, id)
		}
	}
	return out
}

// CooldownRemaining 返回渠道剩余冷却秒数（0 表示不在冷却）。
func (a *App) CooldownRemaining(channelID int64) int64 {
	a.coolMu.Lock()
	defer a.coolMu.Unlock()
	st, ok := a.cooldown[channelID]
	if !ok {
		return 0
	}
	d := time.Until(st.until)
	if d <= 0 {
		return 0
	}
	return int64(d.Seconds()) + 1
}

// MarkFailure 记一次渠道失败：连续 3 次就冷却 60 秒并标记需要半开探测。
func (a *App) MarkFailure(channelID int64) {
	p := a.streakFor(channelID)
	n := p.Add(1)
	if n >= 3 {
		a.CoolDown(channelID, 60*time.Second)
		p.Store(0)
	}
}

// MarkProbeFailure 半开探测失败：继续冷却，且仍然需要下一次探测。
func (a *App) MarkProbeFailure(channelID int64) {
	a.CoolDown(channelID, 120*time.Second)
}

// CoolDown 让渠道冷却指定时长；dur<=0 时按 60 秒处理。
func (a *App) CoolDown(channelID int64, dur time.Duration) {
	if dur <= 0 {
		dur = 60 * time.Second
	}
	a.coolMu.Lock()
	a.cooldown[channelID] = &coolState{until: time.Now().Add(dur), needsProbe: true, probeAt: time.Now()}
	a.coolMu.Unlock()
}

func (a *App) MarkSuccess(channelID int64) {
	a.streakFor(channelID).Store(0)
	a.coolMu.Lock()
	delete(a.cooldown, channelID)
	a.coolMu.Unlock()
}

func (a *App) streakFor(channelID int64) *atomic.Int32 {
	if v, ok := a.failStreak.Load(channelID); ok {
		return v.(*atomic.Int32)
	}
	p := new(atomic.Int32)
	actual, _ := a.failStreak.LoadOrStore(channelID, p)
	return actual.(*atomic.Int32)
}

// ---------- 工具 ----------

func newAtomic(v int64) *atomic.Int64 {
	p := new(atomic.Int64)
	p.Store(v)
	return p
}

func splitSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out[part] = true
		}
	}
	return out
}

func sortTiers(ts []store.Tier) {
	for i := 1; i < len(ts); i++ {
		for j := i; j > 0 && ts[j].Min < ts[j-1].Min; j-- {
			ts[j], ts[j-1] = ts[j-1], ts[j]
		}
	}
}

// OptionInt 读取整数型系统配置。
func (s *Snapshot) OptionInt(key string, def int64) int64 {
	if s == nil {
		return def
	}
	if v, ok := s.Options[key]; ok {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return n
		}
	}
	return def
}

func (s *Snapshot) Option(key, def string) string {
	if s == nil {
		return def
	}
	if v, ok := s.Options[key]; ok && v != "" {
		return v
	}
	return def
}

// parseTimeTiers 把 "HH:MM" 解析成分钟数，预计算好便于热路径比较。
func parseTimeTiers(raw []store.TimeTier) []timeTierParsed {
	out := make([]timeTierParsed, 0, len(raw))
	for _, t := range raw {
		var p timeTierParsed
		for _, d := range t.Weekdays {
			if d >= 1 && d <= 7 {
				p.weekdays[d] = true
			}
		}
		p.startMin = parseHHMM(t.Start)
		p.endMin = parseHHMM(t.End)
		if p.endMin == 0 {
			p.endMin = 24 * 60
		}
		p.multiplier = t.Multiplier
		if p.multiplier > 0 {
			out = append(out, p)
		}
	}
	return out
}

func parseHHMM(s string) int {
	if len(s) != 5 || s[2] != ':' {
		return 0
	}
	h := int(s[0]-'0')*10 + int(s[1]-'0')
	m := int(s[3]-'0')*10 + int(s[4]-'0')
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return 0
	}
	return h*60 + m
}

// TimeMultiplier 返回当前时刻命中的峰谷倍率（没命中为 1）。
func (m *ModelRuntime) TimeMultiplier(now time.Time) float64 {
	if len(m.TimeTiers) == 0 {
		return 1
	}
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	t := now.In(loc)
	wd := int(t.Weekday())
	if wd == 0 {
		wd = 7 // Go 的 0=周日 → ISO 7
	}
	cur := t.Hour()*60 + t.Minute()
	for _, p := range m.TimeTiers {
		if !p.weekdays[wd] {
			continue
		}
		if cur >= p.startMin && cur < p.endMin {
			return p.multiplier
		}
	}
	return 1
}

// ParseTimeTiersForTest 暴露给测试使用。
func ParseTimeTiersForTest(raw []store.TimeTier) []timeTierParsed { return parseTimeTiers(raw) }
