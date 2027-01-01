import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, fmtNum, type Group, type GroupCategory, type MarketModel } from '../../lib/api'
import { Badge, Button, CopyButton, EmptyState, Input, Skeleton } from '../../components/ui'
import { ListPanel, Workspace } from '../../components/WorkspaceList'

/**
 * 用户端「模型广场」：一个模型一张卡片，卡片上直接给出价格、分组、今日用量与
 * 近 50 次调用的健康度，点开再看完整定价与全部分组。
 *
 * - 排序由后端给：按今日调用次数从高到低（没人用的排后面按名字）。
 * - 健康度只算对话调用，工具能力（/v1/tools/*、服务端搜索）不计入。
 * - 价格口径：input/output/cache_* 是美元 / 1M tokens，per_request_price 是美元 / 次。
 */

const FOCUS = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60'

const ALL = 'all'
const UNCATEGORIZED = '__none'

const errMsg = (e: unknown) => (e instanceof Error && e.message ? e.message : '加载失败，请稍后重试')

// ---------- 价格格式化 ----------

const decimalFormats = new Map<number, Intl.NumberFormat>()
function decimal(n: number, digits: number): string {
  let f = decimalFormats.get(digits)
  if (!f) {
    f = new Intl.NumberFormat('en-US', { maximumFractionDigits: digits })
    decimalFormats.set(digits, f)
  }
  return f.format(n)
}

/** 每 1M tokens 的单价（美元）。 */
export function fmtPrice(n: number, sig = 3): string {
  const v = Number.isFinite(n) ? n : 0
  if (v === 0) return '$0'
  const abs = Math.abs(v)
  const digits = abs >= 1 ? 2 : Math.min(8, Math.max(0, sig - 1 - Math.floor(Math.log10(abs))))
  const body = decimal(abs, digits)
  if (body === '0') return '<$0.0001'
  return `${v < 0 ? '-$' : '$'}${body}`
}

/** 分组倍率：×0.08、×1、×1.5，最多 3 位小数并去尾零。 */
function fmtRatio(n: number): string {
  const v = Number.isFinite(n) ? n : 1
  return v.toFixed(3).replace(/\.?0+$/, '')
}

/** 阶梯计价的一档（价格单位同模型：美元 / 1M tokens）。 */
type PriceTier = {
  min: number
  max: number
  input: number
  output: number
  cache_read: number
  cache_write: number
}

/** 解析后端给的 tiers JSON；空串、`[]`、脏数据都返回空数组，不抛错。 */
function parseTiers(raw: string): PriceTier[] {
  if (!raw || raw === '[]') return []
  try {
    const arr = JSON.parse(raw)
    if (!Array.isArray(arr)) return []
    return arr
      .filter((t) => t && typeof t === 'object')
      .map((t) => ({
        min: Number(t.min) || 0,
        max: Number(t.max) || 0,
        input: Number(t.input) || 0,
        output: Number(t.output) || 0,
        cache_read: Number(t.cache_read) || 0,
        cache_write: Number(t.cache_write) || 0,
      }))
      .filter((t) => t.input > 0 || t.output > 0)
      .sort((a, b) => a.min - b.min)
  } catch {
    return []
  }
}

/** token 数 → 「272K」/「1M」。 */
function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0'
  if (n >= 1_000_000) return `${decimal(n / 1_000_000, n % 1_000_000 === 0 ? 0 : 1)}M`
  if (n >= 1000) return `${decimal(n / 1000, n % 1000 === 0 ? 0 : 1)}K`
  return String(n)
}

/** 毫秒 → 「2.3s」/「840ms」。 */
function fmtMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '—'
  return ms < 1000 ? `${Math.round(ms)}ms` : `${(ms / 1000).toFixed(ms < 10000 ? 1 : 0)}s`
}

const isPerCall = (m: MarketModel) => (m.per_request_price ?? 0) > 0

/** 没有可用分组 = 目前没有任何渠道在服务该模型。 */
const isPendingModel = (m: MarketModel) => (m.groups ?? []).length === 0

/** 分组名里常带【稳定】【不降智】等运营标签，卡片上只保留品牌主体。 */
function groupLabel(g: Group): string {
  const short = (g.name || '').replace(/【[^】]*】/g, '').replace(/\s+/g, ' ').trim()
  // 去掉开头的 🚀 等运营符号，卡片上只留主体名，窄屏也能多塞下几个分组。
  const clean = short.replace(/^[^\p{L}\p{N}]+/u, '').trim()
  return clean || short || g.display_name || g.name
}

