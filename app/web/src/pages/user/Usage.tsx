import CallDetail from './CallDetail'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  api,
  fmtClock,
  fmtCompact,
  fmtDuration,
  fmtNum,
  fmtTime,
  fmtUSD,
  type LogRow,
  type UsageKey,
} from '../../lib/api'
import {
  Badge,
  Button,
  EmptyState,
  Input,
  Modal,
  Skeleton,
  SkeletonRows,
  useToast,
} from '../../components/ui'
import { Segmented } from '../../components/ConsoleHeading'
import { useLive } from '../../components/LiveStrip'
import {
  ListPanel,
  MiniStat,
  MobileList,
  MobileRow,
  Pager,
  TableScroller,
  Td,
  Th,
  Workspace,
  useIsDesktop,
} from '../../components/WorkspaceList'

const FOCUS = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60'

type UChipTone = 'brand' | 'mint' | 'violet' | 'amber' | 'slate'
const UCHIP: Record<UChipTone, string> = {
  brand: 'bg-[#e9eeff] text-[#3d55b8]',
  mint: 'bg-[#e4f8ef] text-[#0f8f66]',
  violet: 'bg-[#f0eaff] text-[#6a46d6]',
  amber: 'bg-[#fff2e2] text-[#a5611a]',
  slate: 'bg-[#eef1f8] text-[#5b6b8c]',
}

function UChip({
  tone,
  label,
  value,
  pulse,
}: {
  tone: UChipTone
  label: string
  value: string
  pulse?: boolean
}) {
  return (
    <span className="flex items-center gap-1">
      <span className={`flex items-center gap-1 rounded-full px-1.5 py-[2px] text-[10px] font-medium ${UCHIP[tone]}`}>
        {pulse ? <i className="size-[5px] animate-pulse rounded-full bg-current" /> : null}
        {label}
      </span>
      <b className="tnum text-[12.5px] font-semibold text-strong">{value}</b>
    </span>
  )
}

/** 延迟配色：>3s 首字 / >10s 总耗时 转黄，>10s / >30s 转红。 */
function latTone(ms: number) {
  if (!ms) return 'text-fog-600'
  if (ms <= 3000) return 'text-[#0f9d68]'
  if (ms <= 10000) return 'text-[#c07a12]'
  return 'text-[#d43a5a]'
}

const errMsg = (e: unknown) => (e instanceof Error && e.message ? e.message : '加载失败，请稍后重试')

type RangeKey = 'today' | '7d' | '30d' | 'all'

/** 用量页两种视角：逐条明细 / 按密钥汇总。 */
type ViewKey = 'list' | 'keys'

/** 把时间范围换算成「按密钥」视图要的天数。 */
const KEY_DAYS: Record<RangeKey, number> = { today: 1, '7d': 7, '30d': 30, all: 90 }

const RANGES: { key: RangeKey; label: string }[] = [
  { key: 'today', label: '今天' },
  { key: '7d', label: '近 7 天' },
  { key: '30d', label: '近 30 天' },
  { key: 'all', label: '全部' },
]

/** 返回 unix 秒；0 表示不限制 */
function rangeStart(range: RangeKey): number {
  if (range === 'all') return 0
  const d = new Date()
  d.setHours(0, 0, 0, 0)
  if (range === 'today') return Math.floor(d.getTime() / 1000)
  d.setDate(d.getDate() - (range === '7d' ? 6 : 29))
  return Math.floor(d.getTime() / 1000)
}

const SIZES = [10, 20, 50, 100]


interface Summary {
  count: number
  cost: number
}


function UsageMetrics({ items }: { items: [string, string][] }) {
  return (
    <dl className="usage-metrics tnum">
      {items.map(([label, value]) => (
        <div key={label}>
          <dt className="text-xs text-fog-500">{label}</dt>
          <dd className="mt-1 break-all text-sm font-semibold text-strong">{value}</dd>
        </div>
      ))}
    </dl>
  )
}

