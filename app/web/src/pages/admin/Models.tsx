import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Badge,
  Button,
  EmptyState,
  Field,
  Input,
  Modal,
  Select,
  Skeleton,
  SkeletonRows,
  Spinner,
  useToast,
} from '../../components/ui'
import { Notice, Segmented } from '../../components/ConsoleHeading'
import {
  C,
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
  usePagedList,
} from '../../components/WorkspaceList'
import { api, type ModelPrice } from '../../lib/api'

const PRICE_FIELDS = [
  { key: 'input_price', label: '输入价 · $/1M' },
  { key: 'output_price', label: '输出价 · $/1M' },
  { key: 'cache_read_price', label: '缓存读 · $/1M' },
  { key: 'cache_write_price', label: '缓存写 · $/1M' },
  { key: 'per_request_price', label: '按次价 · $/次' },
] as const

type PriceField = (typeof PRICE_FIELDS)[number]['key']

const errMsg = (e: unknown) => (e instanceof Error ? e.message : '操作失败，请稍后重试')

/** 价格展示：去掉多余的小数零，0 显示为灰色的 0。 */
function fmtPrice(n: number): string {
  if (!Number.isFinite(n)) return '—'
  if (n === 0) return '0'
  return n
    .toFixed(6)
    .replace(/0+$/, '')
    .replace(/\.$/, '')
}

interface ModelFormState {
  name: string
  display_name: string
  input_price: string
  output_price: string
  cache_read_price: string
  cache_write_price: string
  per_request_price: string
  kind: string
  enabled: number
}

const newForm = (): ModelFormState => ({
  name: '',
  display_name: '',
  input_price: '',
  output_price: '',
  cache_read_price: '',
  cache_write_price: '',
  per_request_price: '',
  kind: 'chat',
  enabled: 1,
})

function FormDivider({ label }: { label: string }) {
  return (
    <div className="flex items-center gap-3 pt-1 text-[10px] font-medium uppercase tracking-[0.16em] text-fog-500">
      <span className="h-px flex-1 bg-ink-700/60" />
      <span className="shrink-0">{label}</span>
      <span className="h-px flex-1 bg-ink-700/60" />
    </div>
  )
}

