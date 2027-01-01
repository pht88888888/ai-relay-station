import type { ReactNode } from 'react'

/**
 * 控制台次级页面的版式原语。
 *
 * 只负责「页面级标题 / 分节 / 筛选条 / 提示」的视觉层级，不含任何业务逻辑；
 * 卡片、表格、按钮等仍复用 components/ui.tsx，避免与设计系统重复。
 *
 * 视觉约定（跟随设计系统）：
 * - 表面一律半透明，依赖 `glass-panel` 承接磨砂与自定义背景；
 * - 正文强调使用 `text-strong`，`text-white` 只留给饱和填充；
 * - 调色板 navy #18253d / blue #335bdd / violet #7254df / teal #007f70。
 */

const TONES = {
  blue: { accent: '#335bdd', wash: 'rgba(51, 91, 221, 0.16)' },
  violet: { accent: '#7254df', wash: 'rgba(114, 84, 223, 0.16)' },
  teal: { accent: '#007f70', wash: 'rgba(0, 127, 112, 0.16)' },
  navy: { accent: '#18253d', wash: 'rgba(24, 37, 61, 0.12)' },
} as const

export type ConsoleTone = keyof typeof TONES

interface PageHeaderProps {
  /** 小号英文眉标，例如「管理 · ROUTING」 */
  eyebrow: string
  /** 页面序号，例如「05」，作为背景水印与眉标后缀 */
  index?: string
  title: string
  desc?: ReactNode
  /** 标题下方的关键数字，例如「共 12 个密钥 · 启用 9」 */
  meta?: ReactNode
  actions?: ReactNode
  tone?: ConsoleTone
}