/** 分组名去掉 【】 但保留内容，用来区分同名分组（如 Claude-Kiro 企业 / 稳定）。 */
function groupLabelFull(g: Group): string {
  const name = (g.name || '').replace(/^[^\p{L}\p{N}]+/u, '')
  const head = name.split('【')[0].replace(/\s+/g, ' ').trim()
  const bracket = name.match(/【([^】]*)】/)
  const base = bracket ? `${head} ${bracket[1]}`.trim() : name.trim()
  return base || groupLabel(g)
}

function groupTitle(g: Group): string {
  return [g.name, g.display_name, `倍率 ×${fmtRatio(g.ratio)}`].filter(Boolean).join(' · ')
}

// ---------- 小组件 ----------

function Tag({ children, tone = 'neutral' }: { children: ReactNode; tone?: 'neutral' | 'brand' | 'warn' }) {
  const cls =
    tone === 'brand'
      ? 'border-brand-500/25 bg-brand-500/10 text-brand-400'
      : tone === 'warn'
        ? 'border-amber-400/30 bg-amber-400/10 text-amber-500'
        : 'border-ink-700/80 bg-white/60 text-fog-500'
  return (
    <span
      className={`inline-flex h-[18px] shrink-0 items-center whitespace-nowrap rounded-full border px-1.5 text-[10.5px] leading-none ${cls}`}
    >
      {children}
    </span>
  )
}

interface GroupInfo {
  group: Group
  category: GroupCategory | null
}

function CatChip({
  active,
  label,
  icon,
  count,
  title,
  onClick,
}: {
  active: boolean
  label: string
  icon?: string
  count: number
  title?: string
  onClick: () => void
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      title={title}
      onClick={onClick}
      className={`jl-category press inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-[3px] text-[11.5px] font-medium ${FOCUS} ${
        active
          ? 'border-brand-500 bg-brand-500 text-white shadow-[0_5px_12px_-7px_#3855cf]'
          : 'border-ink-700/80 bg-white/55 text-fog-400 hover:border-brand-500/35 hover:bg-white hover:text-strong'
      }`}
    >
      {icon ? <span aria-hidden>{icon}</span> : null}
      <span className="whitespace-nowrap">{label}</span>
      <span className={`tnum text-[10.5px] ${active ? 'text-white/80' : 'text-fog-500'}`}>{count}</span>
    </button>
  )
}

function LoadError({ message, onRetry }: { message: string; onRetry: () => void }) {
  return (
    <div className="flex flex-col items-center justify-center gap-2 px-4 py-14 text-center">
      <div className="grid size-11 place-items-center rounded-2xl border border-rose-400/25 bg-rose-500/10 text-rose-400">
        <svg viewBox="0 0 24 24" className="size-5" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round">
          <path d="M12 8v5M12 16.5v.5M10.3 3.9 2.6 17.2A2 2 0 0 0 4.3 20h15.4a2 2 0 0 0 1.7-2.8L13.7 3.9a2 2 0 0 0-3.4 0Z" />
        </svg>
      </div>
      <div className="text-[13px] font-medium text-strong">模型广场加载失败</div>
      <div className="max-w-xs text-[12px] leading-5 text-fog-500">{message}</div>
      <Button size="sm" variant="outline" onClick={onRetry}>
        重新加载
      </Button>
    </div>
  )
}

type RecentCall = { t: number; ok: boolean; ms: number; f: number }

/** 近 50 次调用的可用性条：左旧右新，绿=成功、红=失败、灰=没数据。 */
function HealthBar({ recent }: { recent: RecentCall[] }) {
  const calls = [...recent].reverse() // 后端给的是新→旧，这里翻成旧→新
  const total = calls.length
  const ok = calls.filter((r) => r.ok).length
  const oks = calls.filter((r) => r.ok)
  const avgFrt = oks.length > 0 ? oks.reduce((s, r) => s + (r.f || 0), 0) / oks.length : 0
  const empty = Math.max(0, 50 - total)
  return (
    <span className="flex min-w-0 flex-1 items-center gap-1.5">
      <span className="flex h-[7px] min-w-0 flex-1 items-stretch gap-[1px] overflow-hidden" aria-hidden>
        {Array.from({ length: empty }).map((_, i) => (
          <span key={`e${i}`} className="min-w-[1px] flex-1 rounded-[1px] bg-ink-700/35" />
        ))}
        {calls.map((r, i) => (
          <span
            key={i}
            title={`${r.ok ? '成功' : '失败'} · 总耗时 ${fmtMs(r.ms)}${r.f ? ` · 首字 ${fmtMs(r.f)}` : ''}`}
            className={`min-w-[1px] flex-1 rounded-[1px] ${r.ok ? 'bg-mint-400/85' : 'bg-rose-400/85'}`}
          />
        ))}
      </span>
      <span className="tnum shrink-0 whitespace-nowrap text-[10px] leading-4 text-fog-500">
        {total > 0 ? `${ok}/${total}` : '—'}
        {total > 0 && avgFrt > 0 ? ` · ${fmtMs(avgFrt)}` : ''}
      </span>
    </span>
  )
}