export default function Models() {
  const toast = useToast()
  const desktop = useIsDesktop()
  const [rows, setRows] = useState<ModelPrice[]>([])
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [q, setQ] = useState('')
  const [statusFilter, setStatusFilter] = useState<'all' | 'on' | 'off'>('all')
  const [detail, setDetail] = useState<ModelPrice | null>(null)

  const [editing, setEditing] = useState<{ name: string; field: PriceField } | null>(null)
  const [draft, setDraft] = useState('')
  const [savingCell, setSavingCell] = useState<string | null>(null)
  const [toggling, setToggling] = useState<string | null>(null)
  const cancelRef = useRef(false)
  const inputRef = useRef<HTMLInputElement | null>(null)

  const [form, setForm] = useState<ModelFormState | null>(null)
  const [formError, setFormError] = useState('')
  const [saving, setSaving] = useState(false)

  const [delTarget, setDelTarget] = useState<ModelPrice | null>(null)
  const [delBusy, setDelBusy] = useState(false)

  const load = useCallback(
    async (soft = false) => {
      if (soft) setRefreshing(true)
      else setLoading(true)
      try {
        const r = await api.adminModels()
        setRows(r.data)
      } catch (e) {
        toast('error', errMsg(e))
      } finally {
        setLoading(false)
        setRefreshing(false)
      }
    },
    [toast],
  )

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    if (editing) inputRef.current?.focus()
  }, [editing])

  const stats = useMemo(() => {
    const enabled = rows.filter((r) => r.enabled === 1).length
    return { total: rows.length, enabled, disabled: rows.length - enabled }
  }, [rows])

  const filtered = useMemo(() => {
    const key = q.trim().toLowerCase()
    return rows.filter((r) => {
      if (statusFilter === 'on' && r.enabled !== 1) return false
      if (statusFilter === 'off' && r.enabled === 1) return false
      if (!key) return true
      return r.name.toLowerCase().includes(key) || (r.display_name || '').toLowerCase().includes(key)
    })
  }, [rows, q, statusFilter])

  const pager = usePagedList(filtered, 10)
  const resetPager = pager.resetPage
  const filtering = q.trim() !== '' || statusFilter !== 'all'

  const startEdit = (row: ModelPrice, field: PriceField) => {
    cancelRef.current = false
    setDraft(String(row[field]))
    setEditing({ name: row.name, field })
  }

  const commitEdit = async () => {
    if (!editing || savingCell) return
    // 先把本次编辑目标固定下来，避免保存期间用户又点了别的单元格
    const { name, field } = editing
    const row = rows.find((r) => r.name === name)
    const clearIfSelf = () =>
      setEditing((cur) => (cur && cur.name === name && cur.field === field ? null : cur))
    if (!row) {
      clearIfSelf()
      return
    }
    const raw = draft.trim()
    const value = raw === '' ? 0 : Number(raw)
    if (!Number.isFinite(value) || value < 0) {
      toast('error', '价格必须是不小于 0 的数字')
      clearIfSelf()
      return
    }
    const prev = row[field]
    const next = Math.round(value * 1e6) / 1e6
    const cellKey = `${name}|${field}`
    if (next === prev) {
      clearIfSelf()
      return
    }
    setSavingCell(cellKey)
    try {
      await api.saveModel({ ...row, [field]: next })
      setRows((list) => list.map((r) => (r.name === name ? { ...r, [field]: next } : r)))
      setDetail((d) => (d && d.name === name ? { ...d, [field]: next } : d))
      toast(
        'success',
        `${row.display_name || row.name} · ${PRICE_FIELDS.find((f) => f.key === field)?.label ?? ''}已更新`,
      )
    } catch (e) {
      // 保存失败时本地数据未改动，单元格自动回滚为原值
      toast('error', errMsg(e))
    } finally {
      setSavingCell(null)
      clearIfSelf()
    }
  }

  const toggleEnabled = async (row: ModelPrice) => {
    const next = row.enabled === 1 ? 0 : 1
    setToggling(row.name)
    try {
      await api.saveModel({ ...row, enabled: next })
      setRows((list) => list.map((r) => (r.name === row.name ? { ...r, enabled: next } : r)))
      setDetail((d) => (d && d.name === row.name ? { ...d, enabled: next } : d))
      toast('success', next === 1 ? `已上架「${row.name}」` : `已下架「${row.name}」`)
    } catch (e) {
      toast('error', errMsg(e))
    } finally {
      setToggling(null)
    }
  }

  const openCreate = () => {
    setForm(newForm())
    setFormError('')
  }

  const submit = async () => {
    if (!form || saving) return
    const name = form.name.trim()
    if (!name) return setFormError('请填写模型名')
    const nums: Record<string, number> = {}
    for (const f of PRICE_FIELDS) {
      const raw = form[f.key].trim()
      const v = raw === '' ? 0 : Number(raw)
      if (!Number.isFinite(v) || v < 0) {
        return setFormError(`${f.label}必须是不小于 0 的数字`)
      }
      nums[f.key] = Math.round(v * 1e6) / 1e6
    }
    if (
      nums.input_price === 0 &&
      nums.output_price === 0 &&
      nums.cache_read_price === 0 &&
      nums.cache_write_price === 0 &&
      nums.per_request_price === 0
    ) {
      return setFormError('至少填写一个价格，否则该模型会被判为免费')
    }
    setFormError('')
    setSaving(true)
    try {
      await api.saveModel({
        name,
        display_name: form.display_name.trim(),
        input_price: nums.input_price,
        output_price: nums.output_price,
        cache_read_price: nums.cache_read_price,
        cache_write_price: nums.cache_write_price,
        per_request_price: nums.per_request_price,
        kind: form.kind,
        enabled: form.enabled,
      })
      toast('success', `模型「${name}」已保存`)
      setForm(null)
      await load(true)
    } catch (e) {
      const m = errMsg(e)
      setFormError(m)
      toast('error', m)
    } finally {
      setSaving(false)
    }
  }

  const doDelete = async () => {
    if (!delTarget) return
    setDelBusy(true)
    try {
      await api.deleteModel(delTarget.name)
      toast('success', `已删除模型「${delTarget.name}」`)
      setDelTarget(null)
      await load(true)
    } catch (e) {
      toast('error', errMsg(e))
    } finally {
      setDelBusy(false)
    }
  }

  const renderPriceCell = (row: ModelPrice, field: PriceField, align: 'left' | 'right' = 'right') => {
    const cellKey = `${row.name}|${field}`
    if (savingCell === cellKey) {
      return (
        <span className="inline-flex items-center gap-1.5 text-xs text-fog-500">
          <Spinner className="size-3.5" />
          保存中
        </span>
      )
    }
    const isEditing = editing?.name === row.name && editing.field === field
    if (isEditing) {
      return (
        <input
          ref={inputRef}
          value={draft}
          inputMode="decimal"
          spellCheck={false}
          aria-label={`${row.name} 的${PRICE_FIELDS.find((f) => f.key === field)?.label ?? ''}`}
          onChange={(e) => setDraft(e.target.value)}
          onBlur={() => {
            if (cancelRef.current) {
              cancelRef.current = false
              setEditing(null)
              return
            }
            void commitEdit()
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              e.currentTarget.blur()
            } else if (e.key === 'Escape') {
              cancelRef.current = true
              e.currentTarget.blur()
            }
          }}
          className={`field tnum h-8 w-24 rounded-lg border border-brand-500 bg-ink-900/60 px-2 text-[13px] text-strong ${
            align === 'right' ? 'text-right' : 'text-left'
          }`}
        />
      )
    }
    const value = row[field]
    const showDollar = value !== 0
    return (
      <button
        type="button"
        onClick={() => startEdit(row, field)}
        title="点击编辑"
        className={`press tnum -mx-1 min-w-[64px] rounded-md border-b border-dashed border-ink-600/70 px-1.5 py-1 text-[13px] hover:border-brand-500/70 hover:bg-ink-800/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60 ${
          align === 'right' ? 'text-right' : 'text-left'
        } ${value === 0 ? 'text-fog-500' : 'text-strong'}`}
      >
        {showDollar ? '$' : ''}
        {fmtPrice(value)}
      </button>
    )
  }

  return (
    <Workspace>
      <WorkspaceHeader
        index="06"
        title="模型定价"
        desc="价格直接决定计费金额；token 单价为 USD / 1M tokens，点击价格即可修改。"
        stats={[
          { label: '模型', value: loading ? '—' : stats.total, accent: 'brand' },
          { label: '已上架', value: loading ? '—' : stats.enabled, accent: 'mint' },
          { label: '已下架', value: loading ? '—' : stats.disabled, hideOnMobile: true },
        ]}
        actions={
          <>
            <Button size="sm" variant="outline" loading={refreshing} onClick={() => void load(true)}>
              刷新
            </Button>
            <Button size="sm" onClick={openCreate}>
              新增模型
            </Button>
          </>
        }
      />

      <FilterBar>
        <div className="relative min-w-0 flex-1 sm:max-w-xs">
          <Input
            value={q}
            onChange={(e) => {
              setQ(e.target.value)
              resetPager()
            }}
            placeholder="搜索模型名 / 显示名"
            className="h-9 pl-8 pr-8 text-[13px]"
            aria-label="搜索模型"
          />
          <svg
            viewBox="0 0 24 24"
            className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-fog-500"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.8"
          >
            <circle cx="11" cy="11" r="6.5" />
            <path d="M16 16l4 4" strokeLinecap="round" />
          </svg>
          {q ? (
            <button
              type="button"
              onClick={() => {
                setQ('')
                resetPager()
              }}
              aria-label="清空搜索"
              className="press absolute right-1.5 top-1/2 grid size-6 -translate-y-1/2 place-items-center rounded-md text-fog-500 hover:bg-ink-800 hover:text-strong"
            >
              <svg viewBox="0 0 24 24" className="size-3.5" fill="none" stroke="currentColor" strokeWidth="2">
                <path d="M6 6l12 12M18 6 6 18" strokeLinecap="round" />
              </svg>
            </button>
          ) : null}
        </div>

        <Segmented
          ariaLabel="模型状态"
          value={statusFilter}
          options={[
            { key: 'all', label: '全部' },
            { key: 'on', label: '已上架' },
            { key: 'off', label: '已下架' },
          ]}
          onChange={(v) => {
            setStatusFilter(v)
            resetPager()
          }}
        />

        {filtering ? (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              setQ('')
              setStatusFilter('all')
              resetPager()
            }}
          >
            清除筛选
          </Button>
        ) : null}
      </FilterBar>

      <ListPanel
        title="模型列表"
        count={loading ? undefined : `${pager.total} 个`}
        desc="桌面端单元格回车保存、Esc 取消；移动端点行进入详情后修改。"
      >
        {desktop ? (
          <TableScroller minWidth={940}>
            <TableHead>
              <H>模型名</H>
              <H>显示名</H>
              <H className="text-right" >
                <span title="单位：USD / 每百万 tokens，未乘分组倍率">输入价</span>
              </H>
              <H className="text-right">
                <span title="单位：USD / 每百万 tokens，未乘分组倍率">输出价</span>
              </H>
              <H className="text-right">
                <span title="单位：USD / 每百万 tokens，缓存命中读取">缓存读</span>
              </H>
              <H className="text-right">
                <span title="单位：USD / 每百万 tokens，缓存写入">缓存写</span>
              </H>
              <H className="text-right">
                <span title="单位：USD / 次，图片等按张计费的模型使用">按次价</span>
              </H>
              <H>状态</H>
              <H className="text-right">操作</H>
            </TableHead>
            <tbody>
              {loading ? (
                <SkeletonRows rows={8} cols={9} />
              ) : pager.rows.length === 0 ? (
                <tr>
                  <td colSpan={9}>
                    <EmptyState
                      title={filtering ? '没有匹配的模型' : '还没有配置任何模型'}
                      desc={filtering ? '换个关键词或放宽筛选条件试试。' : '新增模型并设置价格后，用户才能调用它。'}
                      action={
                        filtering ? (
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={() => {
                              setQ('')
                              setStatusFilter('all')
                              resetPager()
                            }}
                          >
                            清除筛选
                          </Button>
                        ) : (
                          <Button size="sm" onClick={openCreate}>
                            新增模型
                          </Button>
                        )
                      }
                    />
                  </td>
                </tr>
              ) : (
                pager.rows.map((row) => (
                  <tr key={row.name} className="transition-colors duration-150 hover:bg-white/40">
                    <C>
                      <div className="max-w-[220px] truncate font-mono text-[12.5px] text-strong" title={row.name}>
                        {row.name}
                      </div>
                    </C>
                    <C>
                      <div className="max-w-[160px] truncate text-[12px] text-fog-400" title={row.display_name || undefined}>
                        {row.display_name || <span className="text-fog-500">—</span>}
                      </div>
                    </C>
                    {PRICE_FIELDS.map((f) => (
                      <C key={f.key} className="text-right">
                        {renderPriceCell(row, f.key)}
                      </C>
                    ))}
                    <C>
                      <button
                        type="button"
                        onClick={() => void toggleEnabled(row)}
                        disabled={toggling !== null}
                        className="press rounded-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60 disabled:cursor-not-allowed disabled:opacity-50"
                        title={row.enabled === 1 ? '点击下架' : '点击上架'}
                      >
                        {toggling === row.name ? (
                          <Spinner className="size-4 text-fog-500" />
                        ) : (
                          <Badge tone={row.enabled === 1 ? 'success' : 'neutral'}>
                            {row.enabled === 1 ? '已上架' : '已下架'}
                          </Badge>
                        )}
                      </button>
                    </C>
                    <C className="text-right">
                      <button
                        type="button"
                        onClick={() => setDelTarget(row)}
                        className="press inline-flex h-8 items-center rounded-lg px-2 text-[13px] text-rose-400 transition-colors hover:bg-rose-500/10"
                      >
                        删除
                      </button>
                    </C>
                  </tr>
                ))
              )}
            </tbody>
          </TableScroller>
        ) : (
          <MobileList>
            {loading ? (
              Array.from({ length: 6 }).map((_, i) => (
                <div key={i} className="px-3 py-2.5">
                  <Skeleton className="h-4 w-40" />
                  <Skeleton className="mt-1.5 h-3 w-52" />
                  <Skeleton className="mt-1.5 h-3 w-32" />
                </div>
              ))
            ) : pager.rows.length === 0 ? (
              <EmptyState
                title={filtering ? '没有匹配的模型' : '还没有配置任何模型'}
                desc={filtering ? '换个关键词或放宽筛选条件试试。' : '新增模型并设置价格后，用户才能调用它。'}
                action={
                  filtering ? (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        setQ('')
                        setStatusFilter('all')
                        resetPager()
                      }}
                    >
                      清除筛选
                    </Button>
                  ) : (
                    <Button size="sm" onClick={openCreate}>
                      新增模型
                    </Button>
                  )
                }
              />
            ) : (
              pager.rows.map((row) => (
                <MobileRow
                  key={row.name}
                  title={<span className="font-mono text-[12.5px]">{row.name}</span>}
                  badge={
                    <Badge tone={row.enabled === 1 ? 'success' : 'neutral'}>
                      {row.enabled === 1 ? '已上架' : '已下架'}
                    </Badge>
                  }
                  subtitle={
                    row.kind === 'tool'
                      ? `工具能力 · /v1/tools/*${row.display_name && row.display_name !== row.name ? ' · ' + row.display_name : ''}`
                      : row.kind === 'image'
                        ? `图片模型 · /v1/images/*${row.display_name && row.display_name !== row.name ? ' · ' + row.display_name : ''}`
                        : row.display_name && row.display_name !== row.name
                          ? row.display_name
                          : undefined
                  }
                  meta={
                    <>
                      <MiniStat label="输入">{fmtPrice(row.input_price)}</MiniStat>
                      <MiniStat label="输出">{fmtPrice(row.output_price)}</MiniStat>
                      <MiniStat label="按次">
                        {row.per_request_price === 0 ? '—' : `$${fmtPrice(row.per_request_price)}`}
                      </MiniStat>
                    </>
                  }
                  onOpen={() => setDetail(row)}
                />
              ))
            )}
          </MobileList>
        )}
        <Pager
          page={pager.page}
          size={pager.size}
          total={pager.total}
          onChange={pager.setPage}
          onSize={pager.setSize}
          busy={loading}
        />
      </ListPanel>

      {/* 移动端详情：价格可逐项修改 */}
      <Modal
        open={!!detail}
        onClose={() => setDetail(null)}
        title={detail ? `模型详情 · ${detail.name}` : '模型详情'}
        width="max-w-md"
        footer={
          detail ? (
            <>
              <Button
                size="sm"
                variant="outline"
                loading={toggling === detail.name}
                onClick={() => void toggleEnabled(detail)}
              >
                {detail.enabled === 1 ? '下架' : '上架'}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                className="text-rose-400 hover:bg-rose-500/10 hover:text-rose-400"
                onClick={() => {
                  setDelTarget(detail)
                  setDetail(null)
                }}
              >
                删除
              </Button>
            </>
          ) : null
        }
      >
        {detail ? (
          <div className="space-y-4">
            <DetailGrid>
              <DetailItem label="模型名" wide>
                <span className="break-all font-mono text-[12px]">{detail.name}</span>
              </DetailItem>
              <DetailItem label="显示名">{detail.display_name || '—'}</DetailItem>
              <DetailItem label="状态">
                <Badge tone={detail.enabled === 1 ? 'success' : 'neutral'}>
                  {detail.enabled === 1 ? '已上架' : '已下架'}
                </Badge>
              </DetailItem>
              {PRICE_FIELDS.map((f) => (
                <DetailItem
                  key={f.key}
                  label={f.key === 'per_request_price' ? '按次价（每次）' : `${f.label} / 1M`}
                >
                  <span className="inline-flex">{renderPriceCell(detail, f.key, 'left')}</span>
                </DetailItem>
              ))}
            </DetailGrid>
            <Notice tone="info">
              token 价格（USD / 1M tokens）× 分组倍率 = 实际售价；按次价用于图片等按张计费的模型。
            </Notice>
            <p className="text-[11px] leading-5 text-fog-500">点击价格即可修改，回车保存、Esc 取消，失败会自动回滚。</p>
          </div>
        ) : null}
      </Modal>

      {/* 新增模型 */}
      <Modal
        open={form !== null}
        onClose={() => {
          if (!saving) setForm(null)
        }}
        title="新增模型"
        width="max-w-xl"
        footer={
          form ? (
            <>
              <Button variant="ghost" disabled={saving} onClick={() => setForm(null)}>
                取消
              </Button>
              <Button loading={saving} onClick={() => void submit()}>
                保存模型
              </Button>
            </>
          ) : null
        }
      >
        {form ? (
          <div className="space-y-4">
            <FormDivider label="基础信息" />
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="模型名" hint="与上游请求体里的 model 完全一致">
                <Input
                  value={form.name}
                  autoFocus
                  spellCheck={false}
                  placeholder="deepseek-v4.1-flash"
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                />
              </Field>
              <Field label="显示名" hint="选填，前端展示用">
                <Input
                  value={form.display_name}
                  placeholder="DeepSeek V4.1 Flash"
                  onChange={(e) => setForm({ ...form, display_name: e.target.value })}
                />
              </Field>
            </div>

            <FormDivider label="token 计价 · USD / 1M tokens" />
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="输入价">
                <Input
                  value={form.input_price}
                  inputMode="decimal"
                  placeholder="0.45"
                  onChange={(e) => setForm({ ...form, input_price: e.target.value })}
                />
              </Field>
              <Field label="输出价">
                <Input
                  value={form.output_price}
                  inputMode="decimal"
                  placeholder="1.35"
                  onChange={(e) => setForm({ ...form, output_price: e.target.value })}
                />
              </Field>
              <Field label="缓存读价" hint="缓存命中读取的单价">
                <Input
                  value={form.cache_read_price}
                  inputMode="decimal"
                  placeholder="0.045"
                  onChange={(e) => setForm({ ...form, cache_read_price: e.target.value })}
                />
              </Field>
              <Field label="缓存写价" hint="写入缓存的单价">
                <Input
                  value={form.cache_write_price}
                  inputMode="decimal"
                  placeholder="0.45"
                  onChange={(e) => setForm({ ...form, cache_write_price: e.target.value })}
                />
              </Field>
            </div>

            <FormDivider label="类型与计价" />
            <Field label="模型类型" hint="工具能力（OCR/TTS/ASR/搜索/网页读取）只走 /v1/tools/* 接口，不出现在模型列表里；图片模型只走 /v1/images/*，用对话接口调用会直接报错">
              <Select value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value })}>
                <option value="chat">对话模型</option>
                <option value="image">图片模型（只走 /v1/images/*）</option>
                <option value="tool">工具能力</option>
              </Select>
            </Field>
            <Field label="按次价（USD / 次）" hint="图片等按张计费的模型填这里，填了之后优先于 token 计价；普通对话模型留空">
              <Input
                value={form.per_request_price}
                inputMode="decimal"
                placeholder="0.10"
                onChange={(e) => setForm({ ...form, per_request_price: e.target.value })}
              />
            </Field>

            <div>
              <span className="mb-1.5 block text-[13px] font-medium text-fog-400">状态</span>
              <label className="flex cursor-pointer select-none items-center gap-2 rounded-xl border border-ink-700 bg-ink-900/40 px-3 py-2 text-[13px] text-fog-400 transition-colors duration-150 hover:border-ink-600 hover:text-strong">
                <input
                  type="checkbox"
                  checked={form.enabled === 1}
                  onChange={(e) => setForm({ ...form, enabled: e.target.checked ? 1 : 0 })}
                  className="size-4 accent-brand-500"
                />
                保存后立即上架
              </label>
            </div>

            {formError ? <Notice tone="danger">{formError}</Notice> : null}
          </div>
        ) : null}
      </Modal>

      {/* 删除确认 */}
      <Modal
        open={delTarget !== null}
        onClose={() => {
          if (!delBusy) setDelTarget(null)
        }}
        title="删除模型"
        width="max-w-md"
        footer={
          <>
            <Button variant="ghost" disabled={delBusy} onClick={() => setDelTarget(null)}>
              取消
            </Button>
            <Button variant="danger" loading={delBusy} onClick={() => void doDelete()}>
              确认删除
            </Button>
          </>
        }
      >
        {delTarget ? (
          <div className="space-y-3 text-[13px] leading-6 text-fog-400">
            <p>
              即将删除模型 <b className="font-mono text-strong">{delTarget.name}</b>。
            </p>
            <Notice tone="danger">
              删除后该模型立即不可调用，已发出的请求也会失败；价格配置会一并清除，此操作不可撤销。
            </Notice>
          </div>
        ) : null}
      </Modal>
    </Workspace>
  )
}
