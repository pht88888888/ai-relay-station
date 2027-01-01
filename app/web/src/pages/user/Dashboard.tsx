import CallDetail from './CallDetail'
import { Icon } from '../../layout/navigation'
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
} from 'react'
import { useNavigate } from 'react-router-dom'
import { AnnouncementBanner } from '../../components/Announcements'
import { openAnnouncements } from '../../lib/announcements'
import {
  api,
  fmtCompact,
  fmtNum,
  fmtUSD,
  fmtUSDExact,
  type Dashboard as DashboardData,
  type LogRow,
  type StatPoint,
  type Stats,
} from '../../lib/api'
import { useAuth } from '../../lib/auth'
import { Button, Skeleton, Spinner, useToast } from '../../components/ui'
import './dashboard.css'

const errMsg = (e: unknown) => (e instanceof Error && e.message ? e.message : '加载失败，请稍后重试')

const ARROW = 'M5 12h14m0 0-5-5m5 5-5 5'
const ICONS = {
  refresh: 'M20 11a8 8 0 1 0-2.3 5.7M20 5v6h-6',
  key: 'M15 3a6 6 0 0 0-5.3 8.8L3 18.5V21h3.5l2-2H11v-2l1.1-1.7A6 6 0 1 0 15 3Zm2 5h.01',
  wallet: 'M20 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0 0 4h14a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H6a2 2 0 0 1-2-2V6m17 6h-5a2 2 0 0 0 0 4h5',
  pulse: 'M4 12h4l2.5-6 3.5 12 2.5-6H20',
  copy: 'M9 9h11v11H9zM15 5.5H6.2A1.7 1.7 0 0 0 4.5 7.2V16',
  check: 'm5 12.5 4.5 4.5L19 7',
  chart: 'M4 19V5m5 14V11m5 8V7m5 12V13',
  clock: 'M12 7v5l3.5 2M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z',
  arrowUp: 'M12 19V5m0 0-6 6m6-6 6 6',
  alert: 'M12 8v5M12 16.5v.5',
}

function icon(d: string, className = 'gd-icon') {
  return (
    <svg
      viewBox="0 0 24 24"
      className={className}
      fill="none"
      stroke="currentColor"
      strokeWidth="1.7"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden
    >
      <path d={d} />
    </svg>
  )
}

/* ---------------- 响应式与尺寸 ---------------- */

const MOBILE_QUERY = '(max-width: 767px)'
const clamp = (n: number, min: number, max: number) => Math.min(max, Math.max(min, n))

function useIsMobile() {
  const [mobile, setMobile] = useState(
    () => typeof window !== 'undefined' && window.matchMedia(MOBILE_QUERY).matches,
  )
  useEffect(() => {
    const mq = window.matchMedia(MOBILE_QUERY)
    const sync = () => setMobile(mq.matches)
    sync()
    mq.addEventListener('change', sync)
    return () => mq.removeEventListener('change', sync)
  }, [])
  return mobile
}

function useElementSize<T extends HTMLElement>() {
  const ref = useRef<T | null>(null)
  const [size, setSize] = useState({ width: 0, height: 0 })
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const update = () => {
      const rect = el.getBoundingClientRect()
      const width = Math.round(rect.width)
      const height = Math.round(rect.height)
      setSize((prev) => (prev.width === width && prev.height === height ? prev : { width, height }))
    }
    update()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', update)
      return () => window.removeEventListener('resize', update)
    }
    const observer = new ResizeObserver(update)
    observer.observe(el)
    return () => observer.disconnect()
  }, [])
  return { ref, ...size }
}

/* ---------------- 时间与聚合 ---------------- */

const WEEKDAYS = ['日', '一', '二', '三', '四', '五', '六']

