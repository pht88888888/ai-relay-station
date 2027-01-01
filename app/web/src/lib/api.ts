// 控制面 API 客户端。所有请求同源，Cookie 会话自动携带。

export interface ApiError {
  type: string
  message: string
}

export class RequestError extends Error {
  status: number
  type: string
  constructor(status: number, type: string, message: string) {
    super(message)
    this.status = status
    this.type = type
  }
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const init: RequestInit = {
    method,
    credentials: 'same-origin',
    headers: {},
  }
  if (body !== undefined) {
    ;(init.headers as Record<string, string>)['Content-Type'] = 'application/json'
    init.body = JSON.stringify(body)
  }
  let res: Response
  try {
    res = await fetch(path, init)
  } catch {
    throw new RequestError(0, 'network_error', '网络连接失败，请检查网络后重试')
  }
  const text = await res.text()
  let data: any = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = null
    }
  }
  if (!res.ok) {
    const err = data?.error
    throw new RequestError(res.status, err?.type ?? 'http_error', err?.message ?? `请求失败（${res.status}）`)
  }
  return data as T
}

const get = <T>(p: string) => request<T>('GET', p)
const post = <T>(p: string, b?: unknown) => request<T>('POST', p, b ?? {})

// ---------- 类型 ----------

export interface User {
  id: number
  username: string
  display_name: string
  email: string
  role: number
  status: number
  is_admin: boolean
  balance: number
  balance_usd: number
  used_balance: number
  group: string
  aff_code: string
  created_at: number
}

export interface Group {
  name: string
  display_name: string
  ratio: number
  /** 是否对普通用户可见（管理端可看到全部分组） */
  listable?: boolean
  /** 所属分类的标识；空串表示未分类 */
  category?: string
  /** 分组每分钟请求上限；0 表示不限制 */
  rpm_limit?: number
}

/** 分组分类：模型广场与分组选择器都按它分组展示。 */
export interface GroupCategory {
  name: string
  display_name: string
  description: string
  /** 单字符图标（emoji 或汉字），留空时用名称首字 */
  icon: string
  sort: number
  groups: Group[]
}

/** 模型广场条目：价格来自模型定价表，groups 是能路由到该模型的分组名。 */
export interface MarketModel {
  name: string
  display_name: string
  description: string
  input_price: number
  output_price: number
  cache_read_price: number
  cache_write_price: number
  per_request_price: number
  tiers: string
  enabled: boolean
  groups: string[]
  /** 今日调用次数（模型广场按它排序）。 */
  today_requests: number
  /** 今日成功次数。 */
  today_ok: number
  /** 按分组拆开的健康度：分组名 → 今日调用量 + 最近 50 次调用（新→旧）。 */
  group_stats: Record<
    string,
    { today_requests: number; today_ok: number; recent: { t: number; ok: boolean; ms: number; f: number }[] }
  >
}

export interface Token {
  id: number
  name: string
  key: string
  masked: string
  status: number
  quota: number
  remain: number
  used_quota: number
  unlimited: boolean
  group: string
  model_limits: string
  allow_ips: string
  expires_at: number
  created_at: number
  last_used_at: number
}

/** 「按密钥」视图：一把密钥在某天的用量。 */
export interface UsageKeyDay {
  day: number
  requests: number
  prompt: number
  cache_read: number
  completion: number
  cost: number
}

export interface UsageKey {
  token_id: number
  name: string
  requests: number
  prompt: number
  cache_read: number
  completion: number
  cost: number
  daily: UsageKeyDay[]
}

export interface UsageKeysResp {
  tz: number
  today: number
  since: number
  days: number
  keys: UsageKey[]
}

export interface LogRow {
  id: number
  request_id: string
  user_id: number
  username: string
  token_id: number
  token_name: string
  channel_id: number
  channel_name: string
  model: string
  endpoint: string
  group: string
  ip: string
  prompt_tokens: number
  completion_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  image_count: number
  cost: number
  cost_usd: number
  is_stream: number
  first_token_ms: number
  duration_ms: number
  status: number
  error: string
  created_at: number
}

