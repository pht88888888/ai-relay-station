import {
  useCallback,
  useEffect,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react'
import { Button } from './ui'

/**
 * 次级页面的「单屏工作台」版式原语。
 *
 * 目标：桌面端一屏放下「紧凑页头 + 紧凑筛选 + 可局部滚动的列表 + 吸底分页」，
 * 不再靠一层层大卡片把内容推到首屏之外；移动端只渲染一份高密度列表，
 * 点某一行打开详情弹窗，而不是把桌面表格或大卡片原样堆出来。
 *
 * 约定：
 * - 页面根节点用 <Workspace>（h-full + flex-col），列表区自行滚动；
 * - 表格与移动列表二选一渲染（useIsDesktop），避免同一批数据在 DOM 里出现两次；
 * - 所有交互仍复用 components/ui.tsx 的 Button / Badge / Modal / Toast。
 */

const DESKTOP_QUERY = '(min-width: 768px)'

function subscribeMedia(onChange: () => void) {
  const mql = window.matchMedia(DESKTOP_QUERY)
  mql.addEventListener('change', onChange)
  return () => mql.removeEventListener('change', onChange)
}

/** 与 Tailwind `md`（768px）保持一致，用来决定渲染表格还是移动列表。 */
export function useIsDesktop(): boolean {
  return useSyncExternalStore(
    subscribeMedia,
    () => window.matchMedia(DESKTOP_QUERY).matches,
    () => true,
  )
}

/** 页面根：撑满路由区域，内部自己做纵向分配。 */
export function Workspace({ children, className = '' }: { children: ReactNode; className?: string }) {
  return <div className={`list-workspace flex h-full min-h-0 flex-col gap-2.5 md:gap-3 ${className}`}>{children}</div>
}

export interface HeaderStat {
  label: string
  value: ReactNode
  accent?: 'strong' | 'mint' | 'brand' | 'rose' | 'amber'
  /** 移动端空间紧张时可隐藏的次要指标 */
  hideOnMobile?: boolean
}

const STAT_TONES = {
  strong: 'text-strong',
  mint: 'text-mint-400',
  brand: 'text-brand-400',
  rose: 'text-rose-400',
  amber: 'text-amber-400',
} as const

/**
 * 紧凑页头：一行标题 + 一行指标，右侧操作区。
 * 移动端把描述收起、指标合并成一条，只保留标题与全部操作。
 */
export function WorkspaceHeader({
  title,
  index,
  desc,
  stats,
  actions,
}: {
  title: string
  index?: string
  desc?: ReactNode
  stats?: HeaderStat[]
  actions?: ReactNode
}) {
  return (
    <section className="jl-heading workspace-heading shrink-0">
      <div className="jl-heading-inner relative flex flex-col gap-2 md:flex-row md:flex-wrap md:items-center md:gap-x-3 md:gap-y-2">
        <div className="min-w-0 md:flex-1">
          <div className="flex min-w-0 items-center gap-2">
            <h1 className="whitespace-nowrap text-[19px] font-semibold tracking-tight text-strong md:text-[23px]">{title}</h1>
          </div>
          <div className="jl-stats mt-1 flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-xs leading-5 text-fog-500">
            {stats?.map((s) => (
              <span
                key={s.label}
                className={`inline-flex shrink-0 items-baseline gap-1 whitespace-nowrap ${s.hideOnMobile ? 'jl-secondary hidden sm:inline-flex' : ''}`}
              >
                <span>{s.label}</span>
                <b className={`tnum font-semibold ${STAT_TONES[s.accent ?? 'strong']}`}>{s.value}</b>
              </span>
            ))}
            {desc ? <span className="hidden min-w-0 truncate md:inline md:max-w-[54ch]">{desc}</span> : null}
          </div>
        </div>
        {actions ? (
          <div className="jl-actions flex shrink-0 flex-wrap items-center justify-end gap-1.5 ">{actions}</div>
        ) : null}
      </div>
    </section>
  )
}

/** 紧凑筛选条：内部用 flex，各页只放控件。 */
export function FilterBar({ children, className = '' }: { children: ReactNode; className?: string }) {
  return (
    <div className={`jl-toolbar glass-panel flex shrink-0 flex-wrap items-center gap-2 rounded-2xl px-2.5 py-2 ${className}`}>
      {children}
    </div>
  )
}

/** 列表容器：标题栏 + 局部滚动区 + 吸底分页。 */
export function ListPanel({
  title,
  count,
  desc,
  actions,
  actionsClassName = '',
  children,
  footer,
  className = '',
}: {
  title?: ReactNode
  count?: ReactNode
  desc?: ReactNode
  actions?: ReactNode
  actionsClassName?: string
  children: ReactNode
  footer?: ReactNode
  className?: string
}) {
  return (
    <section className={`workspace-list glass-panel flex min-h-0 flex-1 flex-col overflow-hidden rounded-2xl ${className}`}>
      {title || actions ? (
        <div className="jl-list-head flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-b border-ink-700/55 px-3 py-2">
          <div className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5">
            {title ? <h2 className="text-[13px] font-semibold tracking-tight text-strong">{title}</h2> : null}
            {count !== undefined ? <span className="tnum text-[11px] text-fog-500">{count}</span> : null}
            {desc ? <span className="hidden truncate text-[11px] text-fog-500 md:inline">{desc}</span> : null}
          </div>
          {actions ? <div className={`ml-auto flex flex-wrap items-center gap-1.5 ${actionsClassName}`}>{actions}</div> : null}
        </div>
      ) : null}
      <div className="flex min-h-0 flex-1 flex-col">{children}</div>
      {footer}
    </section>
  )
}

/** 表格滚动容器：纵横都可滚，表头吸顶（wide 表在窄桌面下横向滚动）。 */
export function TableScroller({
  children,
  minWidth = 760,
  fixed = false,
}: {
  children: ReactNode
  minWidth?: number
  /** 固定列宽（配合 colgroup）：内容一律截断，不会把表撑出容器 */
  fixed?: boolean
}) {
  return (
    <div className="min-h-0 flex-1 overflow-auto overscroll-contain" tabIndex={0} role="region" aria-label="数据表格">
      <table
        className={`console-table w-full text-[13px] ${fixed ? 'table-fixed' : ''}`}
        style={{ minWidth }}
      >
        {children}
      </table>
    </div>
  )
}

export function TableHead({ children }: { children: ReactNode }) {
  return (
    <thead>
      <tr className="text-left text-[11px] text-fog-400">{children}</tr>
    </thead>
  )
}

/** 新版紧凑表头：小号大写字重对比，明确「表头 / 数据」两个层级。 */
export function Th({
  children,
  align = 'left',
}: {
  children?: ReactNode
  align?: 'left' | 'right'
}) {
  return (
    <th
      scope="col"
      className={`sticky top-0 z-10 whitespace-nowrap border-b border-[#dbe5f7] bg-[#f2f6ff]/96 px-3 py-2 text-[10px] font-semibold uppercase tracking-[0.1em] text-[#8494b4] ${
        align === 'right' ? 'text-right' : 'text-left'
      } first:pl-4 last:pr-4`}
    >
      {children}
    </th>
  )
}

/** 新版数据格：垂直节奏统一，主要信息与次要信息分层。 */
export function Td({
  children,
  align = 'left',
  className = '',
}: {
  children?: ReactNode
  align?: 'left' | 'right'
  className?: string
}) {
  return (
    <td
      className={`px-3 py-[7px] align-middle ${align === 'right' ? 'text-right' : 'text-left'} first:pl-4 last:pr-4 ${className}`}
    >
      {children}
    </td>
  )
}

export function H({ children, className = '', ariaSort }: {
  children?: ReactNode
  className?: string
  ariaSort?: 'ascending' | 'descending'
}) {
  return (
    <th
      scope="col"
      aria-sort={ariaSort}
      className={`sticky top-0 z-10 whitespace-nowrap border-b border-ink-700/70 bg-[#f1f5fd]/95 px-2.5 py-2 font-semibold first:pl-3.5 last:pr-3.5 ${className}`}
    >
      {children}
    </th>
  )
}

export function C({ children, className = '' }: { children?: ReactNode; className?: string }) {
  return <td className={`px-2.5 py-2 align-middle first:pl-3.5 last:pr-3.5 ${className}`}>{children}</td>
}

/** 移动端列表容器：独立卡片与固定分页共用同一滚动区域。 */
export function MobileList({ children, className = '' }: { children: ReactNode; className?: string }) {
  return (
    <div className={`jl-cards min-h-0 flex-1 overflow-y-auto overscroll-contain ${className}`}>
      {children}
    </div>
  )
}

/** 移动端高密度行：点整行打开详情，操作全部放在详情里。 */
export function MobileRow({
  title,
  badge,
  subtitle,
  meta,
  right,
  onOpen,
}: {
  title: ReactNode
  badge?: ReactNode
  subtitle?: ReactNode
  meta?: ReactNode
  right?: ReactNode
  onOpen: () => void
}) {
  return (
    <button
      type="button"
      onClick={onOpen}
      className="jl-row press flex w-full items-center gap-2 px-3 py-2.5 text-left hover:bg-white/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-brand-500/60"
    >
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="truncate text-[13px] font-medium text-strong">{title}</span>
          {badge}
        </span>
        {subtitle ? <span className="jl-sub mt-0.5 block truncate text-[11px] text-fog-500">{subtitle}</span> : null}
        {meta ? (
          <span className="jl-meta mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px] text-fog-500">{meta}</span>
        ) : null}
      </span>
      {right ? <span className="jl-aside shrink-0 text-right">{right}</span> : null}
      <svg
        aria-hidden
        viewBox="0 0 24 24"
        className="size-4 shrink-0 text-fog-500/70"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.8"
      >
        <path d="m9 6 6 6-6 6" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    </button>
  )
}

/** 行内的小号指标：`label value`，保持移动列表一行里能塞下两三个。 */
export function MiniStat({ label, children }: { label: string; children: ReactNode }) {
  return (
    <span className="jl-stat inline-flex items-baseline gap-1 whitespace-nowrap">
      <span className="text-fog-500">{label}</span>
      <b className="tnum font-medium text-fog-400">{children}</b>
    </span>
  )
}

/** 吸底分页：总条数 + 每页条数 + 上一页/下一页。 */
export function Pager({
  page,
  size,
  total,
  onChange,
  onSize,
  sizes = [10, 20, 50],
  label = '条',
  busy = false,
  touch = false,
}: {
  page: number
  size: number
  total: number
  onChange: (p: number) => void
  onSize?: (s: number) => void
  sizes?: number[]
  label?: string
  busy?: boolean
  touch?: boolean
}) {
  const pages = Math.max(1, Math.ceil(total / size))
  const [target, setTarget] = useState('')
  useEffect(() => { setTarget('') }, [page, size, total])
  const desktop = useIsDesktop()
  if (!desktop) return (
    <footer className="jl-pager" aria-label="列表分页" aria-busy={busy}>
      <span>共 {total} {label}{label === '条' ? '数据' : ''}</span>
      {onSize && <>
        <span aria-hidden="true">·</span>
        <label>
          <select aria-label="每页条数" disabled={busy} value={size} onChange={e => onSize(Number(e.target.value))}>
            {sizes.map(n => <option key={n} value={n}>{n}{label}/页</option>)}
          </select>
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m5 9 7 7 7-7" /></svg>
        </label>
      </>}
      <button type="button" aria-label="上一页" disabled={busy || page <= 1} onClick={() => onChange(page - 1)}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m15 5-7 7 7 7" /></svg>
      </button>
      <b aria-current="page" aria-label={'第 ' + page + ' 页，共 ' + pages + ' 页'}>{page}</b>
      <button type="button" aria-label="下一页" disabled={busy || page >= pages} onClick={() => onChange(page + 1)}>
        <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m9 5 7 7-7 7" /></svg>
      </button>
    </footer>
  )
  const touchSize = touch ? 'min-h-11 px-2' : ''
  return (
    <footer aria-label="列表分页" aria-busy={busy} className={`flex shrink-0 flex-wrap items-center border-t border-ink-700/55 bg-white/35 py-1.5 text-[11px] text-fog-500 ${touch ? 'gap-x-1.5 gap-y-1 px-2' : 'gap-x-3 gap-y-1 px-3'}`}>
      <span className={touch ? 'hidden min-[380px]:inline whitespace-nowrap' : 'whitespace-nowrap'}>
        共 <b className="tnum font-semibold text-fog-400">{total.toLocaleString('zh-CN')}</b> {label}
      </span>
      <span className={touch ? 'whitespace-nowrap' : 'hidden whitespace-nowrap sm:inline'} aria-live="polite">
        第 <b className="tnum text-fog-400">{page}</b> / {pages} 页
      </span>
      <div className="ml-auto flex items-center gap-1.5">
        {pages > 3 && (
          <form className="hidden items-center gap-1.5 lg:flex" onSubmit={e => {
            e.preventDefault()
            const next = Number(target)
            if (!busy && Number.isInteger(next) && next >= 1 && next <= pages) onChange(next)
          }}>
            <label className="flex items-center gap-1.5">跳至
              <input type="number" aria-label="目标页码" className="field h-8 w-16 border border-ink-600 pl-2 text-xs" required
                min={1} max={pages} value={target} placeholder={String(page)} onChange={e => setTarget(e.target.value)} disabled={busy} />
            </label>
            <Button type="submit" variant="ghost" size="sm" disabled={busy || !target}>跳转</Button>
          </form>
        )}
        {onSize ? (
          <select
            aria-label="每页条数"
            value={size}
            onChange={(e) => onSize(Number(e.target.value))}
            disabled={busy}
            className={`field h-8 rounded-lg border border-ink-600 bg-white/70 px-1.5 text-[11px] text-fog-400 disabled:opacity-50 ${touch ? 'min-h-11' : ''}`}
          >
            {sizes.map((n) => (
              <option key={n} value={n}>
                {n} / 页
              </option>
            ))}
          </select>
        ) : null}
        <Button size="sm" variant="outline" className={touchSize} disabled={busy || page <= 1} onClick={() => onChange(page - 1)}>
          上一页
        </Button>
        <Button size="sm" variant="outline" className={touchSize} disabled={busy || page >= pages} onClick={() => onChange(page + 1)}>
          下一页
        </Button>
      </div>
    </footer>
  )
}

/** 详情弹窗里的两列字段网格。 */
export function DetailGrid({ children }: { children: ReactNode }) {
  return <dl className="grid grid-cols-2 gap-x-3 gap-y-2.5 text-[12px]">{children}</dl>
}

export function DetailItem({
  label,
  children,
  wide = false,
}: {
  label: string
  children: ReactNode
  wide?: boolean
}) {
  return (
    <div className={wide ? 'col-span-2' : 'min-w-0'}>
      <dt className="text-[11px] text-fog-500">{label}</dt>
      <dd className="mt-0.5 break-words text-strong">{children}</dd>
    </div>
  )
}

/** 客户端分页：适用于接口一次返回全量的列表（token / 渠道 / 模型 / 用户 / 兑换码）。 */
export function usePagedList<T>(items: T[], initialSize = 10) {
  const [page, setPage] = useState(1)
  const [size, setSize] = useState(initialSize)
  const pages = Math.max(1, Math.ceil(items.length / size))
  const safePage = Math.min(Math.max(1, page), pages)
  useEffect(() => {
    if (safePage !== page) setPage(safePage)
  }, [page, safePage])
  const resetPage = useCallback(() => setPage(1), [])
  const changeSize = useCallback((next: number) => {
    setSize(next)
    setPage(1)
  }, [])
  const start = (safePage - 1) * size
  return {
    page: safePage,
    size,
    pages,
    total: items.length,
    rows: items.slice(start, start + size),
    setPage,
    setSize: changeSize,
    resetPage,
  }
}
