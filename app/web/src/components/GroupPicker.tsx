import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { createPortal } from 'react-dom'
import type { Group, GroupCategory } from '../lib/api'
import { Modal, Spinner } from './ui'
import { useIsDesktop } from './WorkspaceList'

/**
 * 两级「分类 → 分组」选择器。
 *
 * 分组名里普遍带开头 emoji（`💎 ChatGPT 【官key】`、`⚡ Grok Ultra`），
 * 原生 datalist / select 既不能展示分类，也吃不出这些信息，所以这里自绘：
 * - 桌面：按钮下方浮层（毛玻璃、圆角 14、最高 360 内部滚动）；
 * - 窄屏：底部 sheet，复用 `Modal` 的 sheet 模式；
 * - 键盘：↑↓ 移动、Enter 选中、Esc 关闭，搜索框进入即聚焦。
 *
 * 浮层用 portal + fixed 锚定而不是 absolute：这个控件经常出现在可滚动的
 * Modal 表单里，absolute 会被祖先的 `overflow-y-auto` 裁掉。位置随滚动/缩放
 * 重新计算，视觉上仍然贴在按钮正下方（空间不足时翻到上方）。
 */

const LEADING_EMOJI =
  /^(?:\p{Regional_Indicator}{2}|\p{Extended_Pictographic}(?:[\uFE0E\uFE0F]|\p{Emoji_Modifier}|\u200D\p{Extended_Pictographic}[\uFE0E\uFE0F]?)*)/u

const TRAILING_SEPARATOR = /^[\s·.:：|｜\-–—]+/

/** 取字符串开头的 emoji（找不到返回空串）。 */
function leadingEmoji(text: string): string {
  const m = (text || '').trim().match(LEADING_EMOJI)
  return m ? m[0] : ''
}

/** 去掉开头 emoji 与紧随的分隔符，用来做副标题。 */
function stripLeadingEmoji(text: string): string {
  const trimmed = (text || '').trim()
  const emoji = leadingEmoji(trimmed)
  return (emoji ? trimmed.slice(emoji.length) : trimmed).replace(TRAILING_SEPARATOR, '').trim()
}

/** 按码点取首字，避免把 emoji 劈成半个代理对。 */
function firstChar(text: string): string {
  return Array.from((text || '').trim())[0] ?? ''
}

/** 倍率展示：两位有效数字，0.08 / 0.12 / 0.3 / 1；非法值返回空串。 */
function ratioLabel(ratio: number): string {
  const n = Number(ratio)
  if (!Number.isFinite(n) || n <= 0) return ''
  return String(Number(n.toPrecision(2)))
}

function avatarText(group: Group, categoryIcon?: string): string {
  return leadingEmoji(group.name) || (categoryIcon || '').trim() || firstChar(group.display_name || group.name) || '·'
}

/** 头像/分类图标都按单字宽渲染，超长（如多字符 icon）时只留第一个字形。 */
function glyph(text: string): string {
  return Array.from((text || '').trim())[0] ?? ''
}

/**
 * 弹窗底部那排操作（取消 / 提交）不能被浮层压住：
 * 先试着把浮层宽度收到按钮左边（还留得下 280px 才收），收不住就把它的顶边当作高度下界。
 * 横向不相交就不用让位——浮层可以正常浮在弹窗内容上。
 */
function fitPanel(
  el: HTMLElement,
  left: number,
  width: number,
  fromY: number,
): { width: number; ceiling: number | null } {
  const dialog = el.closest('[role="dialog"]')
  if (!dialog) return { width, ceiling: null }
  let nextWidth = width
  let ceiling: number | null = null
  for (const node of dialog.querySelectorAll<HTMLElement>('button, a[href]')) {
    if (node === el) continue
    const rect = node.getBoundingClientRect()
    if (rect.height === 0 || rect.top <= fromY) continue
    if (rect.right <= left || rect.left >= left + nextWidth) continue
    const shrunk = Math.floor(rect.left - left - 6)
    if (shrunk >= 280 && shrunk < nextWidth) {
      nextWidth = shrunk
      continue
    }
    const top = Math.floor(rect.top) - 6
    ceiling = ceiling === null ? top : Math.min(ceiling, top)
  }
  return { width: nextWidth, ceiling }
}