export default function Usage() {
  const toast = useToast()
  const desktop = useIsDesktop()

  const [modelInput, setModelInput] = useState('')
  const [model, setModel] = useState('')
  const [range, setRange] = useState<RangeKey>('today')
  const [size, setSize] = useState(20)
  const [filterOpen, setFilterOpen] = useState(true)
  const [sheet, setSheet] = useState<'stats' | { range: RangeKey; model: string } | null>(null)
  useEffect(() => { if (desktop) setSheet(null) }, [desktop])
  const [page, setPage] = useState(1)
  const [view, setView] = useState<ViewKey>('list')
  const [keys, setKeys] = useState<UsageKey[]>([])
  const [keysLoading, setKeysLoading] = useState(false)
  const [openKey, setOpenKey] = useState<number | null>(null)

  const [rows, setRows] = useState<LogRow[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [failed, setFailed] = useState(false)
  const [summary, setSummary] = useState<Summary | null>(null)
  const [summaryRevision, setSummaryRevision] = useState(0)
  const [revision, setRevision] = useState(0)
  const [keyError, setKeyError] = useState(false)
  const seq = useRef(0)
  const refresh = () => setRevision(n => n + 1)
  const [detail, setDetail] = useState<LogRow | null>(null)
  const { live } = useLive('me')
  const [groups, setGroups] = useState<{ name: string; display_name: string }[]>([])

  // 模型名输入防抖，避免每次按键都打一次接口
  useEffect(() => {
    if (modelInput.trim() === model) return
    const t = window.setTimeout(() => {
      setModel(modelInput.trim())
      setPage(1)
    }, 400)
    return () => window.clearTimeout(t)
  }, [modelInput, model])

  const keysMode = view === 'keys'
  const filters = useCallback(() => {
    const params: Record<string, string | number> = {}
    if (model) params.model = model
    const start = rangeStart(range)
    if (start) params.start = start
    return params
  }, [model, range])

  const loadPage = useCallback(async (silent = false) => {
    const request = ++seq.current
    if (!silent) setLoading(true)
    try {
      const r = await api.logs({ ...filters(), page, size })
      if (request !== seq.current) return
      setRows(r.data ?? [])
      setTotal(r.total)
      setFailed(false)
      if (silent) setSummaryRevision(n => n + 1)
    } catch (e) {
      if (request !== seq.current) return
      setRows([])
      setTotal(0)
      setFailed(true)
      toast('error', errMsg(e))
    } finally {
      if (request === seq.current) setLoading(false)
    }
  }, [filters, page, size, toast])

  useEffect(() => {
    if (!keysMode) void loadPage()
    return () => { seq.current++ }
  }, [loadPage, revision, keysMode])

  // 列表跟着页头实时数据走：第 1 页且页面可见时每 20 秒静默重拉
  useEffect(() => {
    if (page !== 1 || keysMode) return
    const id = window.setInterval(() => {
      if (document.visibilityState === 'visible') void loadPage(true)
    }, 20000)
    return () => window.clearInterval(id)
  }, [page, loadPage, keysMode])

  useEffect(() => { setSummary(null) }, [filters, keysMode])

  // 汇总：服务端聚合，几万条历史也不会被「最近 N 条」截断
  useEffect(() => {
    if (keysMode) return
    let alive = true
    api
      .stats({ ...filters(), buckets: 0 })
      .then((r) => {
        if (!alive) return
        setSummary({ count: r.totals.requests, cost: r.totals.cost })
      })
      .catch(() => {
        if (alive) setSummary(null)
      })
    return () => {
      alive = false
    }
  }, [filters, revision, keysMode, summaryRevision])

  // 「按密钥」视图的数据：服务端聚合，切过来才拉
  const keyDays = KEY_DAYS[range]
  useEffect(() => {
    if (view !== 'keys') return
    let alive = true
    setKeysLoading(true)
    setKeys([])
    setOpenKey(null)
    setKeyError(false)
    api
      .usageByKey({ days: keyDays, model })
      .then((r) => {
        if (!alive) return
        setKeys(r.keys ?? [])
      })
      .catch((e) => {
        if (!alive) return
        setKeys([])
        setKeyError(true)
        toast('error', errMsg(e))
      })
      .finally(() => {
        if (alive) setKeysLoading(false)
      })
    return () => {
      alive = false
    }
  }, [view, keyDays, model, toast, revision])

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

  const groupTitle = (name: string) => {
    if (!name) return '默认分组'
    const hit = groups.find((g) => g.name === name)
    return hit ? hit.display_name || hit.name : name
  }

  const reset = () => {
    setModelInput('')
    setModel('')
    setRange('today')
    setSize(20)
    setPage(1)
  }

  const filtered = useMemo(() => model !== '' || range !== 'today', [model, range])
  const ranges = RANGES.map(r => keysMode && r.key === 'all' ? { ...r, label: '近 90 天' } : r)
  const rangeLabel = ranges.find(r => r.key === range)?.label
  const filterCount = (range !== 'today' ? 1 : 0) + (model ? 1 : 0)
  const pending = keysMode ? keysLoading : loading
  const keyTotals = useMemo(
    () =>
      !keysMode || keyError ? null : keys.reduce(
        (a, k) => ({
          count: a.count + k.requests,
          cost: a.cost + k.cost,
          prompt: a.prompt + k.prompt,
          cache: a.cache + k.cache_read,
          completion: a.completion + k.completion,
        }),
        { count: 0, cost: 0, prompt: 0, cache: 0, completion: 0 },
      ),
    [keys, keysMode, keyError],
  )
  const aggregate = keysMode ? keyTotals : summary
  const avgPrice = aggregate?.count ? Math.round(aggregate.cost / aggregate.count) : 0

  const metrics = {
    rpm: live ? fmtNum(live.rpm) : '—',
    inflight: live ? fmtNum(live.inflight) : '—',
    tokens: live ? fmtCompact(live.tok_1m) : '—',
    requests: pending || (keysMode && !aggregate) ? '—' : fmtNum(aggregate?.count ?? total),
    cost: pending || !aggregate ? '—' : fmtUSD(aggregate.cost, 4),
    average: pending || !aggregate?.count ? '—' : fmtUSD(avgPrice),
  }
  const viewSwitch = (
    <Segmented<ViewKey>
      ariaLabel="用量视图"
      value={view}
      className="min-w-0"
      options={[
        { key: 'list', label: '明细' },
        { key: 'keys', label: '按密钥' },
      ]}
      onChange={setView}
    />
  )
  const refreshButton = (
    <Button size="sm" variant="outline" loading={pending} onClick={refresh}>刷新</Button>
  )

  return (
    <Workspace>
      {desktop ? (
        <section className="jl-intro glass-panel shrink-0 overflow-hidden rounded-2xl">
          <div className="flex items-center gap-x-3 gap-y-2 px-3.5 py-2 md:px-4 md:py-2.5">
            <h1 className="jl-caption shrink-0 whitespace-nowrap text-lg md:text-xl font-semibold tracking-tight text-strong">用量明细</h1>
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
              {refreshButton}
            </div>
          </div>

          <div className="jl-chip-grid flex flex-wrap items-center gap-x-3 gap-y-1 px-3.5 pb-1.5 pt-1 md:px-4">
            <UChip tone="amber" label="我的 RPM" value={metrics.rpm} />
            <UChip tone={live && live.inflight > 0 ? 'mint' : 'slate'} label="在办" value={metrics.inflight} pulse={!!live && live.inflight > 0} />
            <UChip tone="slate" label="Token/分" value={metrics.tokens} />
            <UChip tone="brand" label="请求" value={metrics.requests} />
            <UChip tone="mint" label="总消费" value={metrics.cost} />
            <UChip tone="violet" label="均价" value={metrics.average} />
          </div>

          <div className="flex items-center gap-2 px-3.5 pb-2 md:px-4">
            {viewSwitch}
          </div>
          {filterOpen ? (
          <div className="anim-fade-up flex flex-wrap items-center gap-2 border-t border-ink-700/45 bg-white/35 px-3.5 py-2 md:px-4">
            <Segmented
              ariaLabel="时间范围"
              value={range}
              className="w-full sm:w-auto"
              options={ranges.map((r) => ({ key: r.key, label: r.label }))}
              onChange={(v) => {
                setRange(v)
                setPage(1)
              }}
            />
            <div className="relative min-w-0 flex-1 sm:w-auto sm:max-w-[200px] sm:flex-none">
              <Input
                value={modelInput}
                onChange={(e) => setModelInput(e.target.value)}
                placeholder="模型关键词"
                spellCheck={false}
                autoCapitalize="none"
                className="h-8 pl-7 text-[12.5px]"
                aria-label="按模型名筛选"
              />
              <svg
                viewBox="0 0 24 24"
                className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-fog-500"
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
              >
                <circle cx="11" cy="11" r="6.5" />
                <path d="M16 16l4 4" strokeLinecap="round" />
              </svg>
            </div>
            <Button size="sm" variant="ghost" className="shrink-0" onClick={reset} disabled={!filtered && size === 20}>
              重置
            </Button>
            <span className="ml-auto hidden text-xs text-fog-500 xl:block">
              {keysMode ? '展开密钥查看每日用量' : '选择任意一行查看请求详情'}
            </span>
          </div>
          ) : (
            <div className="flex items-center gap-2 border-t border-ink-700/60 px-3.5 text-xs text-fog-500">
              <button type="button" onClick={() => setFilterOpen(true)} aria-expanded={false}
                className="flex min-h-10 min-w-0 flex-1 items-center gap-2 text-left">
                <span className="shrink-0">{rangeLabel}</span>·
                <span className="truncate">{model ? '模型含「' + model + '」' : '全部模型'}</span>
                <svg viewBox="0 0 24 24" className="ml-auto size-3.5 shrink-0" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden>
                  <path d="M6 9l6 6 6-6" strokeLinecap="round" strokeLinejoin="round" />
                </svg>
              </button>
              {filterCount > 0 && <button type="button" className="min-h-10 px-2 text-brand-400" onClick={reset}>清除</button>}
            </div>
          )}
        </section>
      ) : (
        <header className="usage-mobile shrink-0">
          <div className="flex items-center gap-2">
            <h1 className="jl-caption mr-auto whitespace-nowrap">用量</h1>
            {viewSwitch}
            {refreshButton}
          </div>
          <div className="usage-summary">
            <button type="button" className="usage-totals tnum" aria-haspopup="dialog"
              onClick={() => setSheet('stats')}>
              <span className="sr-only">查看用量统计</span>
              <span>请求 <b>{metrics.requests}</b></span>
              <span>消费 <b>{metrics.cost}</b></span>
              <svg viewBox="0 0 20 20" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden>
                <path d="m5 8 5 5 5-5" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
            </button>
            <button type="button" aria-haspopup="dialog" className="usage-filter" data-active={filtered}
              onClick={() => setSheet({ range, model })}>
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden>
                <path d="M3 5h18l-7 8v7l-4-2v-5Z" strokeLinejoin="round" />
              </svg>
              <span className="sr-only">筛选</span>
              {rangeLabel}
              {model && <span className="truncate">· {model}</span>}
            </button>
          </div>
          <Modal sheet open={sheet === 'stats'} onClose={() => setSheet(null)} title="用量统计">
            <h4 className="mb-2 break-all text-sm font-semibold text-strong">
              {rangeLabel} · {model || '全部模型'}{keyTotals && ' · ' + keys.length + ' 把密钥'}
            </h4>
            <UsageMetrics items={[['请求', metrics.requests], ['总消费', metrics.cost], ['均价', metrics.average]]} />
            {keyTotals && <UsageMetrics items={[
              ['输入', fmtNum(keyTotals.prompt)], ['缓存', fmtNum(keyTotals.cache)], ['输出', fmtNum(keyTotals.completion)],
            ]} />}
            <h4 className="mb-2 mt-5 text-sm font-semibold text-strong">实时用量</h4>
            <UsageMetrics items={[['我的 RPM', metrics.rpm], ['在办', metrics.inflight], ['Token/分', metrics.tokens]]} />
          </Modal>
          {sheet && sheet !== 'stats' && (
            <Modal sheet open title="筛选用量" onClose={() => setSheet(null)} footer={
              <>
                <Button variant="outline" onClick={() => { reset(); setSheet(null) }}>重置</Button>
                <Button type="submit" form="usage-filters" className="flex-1">应用筛选</Button>
              </>
            }>
              <form id="usage-filters" onSubmit={(event) => {
                event.preventDefault()
                const keyword = sheet.model.trim()
                setModelInput(keyword)
                setModel(keyword)
                setRange(sheet.range)
                setPage(1)
                setSheet(null)
              }}>
                <div className="mb-2 text-sm font-medium text-strong">时间范围</div>
                <Segmented ariaLabel="时间范围" className="usage-ranges" options={ranges}
                  value={sheet.range} onChange={(value) => setSheet({ ...sheet, range: value })} />
                <label className="mt-4 block text-sm font-medium text-strong">
                  模型关键词
                  <Input type="search" className="mt-2" aria-label="按模型名筛选" placeholder="全部模型"
                    autoCapitalize="none" spellCheck={false} value={sheet.model}
                    onChange={(event) => setSheet({ ...sheet, model: event.target.value })} />
                </label>
              </form>
            </Modal>
          )}
        </header>
      )}

      {(keysMode ? keyError : failed) && !pending ? (
        <div className="shrink-0 rounded-xl border border-rose-400/25 bg-rose-500/[0.08] px-3 py-2 text-[12px] text-fog-400">
          <span className="text-rose-400">{keysMode ? '密钥用量加载失败' : '日志加载失败'}</span>，请检查网络后重试。
          <button
            type="button"
            onClick={refresh}
            className={`${FOCUS} press ml-2 rounded-md px-2 py-0.5 text-rose-400 underline-offset-2 hover:bg-rose-500/10 hover:underline`}
          >
            重试
          </button>
        </div>
      ) : null}

      {(keysMode ? keyError : failed) && !pending ? null : keysMode ? (
        <KeysPanel
          keys={keys}
          totals={desktop ? keyTotals : null}
          loading={keysLoading}
          days={keyDays}
          open={openKey}
          onToggle={(id) => setOpenKey((cur) => (cur === id ? null : id))}
        />
      ) : (
      <ListPanel>
        {desktop ? (
          <TableScroller minWidth={820} fixed>
            <colgroup>
              <col style={{ width: '17%' }} />
              <col style={{ width: '25%' }} />
              <col style={{ width: '14%' }} />
              <col style={{ width: '15%' }} />
              <col style={{ width: '11%' }} />
              <col style={{ width: '18%' }} />
            </colgroup>
            <thead className="sticky top-0 z-[1]">
              <tr>
                <Th>时间 · 状态</Th>
                <Th>模型</Th>
                <Th align="right">Token</Th>
                <Th align="right">费用</Th>
                <Th>类型</Th>
                <Th>延迟</Th>
              </tr>
            </thead>
            <tbody>
              {loading ? (
                <SkeletonRows rows={10} cols={6} />
              ) : rows.length === 0 ? (
                <tr>
                  <td colSpan={6}>
                    <EmptyState
                      title="没有匹配的调用记录"
                      desc={
                        filtered
                          ? '换个模型名或放宽时间范围试试，也可以直接重置筛选。'
                          : '还没有任何调用。创建密钥并发起第一次请求后即可看到明细。'
                      }
                      action={
                        filtered ? (
                          <Button size="sm" variant="outline" onClick={reset}>
                            重置筛选
                          </Button>
                        ) : undefined
                      }
                    />
                  </td>
                </tr>
              ) : (
                rows.map((l) => {
                  const failedRow = l.status !== 1
                  const tps = l.duration_ms > 0 ? (l.completion_tokens / l.duration_ms) * 1000 : 0
                  return (
                    <tr
                      key={l.id}
                      tabIndex={0}
                      onKeyDown={e => {
                        if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
                          e.preventDefault()
                          e.currentTarget.click()
                        }
                      }}
                      onClick={() => setDetail(l)}
                      className={`cursor-pointer align-middle ${failedRow ? 'bg-rose-500/[0.045]' : ''}`}
                    >
                      <Td>
                        <div className="flex items-center gap-1.5">
                          {failedRow ? <span className="text-xs font-semibold text-rose-400">失败</span> :
                            <span className="size-2 shrink-0 rounded-full bg-mint-400"><span className="sr-only">成功</span></span>}
                          <span className="tnum whitespace-nowrap text-[11.5px] font-medium text-fog-200">
                            {fmtTime(l.created_at)}
                          </span>
                        </div>
                        <div className="pl-[13px] text-[10.5px] text-fog-500">{l.token_name || '—'}</div>
                      </Td>
                      <Td>
                        <div className="truncate font-mono text-[12.5px] font-semibold text-strong" title={l.model}>
                          {l.model || '未知模型'}
                        </div>
                        <div className="truncate text-[10.5px] text-fog-500" title={groupTitle(l.group)}>
                          {groupTitle(l.group)}
                        </div>
                      </Td>
                      <Td align="right">
                        <div className="tnum whitespace-nowrap text-[12px] font-medium leading-[17px] text-[#0f9d68]">
                          ↓ {fmtNum(l.prompt_tokens)}
                        </div>
                        <div className="tnum whitespace-nowrap text-[12px] font-medium leading-[17px] text-[#7c5cf5]">
                          ↑ {fmtNum(l.completion_tokens)}
                        </div>
                        {l.cache_read_tokens > 0 ? (
                          <div className="tnum whitespace-nowrap text-[10.5px] leading-[15px] text-[#0f9d9d]">
                            ⛁ {fmtNum(l.cache_read_tokens)}
                          </div>
                        ) : null}
                      </Td>
                      <Td align="right">
                        <span className="tnum whitespace-nowrap text-[12.5px] font-semibold text-[#0f9d68]">
                          {fmtUSD(l.cost, 4)}
                        </span>
                      </Td>
                      <Td>
                        <span
                          className={`rounded px-1.5 py-[2px] text-[10px] font-medium ${
                            l.is_stream ? 'bg-[#e7f7f0] text-[#0f8f66]' : 'bg-[#eef1f8] text-[#5b6b8c]'
                          }`}
                        >
                          {l.is_stream ? '流式' : '同步'}
                        </span>
                      </Td>
                      <Td>
                        <div className="tnum whitespace-nowrap text-[11px] leading-[17px]">
                          <div className="text-fog-500">
                            首字 <b className={`text-[12px] font-semibold ${latTone(l.first_token_ms)}`}>{fmtDuration(l.first_token_ms)}</b>
                          </div>
                          <div className="text-fog-500">
                            总 <b className={latTone(l.duration_ms)}>{fmtDuration(l.duration_ms)}</b>
                            <span className="mx-1 text-fog-600">·</span>
                            <b className="text-fog-300">{tps > 0 ? `${tps.toFixed(0)} t/s` : '—'}</b>
                          </div>
                        </div>
                      </Td>
                    </tr>
                  )
                })
              )}
            </tbody>
          </TableScroller>
        ) : (
          <MobileList key={`${range}:${model}:${page}:${size}`} className="touch-pan-y">
            {loading ? (
              Array.from({ length: 7 }).map((_, i) => (
                <div key={i} className="px-3 py-2.5">
                  <Skeleton className="h-4 w-36" />
                  <Skeleton className="mt-1.5 h-3 w-48" />
                  <Skeleton className="mt-1.5 h-3 w-28" />
                </div>
              ))
            ) : rows.length === 0 ? (
              <EmptyState
                title="没有匹配的调用记录"
                desc={
                  filtered
                    ? '换个模型名或放宽时间范围试试。'
                    : '还没有任何调用。创建密钥并发起第一次请求后即可看到明细。'
                }
                action={
                  filtered ? (
                    <Button size="sm" variant="outline" onClick={reset}>
                      重置筛选
                    </Button>
                  ) : undefined
                }
              />
            ) : (
              rows.map((l) => (
                <MobileRow
                  key={l.id}
                  title={l.model || groupTitle(l.group)}
                  subtitle={
                    <span className="flex items-center gap-1.5">
                      <span className="truncate">{groupTitle(l.group)}</span>
                      {l.status === 1 ? <Badge tone="success">成功</Badge> : <Badge tone="danger">失败</Badge>}
                    </span>
                  }
                  meta={
                    <>
                      <MiniStat label="输入">{fmtCompact(l.prompt_tokens)}</MiniStat>
                      <MiniStat label="缓存">{fmtCompact(l.cache_read_tokens)}</MiniStat>
                      <MiniStat label="输出">{fmtCompact(l.completion_tokens)}</MiniStat>
                      <span aria-hidden className="basis-full" />
                      <MiniStat label="首字">{fmtDuration(l.first_token_ms)}</MiniStat>
                      <MiniStat label="结束">{fmtClock(l.created_at + l.duration_ms / 1000)}</MiniStat>
                    </>
                  }
                  right={
                    <>
                      <span className="tnum block text-[12.5px] font-semibold text-strong">{fmtUSD(l.cost, 4)}</span>
                      <span className="mt-0.5 block max-w-[88px] truncate text-[10.5px] text-fog-500">
                        {l.username || `#${l.user_id}`}
                      </span>
                    </>
                  }
                  onOpen={() => setDetail(l)}
                />
              ))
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
          sizes={SIZES}
          busy={loading}
          touch={!desktop}
        />
      </ListPanel>
      )}

      <CallDetail row={detail} group={detail ? groupTitle(detail.group) : ''} close={() => setDetail(null)} />
    </Workspace>
  )
}

/** 按密钥汇总：每把钥匙一张卡，柱状图是每天消费，点开看逐日明细。 */
function KeysPanel({
  keys,
  totals,
  loading,
  days,
  open,
  onToggle,
}: {
  keys: UsageKey[]
  totals: (Summary & { prompt: number; cache: number; completion: number }) | null
  loading: boolean
  days: number
  open: number | null
  onToggle: (id: number) => void
}) {
  if (loading && keys.length === 0) {
    return (
      <div className="space-y-2">
        {Array.from({ length: 3 }).map((_, i) => (
          <div key={i} className="glass-panel rounded-2xl px-3.5 py-3">
            <Skeleton className="h-4 w-32" />
            <Skeleton className="mt-2 h-3 w-48" />
            <Skeleton className="mt-3 h-10 w-full" />
          </div>
        ))}
      </div>
    )
  }

  if (keys.length === 0) {
    return (
      <ListPanel>
        <EmptyState
          title="这段时间还没有调用"
          desc="换个时间范围，或者先创建密钥发起请求。"
        />
      </ListPanel>
    )
  }

  return (
    <div className="space-y-2">
      {totals && <div className="glass-panel flex flex-wrap items-center gap-x-4 gap-y-1 rounded-2xl px-3.5 py-2.5">
        <span className="text-[12px] font-semibold text-strong">
          {keys.length} 把密钥 · {fmtNum(totals.count)} 次请求
        </span>
        <span className="text-[11.5px] text-fog-500">
          输入 {fmtCompact(totals.prompt)} · 缓存 {fmtCompact(totals.cache)} · 输出 {fmtCompact(totals.completion)}
        </span>
        <b className="tnum ml-auto text-[13px] font-semibold text-[#0f9d68]">{fmtUSD(totals.cost, 4)}</b>
      </div>}
      {keys.map((k) => (
        <KeyCard key={k.token_id} k={k} days={days} open={open === k.token_id} onToggle={() => onToggle(k.token_id)} />
      ))}
    </div>
  )
}

/** 单把密钥：汇总 + 每日消费柱状图；点开是逐日明细。 */
function KeyCard({
  k,
  days,
  open,
  onToggle,
}: {
  k: UsageKey
  days: number
  open: boolean
  onToggle: () => void
}) {
  const maxCost = Math.max(1, ...k.daily.map((d) => d.cost))
  const today = k.daily.length ? k.daily[k.daily.length - 1].day : 0
  return (
    <div className="glass-panel overflow-hidden rounded-2xl">
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={open}
        className="press block w-full px-3.5 py-3 text-left"
      >
        <div className="flex items-center gap-2">
          <span className="min-w-0 truncate text-[13.5px] font-semibold text-strong">{k.name || `#${k.token_id}`}</span>
          <span className="shrink-0 rounded-full bg-[#eef1f8] px-1.5 py-[1px] text-[10px] font-medium text-[#5b6b8c]">
            {fmtNum(k.requests)} 次
          </span>
          <b className="tnum ml-auto shrink-0 text-[13px] font-semibold text-[#0f9d68]">{fmtUSD(k.cost, 4)}</b>
        </div>
        <div className="mt-1 flex flex-wrap items-center gap-x-3 text-[11px] text-fog-500">
          <span>输入 <b className="tnum text-fog-300">{fmtCompact(k.prompt)}</b></span>
          <span>缓存 <b className="tnum text-[#0f9d9d]">{fmtCompact(k.cache_read)}</b></span>
          <span>输出 <b className="tnum text-[#7c5cf5]">{fmtCompact(k.completion)}</b></span>
        </div>
        <div className="mt-2 flex h-9 items-end gap-[3px]" aria-hidden>
          {k.daily.map((d) => {
            const h = d.cost > 0 ? Math.max(6, Math.round((d.cost / maxCost) * 100)) : 3
            return (
              <span
                key={d.day}
                title={fmtUSD(d.cost, 4)}
                style={{ height: `${h}%` }}
                className={`min-w-[3px] flex-1 rounded-[2px] ${d.day === today ? 'bg-brand-500/70' : 'bg-brand-500/25'}`}
              />
            )
          })}
        </div>
        <div className="mt-1 flex justify-between text-[10px] text-fog-600">
          <span>{k.daily.length ? dayLabel(k.daily[0].day) : ''}</span>
          <span>{days > 1 ? `近 ${days} 天` : '今天'}</span>
          <span>{k.daily.length ? dayLabel(k.daily[k.daily.length - 1].day) : ''}</span>
        </div>
      </button>
      {open ? (
        <div className="anim-fade-up border-t border-ink-700/45 bg-white/35">
          {k.daily
            .filter((d) => d.requests > 0)
            .slice()
            .reverse()
            .map((d) => (
              <div key={d.day} className="flex items-center gap-2 border-b border-ink-700/25 px-3.5 py-1.5 last:border-0">
                <span className="text-[11.5px] text-fog-300">{dayLabel(d.day, true)}</span>
                <span className="tnum text-[11px] text-fog-500">{fmtNum(d.requests)} 次</span>
                <span className="tnum hidden text-[11px] text-fog-500 sm:inline">
                  ↓{fmtCompact(d.prompt)} ⛁{fmtCompact(d.cache_read)} ↑{fmtCompact(d.completion)}
                </span>
                <b className="tnum ml-auto text-[12px] font-semibold text-fog-200">{fmtUSD(d.cost, 4)}</b>
              </div>
            ))}
          {k.daily.every((d) => d.requests === 0) ? (
            <div className="px-3.5 py-2 text-[11.5px] text-fog-500">这段时间没有调用</div>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}

/** 柱状图下方的日期：短格式 11/26，长格式带星期。 */
function dayLabel(day: number, long = false) {
  const d = new Date(day * 1000)
  const md = `${d.getMonth() + 1}/${d.getDate()}`
  if (!long) return md
  return `${md} 周${'日一二三四五六'[d.getDay()]}`
}