/** 一行分组 + 该分组的可用性条（不同分组质量不同，分开看）。 */
function GroupHealthRow({
  info,
  stat,
  label,
}: {
  info: GroupInfo
  stat?: { today_requests: number; today_ok: number; recent: RecentCall[] }
  label?: string
}) {
  const g = info.group
  return (
    <div className="flex min-w-0 items-center gap-1.5">
      <span
        title={groupTitle(g)}
        className="inline-flex h-[17px] max-w-[9rem] shrink-0 items-center gap-1 rounded border border-ink-700/70 bg-white/55 px-1 text-[10.5px] leading-none text-fog-400"
      >
        <span className="truncate">{label ?? groupLabel(g)}</span>
        <span className="tnum shrink-0 text-fog-500">×{fmtRatio(g.ratio)}</span>
      </span>
      <HealthBar recent={stat?.recent ?? []} />
    </div>
  )
}

// ---------- 模型卡片 ----------

function ModelCard({
  model,
  groups,
  expanded,
  onToggle,
}: {
  model: MarketModel
  groups: GroupInfo[]
  expanded: boolean
  onToggle: () => void
}) {
  const m = model
  const perCall = isPerCall(m)
  const tiers = parseTiers(m.tiers)
  const pending = isPendingModel(m)
  const today = m.today_requests ?? 0
  const todayOK = m.today_ok ?? 0
  const failRate = today > 0 ? Math.round(((today - todayOK) / today) * 1000) / 10 : 0
  const groupStats = m.group_stats ?? {}
  const shown = groups.slice(0, 4)
  // 两个分组去掉【】后可能同名（Claude-Kiro 企业/稳定），同名时改用带后缀的全名。
  const labels = new Map<string, string>()
  for (const g of groups) {
    const short = groupLabel(g.group)
    const dup = groups.some((x) => x !== g && groupLabel(x.group) === short)
    labels.set(g.group.name, dup ? groupLabelFull(g.group) : short)
  }
  const rest = groups.length - shown.length

  return (
    <article className="market-card overflow-hidden rounded-xl border border-ink-700 bg-white">
      <div
        role="button"
        tabIndex={0}
        onClick={onToggle}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault()
            onToggle()
          }
        }}
        aria-expanded={expanded}
        className={`cursor-pointer px-4 pt-3 ${FOCUS} ${expanded ? 'pb-2' : 'pb-3'}`}
      >
        <div className="flex min-w-0 items-center gap-1.5">
          <span className="jl-model-name truncate text-[13px] font-semibold text-strong">{m.name}</span>
          {perCall ? <Tag tone="brand">按次</Tag> : null}
          {pending ? <Tag tone="warn">暂未开放</Tag> : null}
          <span className="ml-auto flex shrink-0 items-center gap-1.5">
            <span className="tnum text-[10.5px] text-fog-500">今日 {fmtNum(today)} 次</span>
            <svg
              viewBox="0 0 24 24"
              className={`size-3.5 shrink-0 text-fog-500 transition-transform duration-150 ${expanded ? 'rotate-180' : ''}`}
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
            >
              <path d="m6 9 6 6 6-6" />
            </svg>
          </span>
        </div>

        <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11.5px] leading-4 text-fog-500">
          {perCall ? (
            <span className="whitespace-nowrap">
              按次 <b className="tnum text-[12px] font-semibold text-strong">{fmtPrice(m.per_request_price, 4)}</b>
            </span>
          ) : (
            <>
              <span className="whitespace-nowrap">
                输入 <b className="tnum text-[12px] font-semibold text-strong">{fmtPrice(m.input_price)}</b>
              </span>
              <span className="whitespace-nowrap">
                输出 <b className="tnum text-[12px] font-semibold text-strong">{fmtPrice(m.output_price)}</b>
              </span>
              {m.cache_read_price > 0 ? (
                <span className="hidden whitespace-nowrap sm:inline">
                  缓存读 <b className="tnum font-medium text-fog-400">{fmtPrice(m.cache_read_price)}</b>
                </span>
              ) : null}
              <span className="whitespace-nowrap text-[10.5px] text-fog-600">/1M tokens</span>
            </>
          )}
        </div>

        {groups.length > 0 ? (
          <div className="mt-1.5 space-y-[3px] pb-0.5">
            {shown.map((g) => (
              <GroupHealthRow key={g.group.name} info={g} stat={groupStats[g.group.name]} label={labels.get(g.group.name)} />
            ))}
            {rest > 0 ? <span className="block text-[10.5px] text-fog-500">另有 {rest} 个分组，展开查看</span> : null}
          </div>
        ) : (
          <p className="mt-1.5 pb-0.5 text-[11px] text-fog-500">暂无可用分组</p>
        )}
      </div>

      {expanded ? (
        <div className="border-t border-ink-700/50 px-3 py-2.5 text-[12px] leading-5">
          <div className="mb-3 flex items-center justify-between gap-2">
            <code className="min-w-0 select-all break-all text-strong">{m.name}</code>
            <CopyButton text={m.name} label="复制模型名" />
          </div>
          {m.description ? <p className="mb-2 text-[11.5px] leading-5 text-fog-400">{m.description}</p> : null}

          <div className="mb-2 flex flex-wrap gap-x-3 gap-y-1 rounded-lg border border-ink-700/55 bg-white/45 px-2 py-1.5 text-[11px] text-fog-500">
            <span>
              今日调用 <b className="tnum text-[12px] font-semibold text-strong">{fmtNum(today)}</b> 次
            </span>
            <span>
              成功 <b className={`tnum text-[12px] font-semibold ${failRate >= 30 ? 'text-rose-400' : 'text-strong'}`}>{fmtNum(todayOK)}</b>
            </span>
            {today > 0 ? (
              <span>
                失败率 <b className="tnum text-[12px] font-semibold text-strong">{failRate}%</b>
              </span>
            ) : null}
          </div>

          <div className="grid grid-cols-2 gap-1.5 sm:grid-cols-3">
            {[
              { label: '输入 /1M', value: perCall && m.input_price <= 0 ? '—' : fmtPrice(m.input_price) },
              { label: '输出 /1M', value: perCall && m.output_price <= 0 ? '—' : fmtPrice(m.output_price) },
              { label: '缓存读 /1M', value: m.cache_read_price > 0 ? fmtPrice(m.cache_read_price) : '—' },
              { label: '缓存写 /1M', value: m.cache_write_price > 0 ? fmtPrice(m.cache_write_price) : '—' },
              { label: '按次 /次', value: perCall ? fmtPrice(m.per_request_price, 4) : '—' },
            ].map((it) => (
              <div key={it.label} className="rounded-lg border border-ink-700/55 bg-white/50 px-2 py-1">
                <div className="text-[10px] text-fog-500">{it.label}</div>
                <div className="tnum text-[12.5px] font-semibold text-strong">{it.value}</div>
              </div>
            ))}
          </div>

          <div className="mt-2">
            <div className="mb-1 flex items-baseline justify-between text-[11px] text-fog-500">
              <span>分组健康度（近 50 次调用）</span>
              <span className="tnum">{pending ? '暂未开放' : `${groups.length} 个`}</span>
            </div>
            {groups.length > 0 ? (
              <div className="rounded-lg border border-ink-700/55 bg-white/45 px-2 py-0.5">
                {groups.map((g) => {
                  const st = groupStats[g.group.name]
                  const calls = st?.recent ?? []
                  const total = calls.length
                  const ok = calls.filter((r) => r.ok).length
                  const oks = calls.filter((r) => r.ok)
                  const avgFrt = oks.length > 0 ? oks.reduce((s, r) => s + (r.f || 0), 0) / oks.length : 0
                  const avgMs = total > 0 ? calls.reduce((s, r) => s + (r.ms || 0), 0) / total : 0
                  return (
                    <div
                      key={g.group.name}
                      className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 border-t border-ink-700/40 py-1 text-[11px] text-fog-500 first:border-t-0"
                    >
                      <span className="inline-flex max-w-full items-center gap-1 rounded-md border border-ink-700/60 bg-white/55 px-1.5 py-[2px] text-[11px] leading-4 text-fog-400">
                        <span className="truncate">{labels.get(g.group.name) ?? groupLabel(g.group)}</span>
                        <span className="tnum shrink-0 text-fog-500">×{fmtRatio(g.group.ratio)}</span>
                      </span>
                      <span>
                        今日 <b className="tnum font-semibold text-strong">{fmtNum(st?.today_requests ?? 0)}</b> 次
                      </span>
                      <span>
                        成功 <b className="tnum font-semibold text-strong">{fmtNum(st?.today_ok ?? 0)}</b>
                      </span>
                      <span>
                        近50条 <b className="tnum font-semibold text-strong">{total > 0 ? `${ok}/${total}` : '—'}</b>
                        {total > 0 && avgFrt > 0 ? ` · 首字 ${fmtMs(avgFrt)}` : ''}
                        {total > 0 ? ` · 均 ${fmtMs(avgMs)}` : ''}
                      </span>
                    </div>
                  )
                })}
              </div>
            ) : (
              <p className="rounded-lg border border-ink-700/60 bg-white/50 px-2 py-1.5 text-[11px] leading-5 text-fog-500">
                该模型暂未开放：目前没有渠道在服务它，接入后会自动出现在这里。
              </p>
            )}
          </div>

          {tiers.length > 0 && !perCall ? (
            <div className="mt-2 rounded-lg border border-amber-400/25 bg-amber-400/[0.08] px-2 py-1.5">
              <div className="mb-1 text-[11px] font-medium text-amber-300/90">阶梯计价（按总 token 判档，跨档整单按高档单价计）</div>
              <div className="space-y-0.5 text-[11px] leading-5 text-fog-400">
                {[
                  {
                    key: `base-${tiers[0].min}`,
                    range: tiers[0].min > 0 ? `≤${fmtTokens(tiers[0].min)}` : '全部用量',
                    input: m.input_price,
                    output: m.output_price,
                    cacheRead: m.cache_read_price,
                  },
                  ...tiers.map((t) => ({
                    key: `${t.min}-${t.max}`,
                    range: t.max > 0 ? `${fmtTokens(t.min)}~${fmtTokens(t.max)}` : `>${fmtTokens(t.min)}`,
                    input: t.input,
                    output: t.output,
                    cacheRead: t.cache_read,
                  })),
                ].map((row) => (
                  <div key={row.key} className="flex flex-wrap items-baseline gap-x-2">
                    <span className="tnum shrink-0 text-fog-500">{row.range}</span>
                    <span className="tnum">
                      输入 <b className="font-semibold text-strong">{fmtPrice(row.input)}</b>/M
                    </span>
                    <span className="tnum">
                      输出 <b className="font-semibold text-strong">{fmtPrice(row.output)}</b>/M
                    </span>
                    {row.cacheRead > 0 ? (
                      <span className="tnum">
                        缓存读 <b className="font-semibold text-strong">{fmtPrice(row.cacheRead)}</b>/M
                      </span>
                    ) : null}
                  </div>
                ))}
              </div>
              <p className="mt-1 text-[10.5px] leading-4 text-fog-600">
                判档用量 = prompt + completion 的总 token；一旦越档，整单都按该档单价重算，不是只对超出部分加价。实付单价再乘分组倍率。
              </p>
            </div>
          ) : null}

          <p className="mt-2 text-[10.5px] leading-4 text-fog-600">
            最终费用 = 模型单价 × tokens 用量 × 分组倍率；按次计费直接按次扣费。
          </p>
        </div>
      ) : null}
    </article>
  )
}