/** 相对时间：刚刚 / 12 分钟前 / 3 小时前 / 2 天前 / 07-01 */
function relTime(ts: number) {
  if (!ts) return '—'
  const diff = Math.max(0, Math.floor(Date.now() / 1000) - ts)
  if (diff < 45) return '刚刚'
  if (diff < 3600) return `${Math.max(1, Math.floor(diff / 60))} 分钟前`
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`
  if (diff < 86400 * 7) return `${Math.floor(diff / 86400)} 天前`
  const d = new Date(ts * 1000)
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function greeting(hour: number) {
  if (hour < 5) return '夜深了'
  if (hour < 11) return '早上好'
  if (hour < 13) return '中午好'
  if (hour < 18) return '下午好'
  return '晚上好'
}

type RangeKey = '24h' | '7d' | '30d'

interface Bucket {
  key: string
  /** 坐标轴上的短标签 */
  label: string
  /** 悬浮提示里的完整说明 */
  full: string
  requests: number
  cost: number
  tokens: number
  /** 坐标轴上是否显示标签（24 小时 / 30 天时抽稀） */
  showLabel: boolean
}

const EMPTY_POINTS: StatPoint[] = []

const pad2 = (n: number) => String(n).padStart(2, '0')

function emptyBucket(key: string, label: string, full: string, showLabel: boolean): Bucket {
  return { key, label, full, requests: 0, cost: 0, tokens: 0, showLabel }
}

/** 按自然日聚合最近 n 天（含今天）。数据来自服务端 /api/user/stats 的 daily 桶（t=本地零点）。 */
function buildDays(points: StatPoint[], count: number): Bucket[] {
  const base = new Date()
  base.setHours(0, 0, 0, 0)
  const buckets: Bucket[] = []
  const index = new Map<number, number>()
  for (let i = count - 1; i >= 0; i--) {
    const d = new Date(base)
    d.setDate(base.getDate() - i)
    const key = `${d.getFullYear()}-${d.getMonth() + 1}-${d.getDate()}`
    index.set(Math.floor(d.getTime() / 1000), buckets.length)
    buckets.push({
      ...emptyBucket(
        key,
        `${d.getMonth() + 1}/${d.getDate()}`,
        `${d.getMonth() + 1} 月 ${d.getDate()} 日 · 周${WEEKDAYS[d.getDay()]}`,
        count <= 7 || i === 0 || (count - 1 - i) % 5 === 4,
      ),
      label: i === 0 ? '今天' : `${d.getMonth() + 1}/${d.getDate()}`,
    })
  }
  for (const p of points) {
    const i = index.get(p.t)
    if (i === undefined) continue
    buckets[i].requests += p.requests
    buckets[i].cost += p.cost
    buckets[i].tokens += p.tokens
  }
  return buckets
}

/** 按小时聚合最近 24 小时（含当前小时）。t=本地整点。 */
function buildHours(points: StatPoint[]): Bucket[] {
  const end = new Date()
  end.setMinutes(0, 0, 0)
  const buckets: Bucket[] = []
  const index = new Map<number, number>()
  for (let i = 23; i >= 0; i--) {
    const d = new Date(end)
    d.setHours(end.getHours() - i)
    index.set(Math.floor(d.getTime() / 1000), buckets.length)
    const nextHour = (d.getHours() + 1) % 24
    buckets.push({
      ...emptyBucket(
        `${d.getFullYear()}-${d.getMonth() + 1}-${d.getDate()}-${d.getHours()}`,
        `${pad2(d.getHours())}:00`,
        `${d.getMonth() + 1} 月 ${d.getDate()} 日 ${pad2(d.getHours())}:00–${pad2(nextHour)}:00`,
        i === 0 || i % 4 === 0,
      ),
      label: i === 0 ? '现在' : `${pad2(d.getHours())}:00`,
    })
  }
  for (const p of points) {
    const i = index.get(p.t)
    if (i === undefined) continue
    buckets[i].requests += p.requests
    buckets[i].cost += p.cost
    buckets[i].tokens += p.tokens
  }
  return buckets
}

const RANGES: { key: RangeKey; label: string; long: string }[] = [
  { key: '24h', label: '24 小时', long: '最近 24 小时' },
  { key: '7d', label: '7 天', long: '最近 7 天' },
  { key: '30d', label: '30 天', long: '最近 30 天' },
]

function modelTone(model: string) {
  const m = (model || '').toLowerCase()
  if (m.includes('claude') || m.includes('opus') || m.includes('sonnet')) return 'violet'
  if (m.includes('gpt') || m.includes('gemini') || m.includes('o1') || m.includes('o3')) return 'teal'
  return 'blue'
}

/** 坐标轴上的金额：按数量级收缩，避免 $0.0000 这种无信息刻度。 */
function axisMoney(micro: number) {
  const usd = (micro || 0) / 1e6
  if (usd >= 100) return '$' + usd.toFixed(0)
  if (usd >= 1) return '$' + usd.toFixed(1)
  if (usd >= 0.01) return '$' + usd.toFixed(2)
  return '$' + usd.toFixed(4)
}

/* ---------------- 趋势图 ---------------- */

function TrendChart({ buckets, range, compact = false }: { buckets: Bucket[]; range: RangeKey; compact?: boolean }) {
  const { ref, width: measuredWidth, height: measuredHeight } = useElementSize<HTMLDivElement>()
  const [hover, setHover] = useState<number | null>(null)

  const width = Math.max(compact ? 280 : 380, measuredWidth || (compact ? 320 : 760))
  const height = Math.max(compact ? 190 : 230, measuredHeight || (compact ? 200 : 300))
  const padL = compact ? 26 : 34
  const padR = compact ? 30 : 40
  const padT = compact ? 10 : 12
  const padB = compact ? 20 : 24

  const innerH = height - padT - padB
  // 上下两个独立区间：上半区画消费折线，下半区画请求柱，天然不会互相穿插。
  const costH = Math.max(34, innerH * 0.34)
  const gap = compact ? 10 : 12
  const barsH = Math.max(40, innerH - costH - gap)
  const costBase = padT + costH
  const barsBase = costBase + gap + barsH

  const rawMax = Math.max(1, ...buckets.map((d) => d.requests))
  const step = Math.max(1, Math.ceil(rawMax / 3))
  const maxReq = step * 3
  const rawCostMax = Math.max(0, ...buckets.map((d) => d.cost))
  const maxCost = rawCostMax > 0 ? rawCostMax * 1.18 : 1
  const hasCost = rawCostMax > 0

  const slot = (width - padL - padR) / buckets.length
  const barW = Math.max(4, Math.min(compact ? 20 : 26, slot * 0.42))
  const barH = (d: Bucket) => (d.requests === 0 ? 2 : Math.max(4, (d.requests / maxReq) * barsH))
  const barX = (i: number) => padL + slot * i + (slot - barW) / 2
  const barY = (d: Bucket) => barsBase - barH(d)
  const centerX = (i: number) => padL + slot * i + slot / 2
  const costY = (d: Bucket) => costBase - (d.cost / maxCost) * costH

  const points = buckets.map((d, i) => [centerX(i), costY(d)] as const)
  const linePath = points.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`).join(' ')
  const areaPath = hasCost
    ? `${linePath} L${centerX(buckets.length - 1).toFixed(1)} ${costBase} L${centerX(0).toFixed(1)} ${costBase} Z`
    : ''

  const reqTicks = [0, step, step * 2, step * 3]
  const active = hover === null ? null : buckets[hover]
  const tip = (() => {
    if (hover === null || !active) return null
    const y = hasCost ? Math.min(barY(active), costY(active)) : barY(active)
    return {
      left: clamp(centerX(hover), 84, Math.max(84, width - 84)),
      top: Math.max(8, y),
      below: y < 96,
    }
  })()

  const rangeLong = RANGES.find((r) => r.key === range)?.long ?? ''
  const chartLabel =
    `${rangeLong}请求与消费趋势：` +
    buckets
      .map((d) => `${d.full}请求 ${d.requests} 次${hasCost ? `，消费 ${fmtUSD(d.cost)}` : ''}`)
      .join('；')

  return (
    <div className="gd-chart">
      <div className="gd-chart-stage" ref={ref} onPointerLeave={() => setHover(null)}>
        <svg
          viewBox={`0 0 ${width} ${height}`}
          preserveAspectRatio="none"
          role="group"
          aria-label={chartLabel}
          className="gd-chart-svg"
        >
          <defs>
            <linearGradient id="gd-bar-grad" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="#7d95f3" />
              <stop offset="100%" stopColor="#3b5fd6" stopOpacity="0.86" />
            </linearGradient>
            <linearGradient id="gd-bar-today" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="#4d6ee6" />
              <stop offset="100%" stopColor="#6a54dd" />
            </linearGradient>
            <linearGradient id="gd-area-grad" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor="rgba(114,84,223,0.18)" />
              <stop offset="100%" stopColor="rgba(114,84,223,0)" />
            </linearGradient>
          </defs>

          {/* 消费区网格与右轴 */}
          {[0, 0.5, 1].map((ratio) => {
            const y = costBase - costH * ratio
            return (
              <g key={`c${ratio}`}>
                <line
                  x1={padL}
                  x2={width - padR}
                  y1={y}
                  y2={y}
                  className="gd-grid-line is-soft"
                  strokeDasharray={ratio === 0 ? undefined : '3 7'}
                  vectorEffect="non-scaling-stroke"
                />
                <text x={width - padR + 6} y={y + 3.2} textAnchor="start" className="gd-grid-label is-cost">
                  {ratio === 0 ? '$0' : axisMoney(maxCost * ratio)}
                </text>
              </g>
            )
          })}

          {/* 请求区网格与左轴 */}
          {reqTicks.map((t) => {
            const y = barsBase - (t / maxReq) * barsH
            return (
              <g key={`r${t}`}>
                <line
                  x1={padL}
                  x2={width - padR}
                  y1={y}
                  y2={y}
                  className="gd-grid-line"
                  strokeDasharray={t === 0 ? undefined : '3 7'}
                  vectorEffect="non-scaling-stroke"
                />
                <text x={padL - 7} y={y + 3.2} textAnchor="end" className="gd-grid-label">
                  {fmtNum(t)}
                </text>
              </g>
            )
          })}

          <line
            x1={padL}
            x2={width - padR}
            y1={costBase}
            y2={costBase}
            className="gd-band-divider"
            vectorEffect="non-scaling-stroke"
          />
          {hover !== null && (
            <rect
              x={padL + slot * hover}
              y={padT}
              width={slot}
              height={innerH}
              rx="7"
              fill="rgba(51,91,221,0.05)"
            />
          )}

          {hasCost && <path d={areaPath} fill="url(#gd-area-grad)" />}

          {buckets.map((d, i) => {
            const h = barH(d)
            const zero = d.requests === 0
            const showValue = buckets.length <= 7 && !zero
            return (
              <g key={d.key}>
                <rect
                  className="gd-bar"
                  x={barX(i)}
                  y={barsBase - h}
                  width={barW}
                  height={h}
                  rx={Math.min(5, barW / 2)}
                  fill={
                    zero
                      ? 'rgba(24,37,61,0.12)'
                      : i === buckets.length - 1
                        ? 'url(#gd-bar-today)'
                        : 'url(#gd-bar-grad)'
                  }
                  opacity={hover === null || hover === i ? 1 : 0.5}
                  style={{ animationDelay: `${Math.min(i, 12) * 40}ms`, transition: 'opacity 0.18s ease' }}
                />
                {showValue && (
                  <text
                    x={centerX(i)}
                    y={barsBase - h - 6}
                    textAnchor="middle"
                    className="gd-bar-value"
                  >
                    {fmtNum(d.requests)}
                  </text>
                )}
                <rect
                  x={padL + slot * i}
                  y={padT}
                  width={slot}
                  height={innerH}
                  fill="transparent"
                  className="gd-bar-hit"
                  tabIndex={0}
                  role="img"
                  aria-label={`${d.full}：请求 ${d.requests} 次${hasCost ? `，消费 ${fmtUSD(d.cost)}` : ''}`}
                  onMouseEnter={() => setHover(i)}
                  onFocus={() => setHover(i)}
                  onBlur={() => setHover(null)}
                  onPointerDown={() => setHover(i)}
                />
              </g>
            )
          })}

          {hasCost && (
            <>
              <path className="gd-line" d={linePath} vectorEffect="non-scaling-stroke" />
              {points.map(([x, y], i) =>
                buckets[i].cost > 0 ? (
                  <circle
                    key={i}
                    cx={x}
                    cy={y}
                    r={hover === i ? 4 : 2.5}
                    fill="#ffffff"
                    stroke={i === buckets.length - 1 ? '#7254df' : '#7b62e0'}
                    strokeWidth="1.8"
                    style={{ transition: 'r 0.16s ease' }}
                  />
                ) : null,
              )}
            </>
          )}
        </svg>

        {active && tip && (
          <div
            className={`gd-chart-tip${tip.below ? ' is-below' : ''}`}
            style={{ left: tip.left, top: tip.top }}
            aria-hidden
          >
            <b>{active.full}</b>
            <div>
              请求 <em>{fmtNum(active.requests)}</em> 次
            </div>
            <div>
              Tokens <em>{fmtNum(active.tokens)}</em>
            </div>
            {hasCost && (
              <div>
                消费 <em>{fmtUSD(active.cost)}</em>
              </div>
            )}
          </div>
        )}
      </div>

      <div
        className="gd-chart-axis"
        style={{ paddingLeft: `${(padL / width) * 100}%`, paddingRight: `${(padR / width) * 100}%` }}
      >
        {buckets.map((d, i) => (
          <span
            key={d.key}
            className={`${i === buckets.length - 1 ? 'is-today' : ''}${hover === i ? ' is-hover' : ''}${
              d.showLabel ? '' : ' is-blank'
            }`}
          >
            {d.showLabel ? d.label : ''}
          </span>
        ))}
      </div>
    </div>
  )
}