export interface RelayStatus {
  sticky: { entries: number; hits: number; misses: number; ttl_seconds: number; hit_rate: number }
  cooldowns: { channel_id: number; remaining_seconds: number }[]
  params: {
    h2_ping_seconds: number
    h2_ping_timeout: number
    stream_idle_seconds: number
    drain_seconds: number
    retry_backoff_ms: number
    max_retry: number
  }
  channels: { channel_id: number; name: string; type: string; shards: number; cooldown_seconds: number }[]
}

export type NetProbePoint = { ts: number; loss: number; rtt: number }

export interface NetProbeSeries {
  name: string
  addr: string
  loss: number
  recent_loss: number
  rtt: number
  avg_loss: number
  avg_rtt: number
  points: NetProbePoint[]
}

export interface UpstreamBalance {
  name: string
  provider: string
  base: string
  balance: number
  error?: string
  updated_at: number
}

export interface FinanceSite {
  key: string
  name: string
  requests: number
  gross_revenue: number
  boss_revenue: number
  net_revenue: number
  user_count: number
  user_balance: number
  admin_balance: number
  error?: string
}

export interface FinanceUpstream {
  provider: string
  name: string
  balance: number
  balance_ok: boolean
  today_cost: number
  cost_ok: boolean
  error?: string
  updated_at: number
}

export interface FinanceOverview {
  date: string
  as_of: number
  sites: FinanceSite[]
  gross_revenue: number
  boss_revenue: number
  net_revenue: number
  gross_cost: number
  self_cost: number
  net_cost: number
  gross_profit: number
  net_profit: number
  upstreams: FinanceUpstream[]
  upstream_balance_total: number
  user_balance_total: number
  admin_balance_total: number
  card_balance: number
  complete: boolean
  warnings: string[]
}

export interface BingshanSession {
  configured: boolean
  email?: string
  expires_at?: number
  valid: boolean
  can_refresh: boolean
  needs_refresh: boolean
}

export interface UpstreamRechargeOptions {
  methods: { type: string; label: string; currency: string }[]
  min_amount: number
  max_amount: number
  fee_rate: number
  balance_disabled: boolean
  recharge_center: boolean
  balance_multiplier: number
}

export interface UpstreamRechargeOrder {
  order_id: number
  amount: number
  pay_amount: number
  fee_rate: number
  status: string
  payment_type: string
  out_trade_no: string
  payment_mode: string
  expires_at: string
  qr_text: string
  qr_image: string
  pay_url?: string
  provider?: string
  resume_token: string
}

export interface Channel {
  id: number
  name: string
  type: string
  base_url: string
  api_key: string
  models: string
  group: string
  priority: number
  weight: number
  status: number
  setting: string
  created_at: number
}

export interface ModelPrice {
  name: string
  display_name: string
  input_price: number
  output_price: number
  cache_read_price: number
  cache_write_price: number
  per_request_price: number
  tiers: string
  enabled: number
  kind: string // chat=对话模型；tool=OCR/TTS/ASR/搜索等工具能力
}

export interface AdminUser {
  id: number
  username: string
  display_name: string
  email: string
  role: number
  status: number
  balance: number
  balance_usd: number
  used_balance: number
  used_usd: number
  group: string
  /** 账号级禁止模型；逗号分隔，支持 gpt-* 这类结尾通配。 */
  blocked_models: string
  request_count: number
  created_at: number
  last_login_at: number
}

/** 管理员看单个用户：档案 + 今日用量（日志详情里点用户名打开）。 */
export interface AdminUserDetail extends AdminUser {
  token_count: number
  today_requests: number
  today_cost: number
  today_usd: number
  today_prompt_tokens: number
  today_completion_tokens: number
  today_tokens: number
}

export interface Redemption {
  id: number
  key: string
  amount: number
  amount_usd: number
  status: number
  used_by: number
  expires_at: number
  created_at: number
  redeemed_at: number
}

/** 浏览器时区相对 UTC 的偏移（秒，东为正）。服务端按这个分「自然日/小时」桶。 */
export function tzParam(): number {
  return -new Date().getTimezoneOffset() * 60
}

export interface StatPoint {
  t: number
  requests: number
  cost: number
  tokens: number
}

export interface StatTotals {
  requests: number
  cost: number
  tokens: number
}