interface Section {
  key: string
  icon: string
  title: string
  description?: string
  items: Group[]
}

interface Anchor {
  left: number
  width: number
  maxHeight: number
  below: boolean
  /** below 时是 top，above 时是 bottom */
  offset: number
}

export interface GroupPickerProps {
  value: string
  onChange: (name: string) => void
  /** 可选项；一般是接口返回的全部分组，分类没覆盖到的会落到「其他分组」。 */
  groups: Group[]
  /** 分类；为空时退化成一张平铺列表。 */
  categories: GroupCategory[]
  placeholder?: string
  /** 允许选择「空分组」（跟随账户 / 留空不修改）。 */
  allowEmpty?: boolean
  size?: 'sm' | 'md'
  /** allowEmpty 时那一行的文案，默认「跟随账户（默认）」。 */
  emptyLabel?: string
  ariaLabel?: string
  disabled?: boolean
  loading?: boolean
  className?: string
}

export function GroupPicker({
  value,
  onChange,
  groups,
  categories,
  placeholder = '选择分组',
  allowEmpty = false,
  size = 'md',
  emptyLabel = '跟随账户（默认）',
  ariaLabel = '选择分组',
  disabled = false,
  loading = false,
  className = '',
}: GroupPickerProps) {
  const desktop = useIsDesktop()
  const uid = useId()
  const listId = `group-picker-list-${uid}`
  const optionId = (index: number) => `group-picker-opt-${uid}-${index}`

  const triggerRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)

  const [open, setOpen] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [active, setActive] = useState(0)
  const [anchor, setAnchor] = useState<Anchor | null>(null)

  // ---------- 数据整理 ----------

  const sections = useMemo<Section[]>(() => {
    const listed = new Set<string>()
    const known = new Map<string, Group>()
    for (const g of groups) if (g?.name) known.set(g.name, g)

    const out: Section[] = []
    const sortedCats = [...categories].sort((a, b) => (a.sort ?? 0) - (b.sort ?? 0))

    for (const cat of sortedCats) {
      const items: Group[] = []
      for (const g of cat.groups ?? []) {
        if (!g?.name || listed.has(g.name)) continue
        listed.add(g.name)
        items.push(known.get(g.name) ?? g)
      }
      if (items.length === 0) continue
      out.push({
        key: `cat:${cat.name}`,
        icon: cat.icon || '📁',
        title: cat.display_name || cat.name,
        description: cat.description,
        items,
      })
    }

    // 分类没覆盖到的分组（隐藏分组、还没归类的旧数据）也要能选到。
    const rest: Group[] = []
    for (const [name, g] of known) if (!listed.has(name)) rest.push(g)
    rest.sort((a, b) => (a.display_name || a.name).localeCompare(b.display_name || b.name, 'zh-Hans-CN'))
    if (rest.length > 0) {
      out.push({
        key: 'rest',
        icon: categories.length > 0 ? '📦' : '🧩',
        title: categories.length > 0 ? '其他分组' : '全部分组',
        items: rest,
      })
    }
    return out
  }, [categories, groups])

  const query = keyword.trim().toLowerCase()

  const filtered = useMemo<Section[]>(() => {
    if (!query) return sections
    const out: Section[] = []
    for (const section of sections) {
      const sectionHit =
        section.title.toLowerCase().includes(query) || (section.description ?? '').toLowerCase().includes(query)
      const items = sectionHit
        ? section.items
        : section.items.filter((g) => {
            const title = (g.display_name || g.name).toLowerCase()
            return (
              title.includes(query) ||
              g.name.toLowerCase().includes(query) ||
              (g.category ?? '').toLowerCase().includes(query)
            )
          })
      if (items.length > 0) out.push({ ...section, items })
    }
    return out
  }, [query, sections])

  // 搜索时不再提供「空分组」——它不是一个分组，留在结果里会抢走第一下回车。
  const showEmpty = allowEmpty && query === ''

  // 扁平选项序列：索引 0 留给「空分组」（showEmpty 时），之后按分类顺序展开。
  const options = useMemo<string[]>(() => {
    const list: string[] = []
    if (showEmpty) list.push('')
    for (const section of filtered) for (const g of section.items) list.push(g.name)
    return list
  }, [filtered, showEmpty])

  const blocks = useMemo(() => {
    let cursor = showEmpty ? 1 : 0
    return filtered.map((section) => {
      const start = cursor
      cursor += section.items.length
      return { section, start }
    })
  }, [filtered, showEmpty])

  const current = useMemo(() => groups.find((g) => g.name === value) ?? null, [groups, value])
  const currentRatio = current ? ratioLabel(current.ratio) : ''
  const currentTitle = value ? current?.display_name || value : ''

  // ---------- 关闭 / 定位 ----------

  const closePanel = useCallback((refocus = true) => {
    setOpen(false)
    // 同步把焦点交回按钮：留到 rAF 里可能抢走「刚打开的面板」的焦点。
    if (refocus) triggerRef.current?.focus({ preventScroll: true })
  }, [])

  const reposition = useCallback(() => {
    const el = triggerRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    const vw = window.innerWidth
    const vh = window.innerHeight
    const baseWidth = Math.min(Math.max(Math.round(rect.width), 320), Math.max(240, vw - 16))
    const left = Math.max(8, Math.min(Math.round(rect.left), vw - baseWidth - 8))

    // 下界取视口底部；弹窗底部那排按钮优先让位，保证「取消 / 提交」始终可点。
    const topLimit = 8
    const fitted = fitPanel(el, left, baseWidth, rect.bottom)
    const width = fitted.width
    const bottomLimit = fitted.ceiling === null ? vh - 8 : Math.min(vh - 8, fitted.ceiling)
    const below = bottomLimit - rect.bottom - 8
    const above = rect.top - topLimit - 8

    // 下方够 200 就往下开；否则翻到上方；两边都紧张时取更宽裕的一侧。
    const isBelow = below >= 200 || below >= above
    const maxHeight = Math.min(360, Math.max(120, Math.floor(isBelow ? below : above)))
    const next: Anchor = {
      left,
      width,
      maxHeight,
      below: isBelow,
      offset: Math.round(isBelow ? rect.bottom + 6 : vh - rect.top + 6),
    }
    setAnchor((prev) =>
      prev &&
      prev.left === next.left &&
      prev.width === next.width &&
      prev.maxHeight === next.maxHeight &&
      prev.below === next.below &&
      prev.offset === next.offset
        ? prev
        : next,
    )
  }, [])

  useLayoutEffect(() => {
    if (!open || !desktop) return
    reposition()
  }, [desktop, open, reposition])

  useEffect(() => {
    if (!open || !desktop) return
    const onMove = (e: Event) => {
      const target = e.target
      if (target instanceof Node && panelRef.current?.contains(target)) return
      reposition()
    }
    window.addEventListener('resize', onMove)
    // capture：表单容器自己滚动时也要跟着走
    window.addEventListener('scroll', onMove, true)
    return () => {
      window.removeEventListener('resize', onMove)
      window.removeEventListener('scroll', onMove, true)
    }
  }, [desktop, open, reposition])

  // 桌面：搜索框一挂载就聚焦。面板是「打开后才挂载」的，用 open 触发的 rAF 会抢在挂载之前。
  const attachSearch = useCallback((el: HTMLInputElement | null) => {
    inputRef.current = el
    el?.focus({ preventScroll: true })
  }, [])

  // 打开时重置搜索与高亮；窄屏把焦点给面板本身（弹软键盘会盖掉半个 sheet）。
  useEffect(() => {
    if (!open) return
    setKeyword('')
    setActive(0)
    if (desktop) return
    const id = window.requestAnimationFrame(() => panelRef.current?.focus({ preventScroll: true }))
    return () => window.cancelAnimationFrame(id)
  }, [desktop, open])

  // 打开或改搜索词后，把高亮落到「当前选中的分组」上；不在结果里就落到第一条。
  useEffect(() => {
    const idx = options.findIndex((name) => name === value)
    setActive(idx >= 0 ? idx : 0)
    // 只在开关面板/改搜索词时重算，滚动与点击不应该把高亮拽回去。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keyword, open])

  useEffect(() => {
    if (active > options.length - 1) setActive(Math.max(0, options.length - 1))
  }, [active, options.length])

  // 高亮项滚进视野（面板与 sheet 都适用）
  useEffect(() => {
    if (!open) return
    const el = panelRef.current?.querySelector<HTMLElement>(`[data-idx="${active}"]`)
    el?.scrollIntoView({ block: 'nearest' })
  }, [active, open])

  // Esc 关闭，并且拦在外层 Modal 之前：只想收起选择器，不想顺手关掉整个表单。
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.preventDefault()
      e.stopPropagation()
      closePanel(true)
    }
    document.addEventListener('keydown', onKey, true)
    return () => document.removeEventListener('keydown', onKey, true)
  }, [closePanel, open])

  // 点外部关闭：capture 阶段拦 pointerdown，早于焦点切换与按钮 click。
  useEffect(() => {
    if (!open || !desktop) return
    const onDown = (e: PointerEvent) => {
      const target = e.target
      if (!(target instanceof Node)) return
      if (triggerRef.current?.contains(target) || panelRef.current?.contains(target)) return
      // 点在别的可聚焦控件上时不要抢焦点，交给它自己。
      const focusable =
        target instanceof Element &&
        !!target.closest('button, a[href], input, select, textarea, [tabindex]:not([tabindex="-1"])')
      closePanel(!focusable)
    }
    document.addEventListener('pointerdown', onDown, true)
    return () => document.removeEventListener('pointerdown', onDown, true)
  }, [closePanel, desktop, open])

  // ---------- 交互 ----------

  const choose = useCallback(
    (name: string) => {
      onChange(name)
      closePanel(true)
    },
    [closePanel, onChange],
  )

  // 键盘统一挂在 document 上：面板是 portal，焦点也可能因为鼠标点过按钮而停在触发按钮上，
  // 只挂在面板节点上这两种情况都会漏键。
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => {
      const target = e.target
      if (!(target instanceof Node)) return
      if (!panelRef.current?.contains(target) && !triggerRef.current?.contains(target)) return
      switch (e.key) {
        case 'ArrowDown':
          e.preventDefault()
          if (options.length > 0) setActive((i) => (i + 1) % options.length)
          break
        case 'ArrowUp':
          e.preventDefault()
          if (options.length > 0) setActive((i) => (i - 1 + options.length) % options.length)
          break
        case 'Enter':
          // 焦点在触发按钮上时，回车默认会再 click 一次把面板关掉，这里一并拦掉。
          e.preventDefault()
          if (active >= 0 && active < options.length) choose(options[active])
          break
        case 'Tab':
          // 把焦点交给下一个字段，但面板要收起来。
          closePanel(false)
          break
        default:
          break
      }
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [active, choose, closePanel, open, options])

  // ---------- 片段 ----------

  const rowClass = (isActive: boolean) =>
    `press flex w-full items-center gap-2.5 rounded-[10px] px-2 py-1.5 text-left transition-colors duration-150 ${
      isActive ? 'bg-brand-500/12' : 'hover:bg-ink-800/60'
    }`

  const checkIcon = (
    <svg
      aria-hidden
      viewBox="0 0 24 24"
      className="size-4 shrink-0 text-brand-500"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
    >
      <path d="m5 12.5 4.5 4.5L19 7.5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )

  const emptyRow = showEmpty ? (
    <button
      type="button"
      role="option"
      id={optionId(0)}
      data-idx={0}
      aria-selected={value === ''}
      tabIndex={-1}
      onMouseDown={(e) => e.preventDefault()}
      onMouseEnter={() => setActive(0)}
      onClick={() => choose('')}
      className={rowClass(active === 0)}
    >
      <span
        aria-hidden
        className={`grid size-8 shrink-0 place-items-center rounded-[10px] border border-dashed text-[13px] leading-none ${
          value === '' ? 'border-brand-500/50 text-brand-500' : 'border-ink-600 text-fog-500'
        }`}
      >
        −
      </span>
      <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-fog-400">{emptyLabel}</span>
      {value === '' ? checkIcon : null}
    </button>
  ) : null

  const groupRow = (group: Group, index: number, categoryIcon: string) => {
    const title = group.display_name || group.name
    const subtitle = stripLeadingEmoji(group.name)
    const ratio = ratioLabel(group.ratio)
    const selected = value === group.name
    return (
      <button
        key={group.name}
        type="button"
        role="option"
        id={optionId(index)}
        data-idx={index}
        aria-selected={selected}
        tabIndex={-1}
        onMouseDown={(e) => e.preventDefault()}
        onMouseEnter={() => setActive(index)}
        onClick={() => choose(group.name)}
        className={rowClass(active === index)}
      >
        <span
          aria-hidden
          className={`grid size-8 shrink-0 place-items-center rounded-[10px] border text-[15px] leading-none ${
            selected ? 'border-brand-500/45 bg-brand-500/10' : 'border-ink-700/70 bg-white/70'
          }`}
        >
          {glyph(avatarText(group, categoryIcon))}
        </span>
        <span className="min-w-0 flex-1">
          <span className="flex min-w-0 items-center gap-1.5">
            <span className={`truncate text-[13px] font-medium ${selected ? 'text-brand-500' : 'text-strong'}`}>
              {title}
            </span>
            {group.listable === false ? (
              <span className="shrink-0 rounded-full border border-ink-600 px-1.5 text-[12px] leading-4 text-fog-500">
                隐藏
              </span>
            ) : null}
          </span>
          {subtitle && subtitle !== title ? (
            <span className="mt-0.5 block truncate text-[12px] leading-4 text-fog-500">{subtitle}</span>
          ) : null}
        </span>
        {ratio ? (
          <span className="tnum shrink-0 rounded-full border border-ink-700/80 bg-white/60 px-1.5 py-0.5 text-[12px] font-medium leading-4 text-fog-400">
            ×{ratio}
          </span>
        ) : null}
        {selected ? checkIcon : null}
      </button>
    )
  }

  const listBody = () => {
    if (loading && options.length === 0) {
      return (
        <div className="flex items-center justify-center gap-2 px-3 py-7 text-[12px] text-fog-500">
          <Spinner className="size-4" />
          正在加载分组…
        </div>
      )
    }
    if (options.length === 0) {
      return (
        <div className="px-3 py-8 text-center text-[12px] text-fog-500">
          没有匹配的分组
          {query ? <div className="mt-1 text-fog-500/80">试试更短的关键词，或清空搜索</div> : null}
        </div>
      )
    }
    return (
      <div className="pb-1">
        {showEmpty ? emptyRow : null}
        {blocks.map(({ section, start }) => (
          <div key={section.key} className="pt-0.5">
            <div className="sticky top-0 z-[1] flex items-center gap-1.5 bg-[#f4f7fd]/92 px-2 py-1 text-[12px]">
              <span aria-hidden className="text-[13px] leading-none">
                {glyph(section.icon)}
              </span>
              <span className="truncate font-medium text-fog-400">{section.title}</span>
              <span className="tnum shrink-0 text-[12px] text-fog-500/85">{section.items.length}</span>
            </div>
            {section.items.map((group, i) => groupRow(group, start + i, section.icon))}
          </div>
        ))}
      </div>
    )
  }

  const searchBox = (
    <div className="relative">
      <svg
        aria-hidden
        viewBox="0 0 24 24"
        className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-fog-500"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.8"
      >
        <circle cx="11" cy="11" r="6.5" />
        <path d="M16 16l4 4" strokeLinecap="round" />
      </svg>
      <input
        ref={desktop ? attachSearch : inputRef}
        type="text"
        role="combobox"
        aria-label="搜索分组"
        aria-expanded
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={options.length > 0 ? optionId(active) : undefined}
        autoComplete="off"
        spellCheck={false}
        value={keyword}
        onChange={(e) => setKeyword(e.target.value)}
        placeholder="搜索分组名 / 分类"
        className="field h-9 w-full rounded-lg border border-ink-600 bg-white/70 pl-8 pr-8 text-[13px] text-strong placeholder:text-fog-500"
      />
      {keyword ? (
        <button
          type="button"
          onClick={() => {
            setKeyword('')
            inputRef.current?.focus({ preventScroll: true })
          }}
          aria-label="清空搜索"
          className="press absolute right-1.5 top-1/2 grid size-6 -translate-y-1/2 place-items-center rounded-md text-fog-500 hover:bg-ink-800 hover:text-strong"
        >
          <svg aria-hidden viewBox="0 0 24 24" className="size-3.5" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M6 6l12 12M18 6 6 18" strokeLinecap="round" />
          </svg>
        </button>
      ) : null}
    </div>
  )

  const sizeClass = size === 'sm' ? 'h-9 rounded-lg px-2.5 text-[13px]' : 'h-10 rounded-xl px-3 text-sm'

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        aria-label={ariaLabel}
        onClick={() => setOpen((prev) => !prev)}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault()
            if (!open) setOpen(true)
          }
        }}
        className={`field press flex w-full items-center gap-2 border text-left disabled:cursor-not-allowed disabled:opacity-50 ${sizeClass} ${
          open ? 'border-[#5a72dd] bg-white shadow-[0_0_0_3px_rgba(75,100,214,0.14)]' : 'border-ink-600 bg-white/65'
        } ${className}`}
      >
        <span
          aria-hidden
          className={`grid size-6 shrink-0 place-items-center rounded-[7px] border text-[13px] leading-none ${
            value ? 'border-ink-700/70 bg-white/80' : 'border-dashed border-ink-600 text-fog-500'
          }`}
        >
          {value && current
            ? glyph(leadingEmoji(current.name) || firstChar(current.display_name || current.name))
            : value
              ? glyph(value)
              : '−'}
        </span>
        <span
          className={`min-w-0 flex-1 truncate text-[13px] ${value ? 'font-medium text-strong' : 'text-fog-500'}`}
          title={value ? currentTitle : placeholder}
        >
          {loading && !value ? '正在加载分组…' : value ? currentTitle : placeholder}
        </span>
        {value && currentRatio ? (
          <span className="tnum shrink-0 rounded-full border border-ink-700/80 bg-white/70 px-1.5 py-0.5 text-[12px] font-medium leading-4 text-fog-400">
            ×{currentRatio}
          </span>
        ) : null}
        <svg
          aria-hidden
          viewBox="0 0 24 24"
          className={`size-4 shrink-0 text-fog-500 transition-transform duration-200 ${open ? 'rotate-180' : ''}`}
          fill="none"
          stroke="currentColor"
          strokeWidth="1.8"
        >
          <path d="m6 9 6 6 6-6" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </button>

      {/* 桌面：按钮下方浮层 */}
      {open && desktop && anchor
        ? createPortal(
            <div
              ref={panelRef}
              tabIndex={-1}
              className="anim-pop glass-panel fixed z-[60] flex flex-col overflow-hidden rounded-[14px] shadow-xl focus-visible:outline-none"
              style={{
                left: anchor.left,
                width: anchor.width,
                maxHeight: anchor.maxHeight,
                ...(anchor.below ? { top: anchor.offset } : { bottom: anchor.offset }),
              }}
            >
              {/* 浮层经常压在弹窗表单上：玻璃底之外再垫一层近白，避免下面的输入框透出来干扰读行。 */}
              <div className="flex min-h-0 flex-1 flex-col bg-white/88">
                <div className="shrink-0 border-b border-ink-700/55 p-2">{searchBox}</div>
                <div
                  id={listId}
                  role="listbox"
                  aria-label="分组列表"
                  className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1.5"
                >
                  {listBody()}
                </div>
                <div className="flex shrink-0 items-center gap-2.5 overflow-hidden border-t border-ink-700/55 px-2.5 py-1.5 text-[12px] whitespace-nowrap text-fog-500">
                  <span>↑↓ 选择</span>
                  <span>Enter 确认</span>
                  <span>Esc 关闭</span>
                  <span className="tnum ml-auto pl-1">{options.length} 个可选</span>
                </div>
              </div>
            </div>,
            document.body,
          )
        : null}

      {/* 窄屏：底部 sheet */}
      {!desktop ? (
        <Modal open={open} onClose={() => closePanel(true)} title="选择分组" sheet width="max-w-lg">
          <div
            ref={panelRef}
            tabIndex={-1}
            className="space-y-2 focus-visible:outline-none"
          >
            {searchBox}
            <div id={listId} role="listbox" aria-label="分组列表" className="pb-1">
              {listBody()}
            </div>
          </div>
        </Modal>
      ) : null}
    </>
  )
}

export default GroupPicker
