import { useEffect, useRef, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Badge, Button, EmptyState, Input, Skeleton, SkeletonRows, useToast } from '../../components/ui'
import { Segmented } from '../../components/ConsoleHeading'
import { LiveInline } from '../../components/LiveStrip'
import {
  H,
  ListPanel,
  MiniStat,
  MobileList,
  MobileRow,
  TableHead,
  TableScroller,
  Workspace,
  useIsDesktop,
} from '../../components/WorkspaceList'
import { api, fmtNum, fmtUSD, type Analysis, type AnalysisBreakdown } from '../../lib/api'

type RangeKey = 'today' | '7d' | '30d' | 'all'

const RANGES: { key: RangeKey; label: string }[] = [
  { key: 'today', label: '今天' },
  { key: '7d', label: '近 7 天' },
  { key: '30d', label: '近 30 天' },
  { key: 'all', label: '全部' },
]

function rangeStart(r: RangeKey): number {
  if (r === 'all') return 0
  const d = new Date()
  d.setHours(0, 0, 0, 0)
  if (r === 'today') return Math.floor(d.getTime() / 1000)
  const days = r === '7d' ? 7 : 30
  return Math.floor(d.getTime() / 1000) - (days - 1) * 86400
}

/** token 数量按中文习惯缩写：1.2 亿 / 356 万 / 812 */
function fmtTokens(n: number): string {
  if (!n) return '0'
  if (n >= 1e8) return `${(n / 1e8).toFixed(n >= 1e10 ? 1 : 2)} 亿`
  if (n >= 1e4) return `${(n / 1e4).toFixed(n >= 1e6 ? 1 : 2)} 万`
  return fmtNum(n)
}

function fmtMs(ms: number): string {
  if (!ms) return '—'
  if (ms < 1000) return `${Math.round(ms)}ms`
  return `${(ms / 1000).toFixed(ms < 10000 ? 2 : 1)}s`
}

/** 汇总金额：1 美元以上给 2 位就够看，小额沿用全局 4 位口径 */
function fmtMoney(micro: number): string {
  const usd = (micro || 0) / 1e6
  if (Math.abs(usd) >= 1) return '$' + usd.toFixed(2)
  return fmtUSD(micro)
}

/** 每亿 token 价格：图片/音频这类 token 极少的分组没有意义，直接留空 */
function priceCell(r: AnalysisBreakdown, value: number): string {
  if (r.tokens < 10000) return '—'
  return fmtPrice(value)
}

function fmtPrice(v: number): string {
  if (!v) return '—'
  if (v >= 100) return `$${v.toFixed(0)}`
  if (v >= 10) return `$${v.toFixed(1)}`
  return `$${v.toFixed(2)}`
}

/** 延迟分布：把按秒的桶合并成人类可读的区间 */
function latencyBuckets(hist: { sec: number; count: number }[]) {
  const edges: [number, number, string][] = [
    [0, 1, '<1s'],
    [1, 3, '1–3s'],
    [3, 5, '3–5s'],
    [5, 10, '5–10s'],
    [10, 20, '10–20s'],
    [20, 40, '20–40s'],
    [40, 60, '40–60s'],
    [60, 100000, '≥60s'],
  ]
  const out = edges.map(([lo, hi, label]) => ({ label, count: 0, lo, hi }))
  for (const h of hist) {
    const b = out.find((x) => h.sec >= x.lo && h.sec < x.hi)
    if (b) b.count += h.count
  }
  return out
}

function KpiCard({
  label,
  value,
  sub,
  tone = 'default',
  loading,
}: {
  label: string
  value: string
  sub?: string
  tone?: 'default' | 'brand' | 'mint' | 'amber'
  loading?: boolean
}) {
  const toneCls =
    tone === 'brand' ? 'text-brand-400' : tone === 'mint' ? 'text-mint-400' : tone === 'amber' ? 'text-amber-400' : 'text-fog-100'
  return (
    <div className="surface-card flex min-w-0 flex-col gap-1 rounded-xl px-3 py-2.5">
      <span className="text-[11px] uppercase tracking-wide text-fog-500">{label}</span>
      {loading ? (
        <Skeleton className="h-6 w-20" />
      ) : (
        <b className={`tnum text-[17px] font-semibold leading-5 md:text-[20px] md:leading-6 ${toneCls}`}>{value}</b>
      )}
      <span className="line-clamp-2 text-[11px] leading-4 text-fog-500">{sub || '\u00a0'}</span>
    </div>
  )
}

