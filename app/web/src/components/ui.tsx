import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
} from 'react'
import { createPortal } from 'react-dom'

// ---------- 按钮 ----------

type Variant = 'primary' | 'ghost' | 'outline' | 'danger' | 'subtle'
type Size = 'sm' | 'md'

const variants: Record<Variant, string> = {
  primary:
    'button-primary text-white',
  ghost: 'bg-transparent text-fog-400 hover:bg-ink-800 hover:text-strong',
  outline: 'border border-ink-600 bg-ink-850/85 text-strong hover:border-ink-500 hover:bg-ink-950',
  danger: 'bg-[#b43152] text-white hover:bg-[#992b47]',
  subtle: 'bg-ink-800 text-strong hover:bg-ink-700 border border-ink-700',
}

const sizes: Record<Size, string> = {
  sm: 'h-8 px-3 text-[13px] rounded-lg gap-1.5',
  md: 'h-10 px-4 text-sm rounded-xl gap-2',
}

export function Button({
  variant = 'primary',
  size = 'md',
  loading = false,
  icon,
  className = '',
  children,
  disabled,
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: Variant
  size?: Size
  loading?: boolean
  icon?: ReactNode
}) {
  const refresh = children === '刷新' || children === '⟳'
  return (
    <button
      {...rest}
      disabled={disabled || loading}
      data-variant={variant}
      data-refresh={refresh || undefined}
      aria-label={refresh ? '刷新' : rest['aria-label']}
      aria-busy={loading || undefined}
      className={`ui-button press inline-flex shrink-0 select-none items-center justify-center whitespace-nowrap font-medium ${sizes[size]} ${variants[variant]} disabled:cursor-not-allowed disabled:opacity-45 ${className}`}
    >
      {loading ? <Spinner className="size-4" /> : refresh ? (
        <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
          <path d="M21 4v6h-6M3 20v-6h6M20.5 10A8.8 8.8 0 0 0 4 8m-.5 6A8.8 8.8 0 0 0 20 16" />
        </svg>
      ) : icon}
      {refresh ? <span className="hidden md:inline">刷新</span> : children}
    </button>
  )
}

// ---------- 输入 ----------

export function Input({ className = '', ...rest }: InputHTMLAttributes<HTMLInputElement>) {
  return (
    <input
      {...rest}
      className={`field h-10 w-full rounded-xl border border-ink-600 bg-white/65 px-3 text-sm text-strong placeholder:text-fog-500 disabled:opacity-50 ${className}`}
    />
  )
}

export function Select({ className = '', children, ...rest }: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select
      {...rest}
      className={`field h-10 w-full appearance-none rounded-xl border border-ink-600 bg-white/65 px-3 text-sm text-strong disabled:opacity-50 ${className}`}
    >
      {children}
    </select>
  )
}

export function Field({
  label,
  hint,
  error,
  children,
}: {
  label: string
  hint?: string
  error?: string
  children: ReactNode
}) {
  return (
    <label className="block">
      <span className="mb-1.5 block text-[13px] font-medium text-strong">{label}</span>
      {children}
      {error ? (
        <span className="mt-1.5 block text-xs text-rose-400">{error}</span>
      ) : hint ? (
        <span className="mt-1.5 block text-xs text-fog-500">{hint}</span>
      ) : null}
    </label>
  )
}

// ---------- 卡片 ----------

export function Card({
  children,
  className = '',
  padded = true,
}: {
  children: ReactNode
  className?: string
  padded?: boolean
}) {
  return (
    <div
      className={`glass-panel rounded-[1.25rem] ${padded ? 'p-5' : ''} ${className}`}
    >
      {children}
    </div>
  )
}

export function StatCard({
  label,
  value,
  sub,
  accent = 'text-strong',
  icon,
}: {
  label: string
  value: ReactNode
  sub?: ReactNode
  accent?: string
  icon?: ReactNode
}) {
  return (
    <Card className="relative min-w-0 overflow-hidden">
      <div className="flex items-start justify-between">
        <span className="text-[13px] text-fog-400">{label}</span>
        {icon ? <span className="grid size-8 shrink-0 place-items-center rounded-[10px] bg-brand-500/10 text-brand-400">{icon}</span> : null}
      </div>
      <div className={`tnum mt-2 break-words text-2xl font-bold tracking-tight ${accent}`}>{value}</div>
      {sub ? <div className="mt-1 text-xs text-fog-500">{sub}</div> : null}
    </Card>
  )
}

// ---------- 加载态 ----------

export function Spinner({ className = 'size-4' }: { className?: string }) {
  return (
    <svg className={`animate-spin ${className}`} viewBox="0 0 24 24" fill="none" aria-hidden>
      <circle cx="12" cy="12" r="9" stroke="currentColor" strokeOpacity="0.25" strokeWidth="3" />
      <path d="M21 12a9 9 0 0 0-9-9" stroke="currentColor" strokeWidth="3" strokeLinecap="round" />
    </svg>
  )
}

