import { useCallback, useEffect, useMemo, useState, useSyncExternalStore, type ReactNode } from 'react'
import {
  Badge,
  Button,
  EmptyState,
  Field,
  Input,
  Modal,
  Skeleton,
  SkeletonRows,
  Spinner,
  useToast,
} from '../../components/ui'
import { Notice } from '../../components/ConsoleHeading'
import {
  C,
  H,
  ListPanel,
  MiniStat,
  TableHead,
  TableScroller,
  Workspace,
  WorkspaceHeader,
  useIsDesktop,
} from '../../components/WorkspaceList'
import { api, type Channel, type Group, type GroupCategory, type RelayStatus } from '../../lib/api'

/**
 * 管理端「分组与分类」。
 *
 * 左侧是分类（决定模型广场 / 分组选择器里的展示顺序），右侧是该分类下的分组。
 * 分组可直接在这里新建、复制，再维护展示名、倍率、可见性与所属分类。
 */

const WIDE_QUERY = '(min-width: 1024px)'

function subscribeWide(onChange: () => void) {
  const mql = window.matchMedia(WIDE_QUERY)
  mql.addEventListener('change', onChange)
  return () => mql.removeEventListener('change', onChange)
}

/**
 * 左右分栏需要至少 1024px：768–1023 时分类栏会把表格压到放不下，
 * 这一段改用「分类 chips + 全宽表格」，视觉上仍是桌面密度。
 */
function useIsWide(): boolean {
  return useSyncExternalStore(
    subscribeWide,
    () => window.matchMedia(WIDE_QUERY).matches,
    () => true,
  )
}

const PH = 'placeholder:text-[#93a2bd]'

const UNCAT = '__uncategorized__'
const CAT_NAME_RE = /^[a-z0-9_-]+$/
const CAT_NAME_MAX = 32
const ICON_MAX = 2

const errMsg = (e: unknown) => (e instanceof Error ? e.message : '操作失败，请稍后重试')

const splitList = (s?: string) =>
  (s || '')
    .split(',')
    .map((x) => x.trim())
    .filter(Boolean)

/** 取首个字形簇（emoji 可能由多个码点组成，如 ☁️ / 👨‍👩‍👧）。 */
function firstGrapheme(input: string): string {
  const s = input.trim()
  if (!s) return ''
  try {
    const seg = new Intl.Segmenter('zh-Hans-CN', { granularity: 'grapheme' })
    for (const part of seg.segment(s)) return part.segment
  } catch {
    /* 老浏览器退回按码点取首字 */
  }
  return Array.from(s)[0] || ''
}

function graphemeCount(input: string): number {
  const s = input.trim()
  if (!s) return 0
  try {
    const seg = new Intl.Segmenter('zh-Hans-CN', { granularity: 'grapheme' })
    let n = 0
    for (const _ of seg.segment(s)) n += 1
    return n
  } catch {
    return Array.from(s).length
  }
}

const isEmoji = (g: string) => {
  if (!g) return false
  try {
    return /\p{Extended_Pictographic}/u.test(g)
  } catch {
    return false
  }
}

/** 倍率展示：最多两位小数、去掉多余的 0（0.3 / 0.08 / 1）。 */
function fmtRatio(n: number): string {
  if (!Number.isFinite(n)) return '—'
  const s = n.toFixed(2).replace(/\.?0+$/, '')
  return s === '' || s === '-' ? '0' : s
}

type GroupsView = 'map' | 'list'

interface RouteBucket {
  key: string
  chain: Channel[]
  models: string[]
}

interface GroupRouteInfo {
  routes: RouteBucket[]
  disabled: Channel[]
  modelCount: number
  models: string[]
}

function retryInfo(relay: RelayStatus | null) {
  const retries = relay ? relay.params.max_retry : 2
  const ms = relay ? relay.params.retry_backoff_ms : 300
  const backoff = ms >= 1000
    ? `${(ms / 1000).toFixed(ms % 1000 === 0 ? 0 : 1)} 秒`
    : `${ms} 毫秒`
  return { retries, attempts: retries + 1, ms, backoff }
}

/**
 * 上游展示名：去掉渠道名里的「组号」和运营后缀，只保留「厂商 · 上游分组名」。
 * 导图里不出现任何渠道编号，方便一眼认出是哪个上游。
 */
function upstreamLabel(raw: string): string {
  const cleaned = (raw || '')
    .replace(/[（(][^）)]*组\s*\d+[^）)]*[）)]/g, '')
    .replace(/[·・]\s*(?:\d+(?:\.\d+)?x(?:\s*兜底)?|官key分组)\s*$/i, '')
  return cleaned.replace(/\s*[·・]\s*/g, ' · ').trim() || raw
}

function mapGroupLabel(raw: string): string {
  const cleaned = (raw || '').replace(/[（(][^）)]*组\s*\d+[^）)]*[）)]/g, '').replace(/\s{2,}/g, ' ').trim()
  return cleaned || raw
}

function providerTone(raw: string): string {
  const provider = (raw || '').split(/[·・]/)[0]?.trim().toLowerCase()
  if (provider === 'bingshan') return 'border-[#bfe6dc] bg-[#f0fbf7] text-[#0b6c5d]'
  if (provider === 'zhenghui') return 'border-[#d5cdf8] bg-[#f5f2ff] text-[#5a45a8]'
  if (provider === 'claudex') return 'border-[#f6dfbf] bg-[#fff8ec] text-[#8a5a12]'
  return 'border-[#d5e0f5] bg-[#f4f8ff] text-[#3c52b6]'
}

/** 按模型归并路由：同一串上游只展示一行，避免所有模型重复画一遍。 */
function buildGroupRoutes(channels: Channel[], groupName: string): GroupRouteInfo {
  const list = channels
    .filter((ch) => splitList(ch.group).includes(groupName))
    .sort((a, b) => b.priority - a.priority || a.id - b.id)
  const enabled = list.filter((ch) => ch.status === 1)
  const disabled = list.filter((ch) => ch.status !== 1)

  const models: string[] = []
  const seen = new Set<string>()
  for (const ch of enabled) {
    for (const model of splitList(ch.models)) {
      if (seen.has(model)) continue
      seen.add(model)
      models.push(model)
    }
  }

  const byChain = new Map<string, RouteBucket>()
  for (const model of models) {
    const chain = enabled.filter((ch) => splitList(ch.models).includes(model))
    if (chain.length === 0) continue
    const key = chain.map((ch) => ch.id).join('>')
    let bucket = byChain.get(key)
    if (!bucket) {
      bucket = { key, chain, models: [] }
      byChain.set(key, bucket)
    }
    bucket.models.push(model)
  }

  return { routes: [...byChain.values()], disabled, modelCount: models.length, models }
}

function RetryPolicyBanner({ relay }: { relay: RelayStatus | null }) {
  const desktop = useIsDesktop()
  const [open, setOpen] = useState(desktop)
  useEffect(() => {
    setOpen(desktop)
  }, [desktop])
  const { retries, attempts, backoff } = retryInfo(relay)
  const chips = [
    `最多尝试 ${attempts} 次（首次 + ${retries} 次重试）`,
    '网络 / 空响应：原上游先重试 1 次',
    `同上游重试间隔 ${backoff}`,
    '429 / 5xx / 模型缺失：换下一上游',
    '其余 4xx：直接返回，不重试',
    '上下文超限：立即停止',
    '429 冷却 5–300 秒',
  ]
  return (
    <div className="rounded-2xl border border-[#d7e2f8] bg-[linear-gradient(110deg,#f1f6ff,#faf7ff)] px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span className="inline-flex items-center gap-1.5 text-[12px] font-semibold text-strong">
          <span className="grid size-6 place-items-center rounded-lg border border-white/90 bg-white text-brand-500 shadow-[0_1px_3px_rgba(36,49,88,.1)]">
            <RetryIcon className="size-3.5" />
          </span>
          自动重试策略
        </span>
        <Badge tone={relay ? 'brand' : 'warn'}>{relay ? '实时配置' : '参数未读到 · 默认值'}</Badge>
        <span className="text-[11px] text-fog-500">所有分组共用</span>
        <div className="ml-auto flex items-center gap-2">
          <span className="hidden text-[11px] text-fog-500 sm:inline">箭头为实际尝试顺序，数字为顺位</span>
          <button
            type="button"
            onClick={() => setOpen((v) => !v)}
            aria-expanded={open}
            className="press inline-flex h-6 shrink-0 items-center gap-1 rounded-md px-1.5 text-[11px] text-fog-500 hover:bg-white/70 hover:text-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
          >
            {open ? '收起' : '展开完整策略'}
            <ChevronIcon className={`size-3.5 transition-transform ${open ? '-rotate-90' : 'rotate-90'}`} />
          </button>
        </div>
      </div>
      {open ? (
        <>
          <div className="mt-1.5 flex flex-wrap gap-1">
            {chips.map((text) => (
              <span
                key={text}
                className="inline-flex items-center rounded-full border border-white/90 bg-white/85 px-2 py-0.5 text-[11px] leading-4 text-fog-400 shadow-[0_1px_2px_rgba(36,49,88,.05)]"
              >
                {text}
              </span>
            ))}
          </div>
          <p className="mt-1.5 text-[11px] leading-4 text-fog-500">
            会话粘性会优先固定上次成功的上游；未命中时按顺位尝试，同一顺位内按渠道权重随机；上游冷却中的渠道会自动跳过。
          </p>
        </>
      ) : (
        <p className="mt-1.5 text-[11px] leading-4 text-fog-500">
          {attempts} 次尝试 · 同上游先重试 1 次 · 间隔 {backoff} · 429/5xx/模型缺失换下一上游
        </p>
      )}
    </div>
  )
}