export interface AnalysisTotals {
  requests: number
  failed: number
  ok: number
  prompt_tokens: number
  completion_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  tokens: number
  cost: number
  cost_per_100m: number
  avg_duration_ms: number
  avg_first_token_ms: number
  tokens_per_sec: number
  p50_ms: number
  p95_ms: number
  ok_rate: number
}

export interface AnalysisBreakdown {
  key: string
  name: string
  requests: number
  failed: number
  prompt_tokens: number
  completion_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  tokens: number
  cost: number
  cost_per_100m: number
  list_per_100m: number
  avg_duration_ms: number
  avg_first_token_ms: number
  p50_ms: number
  p95_ms: number
  tokens_per_sec: number
  ok_rate: number
  input_price: number
  output_price: number
}

export interface AnalysisDay {
  t: number
  requests: number
  failed: number
  prompt_tokens: number
  completion_tokens: number
  cache_read_tokens: number
  cost: number
  tokens: number
}

export interface LiveStats {
  scope: 'all' | 'me'
  inflight: number
  active_users: number
  rpm: number
  rpm_avg5m: number
  rpm_peak: number
  users_5m: number
  tokens_5m: number
  /** 最近 1 分钟消耗的 token（输入+输出） */
  tok_1m: number
  /** 最近 5 分钟消耗的 token 合计 / 输入 / 输出 */
  tok_5m: number
  tok_in_5m: number
  tok_out_5m: number
  series: { t: number; requests: number; tokens?: number }[]
  minutes: number
  server_time: number
}

export interface Analysis {
  totals: AnalysisTotals
  daily: AnalysisDay[]
  models: AnalysisBreakdown[]
  channels: AnalysisBreakdown[]
  latency_hist: { sec: number; count: number }[]
  range: { from: number; to: number; tz: number }
}

export interface Stats {
  totals: StatTotals
  today: StatTotals
  by_status?: Record<string, number>
  buckets?: { daily: StatPoint[]; hourly: StatPoint[]; days: number; today: number }
}

export interface Dashboard {
  balance: number
  balance_usd: number
  today_requests: number
  today_cost: number
  today_prompt_tokens: number
  today_completion_tokens: number
  today_tokens: number
  today_usd: number
  total_requests: number
  token_count: number
  used_balance: number
}

export interface Page<T> {
  data: T[]
  total: number
  page: number
  size: number
}

// ---------- 接口 ----------

export type AnnouncementLevel = 'info' | 'success' | 'warn' | 'danger'

export interface Announcement {
  id: number
  title: string
  body: string
  level: AnnouncementLevel
  /** 1=已发布 0=草稿 2=已下线 */
  status: number
  pinned: boolean
  expires_at: number
  created_by: number
  created_at: number
  updated_at: number
  read?: boolean
  read_count?: number
}

export interface SiteInfo {
  name: string
  register_enabled: boolean
  gift_quota: number
  default_group: string
}

export interface PaymentInfo {
  enabled: boolean
  methods: string[]
  minCents: number
  maxCents: number
  dailyCents: number
  microsPerCent: number
  currency: string
  creditCurrency: string
  wxpayQr: string
}

export interface TopupOrder {
  id: string
  cents: number
  micros: number
  method: string
  status: string
  created_at: number
  paid_at: number
  pay_code: string
}

export interface AdminTopupOrder extends TopupOrder {
  user_id: number
  username: string
  trade_no: string
  approved_by: number
  approved_by_username: string
  approval_note: string
  approved_at: number
}

