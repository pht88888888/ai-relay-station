package store

// 金额单位统一为微美元 µ$（1 USD = 1,000,000 µ$）。

type User struct {
	ID            int64  `json:"id"`
	Username      string `json:"username"`
	Password      string `json:"-"`
	DisplayName   string `json:"display_name"`
	Email         string `json:"email"`
	Role          int    `json:"role"`
	Status        int    `json:"status"`
	Balance       int64  `json:"balance"`      // µ$
	UsedBalance   int64  `json:"used_balance"` // µ$
	Group         string `json:"group"`
	BlockedModels string `json:"blocked_models"` // 账号级禁止模型，逗号分隔；gpt-* 表示前缀匹配
	AffCode       string `json:"aff_code"`
	InviterID     int64  `json:"inviter_id"`
	RequestCount  int64  `json:"request_count"`
	CreatedAt     int64  `json:"created_at"`
	LastLoginAt   int64  `json:"last_login_at"`
}

const (
	RoleUser  = 1
	RoleAdmin = 10

	UserStatusEnabled  = 1
	UserStatusDisabled = 2
)

func (u *User) IsAdmin() bool { return u.Role >= RoleAdmin }

type Token struct {
	ID          int64  `json:"id"`
	UserID      int64  `json:"user_id"`
	Key         string `json:"-"`
	Name        string `json:"name"`
	Status      int    `json:"status"`
	Quota       int64  `json:"quota"`      // µ$
	UsedQuota   int64  `json:"used_quota"` // µ$
	Unlimited   bool   `json:"unlimited"`
	Group       string `json:"group"`
	ModelLimits string `json:"model_limits"`
	AllowIPs    string `json:"allow_ips"`
	ExpiresAt   int64  `json:"expires_at"`
	CreatedAt   int64  `json:"created_at"`
	LastUsedAt  int64  `json:"last_used_at"`
	// 非数据库字段，鉴权时填充
	MaskedKey string `json:"masked_key,omitempty"`
	username  string
	userGroup string
}

const (
	TokenStatusEnabled  = 1
	TokenStatusDisabled = 2
	TokenStatusExpired  = 3
	TokenStatusExhaust  = 4
)

// Username / UserGroup 由快照填充，避免鉴权时二次查用户。
func (t *Token) SetUserInfo(username, group string) { t.username, t.userGroup = username, group }
func (t *Token) Username() string                   { return t.username }
func (t *Token) UserGroup() string                  { return t.userGroup }

type Group struct {
	Name        string  `json:"name"`
	DisplayName string  `json:"display_name"`
	Ratio       float64 `json:"ratio"`
	Listable    bool    `json:"listable"`
	// Category 是所属分类的标识，空串表示未分类。
	Category string `json:"category"`
	// RPMLimit 是该分组每分钟允许的请求数，0 表示不限制。
	RPMLimit int `json:"rpm_limit"`
	// MaxContextTokens 是该分组单次请求上下文 token 上限（估算），0 表示不限制。
	MaxContextTokens int `json:"max_context_tokens"`
}

// GroupCategory 是分组的一级分类，供模型广场与分组选择器分组展示。
type GroupCategory struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
	Sort        int64  `json:"sort"`
}

type Channel struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	BaseURL      string   `json:"base_url"`
	APIKey       string   `json:"-"`
	Models       string   `json:"models"`
	Group        string   `json:"group"`
	Priority     int      `json:"priority"`
	Weight       int      `json:"weight"`
	Status       int      `json:"status"`
	Setting      string   `json:"setting"`
	ModelMapping string   `json:"model_mapping"`
	Tag          string   `json:"tag"`
	Balance      *float64 `json:"balance"`
	CreatedAt    int64    `json:"created_at"`
}

const (
	ChannelStatusEnabled  = 1
	ChannelStatusDisabled = 2
)

type Tier struct {
	Min        int64   `json:"min"`
	Max        int64   `json:"max"`
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
	PerRequest float64 `json:"per_request"` // 该档的按次价（图片/固定价模型）
}

type Model struct {
	Name            string  `json:"name"`
	InputPrice      float64 `json:"input_price"`
	OutputPrice     float64 `json:"output_price"`
	CacheReadPrice  float64 `json:"cache_read_price"`
	CacheWritePrice float64 `json:"cache_write_price"`
	PerRequestPrice float64 `json:"per_request_price"`
	Tiers           string  `json:"tiers"`
	TimeTiers       string  `json:"time_tiers"`
	DisplayName     string  `json:"display_name"`
	Description     string  `json:"description"`
	Kind            string  `json:"kind"` // chat=对话模型；tool=OCR/TTS/ASR/搜索等工具能力
	Enabled         int     `json:"enabled"`
}

// TimeTier 是峰谷时段定价：命中的时段按 multiplier 乘一次。
// Weekdays 用 ISO 编号 1=周一 … 7=周日；Start/End 为 "HH:MM"，左闭右开。
type TimeTier struct {
	Weekdays   []int   `json:"weekdays"`
	Start      string  `json:"start"`
	End        string  `json:"end"`
	Multiplier float64 `json:"multiplier"`
}

type Redemption struct {
	ID         int64  `json:"id"`
	Key        string `json:"key"`
	Name       string `json:"name"`
	Amount     int64  `json:"amount"` // µ$
	Status     int    `json:"status"`
	CreatedBy  int64  `json:"created_by"`
	UsedBy     int64  `json:"used_by"`
	CreatedAt  int64  `json:"created_at"`
	RedeemedAt int64  `json:"redeemed_at"`
	ExpiresAt  int64  `json:"expires_at"`
}

const (
	RedeemStatusAvailable = 1
	RedeemStatusDisabled  = 2
	RedeemStatusUsed      = 3
)

type LogRecord struct {
	ID               int64  `json:"id"`
	RequestID        string `json:"request_id"`
	UserID           int64  `json:"user_id"`
	Username         string `json:"username"`
	TokenID          int64  `json:"token_id"`
	TokenName        string `json:"token_name"`
	ChannelID        int64  `json:"channel_id"`
	ChannelName      string `json:"channel_name"`
	Model            string `json:"model"`
	Endpoint         string `json:"endpoint"`
	Group            string `json:"group"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	ImageCount       int64  `json:"image_count"`
	Cost             int64  `json:"cost"` // µ$
	IsStream         int    `json:"is_stream"`
	FirstTokenMS     int64  `json:"first_token_ms"`
	DurationMS       int64  `json:"duration_ms"`
	Status           int    `json:"status"`
	Error            string `json:"error"`
	IP               string `json:"ip"`
	UserAgent        string `json:"user_agent"`
	CreatedAt        int64  `json:"created_at"`
}

const (
	LogStatusSuccess = 1
	LogStatusError   = 2
)
