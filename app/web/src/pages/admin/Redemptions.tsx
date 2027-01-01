import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  Badge,
  Button,
  CopyButton,
  EmptyState,
  Field,
  Input,
  Modal,
  Select,
  Skeleton,
  SkeletonRows,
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
import { api, fmtTime, fmtUSD, type Redemption } from '../../lib/api'

const errMsg = (e: unknown) => (e instanceof Error ? e.message : '操作失败，请稍后重试')

type StatusTab = 'all' | 'available' | 'used'

const TABS: { key: StatusTab; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'available', label: '可用' },
  { key: 'used', label: '已用' },
]

const STATUS_BADGE: Record<number, { label: string; tone: 'success' | 'danger' | 'neutral' }> = {
  1: { label: '可用', tone: 'success' },
  2: { label: '已禁用', tone: 'neutral' },
  3: { label: '已用', tone: 'danger' },
}

interface CreateState {
  amount: string
  count: string
  expiry: 'never' | 'custom'
  expiresAt: string
  name: string
}

const newCreate = (): CreateState => ({
  amount: '',
  count: '10',
  expiry: 'never',
  expiresAt: '',
  name: '',
})

/** datetime-local 字符串 → 秒级时间戳。 */
const toEpoch = (v: string): number | null => {
  if (!v) return null
  const ms = new Date(v).getTime()
  if (!Number.isFinite(ms)) return null
  return Math.floor(ms / 1000)
}

function FormDivider({ label }: { label: string }) {
  return (
    <div className="flex items-center gap-3 pt-1 text-[10px] font-medium uppercase tracking-[0.16em] text-fog-500">
      <span className="h-px flex-1 bg-ink-700/60" />
      <span className="shrink-0">{label}</span>
      <span className="h-px flex-1 bg-ink-700/60" />
    </div>
  )
}