// ---------- 页面 ----------

interface MarketPayload {
  models: MarketModel[]
  categories: GroupCategory[]
}

export default function ModelPlaza() {
  const [data, setData] = useState<MarketPayload | null>(null)
  const [loading, setLoading] = useState(true)
  const [failed, setFailed] = useState<string | null>(null)
  const [order, setOrder] = useState('popular')
  const [query, setQuery] = useState('')
  const [category, setCategory] = useState<string>(ALL)
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set())
  const [toolInfo, setToolInfo] = useState(false)

  const load = useCallback(async () => {
    setLoading(true)
    setFailed(null)
    try {
      const res = await api.modelMarket()
      setData({
        models: Array.isArray(res.data) ? res.data : [],
        categories: Array.isArray(res.categories) ? res.categories : [],
      })
    } catch (e) {
      setFailed(errMsg(e))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const models = useMemo(() => data?.models ?? [], [data])
  const categories = useMemo(() => data?.categories ?? [], [data])

  const orderedCategories = useMemo(
    () =>
      [...categories].sort(
        (a, b) => (a.sort ?? 0) - (b.sort ?? 0) || (a.name ?? '').localeCompare(b.name ?? '', 'zh-CN'),
      ),
    [categories],
  )

  /** 分组名 -> 分组信息 + 所属分类。 */
  const groupIndex = useMemo(() => {
    const map = new Map<string, GroupInfo>()
    for (const c of orderedCategories) {
      for (const g of c.groups ?? []) {
        if (!map.has(g.name)) map.set(g.name, { group: g, category: c })
      }
    }
    return map
  }, [orderedCategories])

  const groupOrder = useMemo(() => {
    const map = new Map<string, number>()
    orderedCategories.forEach((c, i) => map.set(c.name, i))
    return map
  }, [orderedCategories])

  /** 模型 -> 分类名；空串表示未分类。 */
  const categoryOf = useMemo(() => {
    const map = new Map<string, string>()
    for (const m of models) {
      const names = new Set(m.groups ?? [])
      let hit = ''
      for (const c of orderedCategories) {
        if ((c.groups ?? []).some((g) => names.has(g.name))) {
          hit = c.name
          break
        }
      }
      map.set(m.name, hit)
    }
    return map
  }, [models, orderedCategories])

  /** 模型 -> 分组（按倍率从低到高，最划算的排前面）。 */
  const groupsByModel = useMemo(() => {
    const map = new Map<string, GroupInfo[]>()
    for (const m of models) {
      const list: GroupInfo[] = (m.groups ?? []).map(
        (name) => groupIndex.get(name) ?? { group: { name, display_name: name, ratio: 1 }, category: null },
      )
      list.sort(
        (a, b) =>
          (a.group.ratio ?? 1) - (b.group.ratio ?? 1) ||
          (a.group.display_name || a.group.name).localeCompare(b.group.display_name || b.group.name, 'zh-CN'),
      )
      map.set(m.name, list)
    }
    return map
  }, [models, groupIndex])

  const groupCount = useMemo(() => new Set(models.flatMap((m) => m.groups ?? [])).size, [models])
  const perCallCount = useMemo(() => models.filter(isPerCall).length, [models])
  const minRatio = useMemo(() => {
    let min = Number.POSITIVE_INFINITY
    groupsByModel.forEach((list) =>
      list.forEach((g) => {
        const r = g.group.ratio ?? 1
        if (r >= 0 && r < min) min = r
      }),
    )
    return Number.isFinite(min) ? min : 1
  }, [groupsByModel])

  const counts = useMemo(() => {
    const map = new Map<string, number>()
    for (const m of models) {
      if (isPendingModel(m)) continue
      const key = categoryOf.get(m.name) || UNCATEGORIZED
      map.set(key, (map.get(key) ?? 0) + 1)
    }
    return map
  }, [models, categoryOf])

  const q = query.trim().toLowerCase()

  const searched = useMemo(() => {
    if (!q) return models
    return models.filter((m) => {
      if ((m.name ?? '').toLowerCase().includes(q)) return true
      if ((m.display_name ?? '').toLowerCase().includes(q)) return true
      return (m.groups ?? []).some(
        (name) =>
          name.toLowerCase().includes(q) ||
          (groupIndex.get(name)?.group.display_name ?? '').toLowerCase().includes(q),
      )
    })
  }, [models, q, groupIndex])

  const filtered = useMemo(() => {
    const list =
      category === ALL
        ? searched
        : searched.filter((m) => {
            if (isPendingModel(m)) return false
            return (categoryOf.get(m.name) || UNCATEGORIZED) === category
          })
    // 后端已按今日调用频率排好序，这里只在同分类内保持稳定。
    const rank = (m: MarketModel) => {
      if (isPendingModel(m)) return Number.MAX_SAFE_INTEGER
      return groupOrder.get(categoryOf.get(m.name) ?? '') ?? 9999
    }
    return [...list].sort((a, b) => {
      if (order === 'name') return a.name.localeCompare(b.name, 'zh-CN')
      if (order === 'input' || order === 'output') {
        // 按次计价、暂未开放的模型没有可比的 Token 单价。
        const price = (m: MarketModel) => isPerCall(m) || isPendingModel(m)
          ? Infinity : order === 'input' ? m.input_price : m.output_price
        if (price(a) !== price(b)) return price(a) - price(b)
      }
      const ra = a.today_requests ?? 0
      const rb = b.today_requests ?? 0
      if (ra !== rb) return rb - ra
      const ia = rank(a)
      const ib = rank(b)
      if (ia !== ib) return ia - ib
      return (a.name ?? '').localeCompare(b.name ?? '', 'zh-CN')
    })
  }, [searched, category, categoryOf, groupOrder, order])

  const chips = useMemo(() => {
    const items = orderedCategories
      .map((c) => ({
        key: c.name,
        label: c.display_name || c.name,
        icon: c.icon || '',
        desc: c.description,
        count: counts.get(c.name) ?? 0,
      }))
      .filter((c) => c.count > 0)
    const other = counts.get(UNCATEGORIZED) ?? 0
    if (other > 0) {
      items.push({ key: UNCATEGORIZED, label: '未分类', icon: '·', desc: '未归入任何分类的分组', count: other })
    }
    return items
  }, [orderedCategories, counts])

  // 刷新后原分类消失时回到「全部」。
  useEffect(() => {
    if (category === ALL) return
    if ((counts.get(category) ?? 0) <= 0) setCategory(ALL)
  }, [category, counts])

  const hasFilter = q !== '' || category !== ALL
  const reset = useCallback(() => {
    setQuery('')
    setCategory(ALL)
  }, [])

  const toggle = useCallback((name: string) => {
    setExpanded((cur) => {
      const next = new Set(cur)
      if (next.has(name)) next.delete(name)
      else next.add(name)
      return next
    })
  }, [])

  const statsLoading = loading || (failed !== null && models.length === 0)

  const emptyNode =
    models.length === 0 ? (
      <EmptyState
        title="暂时没有可展示的模型"
        desc="站点尚未上架模型，或你所在的分组暂未开放模型。稍后刷新试试。"
        action={
          <Button size="sm" variant="outline" onClick={() => void load()}>
            刷新
          </Button>
        }
      />
    ) : (
      <EmptyState
        title="没有匹配的模型"
        desc={q ? `没有找到与「${query.trim()}」匹配的模型。` : '当前分类下暂无模型，切回「全部」看看。'}
        action={
          <Button size="sm" variant="outline" onClick={reset}>
            清除筛选
          </Button>
        }
      />
    )

  return (
    <Workspace>
      <section className="jl-intro glass-panel shrink-0 overflow-hidden rounded-2xl px-2.5 py-2">
        {/* 标题 + 指标 + 操作，一行放下 */}
        <div className="flex min-w-0 items-center gap-x-2">
          <h1 className="jl-caption shrink-0 text-lg font-semibold tracking-tight text-strong">模型广场</h1>
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2.5 gap-y-0 text-[10.5px] leading-4 text-fog-500">
            <span className="whitespace-nowrap">
              模型 <b className="tnum font-semibold text-strong">{statsLoading ? '—' : fmtNum(models.length)}</b>
            </span>
            <span className="whitespace-nowrap">
              分组 <b className="tnum font-semibold text-strong">{statsLoading ? '—' : fmtNum(groupCount)}</b>
            </span>
            <span className="whitespace-nowrap">
              最低{' '}
              <b className="tnum font-semibold text-mint-400">
                {statsLoading ? '—' : groupCount > 0 ? `×${fmtRatio(minRatio)}` : '—'}
              </b>
            </span>
            <span className="hidden whitespace-nowrap sm:inline">
              按次 <b className="tnum font-semibold text-strong">{statsLoading ? '—' : fmtNum(perCallCount)}</b>
            </span>
          </div>
          <div className="flex shrink-0 items-center">
            <button
              type="button"
              onClick={() => setToolInfo((v) => !v)}
              aria-label="工具接口说明"
              aria-pressed={toolInfo}
              className={`grid size-7 place-items-center rounded-lg text-fog-500 hover:bg-ink-700/50 hover:text-strong ${FOCUS}`}
            >
              <svg viewBox="0 0 24 24" className="size-4" fill="none" stroke="currentColor" strokeWidth="1.8">
                <circle cx="12" cy="12" r="8.5" />
                <path d="M12 11v5M12 7.6v.4" strokeLinecap="round" />
              </svg>
            </button>
            <button
              type="button"
              onClick={() => void load()}
              aria-label="刷新模型广场"
              className={`grid size-7 place-items-center rounded-lg text-fog-500 hover:bg-ink-700/50 hover:text-strong ${FOCUS}`}
            >
              <svg
                viewBox="0 0 24 24"
                className={`size-4 ${loading ? 'animate-spin' : ''}`}
                fill="none"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinecap="round"
              >
                <path d="M20 11a8 8 0 1 0-2.3 5.7M20 5v6h-6" />
              </svg>
            </button>
          </div>
        </div>

        {/* 搜索 */}
        <div className="mt-1.5 flex items-center gap-1.5">
          <div className="relative min-w-0 flex-1 sm:max-w-[260px]">
            <Input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Escape' && query) {
                  e.preventDefault()
                  setQuery('')
                }
              }}
              placeholder="搜索模型 / 分组"
              spellCheck={false}
              autoCapitalize="none"
              autoComplete="off"
              disabled={loading && models.length === 0}
              className="h-7 pl-7 pr-7 text-[12.5px]"
              aria-label="搜索模型名、显示名或分组"
            />
            <svg
              viewBox="0 0 24 24"
              className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-fog-500"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.8"
              aria-hidden
            >
              <circle cx="11" cy="11" r="6.5" />
              <path d="M16 16l4 4" strokeLinecap="round" />
            </svg>
            {query ? (
              <button
                type="button"
                onClick={() => setQuery('')}
                className="absolute right-1 top-1/2 grid size-5 -translate-y-1/2 place-items-center rounded-full text-fog-500 hover:bg-ink-700/60 hover:text-strong"
                aria-label="清空搜索"
              >
                <svg viewBox="0 0 24 24" className="size-3.5" fill="none" stroke="currentColor" strokeWidth="2">
                  <path d="M6 6l12 12M18 6L6 18" strokeLinecap="round" />
                </svg>
              </button>
            ) : null}
          </div>
          {hasFilter ? (
            <button
              type="button"
              onClick={reset}
              className={`press shrink-0 rounded-md px-2 py-1 text-[11.5px] text-fog-500 hover:bg-ink-700/50 hover:text-strong ${FOCUS}`}
            >
              重置
            </button>
          ) : null}
        </div>

        {/* 分类 */}
        <div className="mt-1 flex items-center gap-1 overflow-x-auto pb-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
          <CatChip active={category === ALL} label="全部" count={models.length} onClick={() => setCategory(ALL)} />
          {chips.map((c) => (
            <CatChip
              key={c.key}
              active={category === c.key}
              label={c.label}
              icon={c.icon}
              count={c.count}
              title={c.desc || undefined}
              onClick={() => setCategory(c.key)}
            />
          ))}
        </div>

        {toolInfo ? (
          <div className="mt-1 flex flex-wrap items-center gap-x-2 border-t border-ink-700/40 pt-1 font-mono text-[10px] text-fog-500">
            <span className="font-sans">工具接口（按次计费）：</span>
            <span>/v1/tools/search</span>
            <span>/v1/tools/fetch</span>
            <span>/v1/tools/ocr</span>
            <span>/v1/tools/tts</span>
            <span>/v1/tools/asr</span>
          </div>
        ) : null}
      </section>

      {failed && models.length > 0 ? (
        <div
          role="alert"
          className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1 rounded-xl border border-rose-400/25 bg-rose-500/[0.08] px-3 py-1.5 text-[12px] text-fog-400"
        >
          <span className="font-medium text-rose-400">刷新失败</span>
          <span className="min-w-0 flex-1 truncate">{failed}</span>
          <button
            type="button"
            onClick={() => void load()}
            className={`press rounded-md px-2 py-0.5 text-rose-400 underline-offset-2 hover:bg-rose-500/10 hover:underline ${FOCUS}`}
          >
            重试
          </button>
        </div>
      ) : null}

      <ListPanel
        title="模型列表"
        count={loading ? undefined : hasFilter ? `${fmtNum(filtered.length)} / ${fmtNum(models.length)} 个` : `${fmtNum(filtered.length)} 个`}
        actions={
          <select aria-label="模型排序" value={order} onChange={e => setOrder(e.target.value)}
            className="field h-9 rounded-lg border border-ink-700 px-2 text-xs text-fog-400">
            <option value="popular">今日调用量</option>
            <option value="name">名称 A 至 Z</option>
            <option value="input">基础输入价从低到高</option>
            <option value="output">基础输出价从低到高</option>
          </select>
        }
      >
        <div className="jl-market min-h-0 flex-1 overflow-y-auto overscroll-contain p-2 md:p-3">
          {loading && models.length === 0 ? (
            <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
              {Array.from({ length: 6 }).map((_, i) => (
                <div key={i} className="glass-panel rounded-xl px-3 py-2.5">
                  <Skeleton className="h-4 w-40" />
                  <Skeleton className="mt-2 h-3 w-56" />
                  <Skeleton className="mt-2 h-2 w-full" />
                </div>
              ))}
            </div>
          ) : failed && models.length === 0 ? (
            <LoadError message={failed} onRetry={() => void load()} />
          ) : filtered.length === 0 ? (
            emptyNode
          ) : (
            <div className="grid items-start gap-3 md:grid-cols-2 xl:grid-cols-3">
              {filtered.map((m) => (
                <ModelCard
                  key={m.name}
                  model={m}
                  groups={groupsByModel.get(m.name) ?? []}
                  expanded={expanded.has(m.name)}
                  onToggle={() => toggle(m.name)}
                />
              ))}
            </div>
          )}
        </div>
      </ListPanel>
    </Workspace>
  )
}