function UpstreamPill({ ch, rank }: { ch: Channel; rank: number }) {
  const label = upstreamLabel(ch.name)
  return (
    <span
      className={`inline-flex max-w-full items-center gap-1.5 rounded-xl border px-2 py-1 text-[11.5px] leading-4 shadow-[0_2px_8px_-6px_rgba(36,49,88,.5)] ${providerTone(ch.name)}`}
      title={`第 ${rank} 顺位 · ${label}`}
    >
      <span className="tnum inline-grid size-4 shrink-0 place-items-center rounded-full bg-white/80 text-[10px] font-semibold text-current">
        {rank}
      </span>
      <span className="min-w-0 font-medium">{label}</span>
    </span>
  )
}

function ModelRouteRow({ route, totalModels }: { route: RouteBucket; totalModels: number }) {
  const all = totalModels > 1 && route.models.length === totalModels
  const shown = all ? [] : route.models.slice(0, 3)
  const rest = all ? 0 : route.models.length - shown.length
  const allModelsTitle = route.models.join(', ')
  return (
    <div className="rounded-xl border border-[#e2e9f7] bg-white/80 px-2.5 py-2">
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="flex min-w-0 flex-wrap items-center gap-1" title={allModelsTitle}>
          {all ? (
            <span className="inline-flex items-center rounded-md border border-[#cdd9f3] bg-[#eef3ff] px-1.5 py-0.5 text-[10.5px] font-medium text-[#3c52b6]">
              全部 {totalModels} 个模型
            </span>
          ) : (
            <>
              {shown.map((model) => (
                <span
                  key={model}
                  className="inline-flex items-center rounded-md border border-[#cdd9f3] bg-[#eef3ff] px-1.5 py-0.5 font-mono text-[10.5px] text-[#3c52b6]"
                >
                  {model}
                </span>
              ))}
              {rest > 0 ? (
                <span className="text-[10.5px] text-fog-500">+{rest}</span>
              ) : null}
            </>
          )}
        </span>
        <span aria-hidden className="inline-flex size-4 shrink-0 items-center justify-center text-[13px] text-ink-500">
          →
        </span>
        <span className="flex min-w-0 flex-wrap items-center gap-1">
          {route.chain.map((ch, i) => (
            <span key={ch.id} className="inline-flex items-center gap-1">
              {i > 0 ? (
                <span aria-hidden className="text-[11px] text-ink-500">
                  →
                </span>
              ) : null}
              <UpstreamPill ch={ch} rank={i + 1} />
            </span>
          ))}
        </span>
      </div>
      {all ? (
        <div className="mt-1 truncate font-mono text-[10.5px] text-fog-500" title={allModelsTitle}>
          {route.models.join(' · ')}
        </div>
      ) : null}
    </div>
  )
}

const AVATAR_TONES = [
  'from-[#e2eaff] to-[#efe6ff] text-[#3a4fa8]',
  'from-[#ddf3ec] to-[#e7eefc] text-[#0b6a5c]',
  'from-[#fdeade] to-[#fbe4ef] text-[#8a4b17]',
  'from-[#e8e4fd] to-[#e5edff] text-[#5540a8]',
  'from-[#e4f0fb] to-[#e9e7fd] text-[#225f96]',
] as const

function toneOf(seed: string): string {
  let sum = 0
  for (let i = 0; i < seed.length; i += 1) sum = (sum * 31 + seed.charCodeAt(i)) % 997
  return AVATAR_TONES[sum % AVATAR_TONES.length]
}

/** 分组头像：名称开头的 emoji → 分类图标 → 首字。 */
function GroupAvatar({
  group,
  icon,
  size = 'md',
}: {
  group: Pick<Group, 'name' | 'display_name'>
  icon?: string
  size?: 'md' | 'sm'
}) {
  const head = firstGrapheme(group.name)
  const glyph =
    (head && isEmoji(head) ? head : '') ||
    firstGrapheme(icon || '') ||
    firstGrapheme(group.display_name || '') ||
    firstGrapheme(group.name) ||
    '·'
  const box = size === 'sm' ? 'size-8 rounded-[10px] text-[15px]' : 'size-9 rounded-[11px] text-[17px]'
  return (
    <span
      aria-hidden
      className={`grid shrink-0 place-items-center border border-white/90 bg-linear-to-br font-semibold shadow-[inset_0_1px_0_rgba(255,255,255,.7)] ${box} ${toneOf(group.name)}`}
    >
      {glyph}
    </span>
  )
}

function CategoryAvatar({ cat, size = 'md' }: { cat: Pick<GroupCategory, 'name' | 'display_name' | 'icon'>; size?: 'md' | 'sm' }) {
  const glyph = firstGrapheme(cat.icon) || firstGrapheme(cat.display_name) || firstGrapheme(cat.name) || '·'
  const box = size === 'sm' ? 'size-8 rounded-[10px] text-[15px]' : 'size-9 rounded-[11px] text-[17px]'
  return (
    <span
      aria-hidden
      className={`grid shrink-0 place-items-center border border-white/90 bg-linear-to-br font-semibold shadow-[inset_0_1px_0_rgba(255,255,255,.7)] ${box} ${toneOf(cat.name)}`}
    >
      {glyph}
    </span>
  )
}

// ---------- 小图标 ----------

function Svg({ children, className = 'size-4' }: { children: ReactNode; className?: string }) {
  return (
    <svg aria-hidden viewBox="0 0 24 24" className={className} fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
      {children}
    </svg>
  )
}

const PlusIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <path d="M12 5v14M5 12h14" />
  </Svg>
)
const PencilIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <path d="m4 20 4.5-1 9.7-9.7a2.1 2.1 0 0 0-3-3L5.5 16 4 20Z" />
    <path d="M13.5 6.5l3 3" />
  </Svg>
)
const TrashIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <path d="M4 7h16M9 7V4h6v3m-9 0 1 13h10l1-13" />
    <path d="M10 11v6m4-6v6" />
  </Svg>
)
const SearchIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <circle cx="11" cy="11" r="6.5" />
    <path d="m16 16 4 4" />
  </Svg>
)
const CloseIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <path d="M6 6l12 12M18 6 6 18" />
  </Svg>
)
const ChevronIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <path d="m9 6 6 6-6 6" />
  </Svg>
)
const CopyIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <rect x="9" y="9" width="11" height="11" rx="2" />
    <path d="M5 15V6a2 2 0 0 1 2-2h9" />
  </Svg>
)
const MapIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <rect x="3.5" y="4" width="6" height="4.5" rx="1.2" />
    <rect x="14.5" y="3" width="6" height="4.5" rx="1.2" />
    <rect x="14.5" y="16.5" width="6" height="4.5" rx="1.2" />
    <path d="M9.5 6.2h2.3a2 2 0 0 1 2 2v7.8m0-4.2a2 2 0 0 1-2 2H9.5" />
  </Svg>
)
const ListIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <path d="M8 6h12M8 12h12M8 18h12M4 6h.01M4 12h.01M4 18h.01" />
  </Svg>
)
const RetryIcon = ({ className }: { className?: string }) => (
  <Svg className={className}>
    <path d="M20 11a8 8 0 0 0-14.6-3.2M4 4v4h4M4 13a8 8 0 0 0 14.6 3.2M20 20v-4h-4" />
  </Svg>
)

function IconButton({
  label,
  onClick,
  danger = false,
  size = 'sm',
  disabled,
  children,
}: {
  label: string
  onClick: () => void
  danger?: boolean
  size?: 'sm' | 'md'
  disabled?: boolean
  children: ReactNode
}) {
  const box = size === 'md' ? 'size-8 rounded-lg' : 'size-6 rounded-md'
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      disabled={disabled}
      onClick={onClick}
      className={`press grid shrink-0 place-items-center border border-transparent text-fog-500 hover:border-ink-700/60 hover:bg-white hover:text-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60 disabled:cursor-not-allowed disabled:opacity-40 ${box} ${danger ? 'hover:text-rose-400' : ''}`}
    >
      {children}
    </button>
  )
}

/** 开关：表格里的「对用户可见」。 */
function Toggle({
  checked,
  busy = false,
  onChange,
  label,
}: {
  checked: boolean
  busy?: boolean
  onChange: () => void
  label: string
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      title={label}
      disabled={busy}
      onClick={onChange}
      className={`press relative inline-flex h-[22px] w-[38px] shrink-0 items-center rounded-full border transition-colors duration-200 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60 focus-visible:ring-offset-1 disabled:cursor-not-allowed disabled:opacity-60 ${
        checked ? 'border-brand-500 bg-brand-500' : 'border-ink-500/60 bg-ink-500/40'
      }`}
    >
      <span
        aria-hidden
        className={`pointer-events-none inline-block size-4 rounded-full bg-white shadow-[0_1px_3px_rgba(23,35,61,.35)] transition-transform duration-200 ${
          checked ? 'translate-x-[20px]' : 'translate-x-[3px]'
        }`}
      />
    </button>
  )
}

