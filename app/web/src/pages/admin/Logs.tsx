import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Badge,
  Button,
  EmptyState,
  Input,
  Modal,
  Skeleton,
  SkeletonRows,
  Spinner,
  useToast,
} from '../../components/ui'
import { Segmented } from '../../components/ConsoleHeading'
import {
  Td,
  Th,
  DetailGrid,
  DetailItem,
  FilterBar,
  H,
  ListPanel,
  MiniStat,
  MobileList,
  MobileRow,
  Pager,
  TableHead,
  TableScroller,
  Workspace,
  WorkspaceHeader,
  useIsDesktop,
} from '../../components/WorkspaceList'
import { useLive } from '../../components/LiveStrip'
import { api, fmtClock, fmtCompact, fmtDuration, fmtNum, fmtTime, fmtUSD, type AdminUserDetail, type Group, type LogRow } from '../../lib/api'

// 缓存占比：OpenAI 系 prompt_tokens 已含缓存；Anthropic 系 input_tokens 不含。
// 用「缓存 token 是否超过 input」判断口径，两种都能算对。
function cacheRatio(prompt: number, cr: number, cw: number): string {
  const total = cr + cw > prompt ? prompt + cr + cw : prompt
  if (!total) return '—'
  return `${((cr / total) * 100).toFixed(1)}%`
}

type Tone = 'brand' | 'mint' | 'violet' | 'amber' | 'rose' | 'slate'

const CHIP: Record<Tone, string> = {
  brand: 'bg-[#e9eeff] text-[#3d55b8]',
  mint: 'bg-[#e4f8ef] text-[#0f8f66]',
  violet: 'bg-[#f0eaff] text-[#6a46d6]',
  amber: 'bg-[#fff2e2] text-[#a5611a]',
  rose: 'bg-[#ffe9ee] text-[#c02b4d]',
  slate: 'bg-[#eef1f8] text-[#5b6b8c]',
}

/** 手机版紧凑徽标：标签更短、不带小提示，页头两行就能放下全部指标。 */
function MobChip({
  tone,
  label,
  value,
  pulse,
}: {
  tone: Tone
  label: string
  value: string
  pulse?: boolean
}) {
  return (
    <span className="flex items-center gap-1 whitespace-nowrap">
      <span className={`flex items-center gap-1 rounded-full px-1.5 py-[2px] text-[10px] font-medium ${CHIP[tone]}`}>
        {pulse ? <i className="size-[5px] animate-pulse rounded-full bg-current" /> : null}
        {label}
      </span>
      <b className="tnum text-[12.5px] font-semibold text-strong">{value}</b>
    </span>
  )
}

function Chip({
  tone,
  label,
  value,
  hint,
  pulse,
}: {
  tone: Tone
  label: string
  value: string
  hint?: string
  pulse?: boolean
}) {
  return (
    <span
      className="flex items-center gap-1 rounded-full px-2 py-[3px] transition-colors duration-150"
      title={hint}
    >
      <span className={`flex items-center gap-1 rounded-full px-1.5 py-[2px] text-[10px] font-medium ${CHIP[tone]}`}>
        {pulse ? <i className="size-[5px] animate-pulse rounded-full bg-current" /> : null}
        {label}
      </span>
      <b className="tnum text-[12.5px] font-semibold text-strong">{value}</b>
      {hint ? <span className="hidden text-[10px] text-fog-500 xl:inline">· {hint}</span> : null}
    </span>
  )
}

type RangeKey = 'today' | '7d' | '30d' | 'all'

/** 延迟配色：好/一般/差三档，用于三色条与数字。 */
function latCls(ms: number, good: number, warn: number) {
  if (!ms) return 'text-fog-600'
  if (ms <= good) return 'text-mint-400'
  if (ms <= warn) return 'text-amber-400'
  return 'text-rose-400'
}
function toneOf(ms: number, good: number, warn: number) {
  if (!ms) return 'bg-fog-600'
  if (ms <= good) return 'bg-mint-400'
  if (ms <= warn) return 'bg-amber-400'
  return 'bg-rose-400'
}
const pad2 = (n: number) => String(n).padStart(2, '0')
function fmtLogDate(ts: number) {
  const d = new Date(ts * 1000)
  return `${d.getFullYear()}/${pad2(d.getMonth() + 1)}/${pad2(d.getDate())}`
}
function fmtLogShort(ts: number) {
  const d = new Date(ts * 1000)
  return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`
}

function fmtLogClock(ts: number) {
  const d = new Date(ts * 1000)
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`
}

const RANGES: { key: RangeKey; label: string }[] = [
  { key: 'today', label: '今天' },
  { key: '7d', label: '近 7 天' },
  { key: '30d', label: '近 30 天' },
  { key: 'all', label: '全部' },
]

/** 明细走服务端分页（单页最多 200 条），合计与成功率由 /api/admin/stats 聚合全量。 */