export const api = {
  /** 未登录也能读的站点配置（登录/注册页用） */
  site: () => get<{ site: SiteInfo }>('/api/site'),

  userDiag: (model = '') =>
    post<{ group: string; total: number; ok: number; items: { model: string; ok: boolean; status: number; latency_ms: number; error?: string }[] }>(
      '/api/user/diag',
      { model },
    ),
  announcements: () => get<{ data: Announcement[]; unread: number }>('/api/announcements'),
  readAnnouncements: (body: { ids?: number[]; all?: boolean }) =>
    post<{ ok: boolean }>('/api/announcements/read', body),
  adminAnnouncements: () =>
    get<{ data: Announcement[]; published: number; drafts: number }>('/api/admin/announcements'),
  saveAnnouncement: (body: {
    id?: number
    title: string
    body: string
    level: AnnouncementLevel
    status: number
    pinned: boolean
    expires_at: number
  }) => post<{ ok: boolean; id: number }>('/api/admin/announcement/save', body),
  deleteAnnouncement: (id: number) => post<{ ok: boolean }>('/api/admin/announcement/delete', { id }),
  login: (username: string, password: string) =>
    post<{ user: User }>('/api/auth/login', { username, password }),
  sendEmailCode: (email: string) =>
    post<{ ok: boolean }>('/api/auth/email/send', { email }),
  sendPasswordResetCode: (email: string) =>
    post<{ ok: boolean }>('/api/auth/password/forgot', { email }),
  resetPassword: (email: string, code: string, password: string) =>
    post<{ ok: boolean; username?: string }>('/api/auth/password/reset', { email, code, password }),
  register: (username: string, password: string, email: string, code: string) =>
    post<{ user: User }>('/api/auth/register', { username, password, email, code }),
  logout: () => post<{ ok: boolean }>('/api/auth/logout'),
  self: () => get<{ user: User }>('/api/user/self'),
  dashboard: () => get<Dashboard>('/api/user/dashboard?tz=' + tzParam()),
  groups: () => get<{ data: Group[] }>('/api/group/list'),
  /** 全部分组（含隐藏分组），仅管理端需要 */
  allGroups: () => get<{ data: Group[] }>('/api/group/list?all=1'),
  groupCategories: () => get<{ data: GroupCategory[] }>('/api/group/categories'),
  saveGroupCategory: (body: {
    name: string
    display_name?: string
    description?: string
    icon?: string
    sort?: number
    delete?: boolean
  }) => post<{ ok: boolean }>('/api/admin/group/category/save', body),
  saveGroup: (body: {
    name: string
    display_name?: string
    ratio?: number
    listable?: boolean
    category?: string
    rpm_limit?: number
    /** true 时新建分组；缺省/ false 仅更新已存在的分组 */
    create?: boolean
  }) =>
    post<{ ok: boolean }>('/api/admin/group/save', body),
  modelMarket: () => get<{ data: MarketModel[]; categories: GroupCategory[] }>('/api/model/market'),

  tokens: () => get<{ data: Token[] }>('/api/token/list'),
  createToken: (body: {
    name: string
    quota: number
    unlimited: boolean
    group: string
    model_limits: string
    expires_at: number
  }) => post<{ token: Token }>('/api/token/create', body),
  updateToken: (body: Partial<Token> & { id: number }) => post<{ ok: boolean }>('/api/token/update', body),
  deleteToken: (id: number) => post<{ ok: boolean }>('/api/token/delete', { id }),

  stats: (params: Record<string, string | number> = {}) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== '' && v !== undefined && v !== null) q.set(k, String(v))
    })
    q.set('tz', String(tzParam()))
    return get<Stats>('/api/user/stats?' + q.toString())
  },