export default function Redemptions() {
  const toast = useToast()
  const desktop = useIsDesktop()
  const [rows, setRows] = useState<Redemption[]>([])
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [tab, setTab] = useState<StatusTab>('all')
  const [detail, setDetail] = useState<Redemption | null>(null)

  const [form, setForm] = useState<CreateState | null>(null)
  const [formError, setFormError] = useState('')
  const [creating, setCreating] = useState(false)

  // 生成结果
  const [result, setResult] = useState<{ keys: string[]; amount: number; count: number } | null>(null)

  const load = useCallback(
    async (soft = false) => {
      if (soft) setRefreshing(true)
      else setLoading(true)
      try {
        const r = await api.adminRedemptions()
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

  const stats = useMemo(() => {
    let available = 0
    let used = 0
    let availableAmount = 0
    for (const r of rows) {
      if (r.status === 1) {
        available += 1
        availableAmount += r.amount
      } else if (r.status === 3) {
        used += 1
      }
    }
    return { available, used, availableAmount }
  }, [rows])

  const filtered = useMemo(() => {
    if (tab === 'all') return rows
    if (tab === 'available') return rows.filter((r) => r.status === 1)
    return rows.filter((r) => r.status === 3)
  }, [rows, tab])

  const pager = usePagedList(filtered, 10)
  const resetPager = pager.resetPage

  const openCreate = () => {
    setForm(newCreate())
    setFormError('')
  }

  const submit = async () => {
    if (!form || creating) return
    const amount = Number(form.amount.trim())
    const count = Number(form.count.trim())
    const name = form.name.trim()
    if (!Number.isFinite(amount) || amount <= 0) return setFormError('面额必须是大于 0 的美元金额')
    if (!Number.isInteger(count) || count < 1 || count > 500) return setFormError('数量必须是 1–500 的整数')
    let expiresAt = 0
    if (form.expiry === 'custom') {
      const ts = toEpoch(form.expiresAt)
      if (ts === null) return setFormError('请选择有效期截止时间')
      if (ts <= Math.floor(Date.now() / 1000)) return setFormError('有效期必须晚于当前时间')
      expiresAt = ts
    }
    if (name.length > 20) return setFormError('备注名最多 20 个字符')

    setFormError('')
    setCreating(true)
    try {
      const r = await api.createRedemptions({ amount_usd: amount, count, expires_at: expiresAt, name })
      setResult({ keys: r.keys, amount: r.amount, count: r.keys.length })
      setForm(null)
      toast('success', `已生成 ${r.keys.length} 个兑换码，请及时保存`)
      await load(true)
    } catch (e) {
      const m = errMsg(e)
      setFormError(m)
      toast('error', m)
    } finally {
      setCreating(false)
    }
  }

  const exportTxt = () => {
    if (!result || result.keys.length === 0) return
    const header = `# 兑换码 面额 ${fmtUSD(result.amount)} × ${result.count} 个 · 生成于 ${fmtTime(Math.floor(Date.now() / 1000))}`
    const blob = new Blob([[header, ...result.keys].join('\n')], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `兑换码-${new Date().toISOString().slice(0, 10)}.txt`
    document.body.appendChild(a)
    a.click()
    a.remove()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
    toast('success', `已导出 ${result.keys.length} 个兑换码`)
  }

  const copyKey = async (key: string) => {
    try {
      await navigator.clipboard.writeText(key)
      toast('success', '已复制兑换码')
    } catch {
      toast('error', '复制失败，请手动选中复制')
    }
  }

  const copyAll = async () => {
    if (!result) return
    try {
      await navigator.clipboard.writeText(result.keys.join('\n'))
      toast('success', `已复制 ${result.keys.length} 个兑换码`)
    } catch {
      toast('error', '复制失败，请使用「导出为 txt」或手动选中复制')
    }
  }

  const countOf = (key: StatusTab) =>
    key === 'all' ? rows.length : key === 'available' ? stats.available : stats.used

  return (
    <Workspace>
      <WorkspaceHeader
        index="08"
        title="兑换码"
        desc="批量生成充值兑换码，生成后请立即保存；列表保留最近 300 条。"
        stats={[
          { label: '可用', value: loading ? '—' : stats.available, accent: 'mint' },
          { label: '已用', value: loading ? '—' : stats.used },
          { label: '可用总额', value: loading ? '—' : fmtUSD(stats.availableAmount), accent: 'brand', hideOnMobile: true },
        ]}
        actions={
          <>
            <Button size="sm" variant="outline" loading={refreshing} onClick={() => void load(true)}>
              刷新
            </Button>
            <Button size="sm" onClick={openCreate}>
              生成兑换码
            </Button>
          </>
        }
      />

      {/* 生成结果：一次性展示，不占满首屏，可收起 */}
      {result ? (
        <section
          className="anim-fade-up glass-panel relative shrink-0 overflow-hidden rounded-2xl px-3 py-2.5"
          style={{ borderColor: 'rgba(0,127,112,0.32)' }}
        >
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
            <div className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5">
              <span className="flex items-center gap-1.5 text-[13px] font-semibold text-strong">
                <span className="grid size-4 place-items-center rounded-full bg-mint-400/15 text-[10px] text-mint-400">✓</span>
                已生成 {result.count} 个兑换码
              </span>
              <span className="text-[11px] text-fog-500">
                面额 <span className="tnum text-fog-400">{fmtUSD(result.amount)}</span> · 合计{' '}
                <span className="tnum text-fog-400">{fmtUSD(result.amount * result.count)}</span>
              </span>
              <span className="text-[11px] text-amber-400">仅显示一次，请及时保存</span>
            </div>
            <div className="ml-auto flex flex-wrap items-center gap-1.5">
              <Button size="sm" variant="outline" onClick={() => void copyAll()}>
                全部复制
              </Button>
              <Button size="sm" variant="subtle" onClick={exportTxt}>
                导出 txt
              </Button>
              <Button size="sm" variant="ghost" onClick={() => setResult(null)}>
                收起
              </Button>
            </div>
          </div>
          <div className="mt-2 max-h-28 space-y-1 overflow-y-auto rounded-xl border border-ink-700/70 bg-ink-900/40 p-1.5">
            {result.keys.map((k, i) => (
              <div
                key={k}
                className="flex items-center gap-2 rounded-lg px-1.5 py-1 transition-colors duration-150 hover:bg-ink-800/70"
              >
                <span className="tnum w-6 shrink-0 text-[10px] text-fog-500">{i + 1}.</span>
                <code className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap font-mono text-[12px] text-strong">
                  {k}
                </code>
                <CopyButton text={k} />
              </div>
            ))}
          </div>
        </section>
      ) : null}

      <FilterBar>
        <Segmented
          ariaLabel="兑换码状态"
          value={tab}
          options={TABS.map((t) => ({
            key: t.key,
            label: (
              <>
                {t.label}
                <span className="tnum ml-1 text-[10px] text-fog-500">{countOf(t.key)}</span>
              </>
            ),
          }))}
          onChange={(v) => {
            setTab(v)
            resetPager()
          }}
        />
        <span className="hidden text-[11px] text-fog-500 sm:inline">点击兑换码可快速复制</span>
      </FilterBar>

      <ListPanel title="兑换码列表" count={loading ? undefined : `${pager.total} 条`}>
        {desktop ? (
          <TableScroller minWidth={980}>
            <TableHead>
              <H className="w-16">ID</H>
              <H>兑换码</H>
              <H className="text-right">面额</H>
              <H>状态</H>
              <H className="text-right">使用者</H>
              <H>创建时间</H>
              <H>兑换时间</H>
              <H>有效期</H>
            </TableHead>
            <tbody>
              {loading ? (
                <SkeletonRows rows={8} cols={8} />
              ) : pager.rows.length === 0 ? (
                <tr>
                  <td colSpan={8}>
                    <EmptyState
                      title={
                        tab === 'available' ? '没有可用的兑换码' : tab === 'used' ? '还没有被兑换过的兑换码' : '还没有兑换码'
                      }
                      desc={
                        tab === 'all'
                          ? '生成一批兑换码后，用户可在「充值与兑换」页输入使用。'
                          : '切换到「全部」查看其它状态的兑换码。'
                      }
                      action={
                        tab === 'all' ? (
                          <Button size="sm" onClick={openCreate}>
                            生成兑换码
                          </Button>
                        ) : (
                          <Button size="sm" variant="outline" onClick={() => setTab('all')}>
                            查看全部
                          </Button>
                        )
                      }
                    />
                  </td>
                </tr>
              ) : (
                pager.rows.map((r) => {
                  const badge = STATUS_BADGE[r.status] ?? { label: `状态 ${r.status}`, tone: 'neutral' as const }
                  return (
                    <tr key={r.id} className="transition-colors duration-150 hover:bg-white/40">
                      <C className="tnum text-[12px] text-fog-500">#{r.id}</C>
                      <C>
                        <div className="flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => void copyKey(r.key)}
                            title="点击复制兑换码"
                            className="press max-w-[200px] truncate rounded-md px-1 py-0.5 text-left font-mono text-[12px] text-strong hover:bg-ink-800/70 hover:text-brand-400 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60"
                          >
                            {r.key}
                          </button>
                          <CopyButton text={r.key} label="复制" />
                        </div>
                      </C>
                      <C className="text-right">
                        <span className="tnum whitespace-nowrap text-[13px] text-mint-400">{fmtUSD(r.amount)}</span>
                      </C>
                      <C>
                        <Badge tone={badge.tone}>{badge.label}</Badge>
                      </C>
                      <C className="text-right">
                        <span className="tnum text-[12px] text-fog-400">{r.used_by ? `#${r.used_by}` : '—'}</span>
                      </C>
                      <C>
                        <span className="whitespace-nowrap text-[11px] text-fog-500">{fmtTime(r.created_at)}</span>
                      </C>
                      <C>
                        <span className="whitespace-nowrap text-[11px] text-fog-500">
                          {r.redeemed_at ? fmtTime(r.redeemed_at) : '—'}
                        </span>
                      </C>
                      <C>
                        <span className="whitespace-nowrap text-[11px] text-fog-500">
                          {r.expires_at ? fmtTime(r.expires_at) : '永久有效'}
                        </span>
                      </C>
                    </tr>
                  )
                })
              )}
            </tbody>
          </TableScroller>
        ) : (
          <MobileList>
            {loading ? (
              Array.from({ length: 6 }).map((_, i) => (
                <div key={i} className="px-3 py-2.5">
                  <Skeleton className="h-4 w-48" />
                  <Skeleton className="mt-1.5 h-3 w-40" />
                  <Skeleton className="mt-1.5 h-3 w-28" />
                </div>
              ))
            ) : pager.rows.length === 0 ? (
              <EmptyState
                title={
                  tab === 'available' ? '没有可用的兑换码' : tab === 'used' ? '还没有被兑换过的兑换码' : '还没有兑换码'
                }
                desc={
                  tab === 'all'
                    ? '生成一批兑换码后，用户可在「充值与兑换」页输入使用。'
                    : '切换到「全部」查看其它状态的兑换码。'
                }
                action={
                  tab === 'all' ? (
                    <Button size="sm" onClick={openCreate}>
                      生成兑换码
                    </Button>
                  ) : (
                    <Button size="sm" variant="outline" onClick={() => setTab('all')}>
                      查看全部
                    </Button>
                  )
                }
              />
            ) : (
              pager.rows.map((r) => {
                const badge = STATUS_BADGE[r.status] ?? { label: `状态 ${r.status}`, tone: 'neutral' as const }
                return (
                  <MobileRow
                    key={r.id}
                    title={<span className="font-mono text-[12px]">{r.key}</span>}
                    badge={<Badge tone={badge.tone}>{badge.label}</Badge>}
                    subtitle={`#${r.id} · 创建 ${fmtTime(r.created_at)}`}
                    meta={
                      <>
                        <MiniStat label="面额">{fmtUSD(r.amount)}</MiniStat>
                        <span className="truncate">
                          {r.expires_at ? `有效期至 ${fmtTime(r.expires_at)}` : '永久有效'}
                        </span>
                      </>
                    }
                    onOpen={() => setDetail(r)}
                  />
                )
              })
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

      {/* 移动端兑换码详情 */}
      <Modal
        open={!!detail}
        onClose={() => setDetail(null)}
        title="兑换码详情"
        width="max-w-md"
        footer={
          detail ? (
            <>
              <CopyButton text={detail.key} label="复制兑换码" />
              <Button size="sm" onClick={() => setDetail(null)}>
                关闭
              </Button>
            </>
          ) : null
        }
      >
        {detail ? (
          <div className="space-y-4">
            <div className="rounded-xl border border-ink-700/70 bg-ink-900/40 px-3 py-2">
              <div className="text-[11px] text-fog-500">兑换码</div>
              <div className="mt-0.5 break-all font-mono text-[13px] text-strong">{detail.key}</div>
            </div>
            <DetailGrid>
              <DetailItem label="面额">
                <span className="tnum text-mint-400">{fmtUSD(detail.amount)}</span>
              </DetailItem>
              <DetailItem label="状态">
                <Badge tone={(STATUS_BADGE[detail.status] ?? { tone: 'neutral' as const }).tone}>
                  {(STATUS_BADGE[detail.status] ?? { label: `状态 ${detail.status}` }).label}
                </Badge>
              </DetailItem>
              <DetailItem label="使用者">{detail.used_by ? `#${detail.used_by}` : '—'}</DetailItem>
              <DetailItem label="创建时间">{fmtTime(detail.created_at)}</DetailItem>
              <DetailItem label="兑换时间">{detail.redeemed_at ? fmtTime(detail.redeemed_at) : '—'}</DetailItem>
              <DetailItem label="有效期">{detail.expires_at ? fmtTime(detail.expires_at) : '永久有效'}</DetailItem>
            </DetailGrid>
          </div>
        ) : null}
      </Modal>

      {/* 生成兑换码 */}
      <Modal
        open={form !== null}
        onClose={() => {
          if (!creating) setForm(null)
        }}
        title="生成兑换码"
        width="max-w-lg"
        footer={
          form ? (
            <>
              <Button variant="ghost" disabled={creating} onClick={() => setForm(null)}>
                取消
              </Button>
              <Button loading={creating} onClick={() => void submit()}>
                生成
              </Button>
            </>
          ) : null
        }
      >
        {form ? (
          <div className="space-y-4">
            <FormDivider label="兑换码参数" />
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="面额（美元）" hint="每个兑换码可兑换的金额">
                <div className="relative">
                  <span className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-sm text-fog-500">$</span>
                  <Input
                    autoFocus
                    value={form.amount}
                    inputMode="decimal"
                    placeholder="20.00"
                    className="pl-7 tnum"
                    onChange={(e) => {
                      setForm({ ...form, amount: e.target.value })
                      setFormError('')
                    }}
                  />
                </div>
              </Field>
              <Field label="数量" hint="1–500 个">
                <Input
                  value={form.count}
                  inputMode="numeric"
                  placeholder="10"
                  className="tnum"
                  onChange={(e) => {
                    setForm({ ...form, count: e.target.value })
                    setFormError('')
                  }}
                />
              </Field>
            </div>

            <FormDivider label="生效范围" />
            <Field label="有效期">
              <Select
                value={form.expiry}
                onChange={(e) => {
                  setForm({ ...form, expiry: e.target.value === 'custom' ? 'custom' : 'never' })
                  setFormError('')
                }}
              >
                <option value="never">永久有效</option>
                <option value="custom">指定截止时间</option>
              </Select>
            </Field>

            {form.expiry === 'custom' ? (
              <div className="anim-fade-up">
                <Field label="截止时间" hint="到时后兑换码自动失效">
                  <Input
                    type="datetime-local"
                    value={form.expiresAt}
                    onChange={(e) => {
                      setForm({ ...form, expiresAt: e.target.value })
                      setFormError('')
                    }}
                  />
                </Field>
              </div>
            ) : null}

            <Field label="备注名" hint="选填，最多 20 个字符，便于日后区分批次">
              <Input
                value={form.name}
                placeholder="例如：双十一活动"
                maxLength={20}
                onChange={(e) => {
                  setForm({ ...form, name: e.target.value })
                  setFormError('')
                }}
              />
            </Field>

            {form.amount.trim() && Number(form.amount) > 0 && Number(form.count) > 0 ? (
              <div className="rounded-xl border border-ink-700 bg-ink-900/40 px-3 py-2 text-xs text-fog-500">
                将生成 <span className="tnum text-fog-400">{Number(form.count)}</span> 个兑换码，合计面额{' '}
                <span className="tnum text-mint-400">
                  {fmtUSD(Math.round(Number(form.amount) * 1e6) * Number(form.count))}
                </span>
              </div>
            ) : null}

            {formError ? <Notice tone="danger">{formError}</Notice> : null}
          </div>
        ) : null}
      </Modal>
    </Workspace>
  )
}