function TextArea({
  value,
  onChange,
  placeholder,
  rows = 3,
}: {
  value: string
  onChange: (v: string) => void
  placeholder?: string
  rows?: number
}) {
  return (
    <textarea
      value={value}
      rows={rows}
      spellCheck={false}
      placeholder={placeholder}
      onChange={(e) => onChange(e.target.value)}
      className={`field w-full resize-y rounded-xl border border-ink-600 bg-white/65 px-3 py-2 text-sm leading-6 text-strong ${PH}`}
    />
  )
}

function FormDivider({ label }: { label: string }) {
  return (
    <div className="flex items-center gap-3 pt-1 text-[11px] font-medium uppercase tracking-[0.16em] text-fog-500">
      <span className="h-px flex-1 bg-ink-700/60" />
      <span className="shrink-0">{label}</span>
      <span className="h-px flex-1 bg-ink-700/60" />
    </div>
  )
}

interface CategoryForm {
  name: string
  display_name: string
  description: string
  icon: string
  sort: string
}

interface GroupForm {
  name: string
  display_name: string
  ratio: string
  listable: boolean
  category: string
  rpm_limit: string
}

interface GroupModalState {
  mode: 'create' | 'edit'
  /** 编辑时是原分组；新建时是前端占位（name 以表单为准）。 */
  group: Group
  form: GroupForm
}