/** 用量页「按密钥」：按密钥 + 自然日聚合，服务端算，不拉明细。 */
  usageByKey: (params: { days?: number; start?: number; model?: string } = {}) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== null && v !== 0 && v !== '') q.set(k, String(v))
    })
    q.set('tz', String(tzParam()))
    return get<UsageKeysResp>('/api/user/usage/keys?' + q.toString())
  },

  logs: (params: Record<string, string | number>) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== '' && v !== undefined && v !== null) q.set(k, String(v))
    })
    return get<Page<LogRow>>('/api/log/list?' + q.toString())
  },
  redeem: (key: string) =>
    post<{
      ok: boolean
      amount: number
      amount_usd: number
      balance: number
      balance_usd: number
      source?: 'old_site'
      old_username?: string
    }>('/api/redeem', { key }),
  paymentInfo: () => get<PaymentInfo>('/api/payment/info'),
  createMapayTopup: (cents: number, method: string) =>
    post<{ id: string; action: string; fields: Record<string, string> }>('/api/payment/mapay/create', { cents, method }),
  createWxpayTopup: (cents: number) =>
    post<{ id: string; action: 'qr'; code: string; cents: number; micros: number; qr_url: string; created_at: number }>(
      '/api/payment/wxpay/create',
      { cents },
    ),
  listTopups: () => get<{ data: TopupOrder[] }>('/api/topup/list'),
  checkTopup: (id: string) =>
    post<{ status: string; message?: string }>('/api/topup/check', { id }),

  adminChannels: () => get<{ data: Channel[] }>('/api/admin/channels'),
  saveChannel: (body: Partial<Channel>) => post<{ ok: boolean }>('/api/admin/channel/save', body),
  deleteChannel: (id: number) => post<{ ok: boolean }>('/api/admin/channel/delete', { id }),

  adminModels: () => get<{ data: ModelPrice[] }>('/api/admin/models'),
  saveModel: (body: Partial<ModelPrice>) => post<{ ok: boolean }>('/api/admin/model/save', body),
  deleteModel: (name: string) => post<{ ok: boolean }>('/api/admin/model/delete', { name }),

  adminUsers: (params: { q: string; page: number; size: number; sort: string; dir: string }) =>
    get<{
      data: AdminUser[]
      total: number
      page: number
      stats: { users: number; admins: number; banned: number; balance: number; used_balance: number; request_count: number }
    }>('/api/admin/users?' + new URLSearchParams({ ...params, page: String(params.page), size: String(params.size) })),
  saveUser: (body: Record<string, unknown>) => post<{ ok: boolean }>('/api/admin/user/save', body),
  adminUser: (id: number) => get<AdminUserDetail>('/api/admin/user?id=' + id),

  adminRedemptions: () => get<{ data: Redemption[] }>('/api/admin/redemptions'),
  createRedemptions: (body: { amount_usd: number; count: number; expires_at: number; name: string }) =>
    post<{ keys: string[]; amount: number }>('/api/admin/redeem/create', body),

  adminTopups: () => get<{ data: AdminTopupOrder[] }>('/api/admin/topups'),
  approveTopup: (id: string, note: string) =>
    post<{
      ok: boolean
      status: string
      already_paid?: boolean
      order_id?: string
      user_id?: number
      cents?: number
      micros?: number
      approved_by?: string
      manual_trade_no?: string
    }>('/api/admin/topup/approve', { id, note }),

  adminOptions: () => get<{ data: Record<string, string> }>('/api/admin/options'),
  saveOptions: (body: Record<string, string>) => post<{ ok: boolean }>('/api/admin/option/save', body),

  live: (params: Record<string, string | number> = {}) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== '' && v !== undefined && v !== null) q.set(k, String(v))
    })
    const qs = q.toString()
    return get<LiveStats>('/api/live' + (qs ? '?' + qs : ''))
  },

  adminLive: (params: Record<string, string | number> = {}) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== '' && v !== undefined && v !== null) q.set(k, String(v))
    })
    const qs = q.toString()
    return get<LiveStats>('/api/admin/live' + (qs ? '?' + qs : ''))
  },

  analysis: (params: Record<string, string | number> = {}) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== '' && v !== undefined && v !== null) q.set(k, String(v))
    })
    q.set('tz', String(tzParam()))
    return get<Analysis>('/api/admin/analysis?' + q.toString())
  },

  testChannel: (id: number) =>
    post<{
      id: number
      name: string
      base_url: string
      ok: boolean
      status?: number
      latency_ms: number
      models?: number
      sample?: string
      target?: string
      error?: string
    }>('/api/admin/channel/test', { id }),

  netProbe: (hours = 6) => get<{ hours: number; series: NetProbeSeries[] }>(`/api/admin/netprobe?hours=${hours}`),
  financeOverview: (date?: string, refresh = false) => {
    const q = new URLSearchParams()
    if (date) q.set('date', date)
    if (refresh) q.set('refresh', '1')
    return get<FinanceOverview>(`/api/admin/finance-overview${q.toString() ? '?' + q.toString() : ''}`)
  },
  upstreamBalance: (refresh = false) =>
    get<{ data: UpstreamBalance[]; cached: boolean }>(
      `/api/admin/upstream-balance${refresh ? '?refresh=1' : ''}`,
    ),
  upstreamRechargeOptions: (provider: string) =>
    get<{ data: UpstreamRechargeOptions }>(
      `/api/admin/upstream-recharge/options?provider=${encodeURIComponent(provider)}`,
    ),
  upstreamRechargeOrder: (amount: number, paymentType: string, provider: string) =>
    post<{ data: UpstreamRechargeOrder }>('/api/admin/upstream-recharge/order', {
      amount,
      payment_type: paymentType,
      provider,
    }),
  bingshanSession: () => get<{ data: BingshanSession }>('/api/admin/upstream-bingshan/session'),
  saveBingshanSession: (authToken: string, refreshToken: string) =>
    post<{ data: BingshanSession }>('/api/admin/upstream-bingshan/session', {
      auth_token: authToken,
      refresh_token: refreshToken,
    }),
  refreshBingshanSession: () =>
    post<{ data: BingshanSession }>('/api/admin/upstream-bingshan/session/refresh', {}),
  redeemBingshan: (code: string) =>
    post<{ data: { balance: number; message: string } }>('/api/admin/upstream-bingshan/redeem', { code }),
  relayStatus: () => get<RelayStatus>('/api/admin/relay-status'),
  testSite: () =>
    get<{ ok: boolean; latency_ms: number; channels: number; version: number; error: string }>(
      '/api/admin/site/test',
    ),

  adminStats: (params: Record<string, string | number> = {}) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== '' && v !== undefined && v !== null) q.set(k, String(v))
    })
    q.set('tz', String(tzParam()))
    return get<Stats>('/api/admin/stats?' + q.toString())
  },

  adminLogs: (params: Record<string, string | number>) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== '' && v !== undefined && v !== null) q.set(k, String(v))
    })
    return get<Page<LogRow>>('/api/admin/logs?' + q.toString())
  },
}