/* ---------------- 列表与状态 ---------------- */

function CallRow({ log, compact = false }: { log: LogRow; compact?: boolean }) {
  const [open, setOpen] = useState(false)
  const ok = log.status === 1
  const tone = modelTone(log.model)
  const duration = log.duration_ms ? `${(log.duration_ms / 1000).toFixed(1)}s` : '—'
  const tokens = (log.prompt_tokens || 0) + (log.completion_tokens || 0)
  const hint = [
    log.token_name ? `密钥：${log.token_name}` : '',
    log.channel_name ? `渠道：${log.channel_name}` : '',
    !ok && log.error ? `错误：${log.error}` : '',
  ]
    .filter(Boolean)
    .join(' · ')
  return (
    <li>
      <div role="button" tabIndex={0} onClick={() => setOpen(true)}
        onKeyDown={event => {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault()
            setOpen(true)
          }
        }}
      className={`gd-call${ok ? '' : ' is-err'}`}
      title={hint || undefined}
      aria-label={
        !ok
          ? `${log.model || '未知模型'} 调用失败，${log.error || '未知错误'}，消费 ${fmtUSD(log.cost)}，${relTime(log.created_at)}`
          : undefined
      }
    >
      <span className={`gd-call-status${ok ? ' is-ok' : ' is-err'}`} aria-hidden />
      <div className="gd-call-main">
        <div className="gd-call-title">
          <i className={`gd-model-dot gd-model-dot--${tone}`} aria-hidden />
          <span className="gd-call-model" title={log.model || undefined}>
            {log.model || '未知模型'}
          </span>
          <span className={`gd-status${ok ? ' is-ok' : ' is-err'}`}>{ok ? '成功' : '失败'}</span>
        </div>
        <div className="gd-call-meta">
          <span className="gd-tnum">{fmtNum(tokens)} tokens</span>
          <span aria-hidden>·</span>
          <span className="gd-tnum">{duration}</span>
          {!compact && log.is_stream ? (
            <>
              <span aria-hidden>·</span>
              <span>流式</span>
            </>
          ) : null}
        </div>
      </div>
      <div className="gd-call-right">
        <div className="gd-call-cost gd-tnum" title={`精确消费 ${fmtUSDExact(log.cost)}`}>
          {fmtUSD(log.cost)}
        </div>
        <div className="gd-call-time">{relTime(log.created_at)}</div>
      </div>
      </div>
      {open && <CallDetail row={log} group={log.group || '默认分组'} close={() => setOpen(false)} />}
    </li>
  )
}