export function ConsolePageHeader({ title, desc, meta, actions }: PageHeaderProps) {
  return (
    <header className="relay-page-heading">
      <div className="min-w-0">
        <h1 className="text-[18px] leading-tight font-semibold tracking-tight text-strong md:text-[21px]">{title}</h1>
        {desc && <div className="relay-page-description mt-1 text-xs leading-snug text-fog-500">{desc}</div>}
        {meta && <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1">{meta}</div>}
      </div>
      {actions && <div className="relay-page-actions flex flex-wrap items-center gap-2">{actions}</div>}
    </header>
  )
}

/** 眉标里的一个数字，保持各页一致。 */
export function MetaItem({
  label,
  children,
  accent = false,
}: {
  label: string
  children: ReactNode
  accent?: boolean
}) {
  return (
    <span className="inline-flex items-baseline gap-1.5 text-[12px] text-fog-500">
      <span>{label}</span>
      <b className={`tnum font-semibold ${accent ? 'text-mint-400' : 'text-strong'}`}>{children}</b>
    </span>
  )
}

interface SectionHeadingProps {
  title: string
  eyebrow?: string
  /** 标题右侧的计数，例如「12 条」 */
  count?: ReactNode
  desc?: ReactNode
  actions?: ReactNode
  className?: string
}

/** 分节标题：左侧短色条 + 可选英文眉标，右侧放搜索或批量操作。 */
export function SectionHeading({ title, eyebrow, count, desc, actions, className = '' }: SectionHeadingProps) {
  return (
    <div className={`flex flex-wrap items-end justify-between gap-3 ${className}`}>
      <div className="min-w-0">
        {eyebrow ? (
          <div className="mb-1 flex items-center gap-1.5 text-[10px] font-medium uppercase tracking-[0.16em] text-fog-500">
            <span aria-hidden className="h-2.5 w-[3px] rounded-full bg-brand-400" />
            {eyebrow}
          </div>
        ) : null}
        <h2 className="flex items-baseline gap-2 text-[15px] font-semibold tracking-tight text-strong">
          {title}
          {count !== undefined ? <span className="tnum text-[11px] font-normal text-fog-500">{count}</span> : null}
        </h2>
        {desc ? <p className="mt-0.5 text-[12px] leading-5 text-fog-500">{desc}</p> : null}
      </div>
      {actions ? <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">{actions}</div> : null}
    </div>
  )
}

/** 筛选 / 表单工具条：磨砂底 + 一致的内部间距。 */
export function Toolbar({ children, className = '' }: { children: ReactNode; className?: string }) {
  return <div className={`glass-panel rounded-2xl p-3 md:p-4 ${className}`}>{children}</div>
}

/**
 * 移动端的紧凑指标条：三个数字横排，替代在大屏上使用的 StatCard。
 * 只在 <sm 时出现，避免单列堆叠的卡片把首屏内容挤到折叠线以下。
 */
export function StatStrip({
  items,
  className = '',
}: {
  items: { label: ReactNode; value: ReactNode; accent?: 'strong' | 'mint' | 'brand' | 'rose' | 'amber' }[]
  className?: string
}) {
  const tones = {
    strong: 'text-strong',
    mint: 'text-mint-400',
    brand: 'text-brand-400',
    rose: 'text-rose-400',
    amber: 'text-amber-400',
  } as const
  return (
    <div className={`glass-panel grid grid-cols-3 overflow-hidden rounded-2xl sm:hidden ${className}`}>
      {items.map((it, i) => (
        <div key={i} className={`min-w-0 px-3 py-2.5 ${i ? 'border-l border-ink-700/60' : ''}`}>
          <div className="truncate text-[10px] leading-4 text-fog-500">{it.label}</div>
          <div className={`tnum mt-0.5 truncate text-[15px] font-semibold tracking-tight ${tones[it.accent ?? 'strong']}`}>
            {it.value}
          </div>
        </div>
      ))}
    </div>
  )
}

/** 工具条里的小号字段名。 */
export function FieldLabel({ children }: { children: ReactNode }) {
  return <span className="mb-1.5 block text-[11px] font-medium text-fog-500">{children}</span>
}

/** 分段选择器外壳（时间范围、状态标签等）。 */
export function Segmented<T extends string>({
  value,
  options,
  onChange,
  ariaLabel,
  className = '',
}: {
  value: T
  options: { key: T; label: ReactNode }[]
  onChange: (v: T) => void
  ariaLabel?: string
  className?: string
}) {
  return (
    <div
      className={`jl-switch inline-flex w-full rounded-xl border border-ink-700/70 bg-ink-900/40 p-0.5 sm:w-auto ${className}`}
      role="group"
      aria-label={ariaLabel}
    >
      {options.map((o) => {
        const active = o.key === value
        return (
          <button
            key={o.key}
            type="button"
            onClick={() => onChange(o.key)}
            aria-pressed={active}
            className={`press flex-1 whitespace-nowrap rounded-[10px] px-2.5 py-1.5 text-[12px] transition-colors duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60 ${
              active
                ? 'bg-ink-850 font-medium text-strong shadow-[inset_0_0_0_1px_rgba(51,91,221,0.28)]'
                : 'text-fog-500 hover:bg-ink-800/60 hover:text-strong'
            }`}
          >
            {o.label}
          </button>
        )
      })}
    </div>
  )
}

/** 页面内提示条，统一 info / success / warn / danger 四种语气。 */
export function Notice({
  tone = 'info',
  children,
  action,
  className = '',
}: {
  tone?: 'info' | 'success' | 'warn' | 'danger'
  children: ReactNode
  action?: ReactNode
  className?: string
}) {
  const tones = {
    info: 'border-brand-500/25 bg-brand-500/[0.07] text-fog-400',
    success: 'border-mint-400/30 bg-mint-400/[0.08] text-fog-400',
    warn: 'border-amber-400/30 bg-amber-400/[0.08] text-fog-400',
    danger: 'border-rose-400/25 bg-rose-500/[0.08] text-fog-400',
  }
  const icon = { info: 'i', success: '✓', warn: '!', danger: '!' }[tone]
  const iconTone = {
    info: 'text-brand-400',
    success: 'text-mint-400',
    warn: 'text-amber-400',
    danger: 'text-rose-400',
  }[tone]
  return (
    <div
      role={tone === 'danger' ? 'alert' : undefined}
      className={`flex flex-wrap items-start gap-2 rounded-xl border px-3 py-2.5 text-[13px] leading-5 ${tones[tone]} ${className}`}
    >
      <span className={`mt-px grid size-4 shrink-0 place-items-center rounded-full border border-current text-[10px] font-semibold ${iconTone}`}>
        {icon}
      </span>
      <div className="min-w-0 flex-1">{children}</div>
      {action ? <div className="flex shrink-0 flex-wrap items-center gap-2">{action}</div> : null}
    </div>
  )
}