/** 每日 token 堆叠柱（输入 / 输出），纯 div 实现，轻重且能自适应 */
function TokenChart({ days }: { days: Analysis['daily'] }) {
  const max = Math.max(1, ...days.map((d) => d.prompt_tokens + d.completion_tokens))
  return (
    <div className="flex h-[88px] items-end gap-1">
      {days.map((d) => {
        const total = d.prompt_tokens + d.completion_tokens
        const h = (total / max) * 100
        const outputShare = total ? (d.completion_tokens / total) * 100 : 0
        const dt = new Date(d.t * 1000)
        return (
          <div key={d.t} className="group relative flex h-full min-w-0 flex-1 flex-col justify-end">
            <div
              className="relative w-full overflow-hidden rounded-t-[3px] bg-gradient-to-b from-brand-400/80 to-brand-500/40 transition-all duration-300 group-hover:from-brand-300 group-hover:to-brand-400"
              style={{ height: `${Math.max(h, total > 0 ? 2 : 0)}%` }}
            >
              <div
                className="absolute inset-x-0 top-0 bg-mint-400/75"
                style={{ height: `${outputShare}%` }}
                aria-hidden
              />
            </div>
            <div className="pointer-events-none absolute -top-9 left-1/2 z-10 hidden -translate-x-1/2 whitespace-nowrap rounded-lg border border-white/10 bg-ink-900/95 px-2 py-1 text-[11px] text-fog-200 shadow-lg group-hover:block">
              {`${dt.getMonth() + 1}/${dt.getDate()}`} · {fmtTokens(total)}
              <span className="text-fog-500">（输入 {(total ? (d.prompt_tokens / total) * 100 : 0).toFixed(0)}%）</span>
            </div>
            <span className="mt-1.5 truncate text-center text-[10px] text-fog-600">
              {`${dt.getMonth() + 1}/${dt.getDate()}`}
            </span>
          </div>
        )
      })}
    </div>
  )
}

const thCls = 'whitespace-nowrap px-2 py-1.5 text-right font-medium text-fog-500'
const tdCls = 'tnum whitespace-nowrap px-2 py-2 text-right text-[12px] text-fog-300'