function CallList({
  rows,
  compact = false,
  scrollable = false,
}: {
  rows: LogRow[]
  compact?: boolean
  scrollable?: boolean
}) {
  return (
    <ul
      className="gd-call-list"
      aria-label={scrollable ? '最近调用记录，可滚动查看' : '最近调用记录'}
      tabIndex={scrollable ? 0 : undefined}
    >
      {rows.map((log) => (
        <CallRow key={log.id} log={log} compact={compact} />
      ))}
    </ul>
  )
}

function EmptyPanel({
  title,
  desc,
  action,
}: {
  title: string
  desc: string
  action?: ReactNode
}) {
  return (
    <div className="gd-empty">
      <span className="gd-empty-icon">{icon(ICONS.chart)}</span>
      <b>{title}</b>
      <p>{desc}</p>
      {action}
    </div>
  )
}

function ErrorPanel({ title, desc, onRetry }: { title: string; desc: string; onRetry: () => void }) {
  return (
    <div className="gd-state is-error">
      <span className="gd-state-icon">{icon(ICONS.alert)}</span>
      <b>{title}</b>
      <p>{desc}</p>
      <Button size="sm" variant="outline" onClick={onRetry}>
        重新加载
      </Button>
    </div>
  )
}

function ChartSkeleton() {
  const bars = [42, 68, 34, 84, 56, 74, 94]
  return (
    <div className="gd-chart-skeleton" aria-hidden>
      {bars.map((h, i) => (
        <span key={i} style={{ height: `${h}%`, animationDelay: `${i * 70}ms` }} />
      ))}
    </div>
  )
}

function CallSkeleton({ rows = 5 }: { rows?: number }) {
  return (
    <div className="gd-call-skeleton" aria-hidden>
      {Array.from({ length: rows }).map((_, i) => (
        <div className="gd-call-skel-row" key={i}>
          <Skeleton className="h-3 w-32" />
          <Skeleton className="h-2.5 w-24" />
          <Skeleton className="h-3 w-12" />
        </div>
      ))}
    </div>
  )
}

/* ---------------- 页面 ---------------- */

async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      /* 非安全上下文或权限被拒时回退到 execCommand。 */
    }
  }
  const area = document.createElement('textarea')
  area.value = text
  area.setAttribute('readonly', '')
  area.style.position = 'fixed'
  area.style.top = '0'
  area.style.opacity = '0'
  document.body.appendChild(area)
  area.select()
  area.setSelectionRange(0, text.length)
  let ok = false
  try {
    ok = document.execCommand('copy')
  } catch {
    ok = false
  } finally {
    document.body.removeChild(area)
  }
  return ok
}

type MobileTab = 'overview' | 'calls'