export function Skeleton({ className = 'h-4 w-24' }: { className?: string }) {
  return <div className={`skeleton ${className}`} />
}

export function SkeletonRows({ rows = 5, cols = 5 }: { rows?: number; cols?: number }) {
  return (
    <>
      {Array.from({ length: rows }).map((_, i) => (
        <tr key={i} className="border-b border-ink-800/70">
          {Array.from({ length: cols }).map((_, j) => (
            <td key={j} className="px-4 py-3">
              <Skeleton className={`h-4 ${j === 0 ? 'w-28' : 'w-16'}`} />
            </td>
          ))}
        </tr>
      ))}
    </>
  )
}

export function EmptyState({ title, desc, action }: { title: string; desc?: string; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center gap-2 py-16 text-center">
      <div className="mb-1 grid size-11 place-items-center rounded-2xl border border-brand-500/15 bg-brand-500/10 text-brand-400">
        <svg viewBox="0 0 24 24" className="size-5" fill="none" stroke="currentColor" strokeWidth="1.6">
          <path d="M4 7h16M4 12h10M4 17h7" strokeLinecap="round" />
        </svg>
      </div>
      <div className="text-sm font-medium text-strong">{title}</div>
      {desc ? <div className="max-w-xs text-xs text-fog-500">{desc}</div> : null}
      {action ? <div className="mt-2">{action}</div> : null}
    </div>
  )
}

// ---------- 徽标 ----------

export function Badge({
  children,
  tone = 'neutral',
}: {
  children: ReactNode
  tone?: 'neutral' | 'success' | 'danger' | 'warn' | 'brand'
}) {
  const tones = {
    neutral: 'bg-ink-800 text-fog-400 border-ink-700',
    success: 'bg-mint-400/10 text-mint-400 border-mint-400/25',
    danger: 'bg-rose-400/10 text-rose-400 border-rose-400/25',
    warn: 'bg-amber-400/10 text-amber-400 border-amber-400/25',
    brand: 'bg-brand-500/10 text-brand-400 border-brand-500/25',
  }
  return (
    <span
      data-tone={tone}
      className={`jl-badge inline-flex shrink-0 items-center whitespace-nowrap rounded-full border px-2 py-0.5 text-[11px] font-medium leading-4 ${tones[tone]}`}
    >
      {children}
    </span>
  )
}

// ---------- 弹窗 ----------

export function Modal({
  open,
  onClose,
  title,
  children,
  footer,
  width = 'max-w-lg',
  sheet = false,
}: {
  open: boolean
  onClose: () => void
  title: string
  children: ReactNode
  footer?: ReactNode
  width?: string
  sheet?: boolean
}) {
  const dialog = useRef<HTMLDivElement>(null)
  const close = useRef(onClose)
  useEffect(() => { close.current = onClose }, [onClose])
  useEffect(() => {
    if (!open) return
    const previouslyFocused = document.activeElement instanceof HTMLElement ? document.activeElement : null
    const panel = dialog.current
    const previousOverflow = document.body.style.overflow
    const onKey = (e: KeyboardEvent) => {
      if (e.isComposing || !panel || Array.from(document.querySelectorAll('.relay-modal-panel')).at(-1) !== panel) return
      if (e.key === 'Escape') {
        e.preventDefault()
        close.current()
      }
      if (e.key !== 'Tab' || !panel) return
      const items = Array.from(panel.querySelectorAll<HTMLElement>('button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), a[href], [tabindex="0"]')).filter((el) => el.getClientRects().length > 0)
      const first = items[0]
      const last = items.at(-1)
      if (!first || !last) { e.preventDefault(); panel.focus(); return }
      const active = document.activeElement
      if (!panel.contains(active) || active === panel || (e.shiftKey ? active === first : active === last)) {
        e.preventDefault()
        ;(e.shiftKey ? last : first).focus()
      }
    }
    ;(panel?.querySelector<HTMLElement>('[data-initial-focus]') ?? panel)?.focus({ preventScroll: true })
    document.addEventListener('keydown', onKey)
    document.body.style.overflow = 'hidden'
    return () => {
      document.removeEventListener('keydown', onKey)
      document.body.style.overflow = previousOverflow
      previouslyFocused?.focus({ preventScroll: true })
    }
  }, [open])

  if (!open) return null
  return createPortal(
    <div className={`relay-modal-frame fixed inset-0 z-50 flex justify-center ${sheet ? 'items-end' : 'items-center p-4'}`}>
      <div
        className="anim-veil absolute inset-0 bg-[#1b2b4c]/30"
        onClick={onClose}
        aria-hidden
      />
      <div
        ref={dialog}
        tabIndex={-1}
        role="dialog"
        aria-modal
        aria-label={title}
        className={`relay-modal-panel relative w-full ${width} glass-solid flex flex-col overflow-hidden shadow-xl ${sheet ? 'relay-sheet anim-sheet' : 'anim-pop max-h-[calc(100dvh-2rem)] rounded-[1.35rem]'}`}
      >
        <div className="flex shrink-0 items-center justify-between gap-3 border-b border-ink-700/70 px-5 py-3.5">
          <h3 className="text-base font-semibold text-strong">{title}</h3>
          <button
            onClick={onClose}
            type="button"
            className="press grid size-9 place-items-center rounded-lg text-fog-500 hover:bg-ink-800 hover:text-strong"
            aria-label="关闭"
          >
            <svg viewBox="0 0 24 24" className="size-4" fill="none" stroke="currentColor" strokeWidth="2">
              <path d="M6 6l12 12M18 6L6 18" strokeLinecap="round" />
            </svg>
          </button>
        </div>
        <div className="min-h-0 overflow-y-auto overscroll-contain px-5 py-4">{children}</div>
        {footer ? (
          <div className="flex shrink-0 flex-wrap justify-end gap-2 border-t border-ink-700/70 bg-ink-900/40 px-5 py-3">
            {footer}
          </div>
        ) : null}
      </div>
    </div>,
    document.body,
  )
}