const errMsg = (e: unknown) => (e instanceof Error ? e.message : '加载失败，请稍后重试')

function rangeStart(r: RangeKey): number {
  if (r === 'all') return 0
  const now = Date.now()
  if (r === 'today') {
    const d = new Date()
    d.setHours(0, 0, 0, 0)
    return Math.floor(d.getTime() / 1000)
  }
  const days = r === '7d' ? 7 : 30
  return Math.floor((now - days * 86400_000) / 1000)
}

/** 生成速度：输出 token / 正文生成耗时（总耗时 - 首字）。 */
function outputSpeed(r: { completion_tokens: number; duration_ms: number; first_token_ms: number }) {
  const genMs = r.duration_ms - r.first_token_ms
  if (!r.completion_tokens || genMs <= 0) return '—'
  const tps = r.completion_tokens / (genMs / 1000)
  return `${tps >= 100 ? Math.round(tps) : tps.toFixed(1)} tok/s`
}

export default function Logs() {
  const toast = useToast()
  const desktop = useIsDesktop()
  const [detail, setDetail] = useState<LogRow | null>(null)
  // 日志详情里点用户名弹出用户资料（余额、今日用量…）
  const [userCard, setUserCard] = useState<{ id: number; data: AdminUserDetail | null } | null>(null)
  const [rows, setRows] = useState<LogRow[]>([])
  const [groups, setGroups] = useState<Group[]>([])
  const { live } = useLive('all')
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [revision, setRevision] = useState(0)
  const [refreshing, setRefreshing] = useState(false)
  const [agg, setAgg] = useState<{ count: number; cost: number; rate: number } | null>(null)
  const seqRef = useRef(0)

  const [range, setRange] = useState<RangeKey>('today')
  const [status, setStatus] = useState<'all' | 'ok' | 'fail'>('all')
  const [userInput, setUserInput] = useState('')
  const [modelInput, setModelInput] = useState('')
  const [username, setUsername] = useState('')
  const [model, setModel] = useState('')
  const [page, setPage] = useState(1)
  const [size, setSize] = useState(20)
  const [expanded, setExpanded] = useState<number[]>([])
  // 筛选器默认折叠：页头只留监控/汇总，点多出来的那一条再展开
  const [filterOpen, setFilterOpen] = useState(desktop)

  // 输入防抖：用户名/模型改成服务端过滤，不用每敲一个字就请求
  useEffect(() => {
    const t = window.setTimeout(() => {
      setUsername(userInput.trim())
      setModel(modelInput.trim())
      setPage(1)
    }, 350)
    return () => window.clearTimeout(t)
  }, [userInput, modelInput])

  const filters = useCallback(() => {
    const params: Record<string, string | number> = {}
    const start = rangeStart(range)
    if (start > 0) params.start = start
    if (username) params.username = username
    if (model) params.model = model
    if (status !== 'all') params.status = status === 'ok' ? 1 : 2
    return params
  }, [range, username, model, status])

  const load = useCallback(
    async (soft = false) => {
      const seq = ++seqRef.current
      if (soft) setRefreshing(true)
      else setLoading(true)
      try {
        const r = await api.adminLogs({ ...filters(), page, size })
        if (seq !== seqRef.current) return
        setRows(r.data ?? [])
        setTotal(r.total)
      } catch (e) {
        if (seq === seqRef.current) toast('error', errMsg(e))
      } finally {
        if (seq === seqRef.current) {
          setLoading(false)
          setRefreshing(false)
        }
      }
    },
    [filters, page, size, toast],
  )

  useEffect(() => {
    void load()
  }, [load])

  // 列表也跟着实时数据走：停在第 1 页且页面可见时每 20 秒静默重拉一次
  useEffect(() => {
    if (page !== 1) return
    const id = window.setInterval(() => {
      if (document.visibilityState === 'visible') void load(true)
    }, 20000)
    return () => window.clearInterval(id)
  }, [page, load])

  // 分组用「大标题」（API 密钥页选择分组时看到的那个），不是原始标识
  useEffect(() => {
    let alive = true
    api
      .groups()
      .then((r) => alive && setGroups(r.data ?? []))
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [])

  const groupTitle = useCallback(
    (name: string) => {
      if (!name) return '默认分组'
      const hit = groups.find((g) => g.name === name)
      return hit ? hit.display_name || hit.name : name
    },
    [groups],
  )

  // 全量合计：命中数、总消费、成功率都由服务端按同样条件聚合
  useEffect(() => {
    let alive = true
    api
      .adminStats({ ...filters(), buckets: 0 })
      .then((r) => {
        if (!alive) return
        const fail = r.by_status?.['2'] ?? 0
        const n = r.totals.requests
        setAgg({ count: n, cost: r.totals.cost, rate: n ? ((n - fail) / n) * 100 : 0 })
      })
      .catch(() => {
        if (alive) setAgg(null)
      })
    return () => {
      alive = false
    }
  }, [filters, revision])

  useEffect(() => {
    setExpanded([])
  }, [range, username, model, status, size])

  const pages = Math.max(1, Math.ceil(total / size))

  // 数据变少时把页码拉回有效范围，避免停在空白页
  useEffect(() => {
    if (page > pages) setPage(pages)
  }, [page, pages])

  const toggleError = (id: number) =>
    setExpanded((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))

  const hasFilter = username !== '' || model !== '' || status !== 'all'
  const rangeLabel = RANGES.find((r) => r.key === range)?.label ?? '今天'
  const statusLabel = status === 'ok' ? '只看成功' : status === 'fail' ? '只看失败' : '全部状态'
  const filterCount = (range !== 'today' ? 1 : 0) + (status !== 'all' ? 1 : 0) + (username ? 1 : 0) + (model ? 1 : 0)
  const clearFilters = () => {
    setRange('today')
    setStatus('all')
    setUserInput('')
    setModelInput('')
    setUsername('')
    setModel('')
    setPage(1)
  }

  const liveChips = (
    <>
      <Chip tone="violet" label="RPM" value={live ? fmtNum(live.rpm) : '—'} hint={live ? `均 ${live.rpm_avg5m} · 峰 ${live.rpm_peak}` : ''} />
      <Chip tone="slate" label="在线用户" value={live ? fmtNum(live.users_5m) : '—'} hint={live ? `此刻在跑 ${live.active_users} 人` : ''} />
      <Chip
        tone={live && live.inflight > 0 ? 'mint' : 'slate'}
        label="在办"
        value={live ? fmtNum(live.inflight) : '—'}
        pulse={!!live && live.inflight > 0}
      />
      <Chip
        tone="amber"
        label="Token/分"
        value={live ? fmtCompact(live.tok_1m) : '—'}
        hint={live ? `近 5 分钟 ${fmtCompact(live.tok_5m)} · 入 ${fmtCompact(live.tok_in_5m)} / 出 ${fmtCompact(live.tok_out_5m)}` : ''}
      />
    </>
  )

  const sumChips = (
    <>
      <Chip tone="brand" label="命中" value={agg ? fmtNum(agg.count) : '—'} />
      <Chip tone="mint" label="总消费" value={agg ? fmtUSD(agg.cost, 2) : '—'} />
      <Chip
        tone={!agg ? 'mint' : agg.rate >= 97 ? 'mint' : agg.rate >= 90 ? 'amber' : 'rose'}
        label="成功率"
        value={agg ? `${agg.rate.toFixed(agg.rate > 99.9 && agg.rate < 100 ? 2 : 1)}%` : '—'}
      />
    </>
  )

  // 点日志里的用户名 → 拉这个用户的档案/余额/今日用量
  const openUser = useCallback(
    async (id: number) => {
      if (!id) return
      setUserCard({ id, data: null })
      try {
        const d = await api.adminUser(id)
        setUserCard({ id, data: d })
      } catch (e) {
        setUserCard(null)
        toast('error', errMsg(e))
      }
    },
    [toast],
  )

  const errorBlock = (r: LogRow) => (
    <div className="anim-fade-up space-y-2">
      <div className="flex flex-wrap items-center gap-2 text-xs text-fog-500">
        <span>请求 ID</span>
        <code className="font-mono text-fog-400">{r.request_id || '—'}</code>
        <span>· 模型 {r.model}</span>
      </div>
      <pre className="max-h-56 overflow-auto whitespace-pre-wrap break-words rounded-xl border border-rose-400/25 bg-rose-400/[0.06] px-3 py-2 font-mono text-[12px] leading-5 text-rose-400">
        {r.error || '该请求未记录错误信息'}
      </pre>
    </div>
  )

  return (
    <Workspace>
      {/* 页头 + 筛选合成一块，避免三四条横条把画面切成碎片 */}
      <section className="jl-intro glass-panel shrink-0 overflow-hidden rounded-2xl">
        <div className="flex items-center gap-x-3 gap-y-2 px-3.5 py-2 md:px-4 md:py-2.5">
          <h1 className="jl-caption shrink-0 whitespace-nowrap text-lg md:text-xl font-semibold tracking-tight text-strong">全站日志</h1>
          <div className="ml-auto flex items-center gap-1.5">
            <Button
              size="sm"
              variant={filterOpen ? 'primary' : 'outline'}
              onClick={() => setFilterOpen((v) => !v)}
              aria-expanded={filterOpen}
              aria-label={filterOpen ? '收起筛选' : '展开筛选'}
            >
              <svg viewBox="0 0 24 24" className="size-3.5" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden>
                <path d="M4 6h16l-6.2 7.2V19l-3.6-2v-3.8L4 6Z" strokeLinejoin="round" />
              </svg>
              筛选{filterCount > 0 ? ` ${filterCount}` : ''}
            </Button>
            <Button size="sm" variant="outline" loading={refreshing} onClick={() => { void load(true); setRevision(n => n + 1) }}>
              刷新
            </Button>
          </div>
        </div>

        {/* 实时监控一行、区间汇总一行：手机上固定两行放下，桌面合并成一行 */}
        <div className="jl-chip-grid flex flex-wrap items-center gap-x-2 gap-y-1 px-3.5 pb-1.5 pt-1 md:hidden">
          <MobChip tone="violet" label="RPM" value={live ? fmtNum(live.rpm) : '—'} />
          <MobChip tone="slate" label="在线" value={live ? fmtNum(live.users_5m) : '—'} />
          <MobChip
            tone={live && live.inflight > 0 ? 'mint' : 'slate'}
            label="在办"
            value={live ? fmtNum(live.inflight) : '—'}
            pulse={!!live && live.inflight > 0}
          />
          <MobChip tone="amber" label="Token/分" value={live ? fmtCompact(live.tok_1m) : '—'} />
          <MobChip tone="brand" label="命中" value={agg ? fmtNum(agg.count) : '—'} />
          <MobChip tone="mint" label="消费" value={agg ? fmtUSD(agg.cost, 2) : '—'} />
          <MobChip
            tone={!agg ? 'mint' : agg.rate >= 97 ? 'mint' : agg.rate >= 90 ? 'amber' : 'rose'}
            label="成功"
            value={agg ? `${agg.rate.toFixed(agg.rate > 99.9 && agg.rate < 100 ? 2 : 1)}%` : '—'}
          />
        </div>
        <div className="hidden flex-wrap items-center gap-x-3 gap-y-1 px-3.5 pb-1.5 pt-1 md:flex md:px-4">
          {liveChips}
          {sumChips}
        </div>

        {filterOpen ? (
        <div className="anim-fade-up flex flex-wrap items-center gap-2 border-t border-ink-700/45 bg-white/35 px-3.5 py-2 md:px-4">
          <div className="flex w-full min-w-0 flex-wrap items-center gap-2">
            <Segmented
              ariaLabel="时间范围"
              value={range}
              options={RANGES.map((r) => ({ key: r.key, label: r.label }))}
              onChange={(r) => {
                setRange(r)
                setPage(1)
              }}
            />
            <Segmented
              ariaLabel="请求状态"
              value={status}
              options={[
                { key: 'all', label: '全部' },
                { key: 'ok', label: '成功' },
                { key: 'fail', label: '失败' },
              ]}
              onChange={(v) => {
                setStatus(v)
                setPage(1)
              }}
            />
          </div>
          <div className="flex w-full min-w-0 flex-wrap items-center gap-2 sm:w-auto sm:flex-nowrap">
            <div className="relative min-w-0 flex-1 sm:w-[160px] sm:flex-none">
              <Input
                value={userInput}
                onChange={(e) => {
                  setUserInput(e.target.value)
                }}
                placeholder="用户名"
                spellCheck={false}
                autoCapitalize="none"
                className="h-8 pl-7 text-[12.5px]"
                aria-label="按用户名筛选"
              />
              <svg viewBox="0 0 24 24" className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-fog-500" fill="none" stroke="currentColor" strokeWidth="2">
                <circle cx="11" cy="11" r="6.5" />
                <path d="M16 16l4 4" strokeLinecap="round" />
              </svg>
            </div>
            <div className="relative min-w-0 flex-1 sm:w-[180px] sm:flex-none">
              <Input
                value={modelInput}
                onChange={(e) => setModelInput(e.target.value)}
                placeholder="模型关键词"
                spellCheck={false}
                autoCapitalize="none"
                className="h-8 pl-7 text-[12.5px]"
                aria-label="按模型筛选"
              />
              <svg viewBox="0 0 24 24" className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-fog-500" fill="none" stroke="currentColor" strokeWidth="2">
                <path d="M4 7h16M4 12h10M4 17h6" strokeLinecap="round" />
              </svg>
            </div>
            <span className="ml-auto hidden text-[11px] text-fog-500 xl:block">失败行点开看错误详情</span>
          </div>
        </div>
        ) : (
          <div
            role="button"
            tabIndex={0}
            onClick={() => setFilterOpen(true)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') setFilterOpen(true)
            }}
            className="press flex w-full min-w-0 cursor-pointer flex-wrap items-center gap-x-1.5 gap-y-1 border-t border-ink-700/45 bg-white/35 px-3.5 py-1.5 text-left text-[11.5px] text-fog-500 md:px-4"
          >
            <span className="text-fog-400">{rangeLabel}</span>
            <span className="text-fog-600">·</span>
            <span>{statusLabel}</span>
            {username ? (
              <>
                <span className="text-fog-600">·</span>
                <span className="min-w-0 max-w-[45%] truncate">用户 {username}</span>
              </>
            ) : null}
            {model ? (
              <>
                <span className="text-fog-600">·</span>
                <span className="min-w-0 max-w-[45%] truncate">模型含「{model}」</span>
              </>
            ) : null}
            {filterCount > 0 ? (
              <button
                type="button"
                className="shrink-0 text-brand-300"
                onClick={(e) => {
                  e.stopPropagation()
                  clearFilters()
                }}
              >
                清除
              </button>
            ) : null}
            <svg viewBox="0 0 24 24" className="ml-auto size-3.5 shrink-0 text-fog-600" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden>
              <path d="M6 9l6 6 6-6" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
          </div>
        )}
      </section>

      <ListPanel>
        {desktop ? (
          <TableScroller minWidth={1080} fixed>
            <colgroup>
              <col style={{ width: '14%' }} />
              <col style={{ width: '17%' }} />
              <col style={{ width: '19%' }} />
              <col style={{ width: '14%' }} />
              <col style={{ width: '8%' }} />
              <col style={{ width: '8%' }} />
              <col style={{ width: '12%' }} />
              <col style={{ width: '8%' }} />
            </colgroup>
            <thead className="sticky top-0 z-[1]">
              <tr>
                <Th>密钥 / 用户</Th>
                <Th>模型</Th>
                <Th>分组</Th>
                <Th>端点 · IP</Th>
                <Th align="right">Token</Th>
                <Th align="right">费用</Th>
                <Th>延迟</Th>
                <Th>时间 · 状态</Th>
              </tr>
            </thead>
            <tbody>
              {loading ? (
                <SkeletonRows rows={12} cols={8} />
              ) : rows.length === 0 ? (
                <tr>
                  <td colSpan={8}>
                    <EmptyState
                      title={hasFilter ? '没有符合条件的日志' : '这段时间还没有请求记录'}
                      desc={
                        hasFilter
                          ? '换个用户名或模型关键词，或者放宽时间范围试试。'
                          : '把时间范围切到「近 7 天」或「全部」可以看到更早的记录。'
                      }
                      action={
                        hasFilter ? (
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={() => {
                              setUsername('')
                              setModel('')
                            }}
                          >
                            清除筛选
                          </Button>
                        ) : range !== 'all' ? (
                          <Button size="sm" variant="outline" onClick={() => setRange('all')}>
                            查看全部时间
                          </Button>
                        ) : undefined
                      }
                    />
                  </td>
                </tr>
              ) : (
                rows.map((r) => {
                  const failed = r.status !== 1
                  const isOpen = expanded.includes(r.id)
                  const tps = r.duration_ms > 0 ? (r.completion_tokens / r.duration_ms) * 1000 : 0
                  return (
                    <Fragment key={r.id}>
                      <tr
                        tabIndex={0}
                        onKeyDown={e => {
                          if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
                            e.preventDefault()
                            e.currentTarget.click()
                          }
                        }}
                        onClick={failed && r.error ? () => toggleError(r.id) : () => setDetail(r)}
                        className={`group cursor-pointer align-middle ${failed ? 'bg-rose-500/[0.045]' : ''}`}
                      >
                        <Td>
                          <div className="truncate text-[12.5px] font-medium text-fog-200" title={r.token_name || `#${r.token_id}`}>
                            {r.token_name || `#${r.token_id}`}
                          </div>
                          <div className="truncate text-[10.5px] text-fog-500">
                            {r.token_name === r.username ? `用户 #${r.user_id}` : r.username || `用户 #${r.user_id}`}
                          </div>
                        </Td>
                        <Td>
                          <div className="truncate font-mono text-[12.5px] font-semibold text-strong" title={r.model}>
                            {r.model || '—'}
                          </div>
                          <div className="mt-0.5 flex items-center gap-1">
                            <span
                              className={`rounded px-1 py-[1px] text-[9.5px] font-medium ${
                                r.is_stream ? 'bg-[#e7f7f0] text-[#0f8f66]' : 'bg-[#eef1f8] text-[#5b6b8c]'
                              }`}
                            >
                              {r.is_stream ? '流式' : '同步'}
                            </span>
                            {r.cache_read_tokens > 0 ? (
                              <span className="rounded bg-[#e6f6f6] px-1 py-[1px] text-[9.5px] font-medium text-[#0f9d9d]">
                                缓存
                              </span>
                            ) : null}
                          </div>
                        </Td>
                        <Td>
                          <span
                            className="inline-flex max-w-full items-center truncate rounded-md bg-[#e9eeff] px-2 py-[3px] text-[11.5px] font-medium text-[#3d55b8]"
                            title={groupTitle(r.group)}
                          >
                            {groupTitle(r.group)}
                          </span>
                          <div className="mt-0.5 truncate text-[10.5px] text-fog-500" title={`渠道 ${r.channel_name}`}>
                            {r.channel_name || '—'}
                          </div>
                        </Td>
                        <Td>
                          <div className="truncate font-mono text-[10.5px] text-fog-400" title={r.endpoint}>
                            {r.endpoint || '—'}
                          </div>
                          <div className="tnum truncate text-[10.5px] text-fog-500">{r.ip || '—'}</div>
                        </Td>
                        <Td align="right">
                          <div className="tnum whitespace-nowrap text-[12px] font-medium leading-[17px] text-[#0f9d68]">
                            ↓ {fmtNum(r.prompt_tokens)}
                          </div>
                          <div className="tnum whitespace-nowrap text-[12px] font-medium leading-[17px] text-[#7c5cf5]">
                            ↑ {fmtNum(r.completion_tokens)}
                          </div>
                          {r.cache_read_tokens > 0 ? (
                            <div className="tnum whitespace-nowrap text-[10.5px] leading-[15px] text-[#0f9d9d]">
                              ⛁ {fmtNum(r.cache_read_tokens)}
                            </div>
                          ) : null}
                        </Td>
                        <Td align="right">
                          <span className="tnum whitespace-nowrap text-[12.5px] font-semibold text-[#0f9d68]">
                            {fmtUSD(r.cost, 4)}
                          </span>
                        </Td>
                        <Td>
                          <div className="tnum whitespace-nowrap text-[11px] leading-[17px]">
                            <div className="text-fog-500">
                              首字{' '}
                              <b className={`text-[12px] font-semibold ${latCls(r.first_token_ms, 3000, 10000)}`}>
                                {r.first_token_ms ? fmtDuration(r.first_token_ms) : '—'}
                              </b>
                            </div>
                            <div className="text-fog-500">
                              总 <b className={latCls(r.duration_ms, 10000, 30000)}>{fmtDuration(r.duration_ms)}</b>
                              <span className="mx-1 text-fog-600">·</span>
                              <b className={latCls(tps > 0 ? Math.round(1000 / tps) : 0, 40, 120)}>
                                {tps > 0 ? `${tps.toFixed(0)} t/s` : '—'}
                              </b>
                            </div>
                          </div>
                        </Td>
                        <Td>
                          <div className="flex items-center gap-1.5">
                            <i
                              className={`size-[7px] shrink-0 rounded-full ${failed ? 'bg-rose-400' : 'bg-[#3ecf8e]'}`}
                              title={failed ? r.error || '失败' : '成功'}
                            />
                            <div
                              className="tnum whitespace-nowrap text-[11px] font-medium leading-[16px] text-fog-200"
                              title={new Date(r.created_at * 1000).toLocaleString('zh-CN')}
                            >
                              {fmtLogShort(r.created_at)}
                            </div>
                            {failed && r.error ? (
                              <svg
                                viewBox="0 0 24 24"
                                className={`size-3 shrink-0 text-fog-500 transition-transform duration-150 ${isOpen ? 'rotate-180' : ''}`}
                                fill="none"
                                stroke="currentColor"
                                strokeWidth="2.4"
                              >
                                <path d="M6 9l6 6 6-6" strokeLinecap="round" strokeLinejoin="round" />
                              </svg>
                            ) : null}
                          </div>
                        </Td>
                      </tr>
                      {isOpen && failed ? (
                        <tr>
                          <td colSpan={8} className="px-4 py-3" style={{ background: '#fff6f8' }}>
                            {errorBlock(r)}
                          </td>
                        </tr>
                      ) : null}
                    </Fragment>
                  )
                })
              )}
            </tbody>
          </TableScroller>
        ) : (
          <MobileList key={`${range}:${status}:${username}:${model}:${page}:${size}`} className="touch-pan-y">
            {loading ? (
              Array.from({ length: 8 }).map((_, i) => (
                <div key={i} className="px-3 py-2.5">
                  <Skeleton className="h-4 w-36" />
                  <Skeleton className="mt-1.5 h-3 w-48" />
                  <Skeleton className="mt-1.5 h-3 w-28" />
                </div>
              ))
            ) : rows.length === 0 ? (
              <EmptyState
                title={hasFilter ? '没有符合条件的日志' : '这段时间还没有请求记录'}
                desc={
                  hasFilter
                    ? '换个用户名或模型关键词，或者放宽时间范围试试。'
                    : '把时间范围切到「近 7 天」或「全部」可以看到更早的记录。'
                }
                action={
                  hasFilter ? (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        setUsername('')
                        setModel('')
                      }}
                    >
                      清除筛选
                    </Button>
                  ) : range !== 'all' ? (
                    <Button size="sm" variant="outline" onClick={() => setRange('all')}>
                      查看全部时间
                    </Button>
                  ) : undefined
                }
              />
            ) : (
              rows.map((r) => {
                const failed = r.status !== 1
                return (
                  <MobileRow
                    key={r.id}
                    title={r.model || groupTitle(r.group)}
                    subtitle={
                      <span className="flex items-center gap-1.5">
                        <span className="truncate">{groupTitle(r.group)}</span>
                        <Badge tone={failed ? 'danger' : 'success'}>{failed ? '失败' : '成功'}</Badge>
                      </span>
                    }
                    meta={
                      <>
                        <MiniStat label="输入">{fmtCompact(r.prompt_tokens)}</MiniStat>
                        <MiniStat label="缓存">{fmtCompact(r.cache_read_tokens)}</MiniStat>
                        <MiniStat label="输出">{fmtCompact(r.completion_tokens)}</MiniStat>
                        <span aria-hidden className="basis-full" />
                        <MiniStat label="首字">{fmtDuration(r.first_token_ms)}</MiniStat>
                        <MiniStat label="结束">{fmtClock(r.created_at + r.duration_ms / 1000)}</MiniStat>
                      </>
                    }
                    right={
                      <>
                        <span className="tnum block text-[12.5px] font-semibold text-strong">{fmtUSD(r.cost, 4)}</span>
                        <span className="mt-0.5 block max-w-[88px] truncate text-[10.5px] text-fog-500">
                          {r.username || `#${r.user_id}`}
                        </span>
                      </>
                    }
                    onOpen={() => setDetail(r)}
                  />
                )
              })
            )}
          </MobileList>
        )}
        <Pager
          page={page}
          size={size}
          total={total}
          onChange={setPage}
          onSize={(s) => {
            setSize(s)
            setPage(1)
          }}
          sizes={[20, 50, 100]}
          busy={loading}
          touch={!desktop}
        />
      </ListPanel>

      {/* 移动端日志详情 */}
      <Modal
        open={!!detail}
        onClose={() => setDetail(null)}
        title="请求详情"
        width="max-w-md"
        footer={<Button onClick={() => setDetail(null)}>关闭</Button>}
      >
        {detail ? (
          <div className="space-y-4">
            <div className="min-w-0">
              <div className="flex min-w-0 items-center gap-1.5">
                <span className="truncate text-[15px] font-semibold text-strong">{groupTitle(detail.group)}</span>
                <Badge tone={detail.status === 1 ? 'success' : 'danger'}>
                  {detail.status === 1 ? '成功' : '失败'}
                </Badge>
              </div>
              <div className="mt-0.5 flex items-center gap-2 text-[11.5px] text-fog-500">
                <span className="truncate font-mono">{detail.model || '未知模型'}</span>
                <span className="shrink-0">{detail.is_stream ? '流式' : '普通'}</span>
                <b className="tnum ml-auto shrink-0 text-[13px] font-semibold text-strong">
                  {fmtUSD(detail.cost, 4)}
                </b>
              </div>
            </div>

            <div>
              <div className="mb-1.5 text-[11px] font-semibold text-fog-500">用量</div>
              <DetailGrid>
                <DetailItem label="输入 tokens">
                  <span className="tnum">{fmtNum(detail.prompt_tokens)}</span>
                </DetailItem>
                <DetailItem label="输出 tokens">
                  <span className="tnum">{fmtNum(detail.completion_tokens)}</span>
                </DetailItem>
                <DetailItem label="缓存命中">
                  <span className="tnum">{fmtNum(detail.cache_read_tokens)}</span>
                </DetailItem>
                <DetailItem label="缓存写入">
                  <span className="tnum">{fmtNum(detail.cache_write_tokens)}</span>
                </DetailItem>
                <DetailItem label="缓存占比">
                  {cacheRatio(detail.prompt_tokens, detail.cache_read_tokens, detail.cache_write_tokens)}
                </DetailItem>
                <DetailItem label="输出速度">
                  <span className="tnum">{outputSpeed(detail)}</span>
                </DetailItem>
              </DetailGrid>
            </div>

            <div>
              <div className="mb-1.5 text-[11px] font-semibold text-fog-500">耗时</div>
              <DetailGrid>
                <DetailItem label="首字延迟">
                  <span className="tnum">{fmtDuration(detail.first_token_ms)}</span>
                </DetailItem>
                <DetailItem label="总耗时">
                  <span className="tnum">{fmtDuration(detail.duration_ms)}</span>
                </DetailItem>
                <DetailItem label="开始时间">
                  <span className="tnum">{fmtTime(detail.created_at)}</span>
                </DetailItem>
                <DetailItem label="结束时间">
                  <span className="tnum">{fmtClock(detail.created_at + detail.duration_ms / 1000)}</span>
                </DetailItem>
              </DetailGrid>
            </div>

            <div>
              <div className="mb-1.5 text-[11px] font-semibold text-fog-500">请求</div>
              <DetailGrid>
                <DetailItem label="用户">
                  <button
                    type="button"
                    onClick={() => void openUser(detail.user_id)}
                    className="press inline-flex max-w-full items-center gap-0.5 text-brand-300"
                  >
                    <span className="truncate">{detail.username || `#${detail.user_id}`}</span>
                    <svg
                      aria-hidden
                      viewBox="0 0 24 24"
                      className="size-3.5 shrink-0"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="1.8"
                    >
                      <path d="m9 6 6 6-6 6" strokeLinecap="round" strokeLinejoin="round" />
                    </svg>
                  </button>
                </DetailItem>
                <DetailItem label="令牌">{detail.token_name || `#${detail.token_id}`}</DetailItem>
                <DetailItem label="渠道" wide>
                  {detail.channel_name || `#${detail.channel_id}`}
                </DetailItem>
                <DetailItem label="端点" wide>
                  <span className="break-all font-mono text-[11px]">{detail.endpoint || '—'}</span>
                </DetailItem>
                <DetailItem label="IP">
                  <span className="tnum">{detail.ip || '—'}</span>
                </DetailItem>
                <DetailItem label="请求 ID">
                  <span className="block break-all font-mono text-[10.5px]">{detail.request_id || '—'}</span>
                </DetailItem>
              </DetailGrid>
            </div>

            {detail.status !== 1 ? (
              <div>
                <div className="mb-1 text-[11px] text-fog-500">错误信息</div>
                <pre className="max-h-52 overflow-auto whitespace-pre-wrap break-words rounded-xl border border-rose-400/25 bg-rose-400/[0.06] px-3 py-2 font-mono text-[12px] leading-5 text-rose-400">
                  {detail.error || '该请求未记录错误信息'}
                </pre>
              </div>
            ) : null}
          </div>
        ) : null}
      </Modal>

      {/* 用户资料：日志详情里点用户名打开 */}
      <Modal
        open={!!userCard}
        onClose={() => setUserCard(null)}
        title="用户资料"
        width="max-w-md"
        footer={
          <>
            <Button variant="outline" onClick={() => setUserCard(null)}>
              关闭
            </Button>
            {userCard?.data ? (
              <Button
                onClick={() => {
                  const name = userCard.data?.username ?? ''
                  setUsername(name)
                  setUserInput(name)
                  setPage(1)
                  setUserCard(null)
                  setDetail(null)
                }}
              >
                查看该用户调用
              </Button>
            ) : null}
          </>
        }
      >
        {userCard ? (
          userCard.data ? (
            <div className="space-y-4">
              <div className="min-w-0">
                <div className="flex min-w-0 items-center gap-1.5">
                  <span className="truncate text-[15px] font-semibold text-strong">
                    {userCard.data.display_name || userCard.data.username}
                  </span>
                  {userCard.data.role >= 10 ? <Badge tone="brand">管理员</Badge> : null}
                  {userCard.data.status !== 1 ? <Badge tone="danger">已禁用</Badge> : null}
                </div>
                <div className="mt-0.5 truncate text-[11.5px] text-fog-500">
                  @{userCard.data.username} · {groupTitle(userCard.data.group)} · {userCard.data.email || '无邮箱'}
                </div>
              </div>

              <div>
                <div className="mb-1.5 text-[11px] font-semibold text-fog-500">余额与累计</div>
                <DetailGrid>
                  <DetailItem label="可用余额">
                    <span className="tnum text-mint-400">{fmtUSD(userCard.data.balance, 4)}</span>
                  </DetailItem>
                  <DetailItem label="累计消费">
                    <span className="tnum">{fmtUSD(userCard.data.used_balance, 4)}</span>
                  </DetailItem>
                  <DetailItem label="累计请求">
                    <span className="tnum">{fmtNum(userCard.data.request_count)}</span>
                  </DetailItem>
                  <DetailItem label="密钥数">
                    <span className="tnum">{fmtNum(userCard.data.token_count)}</span>
                  </DetailItem>
                </DetailGrid>
              </div>

              <div>
                <div className="mb-1.5 text-[11px] font-semibold text-fog-500">今日</div>
                <DetailGrid>
                  <DetailItem label="请求">
                    <span className="tnum">{fmtNum(userCard.data.today_requests)}</span>
                  </DetailItem>
                  <DetailItem label="消费">
                    <span className="tnum">{fmtUSD(userCard.data.today_cost, 4)}</span>
                  </DetailItem>
                  <DetailItem label="输入 tokens">
                    <span className="tnum">{fmtCompact(userCard.data.today_prompt_tokens)}</span>
                  </DetailItem>
                  <DetailItem label="输出 tokens">
                    <span className="tnum">{fmtCompact(userCard.data.today_completion_tokens)}</span>
                  </DetailItem>
                </DetailGrid>
              </div>

              <div>
                <div className="mb-1.5 text-[11px] font-semibold text-fog-500">账号</div>
                <DetailGrid>
                  <DetailItem label="用户 ID">#{userCard.data.id}</DetailItem>
                  <DetailItem label="注册时间">
                    <span className="tnum">{fmtTime(userCard.data.created_at)}</span>
                  </DetailItem>
                  <DetailItem label="最近登录" wide>
                    <span className="tnum">
                      {userCard.data.last_login_at ? fmtTime(userCard.data.last_login_at) : '—'}
                    </span>
                  </DetailItem>
                </DetailGrid>
              </div>
            </div>
          ) : (
            <div className="grid place-items-center py-10">
              <Spinner />
            </div>
          )
        ) : null}
      </Modal>

    </Workspace>
  )
}