export default function Groups() {
  const toast = useToast()
  const desktop = useIsDesktop()
  const wide = useIsWide()

  const [categories, setCategories] = useState<GroupCategory[]>([])
  const [groups, setGroups] = useState<Group[]>([])
  const [channels, setChannels] = useState<Channel[]>([])
  const [relay, setRelay] = useState<RelayStatus | null>(null)
  const [view, setView] = useState<GroupsView>(() => {
    try {
      return localStorage.getItem('jiuling-groups-view') === 'list' ? 'list' : 'map'
    } catch {
      return 'map'
    }
  })
  const [modelsKnown, setModelsKnown] = useState(false)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<string | null>(null)
  const [q, setQ] = useState('')

  const load = useCallback(
    async (soft = false) => {
      if (soft) setRefreshing(true)
      else setLoading(true)
      const [catRes, grpRes, chRes, relayRes] = await Promise.allSettled([
        api.groupCategories(),
        api.allGroups(),
        api.adminChannels(),
        api.relayStatus(),
      ])
      if (catRes.status === 'fulfilled') {
        const tree = [...(catRes.value.data ?? [])]
        // 接口末尾会附一个 name="" 的「未分类」伪分类；它由页面自己的 UNCAT 视图接管，
        // 不能当成可编辑的真实分类（否则会出现空标识的编辑/删除按钮）。
        setCategories(tree.filter((c) => c.name !== ''))
        setError('')
        if (grpRes.status !== 'fulfilled') {
          // 兜底：分类接口已带分组时，用它拼出完整分组列表（含未分类伪分类里的分组）
          setGroups(tree.flatMap((c) => c.groups ?? []))
        }
      } else {
        setError(errMsg(catRes.reason))
      }
      if (grpRes.status === 'fulfilled') setGroups(grpRes.value.data ?? [])
      if (chRes.status === 'fulfilled') {
        setChannels(chRes.value.data ?? [])
        setModelsKnown(true)
      } else {
        setChannels([])
        setModelsKnown(false)
      }
      setRelay(relayRes.status === 'fulfilled' ? relayRes.value : null)
      setLoading(false)
      setRefreshing(false)
    },
    [],
  )

  useEffect(() => {
    void load()
  }, [load])

  const changeView = useCallback((next: GroupsView) => {
    setView(next)
    try {
      localStorage.setItem('jiuling-groups-view', next)
    } catch {
      /* 仅本次生效 */
    }
  }, [])

  // 分类排序（后端已按 sort 排，这里再稳一次，避免本地新建后位置跳动）
  const cats = useMemo(
    () =>
      categories
        .filter((c) => c.name !== '')
        .sort((a, b) => (a.sort ?? 0) - (b.sort ?? 0) || a.name.localeCompare(b.name)),
    [categories],
  )

  // 分组按分类归拢：优先用分类接口里的嵌套分组，再用 allGroups 兜底（含未分类）
  const grouped = useMemo(() => {
    const map = new Map<string, Group[]>()
    for (const c of cats) map.set(c.name, [...(c.groups ?? [])])
    const seen = new Set<string>()
    map.forEach((list) => list.forEach((g) => seen.add(g.name)))
    for (const g of groups) {
      if (seen.has(g.name)) continue
      const key = g.category && map.has(g.category) ? g.category : UNCAT
      const list = map.get(key)
      if (list) list.push(g)
      else map.set(key, [g])
    }
    return map
  }, [cats, groups])

  const uncatGroups = grouped.get(UNCAT) ?? []

  const modelCounts = useMemo(() => {
    const acc = new Map<string, Set<string>>()
    for (const ch of channels) {
      const models = splitList(ch.models)
      if (models.length === 0) continue
      for (const g of splitList(ch.group)) {
        let set = acc.get(g)
        if (!set) {
          set = new Set<string>()
          acc.set(g, set)
        }
        for (const m of models) set.add(m)
      }
    }
    const out = new Map<string, number>()
    acc.forEach((set, key) => out.set(key, set.size))
    return out
  }, [channels])

  const totalGroups = useMemo(() => new Set(groups.map((g) => g.name)).size || grouped.size, [groups, grouped])
  const hiddenCount = useMemo(() => groups.filter((g) => g.listable === false).length, [groups])

  // 选中的分类失效（删除 / 首次加载）时自动落到第一个
  useEffect(() => {
    if (loading) return
    const keys = cats.map((c) => c.name)
    if (uncatGroups.length > 0) keys.push(UNCAT)
    setSelected((prev) => (prev && keys.includes(prev) ? prev : (keys[0] ?? null)))
  }, [loading, cats, uncatGroups.length])

  const activeCat = cats.find((c) => c.name === selected) ?? null
  const isUncat = selected === UNCAT
  const activeGroups = selected ? (grouped.get(selected) ?? []) : []
  const filteredGroups = useMemo(() => {
    const key = q.trim().toLowerCase()
    if (!key) return activeGroups
    return activeGroups.filter(
      (g) =>
        g.name.toLowerCase().includes(key) ||
        (g.display_name || '').toLowerCase().includes(key) ||
        (g.category || '').toLowerCase().includes(key),
    )
  }, [activeGroups, q])

  const catLabel = useCallback(
    (name?: string) => {
      if (!name) return '未分类'
      return cats.find((c) => c.name === name)?.display_name || name
    },
    [cats],
  )

  const groupLabel = (g: Group) => g.display_name?.trim() || g.name

  // ---------- 分类表单 ----------
  const [catModal, setCatModal] = useState<{ mode: 'create' | 'edit'; form: CategoryForm } | null>(null)
  const [catErrors, setCatErrors] = useState<{ name?: string; icon?: string; sort?: string }>({})
  const [catError, setCatError] = useState('')
  const [catSaving, setCatSaving] = useState(false)
  const [catFormSeq, setCatFormSeq] = useState(0)
  const [delCat, setDelCat] = useState<GroupCategory | null>(null)
  const [delBusy, setDelBusy] = useState(false)

  const openCreateCategory = () => {
    const nextSort = cats.reduce((max, c) => Math.max(max, c.sort ?? 0), 0) + 10
    setCatFormSeq((v) => v + 1)
    setCatModal({
      mode: 'create',
      form: { name: '', display_name: '', description: '', icon: '', sort: String(nextSort) },
    })
    setCatErrors({})
    setCatError('')
  }

  const openEditCategory = (cat: GroupCategory) => {
    setCatFormSeq((v) => v + 1)
    setCatModal({
      mode: 'edit',
      form: {
        name: cat.name,
        display_name: cat.display_name || '',
        description: cat.description || '',
        icon: cat.icon || '',
        sort: String(cat.sort ?? 0),
      },
    })
    setCatErrors({})
    setCatError('')
  }

  const catNameValid = (() => {
    const n = catModal?.form.name.trim() ?? ''
    return n.length > 0 && n.length <= CAT_NAME_MAX && CAT_NAME_RE.test(n) && n !== UNCAT
  })()

  // 新建时实时给出标识不合法的原因（按钮会同时置灰，不能只靠提交后的报错）
  const catNameLiveError = (() => {
    const n = catModal?.form.name.trim() ?? ''
    if (catModal?.mode !== 'create' || !n) return ''
    if (n.length > CAT_NAME_MAX) return `最多 ${CAT_NAME_MAX} 个字符`
    if (n === UNCAT) return '该标识被系统保留'
    if (!CAT_NAME_RE.test(n)) return '只能使用小写字母、数字、下划线和短横线'
    return ''
  })()

  const closeCatModal = () => {
    if (catSaving) return
    setCatModal(null)
  }

  const submitCategory = async () => {
    if (!catModal || catSaving) return
    const { mode, form } = catModal
    const name = form.name.trim()
    const icon = form.icon.trim()
    const sortRaw = form.sort.trim()
    const next: typeof catErrors = {}
    if (!name) next.name = '请填写分类标识'
    else if (!CAT_NAME_RE.test(name)) next.name = '只能使用小写字母、数字、下划线和短横线'
    else if (name.length > CAT_NAME_MAX) next.name = `最多 ${CAT_NAME_MAX} 个字符`
    else if (mode === 'create' && cats.some((c) => c.name.toLowerCase() === name.toLowerCase())) {
      next.name = '该标识已被其他分类使用'
    } else if (name === UNCAT) next.name = '该标识被系统保留'
    if (icon && graphemeCount(icon) > ICON_MAX) next.icon = `最多 ${ICON_MAX} 个字符`
    const sort = sortRaw === '' ? 0 : Number(sortRaw)
    if (!Number.isInteger(sort)) next.sort = '排序必须是整数'
    setCatErrors(next)
    if (Object.keys(next).length > 0) return

    setCatError('')
    setCatSaving(true)
    try {
      await api.saveGroupCategory({
        name,
        display_name: form.display_name.trim() || name,
        description: form.description.trim(),
        icon,
        sort,
      })
      toast('success', mode === 'create' ? `分类「${form.display_name.trim() || name}」已创建` : '分类已保存')
      setCatModal(null)
      await load(true)
      if (mode === 'create') setSelected(name)
    } catch (e) {
      const msg = errMsg(e)
      setCatError(msg)
      toast('error', msg)
    } finally {
      setCatSaving(false)
    }
  }

  const submitDeleteCategory = async () => {
    if (!delCat || delBusy) return
    setDelBusy(true)
    try {
      await api.saveGroupCategory({ name: delCat.name, delete: true })
      toast('success', `已删除分类「${delCat.display_name || delCat.name}」`)
      setDelCat(null)
      await load(true)
    } catch (e) {
      toast('error', errMsg(e))
    } finally {
      setDelBusy(false)
    }
  }

  // ---------- 分组表单 ----------
  const [grpModal, setGrpModal] = useState<GroupModalState | null>(null)
  const [grpError, setGrpError] = useState('')
  const [grpNameError, setGrpNameError] = useState('')
  const [grpRatioError, setGrpRatioError] = useState('')
  const [grpSaving, setGrpSaving] = useState(false)
  const [toggling, setToggling] = useState<string | null>(null)

  const openCreateGroup = (source?: Group) => {
    const defaultCategory = source?.category || (selected && selected !== UNCAT ? selected : '')
    const copiedName = source ? Array.from(`${source.name} 副本`).slice(0, 120).join('') : ''
    const copiedDisplay = source
      ? Array.from(`${source.display_name?.trim() || source.name} · 副本`).slice(0, 120).join('')
      : ''
    setGrpModal({
      mode: 'create',
      group:
        source ??
        ({ name: '', display_name: '', ratio: 1, listable: true, category: defaultCategory, rpm_limit: 0 } as Group),
      form: {
        name: copiedName,
        display_name: copiedDisplay,
        ratio: source && Number.isFinite(source.ratio) ? String(source.ratio) : '1',
        listable: source ? source.listable !== false : true,
        category: defaultCategory,
        rpm_limit: source?.rpm_limit ? String(source.rpm_limit) : '',
      },
    })
    setGrpError('')
    setGrpNameError('')
    setGrpRatioError('')
  }

  const openGroup = (g: Group) => {
    setGrpModal({
      mode: 'edit',
      group: g,
      form: {
        name: g.name,
        display_name: g.display_name || '',
        ratio: Number.isFinite(g.ratio) ? String(g.ratio) : '1',
        listable: g.listable !== false,
        category: g.category || '',
        rpm_limit: g.rpm_limit ? String(g.rpm_limit) : '',
      },
    })
    setGrpError('')
    setGrpNameError('')
    setGrpRatioError('')
  }

  const closeGroupModal = () => {
    if (grpSaving) return
    setGrpModal(null)
  }

  const submitGroup = async () => {
    if (!grpModal || grpSaving) return
    const { mode, group, form } = grpModal
    const name = mode === 'create' ? form.name.trim() : group.name
    const nameRunes = Array.from(name)
    if (!name) {
      setGrpNameError('请填写分组名称')
      return
    }
    if (nameRunes.length > 120) {
      setGrpNameError('分组名最多 120 个字符')
      return
    }
    if (/[,\r\n\t\x00]/.test(name)) {
      setGrpNameError('分组名不能包含逗号、制表符或换行')
      return
    }
    if (mode === 'create' && groups.some((g) => g.name === name)) {
      setGrpNameError('该分组名已存在')
      return
    }
    setGrpNameError('')
    const ratioRaw = form.ratio.trim()
    const ratio = ratioRaw === '' ? 1 : Number(ratioRaw)
    if (!Number.isFinite(ratio) || ratio < 0 || ratio > 100) {
      setGrpRatioError('倍率需要在 0–100 之间')
      return
    }
    setGrpRatioError('')
    setGrpError('')
    const rpmRaw = form.rpm_limit.trim()
    const rpmLimit = rpmRaw === '' ? 0 : Number(rpmRaw)
    if (!Number.isInteger(rpmLimit) || rpmLimit < 0) {
      setGrpError('RPM 限制必须是不小于 0 的整数')
      return
    }
    setGrpSaving(true)
    const category = form.category === UNCAT ? '' : form.category
    const displayName = form.display_name.trim() || name
    try {
      await api.saveGroup({
        create: mode === 'create',
        name,
        display_name: displayName,
        ratio: Math.round(ratio * 1000) / 1000,
        listable: form.listable,
        category,
        rpm_limit: rpmLimit,
      })
      if (mode === 'create') {
        toast('success', `分组「${displayName}」已创建`)
      } else {
        const moved = category !== (group.category || '')
        toast('success', moved ? `「${groupLabel(group)}」已移到${catLabel(category)}` : '分组已保存')
      }
      setGrpModal(null)
      await load(true)
      if (mode === 'create') setSelected(category || UNCAT)
    } catch (e) {
      const msg = errMsg(e)
      setGrpError(msg)
      toast('error', msg)
    } finally {
      setGrpSaving(false)
    }
  }

  const patchGroup = (name: string, patch: Partial<Group>) => {
    setCategories((list) =>
      list.map((c) => ({ ...c, groups: (c.groups ?? []).map((g) => (g.name === name ? { ...g, ...patch } : g)) })),
    )
    setGroups((list) => list.map((g) => (g.name === name ? { ...g, ...patch } : g)))
  }

  const toggleVisible = async (g: Group) => {
    if (toggling) return
    const next = g.listable === false
    setToggling(g.name)
    patchGroup(g.name, { listable: next })
    try {
      await api.saveGroup({
        name: g.name,
        display_name: g.display_name,
        ratio: g.ratio,
        listable: next,
        category: g.category || '',
      })
      toast('success', next ? `「${groupLabel(g)}」已对用户可见` : `「${groupLabel(g)}」已隐藏`)
      await load(true)
    } catch (e) {
      patchGroup(g.name, { listable: !next })
      toast('error', errMsg(e))
    } finally {
      setToggling(null)
    }
  }

  const clearFilters = () => setQ('')

  const catCount = (name: string) => (grouped.get(name) ?? []).length

  // ---------- 分类条目 ----------
  const categoryRow = (cat: GroupCategory, count: number) => {
    const active = selected === cat.name
    return (
      <div
        key={cat.name}
        className={`group/cat relative rounded-xl border transition-colors duration-150 ${
          active
            ? 'border-[#c7d5f7] bg-[linear-gradient(110deg,#e9efff,#f2ecff)]'
            : 'border-transparent hover:border-ink-700/50 hover:bg-white/60'
        }`}
      >
        <button
          type="button"
          onClick={() => {
            setSelected(cat.name)
            setQ('')
          }}
          aria-current={active ? 'true' : undefined}
          className="press flex w-full items-center gap-2 rounded-xl py-1.5 pl-1.5 pr-14 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60"
        >
          <CategoryAvatar cat={cat} size="sm" />
          <span className="min-w-0 flex-1">
            <span className={`block truncate text-[12.5px] font-medium ${active ? 'text-brand-500' : 'text-strong'}`}>
              {cat.display_name || cat.name}
            </span>
            <span className="mt-0.5 flex items-center gap-1 truncate text-[11px] text-fog-500">
              <span className="truncate font-mono">{cat.name}</span>
              <span aria-hidden>·</span>
              <b className="tnum shrink-0 font-medium text-fog-400">{count}</b>
              <span className="shrink-0">个分组</span>
            </span>
          </span>
        </button>
        <div className="absolute right-1 top-1/2 flex -translate-y-1/2 items-center gap-0.5 opacity-0 transition-opacity duration-150 focus-within:opacity-100 group-hover/cat:opacity-100">
          <IconButton label={`编辑分类「${cat.display_name || cat.name}」`} onClick={() => openEditCategory(cat)}>
            <PencilIcon className="size-3.5" />
          </IconButton>
          <IconButton label={`删除分类「${cat.display_name || cat.name}」`} danger onClick={() => setDelCat(cat)}>
            <TrashIcon className="size-3.5" />
          </IconButton>
        </div>
      </div>
    )
  }

  // ---------- 分组行 ----------
  const groupRow = (g: Group) => {
    const visible = g.listable !== false
    const count = modelCounts.get(g.name)
    return (
      <tr key={g.name} className={`transition-colors duration-150 hover:bg-white/40 ${visible ? '' : 'bg-white/15'}`}>
        <C>
          <div className="flex min-w-0 items-center gap-2.5">
            <GroupAvatar group={g} icon={activeCat?.icon} />
            <div className="min-w-0">
              <div className="flex min-w-0 items-center gap-1.5">
                <span className={`truncate text-[13px] font-medium ${visible ? 'text-strong' : 'text-fog-400'}`} title={groupLabel(g)}>
                  {groupLabel(g)}
                </span>
                {!visible ? <Badge tone="neutral">隐藏</Badge> : null}
              </div>
              <div className="mt-0.5 truncate font-mono text-[11px] text-fog-500" title={g.name}>
                {g.name}
              </div>
            </div>
          </div>
        </C>
        <C className="text-right">
          <span className="tnum inline-block text-[13px] font-semibold text-strong" title={`原始值 ${g.ratio}`}>
            ×{fmtRatio(g.ratio)}
          </span>
        </C>
        <C className="text-right">
          {modelsKnown ? (
            <span className={`tnum text-[13px] ${count ? 'text-fog-400' : 'text-fog-500'}`} title="该分组下所有渠道覆盖的模型数（去重）">
              {count ?? 0}
            </span>
          ) : (
            <span className="text-[13px] text-fog-500" title="渠道数据加载失败，暂无法统计">
              —
            </span>
          )}
        </C>
        <C>
          <div className="flex items-center gap-2">
            <Toggle
              checked={visible}
              busy={toggling === g.name}
              onChange={() => void toggleVisible(g)}
              label={`${visible ? '隐藏' : '显示'}分组「${groupLabel(g)}」`}
            />
            <span className={`text-[11px] ${visible ? 'text-mint-400' : 'text-fog-500'}`}>{visible ? '可见' : '隐藏'}</span>
            {toggling === g.name ? <Spinner className="size-3.5 text-fog-500" /> : null}
          </div>
        </C>
        <C className="text-right">
          <div className="flex justify-end gap-1">
            <Button size="sm" variant="ghost" onClick={() => openCreateGroup(g)}>
              复制
            </Button>
            <Button size="sm" variant="ghost" onClick={() => openGroup(g)}>
              编辑
            </Button>
          </div>
        </C>
      </tr>
    )
  }

  const mobileCard = (g: Group) => {
    const visible = g.listable !== false
    const count = modelCounts.get(g.name)
    return (
      <button
        key={g.name}
        type="button"
        onClick={() => openGroup(g)}
        className="press flex w-full items-center gap-2.5 rounded-xl border border-white/85 bg-white/72 px-2.5 py-2 text-left shadow-[0_2px_10px_-8px_rgba(36,49,88,.55)] hover:bg-white/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60"
      >
        <GroupAvatar group={g} icon={activeCat?.icon} />
        <span className="min-w-0 flex-1">
          <span className="flex min-w-0 items-center gap-1.5">
            <span className={`truncate text-[13px] font-medium ${visible ? 'text-strong' : 'text-fog-400'}`}>{groupLabel(g)}</span>
            {!visible ? <Badge tone="neutral">隐藏</Badge> : null}
          </span>
          <span className="mt-0.5 block truncate font-mono text-[11px] text-fog-500">{g.name}</span>
          <span className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px] text-fog-500">
            <MiniStat label="倍率">×{fmtRatio(g.ratio)}</MiniStat>
            <MiniStat label="模型">{modelsKnown ? (count ?? 0) : '—'}</MiniStat>
            {isUncat ? <MiniStat label="分类">{catLabel(g.category)}</MiniStat> : null}
          </span>
        </span>
        <ChevronIcon className="size-4 shrink-0 text-fog-500/70" />
      </button>
    )
  }

  const grpPreview: Group | null = grpModal
    ? {
        name: grpModal.mode === 'create' ? grpModal.form.name.trim() || '新分组' : grpModal.group.name,
        display_name: grpModal.form.display_name.trim(),
        ratio: Number(grpModal.form.ratio.trim() || 1),
        listable: grpModal.form.listable,
        category: grpModal.form.category === UNCAT ? '' : grpModal.form.category,
        rpm_limit: Number(grpModal.form.rpm_limit.trim() || 0),
      }
    : null

  const noCategories = !loading && cats.length === 0 && uncatGroups.length === 0
  const emptyList = loading ? (
    <div className="space-y-2 p-3">
      {Array.from({ length: 4 }).map((_, i) => (
        <div key={i} className="flex items-center gap-2">
          <Skeleton className="size-9 rounded-xl" />
          <div className="flex-1">
            <Skeleton className="h-3.5 w-28" />
            <Skeleton className="mt-1 h-3 w-16" />
          </div>
        </div>
      ))}
    </div>
  ) : null

  const groupMapCard = (g: Group, info: GroupRouteInfo) => {
    const visible = g.listable !== false
    const label = mapGroupLabel(groupLabel(g))
    const { attempts, backoff } = retryInfo(relay)
    return (
      <div className="relative overflow-hidden rounded-2xl border border-[#d5def0] bg-white/88 shadow-[0_10px_28px_-22px_rgba(36,49,88,.5)] backdrop-blur-sm">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 px-3 pb-2 pt-2.5">
          <GroupAvatar group={g} icon={activeCat?.icon} />
          <button
            type="button"
            onClick={() => openGroup(g)}
            className="min-w-0 flex-1 rounded-lg text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
            title={`编辑分组「${label}」`}
          >
            <span className={`block truncate text-[13px] font-semibold ${visible ? 'text-strong' : 'text-fog-400'}`}>
              {label}
            </span>
            <span className="mt-0.5 block truncate font-mono text-[10.5px] text-fog-500">{g.name}</span>
          </button>
          <div className="ml-auto flex flex-wrap items-center justify-end gap-1">
            <Badge tone="brand">×{fmtRatio(g.ratio)}</Badge>
            {g.rpm_limit ? <Badge tone="warn">RPM {g.rpm_limit}</Badge> : null}
            {!visible ? <Badge tone="neutral">隐藏</Badge> : null}
            <Toggle
              checked={visible}
              busy={toggling === g.name}
              onChange={() => void toggleVisible(g)}
              label={`切换分组「${label}」对用户可见`}
            />
            <IconButton label={`复制分组「${label}」`} onClick={() => openCreateGroup(g)}>
              <CopyIcon className="size-3.5" />
            </IconButton>
            <IconButton label={`编辑分组「${label}」`} onClick={() => openGroup(g)}>
              <PencilIcon className="size-3.5" />
            </IconButton>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 border-t border-[#e6edf9] bg-[#f7f9ff] px-3 py-1.5 text-[11px] leading-4 text-fog-500">
          <span className="inline-flex items-center gap-1 font-medium text-fog-400">
            <RetryIcon className="size-3.5" />
            重试
          </span>
          <span>最多 {attempts} 次尝试</span>
          <span className="text-ink-500">·</span>
          <span>同上游先重试 1 次</span>
          <span className="text-ink-500">·</span>
          <span>间隔 {backoff}</span>
          <span className="text-ink-500">·</span>
          <span>仍失败沿箭头换下一上游</span>
        </div>
        <div className="space-y-1.5 p-3">
          {info.routes.length === 0 ? (
            <Notice tone="warn">
              当前没有启用的上游，模型暂无可用线路；请到「渠道」启用至少一个下属于此分组的上游。
            </Notice>
          ) : (
            info.routes.map((route) => <ModelRouteRow key={route.key} route={route} totalModels={info.modelCount} />)
          )}
          {info.disabled.length > 0 ? (
            <div className="mt-2 flex flex-wrap items-center gap-1.5 border-t border-dashed border-ink-700/50 pt-2 text-[11px] text-fog-500">
              <span className="font-medium">已停用（不参与路由）</span>
              {info.disabled.map((ch) => (
                <span
                  key={ch.id}
                  className="inline-flex items-center rounded-full border border-ink-700/70 bg-ink-800/70 px-2 py-0.5 text-fog-500"
                  title="已停用，不参与自动路由"
                >
                  {upstreamLabel(ch.name)}
                </span>
              ))}
            </div>
          ) : null}
        </div>
      </div>
    )
  }

  const mapBody = () => {
    if (!modelsKnown) {
      return (
        <div className="flex min-h-0 flex-1 items-center justify-center p-4">
          <div className="w-full max-w-sm">
            <Notice tone="warn" action={<Button size="sm" variant="outline" onClick={() => void load(true)}>重试</Button>}>
              上游渠道数据未加载，暂时无法绘制线路。请重试刷新。
            </Notice>
          </div>
        </div>
      )
    }
    const items = filteredGroups.map((g) => ({ g, info: buildGroupRoutes(channels, g.name) }))
    const routeCount = items.reduce((n, item) => n + item.info.routes.length, 0)
    const rootCat: GroupCategory = isUncat
      ? { name: UNCAT, display_name: '未分类', description: '这些分组还没有归入任何分类', icon: '·', sort: 0, groups: uncatGroups }
      : activeCat ?? { name: selected || 'group', display_name: selected || '分组', description: '', icon: '·', sort: 0, groups: activeGroups }

    return (
      <div className="flex min-h-0 flex-1 flex-col">
        <div className="shrink-0 border-b border-ink-700/50 bg-white/45 p-2.5 lg:p-3">
          <RetryPolicyBanner relay={relay} />
        </div>
        <div
          className="min-h-0 flex-1 overflow-auto overscroll-contain p-3 lg:p-4"
          style={{ backgroundImage: 'radial-gradient(#d4def2 1px, transparent 1px)', backgroundSize: '18px 18px' }}
          role="region"
          aria-label="分组上游导图"
          tabIndex={0}
        >
          <div className="mx-auto flex w-full max-w-[1320px] flex-col gap-3 lg:flex-row lg:items-stretch">
            <div className="relative w-full shrink-0 lg:w-[232px] lg:self-center lg:pr-8">
              <div className="rounded-2xl border-2 border-brand-500/20 bg-linear-to-br from-[#eef3ff] to-[#f7f3ff] p-3 shadow-[0_10px_30px_-22px_rgba(36,49,88,.55)]">
                <div className="text-[10px] font-semibold uppercase tracking-[0.12em] text-brand-400">分类</div>
                <div className="mt-2 flex items-center gap-2.5">
                  <CategoryAvatar cat={rootCat} />
                  <div className="min-w-0">
                    <div className="truncate text-[14px] font-semibold text-strong">{rootCat.display_name}</div>
                    <div className="mt-0.5 truncate text-[11px] text-fog-500">
                      {filteredGroups.length === activeGroups.length
                        ? `${activeGroups.length} 个分组`
                        : `显示 ${filteredGroups.length} / ${activeGroups.length} 个分组`}
                    </div>
                  </div>
                </div>
                {rootCat.description ? (
                  <p className="mt-2 text-[11px] leading-4 text-fog-500">{rootCat.description}</p>
                ) : null}
                <div className="mt-2 flex flex-wrap gap-1.5">
                  <Badge tone="brand">{filteredGroups.length} 个分组</Badge>
                  <Badge tone="neutral">{routeCount} 条线路</Badge>
                </div>
              </div>
              <span
                aria-hidden
                className="pointer-events-none absolute right-0 top-1/2 hidden h-0 w-8 -translate-y-1/2 border-t-2 border-[#c2d0ec] lg:block"
              />
            </div>

            <div className="flex min-w-0 flex-1 flex-col gap-3">
              {items.map(({ g, info }, index) => (
                <div key={g.name} className="relative lg:pl-8">
                  {index > 0 || index < items.length - 1 ? (
                    <span
                      aria-hidden
                      className={`pointer-events-none absolute left-0 hidden w-0 border-l-2 border-[#c2d0ec] lg:block ${
                        index === 0
                          ? 'top-1/2 -bottom-3'
                          : index === items.length - 1
                            ? '-top-3 bottom-1/2'
                            : '-top-3 -bottom-3'
                      }`}
                    />
                  ) : null}
                  <span
                    aria-hidden
                    className="pointer-events-none absolute left-0 top-1/2 hidden h-0 w-8 border-t-2 border-[#c2d0ec] lg:block"
                  />
                  {groupMapCard(g, info)}
                </div>
              ))}
            </div>
          </div>
        </div>
      </div>
    )
  }

  const listBody = () => {
    if (loading) {
      if (view === 'map') {
        return (
          <div className="flex min-h-0 flex-1 flex-col">
            <div className="shrink-0 border-b border-ink-700/50 p-3">
              <Skeleton className="h-24 w-full rounded-2xl" />
            </div>
            <div className="flex gap-4 p-4">
              <Skeleton className="h-36 w-48 shrink-0 rounded-2xl" />
              <div className="flex-1 space-y-3">
                <Skeleton className="h-36 w-full rounded-2xl" />
                <Skeleton className="h-36 w-full rounded-2xl" />
              </div>
            </div>
          </div>
        )
      }
      return desktop ? (
        <TableScroller minWidth={540}>
          <TableHead>
            <H>分组</H>
            <H className="text-right">倍率</H>
            <H className="text-right">模型</H>
            <H>对用户可见</H>
            <H className="text-right">操作</H>
          </TableHead>
          <tbody>
            <SkeletonRows rows={6} cols={5} />
          </tbody>
        </TableScroller>
      ) : (
        <div className="min-h-0 flex-1 space-y-1.5 overflow-y-auto p-1.5">
          {Array.from({ length: 5 }).map((_, i) => (
            <div key={i} className="flex items-center gap-2.5 rounded-xl border border-white/70 bg-white/55 px-2.5 py-2.5">
              <Skeleton className="size-9 rounded-xl" />
              <div className="flex-1">
                <Skeleton className="h-3.5 w-36" />
                <Skeleton className="mt-1.5 h-3 w-24" />
                <Skeleton className="mt-1.5 h-3 w-40" />
              </div>
            </div>
          ))}
        </div>
      )
    }
    if (error && cats.length === 0) {
      return (
        <div className="flex min-h-0 flex-1 items-center justify-center p-4">
          <div className="w-full max-w-sm">
            <Notice tone="danger" action={<Button size="sm" variant="outline" onClick={() => void load()}>重试</Button>}>
              分类数据加载失败：{error}
            </Notice>
          </div>
        </div>
      )
    }
    if (noCategories) {
      return (
        <EmptyState
          title="还没有任何分类"
          desc="先建一个分类，再把分组挂到分类下；也可以直接新建未分类分组，之后再到「渠道」里绑定模型。"
          action={
            <div className="flex flex-wrap items-center justify-center gap-2">
              <Button size="sm" icon={<PlusIcon className="size-4" />} onClick={() => openCreateGroup()}>
                新建分组
              </Button>
              <Button size="sm" variant="outline" onClick={openCreateCategory}>
                新建分类
              </Button>
            </div>
          }
        />
      )
    }
    if (!selected) {
      return <EmptyState title="选择左侧的分类" desc="选中分类后在这里维护它下面的分组。" />
    }
    if (activeGroups.length === 0) {
      return (
        <EmptyState
          title={`「${isUncat ? '未分类' : activeCat?.display_name || selected}」下还没有分组`}
          desc="可以直接新建分组，再到「渠道」里把模型挂到这个分组；无需手工改数据库。"
          action={
            <Button size="sm" icon={<PlusIcon className="size-4" />} onClick={() => openCreateGroup()}>
              新建分组
            </Button>
          }
        />
      )
    }
    if (filteredGroups.length === 0) {
      return (
        <EmptyState
          title="没有匹配的分组"
          desc={`当前分类下没有包含「${q.trim()}」的分组。`}
          action={<Button size="sm" variant="outline" onClick={clearFilters}>清除搜索</Button>}
        />
      )
    }
    if (view === 'map') {
      return mapBody()
    }
    return desktop ? (
      <TableScroller minWidth={540}>
        <TableHead>
          <H>分组</H>
          <H className="text-right">倍率</H>
          <H className="text-right" >
            <span title="该分组下所有渠道覆盖的模型数（去重）">模型</span>
          </H>
          <H>对用户可见</H>
          <H className="text-right">操作</H>
        </TableHead>
        <tbody>{filteredGroups.map(groupRow)}</tbody>
      </TableScroller>
    ) : (
      <div className="min-h-0 flex-1 space-y-1.5 overflow-y-auto overscroll-contain p-1.5">
        {filteredGroups.map(mobileCard)}
      </div>
    )
  }

  return (
    <Workspace>
      <WorkspaceHeader
        index="10"
        title="分组与分类"
        desc="导图展示分类 → 分组 → 模型线路 → 上游渠道，以及自动重试策略；列表视图保留倍率、可见性与快捷维护。"
        stats={[
          { label: '分类', value: loading ? '—' : cats.length, accent: 'brand' },
          { label: '分组', value: loading ? '—' : totalGroups, accent: 'strong' },
          { label: '隐藏', value: loading ? '—' : hiddenCount, accent: 'amber', hideOnMobile: true },
        ]}
        actions={
          <>
            <Button size="sm" variant="outline" loading={refreshing} onClick={() => void load(true)}>
              刷新
            </Button>
            <Button size="sm" icon={<PlusIcon className="size-4" />} onClick={() => openCreateGroup()}>
              新建分组
            </Button>
            <Button size="sm" variant="outline" icon={<PlusIcon className="size-4" />} onClick={openCreateCategory}>
              新建分类
            </Button>
          </>
        }
      />

      {error && cats.length > 0 ? (
        <Notice tone="warn" className="shrink-0" action={<Button size="sm" variant="outline" onClick={() => void load(true)}>重试</Button>}>
          分类数据刷新失败：{error}，当前展示的是上一次的数据。
        </Notice>
      ) : null}

      <div className="flex min-h-0 flex-1 gap-2.5">
        {wide ? (
          <aside className="glass-panel flex w-[236px] shrink-0 flex-col overflow-hidden rounded-2xl">
            <div className="flex shrink-0 items-center gap-2 border-b border-ink-700/55 px-2.5 py-2">
              <h2 className="text-[13px] font-semibold tracking-tight text-strong">分类</h2>
              <span className="tnum text-[11px] text-fog-500">{cats.length}</span>
              <Button
                size="sm"
                variant="ghost"
                className="ml-auto h-7 gap-1 px-2 text-[12px]"
                icon={<PlusIcon className="size-3.5" />}
                onClick={openCreateCategory}
              >
                新建
              </Button>
            </div>
            <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1.5">
              {emptyList}
              {!loading && cats.length === 0 && uncatGroups.length === 0 ? (
                <p className="px-2 py-6 text-center text-[12px] leading-5 text-fog-500">
                  {error ? '分类加载失败' : '还没有分类'}
                  <br />
                  {error ? '请点右上角「重试」重新加载' : '点上方「新建」创建第一个分类'}
                </p>
              ) : null}
              {!loading ? (
                <div className="space-y-0.5">
                  {cats.map((cat) => categoryRow(cat, catCount(cat.name)))}
                  {uncatGroups.length > 0 ? (
                    <div
                      className={`mt-1 rounded-xl border transition-colors duration-150 ${
                        isUncat ? 'border-[#c7d5f7] bg-[linear-gradient(110deg,#e9efff,#f2ecff)]' : 'border-transparent hover:border-ink-700/50 hover:bg-white/60'
                      }`}
                    >
                      <button
                        type="button"
                        onClick={() => {
                          setSelected(UNCAT)
                          setQ('')
                        }}
                        aria-current={isUncat ? 'true' : undefined}
                        className="press flex w-full items-center gap-2 rounded-xl px-1.5 py-1.5 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60"
                      >
                        <span
                          aria-hidden
                          className="grid size-8 shrink-0 place-items-center rounded-[10px] border border-white/90 bg-white/70 text-[14px] text-fog-500"
                        >
                          ·
                        </span>
                        <span className="min-w-0 flex-1">
                          <span className={`block truncate text-[12.5px] font-medium ${isUncat ? 'text-brand-500' : 'text-strong'}`}>未分类</span>
                          <span className="mt-0.5 flex items-center gap-1 text-[11px] text-fog-500">
                            <b className="tnum font-medium text-fog-400">{uncatGroups.length}</b>
                            <span>个分组待归类</span>
                          </span>
                        </span>
                      </button>
                    </div>
                  ) : null}
                </div>
              ) : null}
            </div>
            <div className="shrink-0 border-t border-ink-700/55 bg-white/35 px-3 py-2 text-[11px] leading-4 text-fog-500">
              分类只影响展示顺序，不影响路由
            </div>
          </aside>
        ) : null}

        <div className="flex min-h-0 min-w-0 flex-1 flex-col gap-2">
          {!wide ? (
            <div className="glass-panel flex shrink-0 flex-col gap-1.5 rounded-xl px-1.5 py-1.5">
              <div className="flex items-center gap-1.5 overflow-x-auto overscroll-x-contain">
                {cats.map((cat) => {
                  const active = selected === cat.name
                  return (
                    <button
                      key={cat.name}
                      type="button"
                      aria-pressed={active}
                      onClick={() => {
                        setSelected(cat.name)
                        setQ('')
                      }}
                      className={`press inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-[12px] font-medium ${
                        active
                          ? 'border-[#c3d2f8] bg-[linear-gradient(110deg,#e9efff,#f2ecff)] text-brand-500'
                          : 'border-ink-700/60 bg-white/65 text-fog-400'
                      }`}
                    >
                      <span aria-hidden className="text-[14px] leading-none">
                        {firstGrapheme(cat.icon) || firstGrapheme(cat.display_name) || firstGrapheme(cat.name)}
                      </span>
                      <span className="max-w-[9em] truncate">{cat.display_name || cat.name}</span>
                      <b className="tnum text-[11px] font-semibold opacity-70">{catCount(cat.name)}</b>
                    </button>
                  )
                })}
                {uncatGroups.length > 0 ? (
                  <button
                    type="button"
                    aria-pressed={isUncat}
                    onClick={() => {
                      setSelected(UNCAT)
                      setQ('')
                    }}
                    className={`press inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full border px-2.5 text-[12px] font-medium ${
                      isUncat
                        ? 'border-[#c3d2f8] bg-[linear-gradient(110deg,#e9efff,#f2ecff)] text-brand-500'
                        : 'border-ink-700/60 bg-white/65 text-fog-400'
                    }`}
                  >
                    <span aria-hidden className="text-[14px] leading-none">
                      ·
                    </span>
                    未分类
                    <b className="tnum text-[11px] font-semibold opacity-70">{uncatGroups.length}</b>
                  </button>
                ) : null}
                {!loading && cats.length === 0 ? <span className="px-1 text-[12px] text-fog-500">还没有分类</span> : null}
              </div>
              {!desktop && selected && !isUncat && activeCat ? (
                <div className="flex items-center gap-1.5 border-t border-ink-700/40 px-1 pt-1.5">
                  <span className="min-w-0 flex-1 truncate text-[11px] text-fog-500">
                    {activeCat.description || `标识 ${activeCat.name}`}
                  </span>
                  <IconButton size="md" label="编辑当前分类" onClick={() => openEditCategory(activeCat)}>
                    <PencilIcon className="size-4" />
                  </IconButton>
                  <IconButton size="md" label="删除当前分类" danger onClick={() => setDelCat(activeCat)}>
                    <TrashIcon className="size-4" />
                  </IconButton>
                </div>
              ) : null}
            </div>
          ) : null}

          <ListPanel
            className="min-w-0"
            title={
              selected ? (
                <span className="inline-flex min-w-0 items-center gap-1.5">
                  {!isUncat && activeCat ? <CategoryAvatar cat={activeCat} size="sm" /> : null}
                  <span className="truncate">{isUncat ? '未分类' : activeCat?.display_name || selected}</span>
                </span>
              ) : (
                '分组'
              )
            }
            count={
              selected && !loading
                ? q.trim()
                  ? `${filteredGroups.length} / ${activeGroups.length} 个分组`
                  : `${activeGroups.length} 个分组`
                : undefined
            }
            desc={wide ? activeCat?.description || (isUncat ? '这些分组还没有归入任何分类' : undefined) : undefined}
            actions={
              <>
                <div
                  className="jl-switch inline-flex shrink-0 items-center rounded-lg border border-ink-700/70 bg-white/60 p-0.5"
                  role="group"
                  aria-label="分组展示方式"
                >
                  {(['map', 'list'] as const).map((mode) => (
                    <button
                      key={mode}
                      type="button"
                      aria-pressed={view === mode}
                      onClick={() => changeView(mode)}
                      className={`press inline-flex h-7 items-center gap-1 rounded-md px-2 text-[11.5px] font-medium transition-colors duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60 ${
                        view === mode
                          ? 'bg-white text-brand-500 shadow-[0_1px_3px_rgba(36,49,88,.15)]'
                          : 'text-fog-400 hover:text-strong'
                      }`}
                    >
                      {mode === 'map' ? <MapIcon className="size-3.5" /> : <ListIcon className="size-3.5" />}
                      {mode === 'map' ? '导图' : '列表'}
                    </button>
                  ))}
                </div>
                {desktop ? (
                  <>
                    <div className="relative w-36">
                      <Input
                        value={q}
                        onChange={(e) => setQ(e.target.value)}
                        placeholder="搜索分组"
                        aria-label="搜索分组"
                        className={`h-8 pl-7 pr-7 text-[12px] ${PH}`}
                      />
                      <SearchIcon className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-fog-500" />
                      {q ? (
                        <button
                          type="button"
                          onClick={() => setQ('')}
                          aria-label="清空搜索"
                          className="press absolute right-1 top-1/2 grid size-6 -translate-y-1/2 place-items-center rounded-md text-fog-500 hover:bg-ink-800 hover:text-strong"
                        >
                          <CloseIcon className="size-3.5" />
                        </button>
                      ) : null}
                    </div>
                    {!isUncat && activeCat ? (
                      <>
                        <Button size="sm" variant="outline" onClick={() => openEditCategory(activeCat)}>
                          编辑分类
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="text-rose-400 hover:bg-rose-400/10 hover:text-rose-400"
                          onClick={() => setDelCat(activeCat)}
                        >
                          删除
                        </Button>
                      </>
                    ) : null}
                  </>
                ) : null}
              </>
            }
          >
            {listBody()}
          </ListPanel>
        </div>
      </div>

      {/* 分类新建 / 编辑 */}
      <Modal
        open={catModal !== null}
        onClose={closeCatModal}
        title={catModal?.mode === 'create' ? '新建分类' : '编辑分类'}
        width="max-w-lg"
        sheet={!desktop}
        footer={
          catModal ? (
            <>
              <Button variant="ghost" disabled={catSaving} onClick={closeCatModal}>
                取消
              </Button>
              <Button
                loading={catSaving}
                disabled={catModal.mode === 'create' && !catNameValid}
                onClick={() => void submitCategory()}
              >
                {catModal.mode === 'create' ? '创建分类' : '保存修改'}
              </Button>
            </>
          ) : null
        }
      >
        {catModal ? (
          <div key={`cat-form-${catFormSeq}`} className="space-y-4">
            <FormDivider label="分类信息" />
            <div className="grid gap-3 sm:grid-cols-[1fr_1.4fr]">
              <Field label="图标" error={catErrors.icon} hint="单字符，留空用分类名首字">
                <div className="flex items-center gap-2">
                  <span
                    aria-hidden
                    className={`grid size-10 shrink-0 place-items-center rounded-xl border border-white/90 bg-linear-to-br text-[19px] font-semibold ${toneOf(catModal.form.name || 'new')}`}
                  >
                    {firstGrapheme(catModal.form.icon) || firstGrapheme(catModal.form.display_name) || firstGrapheme(catModal.form.name) || '·'}
                  </span>
                  <span className="w-20 shrink-0">
                    <Input
                      value={catModal.form.icon}
                      maxLength={8}
                      placeholder="💎"
                      aria-label="分类图标"
                      autoComplete="off"
                      className={`tnum h-10 w-full text-center text-[16px] ${PH}`}
                      onChange={(e) => setCatModal({ ...catModal, form: { ...catModal.form, icon: e.target.value } })}
                    />
                  </span>
                </div>
              </Field>
              <Field
                label="分类标识"
                error={catErrors.name || catNameLiveError}
                hint={catModal.mode === 'edit' ? '标识创建后不可修改' : '必填；仅小写字母、数字、下划线和短横线'}
              >
                <Input
                  value={catModal.form.name}
                  spellCheck={false}
                  autoComplete="off"
                  autoFocus={catModal.mode === 'create'}
                  disabled={catModal.mode === 'edit'}
                  placeholder="gpt"
                  className={PH}
                  onChange={(e) => setCatModal({ ...catModal, form: { ...catModal.form, name: e.target.value } })}
                />
              </Field>
            </div>

            <div className="grid gap-3 sm:grid-cols-[1.4fr_1fr]">
              <Field label="显示名" hint="用户端看到的名字，留空则与标识一致">
                <Input
                  value={catModal.form.display_name}
                  autoComplete="off"
                  placeholder="GPT 系列"
                  className={PH}
                  onChange={(e) => setCatModal({ ...catModal, form: { ...catModal.form, display_name: e.target.value } })}
                />
              </Field>
              <Field label="排序" error={catErrors.sort} hint="数字越小越靠前">
                <Input
                  value={catModal.form.sort}
                  inputMode="numeric"
                  autoComplete="off"
                  placeholder="10"
                  className={`tnum ${PH}`}
                  onChange={(e) => setCatModal({ ...catModal, form: { ...catModal.form, sort: e.target.value } })}
                />
              </Field>
            </div>

            <Field label="说明" hint="会展示在模型广场与分组选择器的分类标题下">
              <TextArea
                value={catModal.form.description}
                rows={3}
                placeholder="官方与第三方 GPT 通道"
                onChange={(v) => setCatModal({ ...catModal, form: { ...catModal.form, description: v } })}
              />
            </Field>

            {catModal.mode === 'edit' ? (
              <p className="text-[11px] leading-5 text-fog-500">
                提示：分类标识用于接口与数据迁移，创建后不可修改；只改显示名不会影响已有分组。
              </p>
            ) : null}
            {catError ? <Notice tone="danger">{catError}</Notice> : null}
          </div>
        ) : null}
      </Modal>

      {/* 删除分类 */}
      <Modal
        open={delCat !== null}
        onClose={() => {
          if (!delBusy) setDelCat(null)
        }}
        title="删除分类"
        width="max-w-md"
        sheet={!desktop}
        footer={
          <>
            <Button variant="ghost" disabled={delBusy} onClick={() => setDelCat(null)}>
              取消
            </Button>
            <Button variant="danger" loading={delBusy} onClick={() => void submitDeleteCategory()}>
              确认删除
            </Button>
          </>
        }
      >
        {delCat ? (
          <div className="space-y-3 text-[13px] leading-6 text-fog-400">
            <p>
              即将删除分类{' '}
              <b className="text-strong">{delCat.display_name || delCat.name}</b>
              <span className="font-mono text-[12px] text-fog-500">（{delCat.name}）</span>。
            </p>
            <Notice tone="danger">
              该分类下的 <b className="tnum">{catCount(delCat.name)}</b> 个分组不会删除，而是会移到「未分类」，之后可以再分配到其他分类。
            </Notice>
            <p className="text-[12px] text-fog-500">删除分类不可撤销，但分组本身、倍率与可见性配置都会保留。</p>
          </div>
        ) : null}
      </Modal>

      {/* 分组新建 / 编辑 */}
      <Modal
        open={grpModal !== null}
        onClose={closeGroupModal}
        title={grpModal?.mode === 'create' ? '新建分组' : '编辑分组'}
        width="max-w-lg"
        sheet={!desktop}
        footer={
          grpModal ? (
            <>
              {grpModal.mode === 'edit' ? (
                <Button
                  variant="outline"
                  className="mr-auto"
                  disabled={grpSaving}
                  onClick={() => openCreateGroup(grpModal.group)}
                >
                  复制为新分组
                </Button>
              ) : null}
              <Button variant="ghost" disabled={grpSaving} onClick={closeGroupModal}>
                取消
              </Button>
              <Button loading={grpSaving} onClick={() => void submitGroup()}>
                {grpModal.mode === 'create' ? '创建分组' : '保存修改'}
              </Button>
            </>
          ) : null
        }
      >
        {grpModal && grpPreview ? (
          <div className="space-y-4">
            <div className="flex items-start gap-3 rounded-xl border border-white/85 bg-white/55 px-3 py-2.5">
              <GroupAvatar group={grpPreview} icon={activeCat?.icon} />
              <div className="min-w-0 flex-1">
                <div className="break-all font-mono text-[12.5px] font-medium text-strong">{grpPreview.name}</div>
                <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[11px] text-fog-500">
                  <MiniStat label="倍率">×{fmtRatio(grpPreview.ratio)}</MiniStat>
                  <MiniStat label="RPM">{grpPreview.rpm_limit ? `≤${grpPreview.rpm_limit}` : '不限'}</MiniStat>
                  <MiniStat label="模型">
                    {modelsKnown ? (grpModal.mode === 'edit' ? (modelCounts.get(grpModal.group.name) ?? 0) : 0) : '—'}
                  </MiniStat>
                  <MiniStat label="分类">{catLabel(grpPreview.category)}</MiniStat>
                </div>
              </div>
              <Badge tone={grpModal.form.listable ? 'success' : 'neutral'}>{grpModal.form.listable ? '可见' : '隐藏'}</Badge>
            </div>
            <p className="-mt-2 text-[11px] leading-5 text-fog-500">
              {grpModal.mode === 'create'
                ? '分组名称（主键）创建后不可修改；创建后到「渠道」页把模型挂到该分组才会有流量。'
                : '分组名称（主键）不可修改；这里调整展示、倍率、分类与可见性，保存后即时生效。'}
            </p>

            <FormDivider label="展示与计费" />
            {grpModal.mode === 'create' ? (
              <Field
                label="分组名称（唯一标识）"
                error={grpNameError}
                hint="创建后不可修改；最多 120 个字符，不要包含逗号、制表符或换行"
              >
                <Input
                  value={grpModal.form.name}
                  autoFocus
                  maxLength={120}
                  spellCheck={false}
                  placeholder="例如：Claude Opus 5.5"
                  onChange={(e) => {
                    setGrpNameError('')
                    setGrpModal({ ...grpModal, form: { ...grpModal.form, name: e.target.value } })
                  }}
                />
              </Field>
            ) : null}
            <Field label="显示名（标题）" hint="留空则直接展示分组名">
              <Input
                value={grpModal.form.display_name}
                placeholder="GPT 系列 · 官方 key"
                maxLength={120}
                onChange={(e) => setGrpModal({ ...grpModal, form: { ...grpModal.form, display_name: e.target.value } })}
              />
            </Field>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="倍率" error={grpRatioError} hint="× 数字，例：0.3；0 表示免费">
                <Input
                  value={grpModal.form.ratio}
                  inputMode="decimal"
                  placeholder="0.3"
                  className="tnum"
                  onChange={(e) => {
                    setGrpRatioError('')
                    setGrpModal({ ...grpModal, form: { ...grpModal.form, ratio: e.target.value } })
                  }}
                />
              </Field>
              <Field label="所属分类" hint="决定在模型广场里的归类">
                <select
                  value={grpModal.form.category || ''}
                  onChange={(e) => setGrpModal({ ...grpModal, form: { ...grpModal.form, category: e.target.value } })}
                  className="field h-10 w-full appearance-none rounded-xl border border-ink-600 bg-white/65 px-3 text-sm text-strong"
                >
                  <option value="">未分类</option>
                  {cats.map((c) => (
                    <option key={c.name} value={c.name}>
                      {c.display_name || c.name}
                    </option>
                  ))}
                  {grpModal.form.category && !cats.some((c) => c.name === grpModal.form.category) ? (
                    <option value={grpModal.form.category}>{grpModal.form.category}（已失效）</option>
                  ) : null}
                </select>
              </Field>
            </div>

            <Field
              label="每分钟请求上限（RPM）"
              hint="0 表示不限制；每个用户在该分组内单独计数，只计入对话/图片/工具等实际调用上游的请求"
            >
              <Input
                value={grpModal.form.rpm_limit}
                inputMode="numeric"
                placeholder="0"
                className="tnum"
                onChange={(e) => setGrpModal({ ...grpModal, form: { ...grpModal.form, rpm_limit: e.target.value } })}
              />
            </Field>

            <div className="flex items-center gap-3 rounded-xl border border-ink-700/70 bg-white/55 px-3 py-2.5 transition-colors duration-150 hover:border-ink-600 hover:bg-white/75">
              <Toggle
                checked={grpModal.form.listable}
                onChange={() => setGrpModal({ ...grpModal, form: { ...grpModal.form, listable: !grpModal.form.listable } })}
                label="切换分组对用户可见"
              />
              <div className="min-w-0 flex-1">
                <div className="text-[13px] font-medium text-strong">对用户可见</div>
                <div className="mt-0.5 text-[11px] leading-4 text-fog-500">
                  关闭后普通用户在分组选择器与模型广场看不到该分组（已有密钥不受影响）
                </div>
              </div>
            </div>

            {grpError ? <Notice tone="danger">{grpError}</Notice> : null}
          </div>
        ) : null}
      </Modal>
    </Workspace>
  )
}