// ---------- Toast ----------

interface ToastItem {
  id: number
  kind: 'success' | 'error' | 'info'
  text: string
}

const ToastCtx = createContext<(kind: ToastItem['kind'], text: string) => void>(() => {})

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([])
  const seq = useRef(0)

  const push = useCallback((kind: ToastItem['kind'], text: string) => {
    const id = ++seq.current
    setItems((prev) => [...prev, { id, kind, text }])
    window.setTimeout(() => setItems((prev) => prev.filter((t) => t.id !== id)), kind === 'error' ? 5200 : 3200)
  }, [])

  return (
    <ToastCtx.Provider value={push}>
      {children}
      {createPortal(
        <div className="relay-toasts pointer-events-none fixed left-1/2 z-[100] flex w-full max-w-sm -translate-x-1/2 flex-col gap-2 px-4">
          {items.map((t) => (
            <div
              key={t.id}
              role={t.kind === 'error' ? 'alert' : 'status'}
              className={`anim-fade-up pointer-events-auto flex items-start gap-2 rounded-xl border px-3.5 py-2.5 text-[13px] shadow-xl ${
                t.kind === 'success'
                  ? 'border-mint-400/25 bg-[#eefaf6] text-mint-400'
                  : t.kind === 'error'
                    ? 'border-rose-400/25 bg-[#fff4f6] text-rose-400'
                    : 'border-ink-600 bg-ink-850 text-strong'
              }`}
            >
              <span className="mt-0.5 shrink-0">
                {t.kind === 'success' ? '✓' : t.kind === 'error' ? '!' : 'i'}
              </span>
              <span className="leading-5">{t.text}</span>
            </div>
          ))}
        </div>,
        document.body,
      )}
    </ToastCtx.Provider>
  )
}

export const useToast = () => useContext(ToastCtx)

// ---------- 分页 ----------

export function Pagination({
  page,
  size,
  total,
  onChange,
}: {
  page: number
  size: number
  total: number
  onChange: (p: number) => void
}) {
  const pages = Math.max(1, Math.ceil(total / size))
  return (
    <div className="flex items-center justify-between px-1 py-3 text-xs text-fog-500">
      <span>
        共 <b className="tnum text-fog-400">{total}</b> 条 · 第 {page}/{pages} 页
      </span>
      <div className="flex gap-2">
        <Button size="sm" variant="outline" disabled={page <= 1} onClick={() => onChange(page - 1)}>
          上一页
        </Button>
        <Button size="sm" variant="outline" disabled={page >= pages} onClick={() => onChange(page + 1)}>
          下一页
        </Button>
      </div>
    </div>
  )
}

// ---------- 表格外壳 ----------

export function TableShell({ head, children }: { head: ReactNode; children: ReactNode }) {
  return (
    <div className="glass-panel overflow-x-auto overscroll-x-contain rounded-[1.25rem]">
      <table className="console-table w-full min-w-[640px] text-sm">
        <thead>
          <tr className="bg-[#edf2fb]/80 text-left text-xs text-fog-400">
            {head}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}

export function Th({ children, className = '' }: { children?: ReactNode; className?: string }) {
  return <th className={`whitespace-nowrap border-b border-ink-700/80 px-4 py-3 font-semibold ${className}`}>{children}</th>
}

export function Td({ children, className = '' }: { children?: ReactNode; className?: string }) {
  return <td className={`px-4 py-3 align-middle ${className}`}>{children}</td>
}

// ---------- 复制 ----------

export function CopyButton({ text, label = '复制' }: { text: string; label?: string }) {
  const [done, setDone] = useState(false)
  const toast = useToast()
  return (
    <Button
      size="sm"
      variant="outline"
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text)
          setDone(true)
          window.setTimeout(() => setDone(false), 1600)
          toast('success', '已复制到剪贴板')
        } catch {
          toast('error', '复制失败，请手动选中复制')
        }
      }}
    >
      {done ? '已复制' : label}
    </Button>
  )
}