function BreakdownTable({ rows, kind }: { rows: AnalysisBreakdown[]; kind: 'model' | 'channel' }) {
  if (rows.length === 0) {
    return <EmptyState title="这个范围内没有调用" desc="换个时间范围或确认有流量进来。" />
  }
  return (
    <div className="overflow-auto">
      <table className="w-full min-w-[860px] border-collapse text-[12px]">
        <thead>
          <tr className="border-b border-white/[0.06]">
            <th className="px-2 py-1.5 text-left font-medium text-fog-500">{kind === 'model' ? '模型' : '渠道'}</th>
            <th className={thCls}>请求</th>
            <th className={thCls}>输入 / 输出</th>
            <th className={thCls}>消费</th>
            <th className={thCls}>实付 / 亿</th>
            {kind === 'model' && <th className={thCls}>牌价 / 亿</th>}
            {kind === 'model' && <th className={thCls}>折扣</th>}
            <th className={thCls}>平均耗时</th>
            <th className={thCls}>P95</th>
            <th className={thCls}>成功率</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => {
            const failed = r.requests - Math.round((r.ok_rate / 100) * r.requests)
            const discount = r.list_per_100m > 0 ? (r.cost_per_100m / r.list_per_100m) * 100 : 0
            return (
              <tr key={r.key} className="border-b border-white/[0.04] transition-colors last:border-0 hover:bg-white/[0.03]">
                <td className="max-w-[220px] truncate px-2 py-2 text-left font-mono text-[12px] text-fog-200" title={r.name}>
                  {r.name}
                </td>
                <td className={tdCls}>
                  {fmtNum(r.requests)}
                  {failed > 0 && <span className="ml-1 text-rose-400/80">−{failed}</span>}
                </td>
                <td className={tdCls}>
                  {fmtTokens(r.prompt_tokens)} / {fmtTokens(r.completion_tokens)}
                </td>
                <td className={`${tdCls} text-fog-100`}>{fmtMoney(r.cost)}</td>
                <td className={`${tdCls} text-mint-400`}>{priceCell(r, r.cost_per_100m)}</td>
                {kind === 'model' && <td className={tdCls}>{priceCell(r, r.list_per_100m)}</td>}
                {kind === 'model' && (
                  <td className={tdCls}>
                    {r.list_per_100m > 0 ? (
                      <span className={discount < 50 ? 'text-mint-400' : 'text-fog-400'}>{discount.toFixed(1)}%</span>
                    ) : (
                      '—'
                    )}
                  </td>
                )}
                <td className={tdCls}>{fmtMs(r.avg_duration_ms)}</td>
                <td className={tdCls}>{fmtMs(r.p95_ms)}</td>
                <td className={tdCls}>
                  <span className={r.ok_rate >= 99 ? 'text-mint-400' : r.ok_rate >= 95 ? 'text-amber-400' : 'text-rose-400'}>
                    {r.ok_rate.toFixed(r.ok_rate > 99.9 && r.ok_rate < 100 ? 2 : 1)}%
                  </span>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

export default function Insights() {
  const toast = useToast()
  const desktop = useIsDesktop()
  const navigate = useNavigate()
  const [range, setRange] = useState<RangeKey>('7d')
  const seq = useRef(0)
  const [modelInput, setModelInput] = useState('')
  useEffect(() => {
    const timer = window.setTimeout(() => setModel(modelInput.trim()), 350)
    return () => window.clearTimeout(timer)
  }, [modelInput])
  const [model, setModel] = useState('')
  const [tab, setTab] = useState<'model' | 'channel'>('model')
  const [data, setData] = useState<Analysis | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)

  const load = async (soft = false) => {
    const request = ++seq.current
    if (soft) setRefreshing(true)
    else setLoading(true)
    try {
      const params: Record<string, string | number> = {}
      const start = rangeStart(range)
      if (start > 0) params.start = start
      if (model.trim()) params.model = model.trim()
      const d = await api.analysis(params)
      if (seq.current === request) setData(d)
    } catch (e) {
      if (seq.current !== request) return
      if (!soft) setData(null)
      toast('error', e instanceof Error ? e.message : '统计加载失败')
    } finally {
      if (request === seq.current) {
        setLoading(false)
        setRefreshing(false)
      }
    }
  }

  useEffect(() => {
    void load()
    return () => { seq.current++ }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [range, model])

  const t = data?.totals
  const hist = useMemo(() => latencyBuckets(data?.latency_hist ?? []), [data])
  const histTotal = hist.reduce((s, x) => s + x.count, 0)
  const histMax = Math.max(1, ...hist.map((x) => x.count))
  const rows = tab === 'model' ? (data?.models ?? []) : (data?.channels ?? [])
  const cacheHit = t && t.tokens ? ((t.cache_read_tokens || 0) / Math.max(1, t.tokens + (t.cache_read_tokens || 0))) * 100 : 0

  return (
    <Workspace className="overflow-y-auto">
      <section className="jl-intro glass-panel shrink-0 overflow-hidden rounded-2xl">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2 px-3.5 py-2 md:px-4 md:py-2.5">
          <h1 className="jl-caption shrink-0 whitespace-nowrap text-lg md:text-xl font-semibold tracking-tight text-strong">统计分析</h1>
          <LiveInline scope="all" />
          <div className="ml-auto flex items-center gap-1.5">
            <Button size="sm" variant="outline" loading={refreshing} onClick={() => void load(true)}>
              刷新
            </Button>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2 border-t border-ink-700/45 bg-white/35 px-3.5 py-2 md:px-4">
          <Segmented
            ariaLabel="时间范围"
            value={range}
            options={RANGES.map((r) => ({ key: r.key, label: r.label }))}
            onChange={(r) => setRange(r)}
          />
          <div className="relative min-w-0 flex-1 sm:max-w-[220px]">
            <Input
              value={modelInput}
              onChange={(e) => setModelInput(e.target.value)}
              placeholder="只看某个模型"
              className="h-8 pl-7 text-[12.5px]"
              aria-label="按模型筛选"
            />
            <svg
              viewBox="0 0 24 24"
              className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-fog-500"
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
            >
              <path d="M4 7h16M4 12h10M4 17h6" strokeLinecap="round" />
            </svg>
          </div>
          <span className="ml-auto hidden text-[11px] text-fog-500 xl:block">延迟取自成功请求，按秒分桶估算</span>
        </div>
      </section>

      <div className="grid grid-cols-2 gap-2.5 lg:grid-cols-4">
        <KpiCard
          label="Token 总用量"
          value={t ? fmtTokens(t.tokens) : '—'}
          sub={t ? `输入 ${fmtTokens(t.prompt_tokens)} · 输出 ${fmtTokens(t.completion_tokens)}` : ''}
          tone="brand"
          loading={loading}
        />
        <KpiCard
          label="消费 / 每亿 token"
          value={t ? fmtMoney(t.cost) : '—'}
          sub={t ? `实付 ${fmtPrice(t.cost_per_100m)} / 亿` : ''}
          tone="mint"
          loading={loading}
        />
        <KpiCard
          label="平均耗时 · P95"
          value={t ? `${fmtMs(t.avg_duration_ms)} · ${fmtMs(t.p95_ms)}` : '—'}
          sub={t ? `P50 ${fmtMs(t.p50_ms)} · 首字 ${fmtMs(t.avg_first_token_ms)}` : ''}
          loading={loading}
        />
        <KpiCard
          label="成功率 · 吞吐"
          value={t ? `${t.ok_rate.toFixed(t.ok_rate > 99.9 && t.ok_rate < 100 ? 2 : 1)}%` : '—'}
          sub={t ? `${fmtNum(t.requests)} 次请求 · ${fmtNum(Math.round(t.tokens_per_sec))} tokens/s` : ''}
          tone={t && t.ok_rate < 95 ? 'amber' : 'default'}
          loading={loading}
        />
      </div>

      <div className="grid gap-2.5 lg:grid-cols-[1fr_1fr]">
        <div className="surface-card rounded-xl px-3 py-2.5">
          <div className="mb-2 flex items-center justify-between gap-2">
            <span className="text-[12px] text-fog-400">每日 Token 用量</span>
            <span className="flex items-center gap-3 text-[11px] text-fog-500">
              <span className="flex items-center gap-1">
                <i className="size-2 rounded-sm bg-brand-400/80" />
                输入
              </span>
              <span className="flex items-center gap-1">
                <i className="size-2 rounded-sm bg-mint-400/70" />
                输出
              </span>
            </span>
          </div>
          {loading ? (
            <Skeleton className="h-[88px] w-full" />
          ) : (data?.daily.length ?? 0) === 0 ? (
            <div className="flex h-[88px] items-center justify-center text-[12px] text-fog-500">这个范围没有调用</div>
          ) : (
            <TokenChart days={data!.daily} />
          )}
        </div>

        <div className="surface-card rounded-xl px-3 py-2.5">
          <div className="mb-2 flex items-center justify-between">
            <span className="text-[12px] text-fog-400">耗时分布</span>
            <span className="text-[11px] text-fog-500">缓存读占比 {cacheHit.toFixed(0)}%</span>
          </div>
          {loading ? (
            <Skeleton className="h-[88px] w-full" />
          ) : (
            <div className="space-y-1.5">
              {hist.map((b) => (
                <div key={b.label} className="flex items-center gap-2">
                  <span className="w-[52px] shrink-0 text-right text-[11px] text-fog-500">{b.label}</span>
                  <div className="h-2.5 flex-1 overflow-hidden rounded-full bg-white/[0.05]">
                    <div
                      className="h-full rounded-full bg-gradient-to-r from-brand-500/70 to-brand-300/80 transition-all duration-500"
                      style={{ width: `${(b.count / histMax) * 100}%` }}
                    />
                  </div>
                  <span className="tnum w-[52px] shrink-0 text-right text-[11px] text-fog-400">
                    {histTotal ? ((b.count / histTotal) * 100).toFixed(1) : '0'}%
                  </span>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      <ListPanel
        className="max-lg:flex-none"
        title="按模型 / 渠道拆解"
        count={loading ? undefined : `${fmtNum(rows.length)} 项`}
        desc="实付 / 亿 = 该组真实扣费折算到一亿 token 的价格；牌价 / 亿按当前模型定价与真实输入输出比例折算，折扣即二者的比值。"
        actions={
          <Segmented
            ariaLabel="拆分维度"
            value={tab}
            options={[
              { key: 'model', label: '模型' },
              { key: 'channel', label: '渠道' },
            ]}
            onChange={(v) => setTab(v)}
          />
        }
      >
        {loading ? (
          desktop ? (
            <TableScroller minWidth={900}>
              <TableHead>
                <H>{tab === 'model' ? '模型' : '渠道'}</H>
                <H className="text-right">请求</H>
                <H className="text-right">输入 / 输出</H>
                <H className="text-right">消费</H>
                <H className="text-right">实付 / 亿</H>
                {tab === 'model' && <H className="text-right">牌价 / 亿</H>}
                <H className="text-right">平均耗时</H>
                <H className="text-right">P95</H>
              </TableHead>
              <tbody><SkeletonRows rows={6} cols={tab === 'model' ? 8 : 6} /></tbody>
            </TableScroller>
          ) : (
            <div className="space-y-2 p-3">
              {Array.from({ length: 4 }).map((_, i) => (
                <Skeleton key={i} className="h-16 w-full" />
              ))}
            </div>
          )
        ) : desktop ? (
          <BreakdownTable rows={rows} kind={tab} />
        ) : (
          <MobileList className="max-lg:max-h-none max-lg:flex-none max-lg:overflow-visible">
            {rows.map((r) => {
              const discount = r.list_per_100m > 0 ? (r.cost_per_100m / r.list_per_100m) * 100 : 0
              return (
                <MobileRow
                  key={r.key}
                  title={r.name}
                  badge={
                    r.ok_rate >= 99 ? (
                      <Badge tone="success">稳</Badge>
                    ) : r.ok_rate >= 95 ? (
                      <Badge tone="warn">{r.ok_rate.toFixed(1)}%</Badge>
                    ) : (
                      <Badge tone="danger">{r.ok_rate.toFixed(1)}%</Badge>
                    )
                  }
                  subtitle={`${fmtNum(r.requests)} 请求 · ${fmtTokens(r.tokens)} tokens`}
                  onOpen={() => {
                    // 模型行：直接筛到这个模型；渠道行：跳到连通性页测它
                    if (tab === 'model') setModelInput(r.name)
                    else navigate('/admin/health')
                  }}
                  meta={
                    <>
                      <MiniStat label="消费">{fmtMoney(r.cost)}</MiniStat>
                      <MiniStat label="每亿">{priceCell(r, r.cost_per_100m)}</MiniStat>
                      <MiniStat label="均耗时">{fmtMs(r.avg_duration_ms)}</MiniStat>
                      {tab === 'model' && r.list_per_100m > 0 && (
                        <MiniStat label="折扣">{discount.toFixed(1)}%</MiniStat>
                      )}
                    </>
                  }
                />
              )
            })}
          </MobileList>
        )}
      </ListPanel>
    </Workspace>
  )
}