// ---------- 格式化 ----------

// 控制台金额统一保留 4 位小数，同一屏内余额、消费、汇总的口径完全一致。
// 只有低于 0.0001 美元的单次计费才自动展开到更多位，避免整屏出现 $0.0000。
export const fmtUSD = (micro: number, digits = 4) => {
  const usd = (micro || 0) / 1e6
  if (!Number.isFinite(usd)) return '$' + (0).toFixed(digits)
  const abs = Math.abs(usd)
  if (abs === 0) return '$' + (0).toFixed(digits)
  const d = abs >= Math.pow(10, -digits) ? digits : Math.min(8, 3 - Math.floor(Math.log10(abs)) - 1)
  return '$' + usd.toFixed(d)
}

// 悬浮提示里用来展示“精确值”，最多 8 位并去掉尾零。
export const fmtUSDExact = (micro: number) => {
  const usd = (micro || 0) / 1e6
  if (!Number.isFinite(usd) || usd === 0) return '$0.00'
  const fixed = usd.toFixed(8).replace(/(\.\d{2}\d*?)0+$/, '$1')
  return '$' + fixed
}

export const fmtNum = (n: number) => n.toLocaleString('zh-CN')

/** token 这类大数字用 1.2M / 456K 这种紧凑写法，页头小徽标里塞得下。 */
export const fmtCompact = (n: number) => {
  const v = Math.round(n)
  const abs = Math.abs(v)
  if (abs < 10000) return v.toLocaleString('zh-CN')
  const [unit, div] = abs >= 1e9 ? ['B', 1e9] : abs >= 1e6 ? ['M', 1e6] : ['K', 1e3]
  const scaled = v / div
  const digits = Math.abs(scaled) >= 100 ? 0 : 1
  return `${scaled.toFixed(digits).replace(/\.0$/, '')}${unit}`
}

export const fmtTime = (ts: number) => {
  if (!ts) return '—'
  const d = new Date(ts * 1000)
  const p = (x: number) => String(x).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

export const fmtDate = (ts: number) => fmtTime(ts).slice(0, 10)

/** 只取时分秒，日志行里显示「结束时间」用。 */
export const fmtClock = (ts: number) => {
  if (!ts) return '—'
  const d = new Date(Math.round(ts) * 1000)
  const p = (x: number) => String(x).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

export const fmtDuration = (ms: number) => {
  if (!ms) return '—'
  if (ms < 1000) return `${ms}ms`
  return (ms / 1000).toFixed(2) + 's'
}