export default function Dashboard() {
  const { user, setUser } = useAuth()
  const nav = useNavigate()
  const toast = useToast()
  const isMobile = useIsMobile()

  const [data, setData] = useState<DashboardData | null>(null)
  const [logs, setLogs] = useState<LogRow[]>([])
  const [stats, setStats] = useState<Stats | null>(null)
  const [logsTotal, setLogsTotal] = useState(0)
  const [logsLoaded, setLogsLoaded] = useState(false)
  const [logsFailed, setLogsFailed] = useState(false)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [failed, setFailed] = useState(false)
  const [copied, setCopied] = useState(false)
  const [mobileTab, setMobileTab] = useState<MobileTab>('overview')
  const [range, setRange] = useState<RangeKey>('7d')
  const [rangeTouched, setRangeTouched] = useState(false)
  const [updatedAt, setUpdatedAt] = useState<number | null>(null)

  useEffect(() => {
    if (user && data && (user.balance !== data.balance || user.used_balance !== data.used_balance)) {
      setUser({ ...user, balance: data.balance, balance_usd: data.balance_usd, used_balance: data.used_balance })
    }
  }, [user, data, setUser])

  const copyTimer = useRef<number | undefined>(undefined)
  const pageRef = useRef<HTMLDivElement | null>(null)
  const autoRange = useRef(false)
  const reqId = useRef(0)
  useEffect(() => () => window.clearTimeout(copyTimer.current), [])

  const load = useCallback(
    async (silent: boolean) => {
      const id = ++reqId.current
      if (silent) setRefreshing(true)
      else setLoading(true)
      // 图表与合计全部由服务端聚合（日志可能有几十万行历史），
      // 明细只取最近 12 条做「最近调用」列表。
      const [dash, logPage, stat] = await Promise.allSettled([
        api.dashboard(),
        api.logs({ page: 1, size: 12 }),
        api.stats({ buckets: 1, days: 30 }),
      ])
      if (id !== reqId.current) return

      if (dash.status === 'fulfilled') {
        setData(dash.value)
        setFailed(false)
      } else {
        setData(null)
        setFailed(true)
        if (!silent) toast('error', errMsg(dash.reason))
      }

      setLogsLoaded(true)
      if (logPage.status === 'fulfilled') {
        setLogs(logPage.value.data ?? [])
        setLogsTotal(logPage.value.total)
        setLogsFailed(false)
      } else {
        setLogs([])
        setLogsTotal(0)
        setLogsFailed(true)
      }

      if (stat.status === 'fulfilled') setStats(stat.value)
      else setStats(null)

      setUpdatedAt(Date.now())
      setRefreshing(false)
      setLoading(false)
    },
    [toast],
  )

  useEffect(() => {
    void load(false)
    return () => { reqId.current++ }
  }, [load])

  const dailyPoints = stats?.buckets?.daily ?? EMPTY_POINTS
  const hourlyPoints = stats?.buckets?.hourly ?? EMPTY_POINTS
  const buckets7 = useMemo(() => buildDays(dailyPoints, 7), [dailyPoints])
  const week = useMemo(
    () => ({
      requests: buckets7.reduce((sum, d) => sum + d.requests, 0),
      cost: buckets7.reduce((sum, d) => sum + d.cost, 0),
      tokens: buckets7.reduce((sum, d) => sum + d.tokens, 0),
    }),
    [buckets7],
  )

  const chartBuckets = useMemo(() => {
    if (range === '24h') return buildHours(hourlyPoints)
    if (range === '30d') return buildDays(dailyPoints, 30)
    return buckets7
  }, [range, hourlyPoints, dailyPoints, buckets7])

  const chartTotals = useMemo(
    () => ({
      requests: chartBuckets.reduce((sum, d) => sum + d.requests, 0),
      cost: chartBuckets.reduce((sum, d) => sum + d.cost, 0),
    }),
    [chartBuckets],
  )

  // 新账号只有今天的记录时，7 天视图会只剩一根柱子；自动切到 24 小时更能说明问题。
  useEffect(() => {
    if (autoRange.current || !stats?.buckets || rangeTouched) return
    autoRange.current = true
    const history = buckets7.slice(0, -1).some((d) => d.requests > 0)
    if (!history && (buckets7.at(-1)?.requests ?? 0) > 0) setRange('24h')
  }, [stats, buckets7, rangeTouched])

  const statsFailed = logsLoaded && !stats?.buckets
  const statsReady = !!stats?.buckets
  const statsPending = !statsReady && (loading || refreshing)
  const degraded = failed || logsFailed || statsFailed
  const busy = loading || refreshing
  const dataPending = !data && busy
  const logsPending = (!logsLoaded || logsFailed) && busy
  const logsReady = logsLoaded && !logsFailed
  const liveLabel = busy ? '同步中' : degraded ? '部分异常' : '已同步'
  const liveClass = busy ? ' is-loading' : degraded ? ' is-warn' : ''
  const recent = useMemo(() => logs.slice(0, 12), [logs])
  const overviewRecent = useMemo(() => logs.slice(0, 3), [logs])
  const callsRecent = useMemo(() => logs.slice(0, 5), [logs])
  const balance = data?.balance ?? user?.balance ?? 0
  const usedBalance = data?.used_balance ?? user?.used_balance ?? 0
  const group = user?.group || '默认'
  const name = user?.display_name || user?.username || '朋友'
  const hasLogs = chartTotals.requests > 0
  const hasCost = chartBuckets.some((d) => d.cost > 0)
  const weekHistory = buckets7.slice(0, -1).some((d) => d.requests > 0)

  const now = new Date()
  const todayReq = data?.today_requests ?? 0
  const yesterdayReq = buckets7[buckets7.length - 2]?.requests ?? 0
  const delta = useMemo(() => {
    if (!statsReady || !data) return null
    if (yesterdayReq === 0) return todayReq === 0 ? null : { dir: 'up' as const, text: '新增' }
    const pct = Math.round(((todayReq - yesterdayReq) / yesterdayReq) * 100)
    if (pct === 0) return { dir: 'flat' as const, text: '持平' }
    return { dir: pct > 0 ? ('up' as const) : ('down' as const), text: `${pct > 0 ? '+' : ''}${pct}%` }
  }, [data, statsReady, todayReq, yesterdayReq])

  const endpoint = useMemo(() => {
    if (typeof window === 'undefined') return '/v1'
    return `${window.location.origin}/v1`
  }, [])

  const copyEndpoint = async () => {
    if (!(await copyText(endpoint))) {
      toast('error', '复制失败，请手动选中复制')
      return
    }
    setCopied(true)
    window.clearTimeout(copyTimer.current)
    copyTimer.current = window.setTimeout(() => setCopied(false), 1800)
    toast('success', '已复制接口地址')
  }

  const refresh = () => {
    if (loading || refreshing) return
    void load(true)
  }

  const weekReqText = statsReady ? fmtNum(week.requests) : '—'
  const weekCostText = statsReady ? fmtUSD(week.cost) : '—'
  const todayReqText = data ? fmtNum(todayReq) : '—'
  const todayCostText = data ? fmtUSD(data.today_cost) : '—'
  const tokenCountText = data ? fmtNum(data.token_count) : '—'
  const todayInText = data ? fmtCompact(data.today_prompt_tokens ?? 0) : '—'
  const todayOutText = data ? fmtCompact(data.today_completion_tokens ?? 0) : '—'
  const todayTokText = data ? fmtCompact(data.today_tokens ?? 0) : '—'
  const rangeLabel = RANGES.find((r) => r.key === range)?.long ?? ''
  const updatedText = updatedAt
    ? new Date(updatedAt).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
    : '—'

  const rangeSwitch = (compact = false) => (
    <div className={`gd-range${compact ? ' is-compact' : ''}`} role="group" aria-label="趋势时间范围">
      {RANGES.map((item) => (
        <button
          key={item.key}
          type="button"
          className="gd-range-btn press"
          aria-pressed={range === item.key}
          onClick={() => {
            setRangeTouched(true)
            setRange(item.key)
          }}
        >
          {item.label}
        </button>
      ))}
    </div>
  )

  const refreshButton = (compact = false) => (
    <button
      type="button"
      className={`gd-icon-btn${compact ? ' is-small' : ''}`}
      onClick={refresh}
      disabled={loading || refreshing}
      aria-label={refreshing ? '正在刷新数据' : `刷新数据，上次更新 ${updatedText}`}
      aria-busy={refreshing || undefined}
      title={`刷新数据 · 上次更新 ${updatedText}`}
    >
      {refreshing ? <Spinner className="gd-icon" /> : icon(ICONS.refresh)}
    </button>
  )

  const tabs: { key: MobileTab; label: string }[] = [
    { key: 'overview', label: '概览' },
    { key: 'calls', label: '调用' },
  ]

  function switchTab(next: MobileTab, focus = false) {
    setMobileTab(next)
    window.requestAnimationFrame(() => {
      if (focus) document.getElementById(`gd-m-tab-${next}`)?.focus()
      const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches
      pageRef.current?.scrollTo({ top: 0, behavior: reduce ? 'auto' : 'smooth' })
    })
  }

  function onTabKeyDown(e: ReactKeyboardEvent<HTMLButtonElement>) {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
    e.preventDefault()
    const next: MobileTab = mobileTab === 'overview' ? 'calls' : 'overview'
    switchTab(next, true)
  }

  if (isMobile) {
    return (
      <div className="gd-page gd-mobile" ref={pageRef}>
        <AnnouncementBanner onOpen={openAnnouncements} />
        <header className="gd-m-head">
          <div className="jl-avatar"><img src="/logo.webp" alt="" /></div>
          <div className="gd-head-copy">
            <h1 className="gd-m-title">{greeting(now.getHours())}，{name}</h1>
            <span className={'gd-live' + liveClass}><i aria-hidden />{liveLabel}</span>
          </div>
          {refreshButton(true)}
        </header>

        {failed && !busy && (
          <div className="gd-outage" role="alert">
            <span className="gd-outage-icon" aria-hidden>
              !
            </span>
            <span>概览数据加载失败，余额来自登录会话；今日用量暂不可用。</span>
            <button type="button" className="gd-outage-retry" onClick={() => void load(false)}>
              重试
            </button>
          </div>
        )}

        <section className="gd-m-balance" aria-label="账户余额">
          <div className="gd-m-balance-top">
            <span>可用余额 · {group}</span>
            <span className={`gd-live${failed ? ' is-warn' : dataPending ? ' is-loading' : ''}`}>
              <i aria-hidden />
              {failed ? '缓存余额' : dataPending ? '余额同步中' : '已同步'}
            </span>
          </div>
          <div className="gd-m-balance-value gd-tnum" title={fmtUSDExact(balance)}>
            {fmtUSD(balance)}
            <span>USD</span>
          </div>
          {statsReady && weekHistory && <div className="jl-week" title="近七天请求量">
            <div>{buckets7.map(d => <i key={d.key} title={d.full + ' · ' + d.requests + ' 次'} style={{ height: Math.max(4, d.requests / Math.max(1, ...buckets7.map(x => x.requests)) * 100) + '%' }} />)}</div>
            <span>近 7 天请求</span>
          </div>}
          <div className="gd-m-balance-meta">
            <span>
              累计消费 <b>{fmtUSD(usedBalance)}</b>
            </span>
            <span>
              今日消费 <b>{dataPending ? '载入中' : todayCostText}</b>
            </span>
            <button type="button" className="gd-m-charge press" onClick={() => nav('/topup')}>
              充值
            </button>
          </div>
        </section>

        <div className="gd-m-tabs" role="tablist" aria-label="仪表盘视图">
          {tabs.map((tab) => (
            <button
              key={tab.key}
              id={`gd-m-tab-${tab.key}`}
              type="button"
              role="tab"
              aria-selected={mobileTab === tab.key}
              aria-controls={`gd-m-panel-${tab.key}`}
              tabIndex={mobileTab === tab.key ? 0 : -1}
              className="gd-m-tab"
              aria-label={tab.key === 'calls' ? `调用记录，${logs.length} 条` : tab.label}
              onClick={() => switchTab(tab.key)}
              onKeyDown={onTabKeyDown}
            >
              {tab.label}
              {tab.key === 'calls' && logs.length > 0 && (
                <span className="gd-m-tab-count">{logs.length}</span>
              )}
            </button>
          ))}
        </div>

        {mobileTab === 'overview' ? (
          <div
            className="gd-m-panel-wrap"
            id="gd-m-panel-overview"
            role="tabpanel"
            aria-labelledby="gd-m-tab-overview"
            tabIndex={-1}
          >
            <section className="gd-m-endpoint" aria-label="接口地址">
              <div className="gd-m-endpoint-copy">
                <span>OpenAI 兼容接口</span>
                <code title={endpoint}>{endpoint}</code>
              </div>
              <button
                type="button"
                className={`gd-m-copy${copied ? ' is-copied' : ''}`}
                onClick={() => void copyEndpoint()}
                aria-label={copied ? '接口地址已复制' : '复制接口地址'}
              >
                {copied ? icon(ICONS.check) : icon(ICONS.copy)}
                {copied ? '已复制' : '复制'}
              </button>
            </section>

            <section className="gd-m-stats" aria-label="账户指标">
              <div className="gd-m-stat">
                <span>今日请求</span>
                <b className="gd-tnum">
                  {dataPending ? <span className="skeleton gd-inline-skel" aria-hidden /> : todayReqText}
                </b>
                <em>{dataPending ? '正在载入' : data ? '次' : '暂不可用'}</em>
              </div>
              <div className="gd-m-stat">
                <span>今日消费</span>
                <b className="gd-tnum">
                  {dataPending ? <span className="skeleton gd-inline-skel is-wide" aria-hidden /> : todayCostText}
                </b>
                <em>{dataPending ? '正在载入' : data ? '实时结算' : '暂不可用'}</em>
              </div>
              <div className="gd-m-stat">
                <span>今日输入</span>
                <b className="gd-tnum">
                  {dataPending ? <span className="skeleton gd-inline-skel" aria-hidden /> : todayInText}
                </b>
                <em>{dataPending ? '正在载入' : data ? 'tokens' : '暂不可用'}</em>
              </div>
              <div className="gd-m-stat">
                <span>今日输出</span>
                <b className="gd-tnum">
                  {dataPending ? <span className="skeleton gd-inline-skel" aria-hidden /> : todayOutText}
                </b>
                <em>{dataPending ? '正在载入' : data ? 'tokens' : '暂不可用'}</em>
              </div>
              <div className="gd-m-stat">
                <span>近 7 天请求</span>
                <b className="gd-tnum">
                  {statsPending ? <span className="skeleton gd-inline-skel" aria-hidden /> : weekReqText}
                </b>
                <em>{statsPending ? '正在汇总' : !statsReady ? '暂不可用' : '含今天'}</em>
              </div>
              <div className="gd-m-stat">
                <span>近 7 天消费</span>
                <b className="gd-tnum">
                  {statsPending ? <span className="skeleton gd-inline-skel is-wide" aria-hidden /> : weekCostText}
                </b>
                <em>{statsPending ? '正在汇总' : !statsReady ? '暂不可用' : '按自然日'}</em>
              </div>
            </section>

            <section className="gd-m-quick" aria-label="快捷操作">
              <button type="button" className="gd-m-action" onClick={() => nav('/tokens?new=1')}>
                <span className="gd-m-action-icon">{icon(ICONS.key)}</span>
                <b>新建密钥</b>
                <span>创建调用凭证</span>
              </button>
              <button type="button" className="gd-m-action" onClick={() => nav('/topup')}>
                <span className="gd-m-action-icon is-teal">{icon(ICONS.wallet)}</span>
                <b>充值兑换</b>
                <span>兑换码入账</span>
              </button>
              <button type="button" className="gd-m-action" onClick={() => nav('/models')}>
                <span className="gd-m-action-icon is-violet"><Icon name="plaza" /></span>
                <b>模型广场</b>
                <span>查看价格与分组</span>
              </button>
            </section>

            <section className="gd-panel gd-m-recent" aria-labelledby="gd-m-recent-title">
              <div className="gd-panel-head">
                <div>
                  <h2 className="gd-panel-title" id="gd-m-recent-title">
                    最近调用
                  </h2>
                </div>
                <button type="button" className="gd-text-link" onClick={() => nav('/usage')}>
                  全部
                  {icon(ARROW, 'gd-icon gd-icon--xs')}
                </button>
              </div>
              <div className="gd-recent-body">
                {logsPending ? (
                  <CallSkeleton rows={3} />
                ) : logsFailed ? (
                  <ErrorPanel
                    title="调用记录加载失败"
                    desc="最近调用暂时不可用，请稍后重试。"
                    onRetry={() => void load(false)}
                  />
                ) : overviewRecent.length === 0 ? (
                  <EmptyPanel
                    title="还没有调用记录"
                    desc="创建密钥并发出第一次请求后，这里会出现明细。"
                    action={
                      <Button size="sm" onClick={() => nav('/tokens?new=1')}>
                        去创建密钥
                      </Button>
                    }
                  />
                ) : (
                  <CallList rows={overviewRecent} compact />
                )}
              </div>
            </section>
          </div>
        ) : (
          <div
            className="gd-m-panel-wrap"
            id="gd-m-panel-calls"
            role="tabpanel"
            aria-labelledby="gd-m-tab-calls"
            tabIndex={-1}
          >
            <section className="gd-panel gd-m-trend" aria-labelledby="gd-m-trend-title">
              <div className="gd-panel-head is-stack">
                <div className="gd-panel-head-row">
                  <div>
                    <h2 className="gd-panel-title" id="gd-m-trend-title">
                      用量趋势
                    </h2>
                    <p className="gd-panel-desc">
                      {statsPending ? (
                        '正在汇总…'
                      ) : statsReady ? (
                        <>
                          {rangeLabel} · <b>{fmtNum(chartTotals.requests)}</b> 次 · {fmtUSD(chartTotals.cost)}
                        </>
                      ) : (
                        '调用记录暂不可用'
                      )}
                    </p>
                  </div>
                  {refreshButton(true)}
                </div>
                <div className="gd-m-trend-tools">
                  {rangeSwitch(true)}
                  <span className="gd-legends">
                    <span className="gd-legend">
                      <i className="is-bar" aria-hidden />
                      请求
                    </span>
                    {hasCost && (
                      <span className="gd-legend">
                        <i className="is-line" aria-hidden />
                        消费
                      </span>
                    )}
                  </span>
                </div>
              </div>
              <div className="gd-m-trend-body">
                {statsPending ? (
                  <ChartSkeleton />
                ) : statsFailed ? (
                  <ErrorPanel
                    title="趋势暂不可用"
                    desc="统计数据加载失败，请重试。"
                    onRetry={() => void load(false)}
                  />
                ) : !hasLogs ? (
                  <EmptyPanel
                    title={rangeLabel + '暂无调用'}
                    desc="创建密钥并发出第一次请求后，这里会出现用量曲线。"
                    action={
                      <Button size="sm" onClick={() => nav('/tokens?new=1')}>
                        去创建密钥
                      </Button>
                    }
                  />
                ) : (
                  <TrendChart buckets={chartBuckets} range={range} compact />
                )}
              </div>
            </section>

            <section className="gd-panel gd-m-recent" aria-labelledby="gd-m-calls-title">
              <div className="gd-panel-head">
                <div>
                  <h2 className="gd-panel-title" id="gd-m-calls-title">
                    最近调用
                  </h2>
                  <p className="gd-panel-desc">
                    {logsPending
                      ? '正在载入…'
                      : logsReady
                        ? `最新 ${callsRecent.length} 条 · 共 ${fmtNum(logsTotal)} 条`
                        : '数据暂不可用'}
                  </p>
                </div>
                <button type="button" className="gd-text-link" onClick={() => nav('/usage')}>
                  全部
                  {icon(ARROW, 'gd-icon gd-icon--xs')}
                </button>
              </div>
              <div className="gd-recent-body">
                {logsPending ? (
                  <CallSkeleton rows={5} />
                ) : logsFailed ? (
                  <ErrorPanel
                    title="调用记录加载失败"
                    desc="最近调用暂时不可用，请稍后重试。"
                    onRetry={() => void load(false)}
                  />
                ) : callsRecent.length === 0 ? (
                  <EmptyPanel
                    title="还没有调用记录"
                    desc="创建密钥并发出第一次请求后，这里会出现明细。"
                    action={
                      <Button size="sm" onClick={() => nav('/tokens?new=1')}>
                        去创建密钥
                      </Button>
                    }
                  />
                ) : (
                  <CallList rows={callsRecent} />
                )}
              </div>
            </section>
          </div>
        )}
      </div>
    )
  }

  return (
    <div className="gd-page gd-desktop">
      <AnnouncementBanner onOpen={openAnnouncements} />

      <header className="gd-head">
        <div className="gd-head-copy">
          <div className="gd-kicker">
            <span>账户概览</span>
            <span className={`gd-live${liveClass}`}>
              <i aria-hidden />
              {liveLabel}
            </span>
          </div>
          <h1 className="gd-title">
            {greeting(now.getHours())}，{name}
          </h1>
          <p className="gd-sub">
            分组 <b>{group}</b> · 按量计费
          </p>
        </div>

        <div className="gd-head-actions">
          <button
            type="button"
            className={`gd-endpoint${copied ? ' is-copied' : ''}`}
            onClick={() => void copyEndpoint()}
            aria-label={copied ? `接口地址已复制：${endpoint}` : `复制接口地址 ${endpoint}`}
            title={copied ? '已复制' : `复制 ${endpoint}`}
          >
            <span className="gd-endpoint-label">API</span>
            <code>{endpoint}</code>
            {copied ? icon(ICONS.check) : icon(ICONS.copy)}
          </button>
          <Button size="sm" onClick={() => nav('/tokens?new=1')}>
            新建密钥
          </Button>
        </div>
      </header>

      {failed && !busy && (
        <div className="gd-outage" role="alert">
          <span className="gd-outage-icon" aria-hidden>
            !
          </span>
          <span>概览数据加载失败，余额来自登录会话；今日用量暂不可用。</span>
          <button type="button" className="gd-outage-retry" onClick={() => void load(false)}>
            重试
          </button>
        </div>
      )}

      <section className="gd-metrics" aria-label="账户指标">
        <div className="gd-metric gd-metric--balance">
          <div className="gd-metric-top">
            <span className="gd-metric-icon is-brand">{icon(ICONS.wallet)}</span>
            <span>可用余额</span>
            <span className="gd-part">USD</span>
          </div>
          <div className="gd-metric-value gd-tnum" title={`精确余额 ${fmtUSDExact(balance)}`}>
            {dataPending ? <Skeleton className="h-6 w-24" /> : fmtUSD(balance)}
          </div>
          <div className="gd-metric-foot">
            <span>
              累计消费 <b className="gd-tnum">{fmtUSD(usedBalance)}</b>
            </span>
            <button type="button" className="gd-mini-cta press" onClick={() => nav('/topup')}>
              充值
            </button>
          </div>
        </div>

        <div className="gd-metric gd-metric--pair">
          <div className="gd-metric-top">
            <span className="gd-metric-icon is-teal">{icon(ICONS.pulse)}</span>
            <span>今日</span>
            {delta ? (
              <span className={`gd-delta is-${delta.dir}`}>
                {delta.dir === 'up' ? '↑ ' : delta.dir === 'down' ? '↓ ' : '· '}
                {delta.text}
              </span>
            ) : null}
          </div>
          <div className="gd-pair">
            <div>
              <b className="gd-tnum">
                {dataPending ? <Skeleton className="h-5 w-12" /> : todayReqText}
              </b>
              <span>请求</span>
            </div>
            <div>
              <b className="gd-tnum">
                {dataPending ? <Skeleton className="h-5 w-16" /> : todayCostText}
              </b>
              <span>消费</span>
            </div>
          </div>
          <div className="gd-metric-foot">
            <span>
              {dataPending
                ? '正在载入…'
                : data && statsReady
                  ? yesterdayReq === 0
                    ? '昨日没有调用'
                    : `较昨日 ${fmtNum(yesterdayReq)} 次`
                  : '数据暂不可用'}
            </span>
          </div>
        </div>

        <div className="gd-metric gd-metric--spark">
          <div className="gd-metric-top">
            <span className="gd-metric-icon is-violet">{icon(ICONS.chart)}</span>
            <span>近 7 天</span>
          </div>
          <div className="gd-pair">
            <div>
              <b className="gd-tnum">
                {statsPending ? <Skeleton className="h-5 w-12" /> : weekReqText}
              </b>
              <span>请求</span>
            </div>
            <div>
              <b className="gd-tnum">
                {statsPending ? <Skeleton className="h-5 w-16" /> : weekCostText}
              </b>
              <span>消费</span>
            </div>
          </div>
          <div className="gd-metric-foot">
            <span>
              {statsPending
                ? '正在汇总…'
                : !statsReady
                  ? '数据暂不可用'
                  : week.requests === 0
                    ? '这 7 天暂无调用'
                    : weekHistory
                    ? `日均 ${fmtNum(Math.round(week.requests / 7))} 次`
                    : '这 7 天只有今天有调用'}
            </span>
            {weekHistory && !statsPending && (
              <span className="gd-spark is-inline" aria-hidden>
                {buckets7.map((d) => {
                  const peak = Math.max(1, ...buckets7.map((x) => x.requests))
                  return <i key={d.key} style={{ height: `${Math.max(8, (d.requests / peak) * 100)}%` }} />
                })}
              </span>
            )}
          </div>
        </div>

        <div className="gd-metric gd-metric--tokens">
          <div className="gd-metric-top">
            <span className="gd-metric-icon is-teal">{icon(ICONS.pulse)}</span>
            <span>今日 Token</span>
          </div>
          <div className="gd-pair">
            <div>
              <b className="gd-tnum">
                {dataPending ? <Skeleton className="h-5 w-12" /> : todayInText}
              </b>
              <span>输入</span>
            </div>
            <div>
              <b className="gd-tnum">
                {dataPending ? <Skeleton className="h-5 w-12" /> : todayOutText}
              </b>
              <span>输出</span>
            </div>
          </div>
          <div className="gd-metric-foot">
            <span>{dataPending ? '正在载入…' : data ? `合计 ${todayTokText} tokens` : '数据暂不可用'}</span>
          </div>
        </div>

        <div className="gd-metric gd-metric--keys">
          <div className="gd-metric-top">
            <span className="gd-metric-icon is-amber">{icon(ICONS.key)}</span>
            <span>密钥</span>
          </div>
          <div className="gd-metric-value gd-tnum">
            {dataPending ? <Skeleton className="h-5 w-10" /> : tokenCountText}
          </div>
          <div className="gd-metric-foot">
            <button type="button" className="gd-text-link is-small" onClick={() => nav('/tokens')}>
              管理
              {icon(ARROW, 'gd-icon gd-icon--xs')}
            </button>
          </div>
        </div>
      </section>

      <div className="gd-main">
        <section className="gd-panel gd-trend" aria-labelledby="gd-trend-title">
          <div className="gd-panel-head">
            <div>
              <h2 className="gd-panel-title" id="gd-trend-title">
                用量趋势
              </h2>
              <p className="gd-panel-desc">
                {statsPending ? (
                  '正在汇总…'
                ) : statsReady ? (
                  <>
                    {rangeLabel} · <b>{fmtNum(chartTotals.requests)}</b> 次请求 · 消费{' '}
                    <b>{fmtUSD(chartTotals.cost)}</b>
                  </>
                ) : (
                  '调用记录暂不可用'
                )}
              </p>
            </div>
            <div className="gd-chart-tools">
              {rangeSwitch()}
              {refreshButton()}
            </div>
          </div>

          <div className="gd-trend-body">
            {statsPending ? (
              <ChartSkeleton />
            ) : statsFailed ? (
              <ErrorPanel
                title="趋势暂不可用"
                desc="统计数据加载失败，请重试。"
                onRetry={() => void load(false)}
              />
            ) : !hasLogs ? (
              <EmptyPanel
                title={rangeLabel + '暂无调用'}
                desc="创建一枚密钥并发出第一次请求后，这里会出现用量曲线。"
                action={
                  <Button size="sm" onClick={() => nav('/tokens?new=1')}>
                    去创建密钥
                  </Button>
                }
              />
            ) : (
              <>
                <div className="gd-chart-legend">
                  <span className="gd-legend">
                    <i className="is-bar" aria-hidden />
                    请求数
                  </span>
                  {hasCost && (
                    <span className="gd-legend">
                      <i className="is-line" aria-hidden />
                      消费
                    </span>
                  )}
                  <span className="gd-updated">更新于 {updatedText}</span>
                </div>
                <TrendChart buckets={chartBuckets} range={range} />
              </>
            )}
          </div>
        </section>

        <section className="gd-panel gd-recent" aria-labelledby="gd-recent-title">
          <div className="gd-panel-head">
            <div>
              <h2 className="gd-panel-title" id="gd-recent-title">
                最近调用
              </h2>
              <p className="gd-panel-desc">
                {logsPending
                  ? '正在载入…'
                  : logsReady
                    ? `最新 ${recent.length} 条 · 共 ${fmtNum(logsTotal)} 条`
                    : '数据暂不可用'}
              </p>
            </div>
            <button type="button" className="gd-text-link" onClick={() => nav('/usage')}>
              查看全部
              {icon(ARROW, 'gd-icon gd-icon--xs')}
            </button>
          </div>

          <div className="gd-recent-body">
            {logsPending ? (
              <CallSkeleton rows={6} />
            ) : logsFailed ? (
              <ErrorPanel
                title="调用记录加载失败"
                desc="最近调用暂时不可用，请稍后重试。"
                onRetry={() => void load(false)}
              />
            ) : recent.length === 0 ? (
              <EmptyPanel
                title="还没有调用记录"
                desc="密钥创建好后，用任意 OpenAI 兼容客户端发起一次请求即可看到明细。"
                action={
                  <Button size="sm" variant="outline" onClick={() => nav('/tokens?new=1')}>
                    创建密钥
                  </Button>
                }
              />
            ) : (
              <CallList rows={recent} scrollable />
            )}
          </div>
        </section>
      </div>
    </div>
  )
}
