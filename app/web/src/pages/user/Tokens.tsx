import { MobileTokens } from './MobileTokens'
import { useSearchParams } from 'react-router-dom'
import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react'
import { api, fmtTime, fmtUSD, type Group, type GroupCategory, type Token } from '../../lib/api'
import {
  Badge,
  Button,
  CopyButton,
  EmptyState,
  Field,
  Input,
  Modal,
  SkeletonRows,
  useToast,
} from '../../components/ui'
import { FieldLabel, Notice, Segmented } from '../../components/ConsoleHeading'
import { GroupPicker } from '../../components/GroupPicker'
import {
  C,
  DetailGrid,
  DetailItem,
  FilterBar,
  H,
  ListPanel,
  Pager,
  TableHead,
  TableScroller,
  Workspace,
  WorkspaceHeader,
  useIsDesktop,
  usePagedList,
} from '../../components/WorkspaceList'

const FOCUS = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60'

const errMsg = (e: unknown) => (e instanceof Error && e.message ? e.message : '操作失败，请稍后重试')

type StatusFilter = 'all' | 'on' | 'off'

interface TokenForm {
  name: string
  limited: boolean
  quotaUSD: string
  group: string
  modelLimits: string
  expires: string
}

const EMPTY_FORM: TokenForm = {
  name: '',
  limited: false,
  quotaUSD: '5',
  group: '',
  modelLimits: '',
  expires: '',
}

export default function Tokens() {
  const toast = useToast()
  const desktop = useIsDesktop()

  const [rows, setRows] = useState<Token[]>([])
  const [groups, setGroups] = useState<Group[]>([])
  const [categories, setCategories] = useState<GroupCategory[]>([])
  const [groupLoading, setGroupLoading] = useState(true)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [failed, setFailed] = useState(false)

  const [q, setQ] = useState('')
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all')

  const [params, setParams] = useSearchParams()
  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<Token | null>(null)
  const [form, setForm] = useState<TokenForm>(EMPTY_FORM)
  const [formError, setFormError] = useState('')
  const [saving, setSaving] = useState(false)

  const [created, setCreated] = useState<Token | null>(null)
  const [view, setView] = useState<Token | null>(null)
  const [deleting, setDeleting] = useState<Token | null>(null)
  const [deleteBusy, setDeleteBusy] = useState(false)
  const [busyId, setBusyId] = useState<number | null>(null)

  const loadTokens = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true)
      else setLoading(true)
      try {
        const r = await api.tokens()
        setRows(r.data)
        setFailed(false)
      } catch (e) {
        setFailed(true)
        toast('error', errMsg(e))
      } finally {
        if (silent) setRefreshing(false)
        else setLoading(false)
      }
    },
    [toast],
  )

  useEffect(() => {
    void loadTokens()
    // 分组选择器要分类分节；分类接口不可用时 GroupPicker 会退化成平铺列表。
    let alive = true
    Promise.allSettled([api.groupCategories(), api.groups()]).then(([cats, list]) => {
      if (!alive) return
      if (cats.status === 'fulfilled') setCategories(cats.value.data ?? [])
      if (list.status === 'fulfilled') setGroups(list.value.data ?? [])
      setGroupLoading(false)
    })
    return () => {
      alive = false
    }
  }, [loadTokens])

  const groupName = useCallback(
    (g: string) => {
      if (!g) return '跟随账户'
      const hit = groups.find((x) => x.name === g)
      return hit ? hit.display_name || hit.name : g
    },
    [groups],
  )

  const visible = useMemo(() => {
    const key = q.trim().toLowerCase()
    return rows.filter((t) => {
      if (statusFilter === 'on' && t.status !== 1) return false
      if (statusFilter === 'off' && t.status === 1) return false
      if (!key) return true
      return (
        t.name.toLowerCase().includes(key) ||
        (t.masked || '').toLowerCase().includes(key) ||
        groupName(t.group).toLowerCase().includes(key) ||
        (t.model_limits || '').toLowerCase().includes(key)
      )
    })
  }, [groupName, q, rows, statusFilter])

  const pager = usePagedList(visible, 10)
  const resetPager = pager.resetPage

  const enabled = useMemo(() => rows.filter((r) => r.status === 1).length, [rows])
  const filtering = q.trim() !== '' || statusFilter !== 'all'

  const toLocalInput = (epoch: number) => {
    const d = new Date(epoch * 1000)
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
  }

  const openCreate = () => {
    setEditing(null)
    setForm(EMPTY_FORM)
    setFormError('')
    setFormOpen(true)
  }

  useEffect(() => {
    if (params.get('new') !== '1') return
    openCreate()
    const next = new URLSearchParams(params)
    next.delete('new')
    setParams(next, { replace: true })
  }, [params, setParams])

  const set = <K extends keyof TokenForm>(key: K, value: TokenForm[K]) =>
    setForm((f) => ({ ...f, [key]: value }))

  // 编辑已有密钥：分组改完，下一笔请求就按新分组倍率计费；
  // 额度改的是「总额度」，已用额度不会退还。
  const openEdit = (t: Token) => {
    setEditing(t)
    setFormError('')
    setForm({
      name: t.name,
      limited: !t.unlimited,
      quotaUSD: t.quota > 0 ? String(+(t.quota / 1_000_000).toFixed(4)) : '',
      group: t.group || '',
      modelLimits: t.model_limits || '',
      expires: t.expires_at ? toLocalInput(t.expires_at) : '',
    })
    setFormOpen(true)
  }

  const closeForm = () => {
    if (saving) return
    setFormOpen(false)
    setEditing(null)
  }

  const submitForm = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    if (saving) return

    const name = form.name.trim()
    if (!name) {
      setFormError('请为密钥起一个名字，便于日后区分')
      return
    }
    if (name.length > 50) {
      setFormError('名称不能超过 50 个字符')
      return
    }

    let quota = 0
    if (form.limited) {
      const usd = Number(form.quotaUSD)
      if (!form.quotaUSD.trim() || Number.isNaN(usd) || usd <= 0) {
        setFormError('请输入大于 0 的额度金额')
        return
      }
      if (usd > 1_000_000) {
        setFormError('额度上限为 $1,000,000')
        return
      }
      quota = Math.round(usd * 1_000_000) // 美元 → µ$
    }

    let expiresAt = 0
    if (form.expires) {
      const t = new Date(form.expires).getTime()
      if (Number.isNaN(t)) {
        setFormError('过期时间格式不正确')
        return
      }
      // 编辑时允许保留原本就已经过期的值，否则连改分组都保存不了
      const keepingOldExpiry = editing != null && editing.expires_at === Math.floor(t / 1000)
      if (t <= Date.now() && !keepingOldExpiry) {
        setFormError('过期时间需要晚于当前时间')
        return
      }
      expiresAt = Math.floor(t / 1000)
    }

    setSaving(true)
    setFormError('')
    try {
      const modelLimits = form.modelLimits
        .split(',')
        .map((x) => x.trim())
        .filter(Boolean)
        .join(',')

      if (editing) {
        await api.updateToken({
          id: editing.id,
          name,
          status: editing.status,
          quota,
          unlimited: !form.limited,
          group: form.group,
          model_limits: modelLimits,
          expires_at: expiresAt,
        })
        setFormOpen(false)
        setEditing(null)
        toast('success', '密钥已更新')
        void loadTokens(true)
      } else {
        const r = await api.createToken({
          name,
          quota,
          unlimited: !form.limited,
          group: form.group,
          model_limits: modelLimits,
          expires_at: expiresAt,
        })
        setFormOpen(false)
        setForm(EMPTY_FORM)
        setCreated(r.token)
        setQ('')
        setStatusFilter('all')
        resetPager()
        toast('success', '密钥创建成功，请立即保存完整密钥')
        void loadTokens(true)
      }
    } catch (err) {
      const msg = errMsg(err)
      setFormError(msg)
      toast('error', msg)
    } finally {
      setSaving(false)
    }
  }

  const toggleStatus = async (t: Token) => {
    if (busyId !== null) return
    const next = t.status === 1 ? 2 : 1
    setBusyId(t.id)
    try {
      await api.updateToken({
        id: t.id,
        name: t.name,
        status: next,
        quota: t.quota,
        unlimited: t.unlimited,
        group: t.group,
        model_limits: t.model_limits,
        expires_at: t.expires_at,
      })
      setRows((prev) => prev.map((x) => (x.id === t.id ? { ...x, status: next } : x)))
      setView((v) => (v && v.id === t.id ? { ...v, status: next } : v))
      toast('success', next === 1 ? '密钥已启用' : '密钥已禁用')
    } catch (e) {
      toast('error', errMsg(e))
    } finally {
      setBusyId(null)
    }
  }

  const confirmDelete = async () => {
    if (!deleting || deleteBusy) return
    setDeleteBusy(true)
    try {
      await api.deleteToken(deleting.id)
      setRows((prev) => prev.filter((x) => x.id !== deleting.id))
      toast('success', '密钥已删除')
      setDeleting(null)
    } catch (e) {
      toast('error', errMsg(e))
    } finally {
      setDeleteBusy(false)
    }
  }

  const statusBadge = (t: Token) =>
    t.status === 1 ? <Badge tone="success">● 启用中</Badge> : <Badge tone="danger">已禁用</Badge>

  const actions = (t: Token) => (
    <div className="flex items-center justify-end gap-1">
      {t.key ? (
        <CopyButton text={t.key} label="复制" />
      ) : (
        <Button size="sm" variant="outline" disabled>
          复制
        </Button>
      )}
      <button
        type="button"
        disabled={busyId !== null}
        onClick={() => openEdit(t)}
        className={`${FOCUS} press inline-flex h-8 items-center justify-center rounded-lg px-2 text-[13px] font-medium text-fog-400 transition-colors duration-150 hover:bg-ink-800 hover:text-strong disabled:cursor-not-allowed disabled:opacity-45`}
      >
        编辑
      </button>
      <Button
        size="sm"
        variant="outline"
        loading={busyId === t.id}
        disabled={busyId !== null && busyId !== t.id}
        onClick={() => void toggleStatus(t)}
      >
        {t.status === 1 ? '禁用' : '启用'}
      </Button>
      <button
        type="button"
        disabled={busyId !== null}
        onClick={() => setDeleting(t)}
        className={`${FOCUS} press inline-flex h-8 items-center justify-center rounded-lg px-2 text-[13px] font-medium text-rose-400 transition-colors duration-150 hover:bg-rose-500/12 disabled:cursor-not-allowed disabled:opacity-45`}
      >
        删除
      </button>
    </div>
  )

  return (
    <Workspace className={desktop ? '' : 'token-mobile'}>
      {desktop ? (
        <>
          <WorkspaceHeader
            index="02"
            title="API 密钥"
            desc="使用 sk- 开头的密钥调用接口，请妥善保管，切勿泄露。"
            stats={[
              { label: '共', value: loading ? '—' : `${rows.length} 个`, accent: 'brand' },
              { label: '启用', value: loading ? '—' : `${enabled} 个`, accent: 'mint' },
              { label: '停用', value: loading ? '—' : `${rows.length - enabled} 个`, hideOnMobile: true },
            ]}
            actions={
              <>
                <Button size="sm" variant="outline" loading={refreshing} onClick={() => void loadTokens(true)}>
                  ⟳
                </Button>
                <Button size="sm" onClick={openCreate}>
                  + 新建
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
                placeholder="搜索名称 / 密钥 / 分组 / 模型"
                className="h-9 pl-8 pr-8 text-[13px]"
                aria-label="搜索密钥"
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
              ariaLabel="密钥状态"
              value={statusFilter}
              options={[
                { key: 'all', label: '全部' },
                { key: 'on', label: '启用' },
                { key: 'off', label: '已禁用' },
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

          {failed && !loading ? (
            <Notice
              tone="danger"
              className="shrink-0"
              action={
                <Button size="sm" variant="outline" onClick={() => void loadTokens()}>
                  重新加载
                </Button>
              }
            >
              密钥列表加载失败，请检查网络后重试。
            </Notice>
          ) : null}

          <ListPanel
            title="密钥列表"
            count={loading ? undefined : `${pager.total} 个`}
            desc="分组、额度、模型限制随时可改；怀疑密钥泄露时请立即禁用并新建一枚。"
          >
            <TableScroller minWidth={940}>
              <TableHead>
                <H>名称</H>
                <H>密钥</H>
                <H>状态</H>
                <H>额度</H>
                <H>已用</H>
                <H>分组</H>
                <H>最后使用</H>
                <H className="text-right">操作</H>
              </TableHead>
              <tbody>
                {loading ? (
                  <SkeletonRows rows={8} cols={8} />
                ) : pager.rows.length === 0 ? (
                  <tr>
                    <td colSpan={8}>
                      <EmptyState
                        title={filtering ? '没有匹配的密钥' : '还没有任何密钥'}
                        desc={
                          filtering
                            ? '换个关键词或状态筛选试试，也可以直接清除筛选。'
                            : '创建第一枚密钥后即可开始调用 API。'
                        }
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
                              创建第一个密钥
                            </Button>
                          )
                        }
                      />
                    </td>
                  </tr>
                ) : (
                  pager.rows.map((t) => (
                    <tr
                      key={t.id}
                      className="transition-colors duration-150 hover:bg-white/40"
                    >
                      <C>
                        <div className="max-w-[180px]">
                          <div className="truncate text-[13px] font-medium text-strong" title={t.name}>
                            {t.name || '未命名密钥'}
                          </div>
                          <div className="mt-0.5 truncate text-[11px] text-fog-500">
                            {t.expires_at ? `到期 ${fmtTime(t.expires_at)}` : '永不过期'}
                            {t.model_limits ? ` · 限 ${t.model_limits.split(',').length} 个模型` : ''}
                          </div>
                        </div>
                      </C>
                      <C>
                        <span className="whitespace-nowrap font-mono text-[12px] text-fog-400">
                          {t.masked || '—'}
                        </span>
                      </C>
                      <C>{statusBadge(t)}</C>
                      <C>
                        {t.unlimited ? (
                          <span className="whitespace-nowrap text-[13px] text-strong">无限</span>
                        ) : (
                          <div className="whitespace-nowrap">
                            <div className="tnum text-[13px] text-strong">{fmtUSD(Math.max(0, t.remain), 4)}</div>
                            <div className="tnum text-[11px] text-fog-500">共 {fmtUSD(t.quota, 4)}</div>
                          </div>
                        )}
                      </C>
                      <C>
                        <span className="tnum whitespace-nowrap text-[13px] text-fog-400">
                          {fmtUSD(t.used_quota, 4)}
                        </span>
                      </C>
                      <C>
                        <span className="whitespace-nowrap text-[12px] text-fog-400">{groupName(t.group)}</span>
                      </C>
                      <C>
                        <span className="whitespace-nowrap text-[12px] text-fog-400">
                          {t.last_used_at ? fmtTime(t.last_used_at) : <span className="text-fog-500">从未使用</span>}
                        </span>
                      </C>
                      <C className="text-right">{actions(t)}</C>
                    </tr>
                  ))
                )}
              </tbody>
            </TableScroller>
            <Pager
              page={pager.page}
              size={pager.size}
              total={pager.total}
              onChange={pager.setPage}
              onSize={pager.setSize}
              busy={loading}
            />
          </ListPanel>
        </>
      ) : (
        <MobileTokens
          pager={pager}
          groups={groups}
          total={rows.length}
          enabled={enabled}
          loading={loading}
          refreshing={refreshing}
          failed={failed}
          query={q}
          status={statusFilter}
          onFilter={(query, status) => {
            setQ(query)
            setStatusFilter(status)
            resetPager()
          }}
          onCreate={openCreate}
          onRefresh={() => void loadTokens(true)}
          onDetails={setView}
        />
      )}

      {/* 移动端详情：所有操作都在这里，保证 768 以下不丢功能 */}
      <Modal
        open={!!view}
        onClose={() => setView(null)}
        title="密钥详情"
        width="max-w-md"
        footer={
          view ? (
            <>
              {view.key ? (
                <CopyButton text={view.key} label="复制密钥" />
              ) : (
                <Button size="sm" variant="outline" disabled>
                  复制密钥
                </Button>
              )}
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  setView(null)
                  openEdit(view)
                }}
              >
                编辑
              </Button>
              <Button
                size="sm"
                variant="outline"
                loading={busyId === view.id}
                onClick={() => void toggleStatus(view)}
              >
                {view.status === 1 ? '禁用' : '启用'}
              </Button>
              <Button
                size="sm"
                variant="danger"
                onClick={() => {
                  setDeleting(view)
                  setView(null)
                }}
              >
                删除
              </Button>
            </>
          ) : null
        }
      >
        {view ? (
          <div className="space-y-4">
            <DetailGrid>
              <DetailItem label="名称">{view.name || '未命名密钥'}</DetailItem>
              <DetailItem label="状态">{statusBadge(view)}</DetailItem>
              <DetailItem label="密钥" wide>
                <span className="break-all font-mono text-[12px]">{view.key || view.masked || '—'}</span>
              </DetailItem>
              <DetailItem label="剩余额度">
                <span className="tnum">{view.unlimited ? '无限' : fmtUSD(Math.max(0, view.remain), 4)}</span>
              </DetailItem>
              <DetailItem label="总额度">
                <span className="tnum">{view.unlimited ? '无限' : fmtUSD(view.quota, 4)}</span>
              </DetailItem>
              <DetailItem label="已用">
                <span className="tnum">{fmtUSD(view.used_quota, 4)}</span>
              </DetailItem>
              <DetailItem label="分组">{groupName(view.group)}</DetailItem>
              <DetailItem label="最后使用">{view.last_used_at ? fmtTime(view.last_used_at) : '从未使用'}</DetailItem>
              <DetailItem label="过期时间">{view.expires_at ? fmtTime(view.expires_at) : '永不过期'}</DetailItem>
              <DetailItem label="模型限制" wide>
                {view.model_limits ? (
                  <span className="font-mono text-[12px]">{view.model_limits.split(',').join('、')}</span>
                ) : (
                  <span className="text-fog-500">不限制</span>
                )}
              </DetailItem>
            </DetailGrid>
            <p className="text-[11px] leading-5 text-fog-500">
              如果怀疑密钥泄露，请立即禁用并新建一枚；历史调用记录不受影响。
            </p>
          </div>
        ) : null}
      </Modal>

      {/* 新建 / 编辑密钥（同一套表单） */}
      <Modal
        open={formOpen}
        onClose={closeForm}
        title={editing ? '编辑密钥' : '新建密钥'}
        footer={
          <>
            <Button variant="outline" onClick={closeForm} disabled={saving}>
              取消
            </Button>
            <Button type="submit" form="token-form" loading={saving} disabled={saving}>
              {editing ? '保存修改' : '创建密钥'}
            </Button>
          </>
        }
      >
        <form id="token-form" onSubmit={submitForm} className="space-y-4" noValidate>
          <Field label="名称" hint="例如：生产环境、个人测试">
            <Input
              value={form.name}
              onChange={(e) => set('name', e.target.value)}
              placeholder="给这枚密钥起个名字"
              maxLength={50}
              disabled={saving}
              data-initial-focus
            />
          </Field>

          <div>
            <FieldLabel>额度</FieldLabel>
            <div className="grid grid-cols-2 gap-2">
              {(
                [
                  [false, '无限额度', '不单独限制'],
                  [true, '限额', '达到上限即停用'],
                ] as const
              ).map(([limited, label, desc]) => (
                <button
                  key={String(limited)}
                  type="button"
                  onClick={() => set('limited', limited)}
                  disabled={saving}
                  className={`${FOCUS} press rounded-xl border px-3 py-2.5 text-left transition-colors duration-150 ${
                    form.limited === limited
                      ? 'border-brand-500/60 bg-brand-500/10'
                      : 'border-ink-600 bg-ink-900/50 hover:border-ink-500'
                  }`}
                >
                  <span className="block text-[13px] font-medium text-strong">{label}</span>
                  <span className="mt-0.5 block text-[11px] text-fog-500">{desc}</span>
                </button>
              ))}
            </div>
            {form.limited && (
              <div className="anim-fade-up mt-2">
                <div className="relative">
                  <span className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-sm text-fog-500">$</span>
                  <Input
                    inputMode="decimal"
                    value={form.quotaUSD}
                    onChange={(e) => set('quotaUSD', e.target.value.replace(/[^\d.]/g, ''))}
                    placeholder="5"
                    className="pl-7"
                    disabled={saving}
                  />
                </div>
                <span className="mt-1.5 block text-[11px] text-fog-500">
                  {editing
                    ? '改的是总额度，已用额度不会退还'
                    : '美元，按实时用量扣减；填 5 表示这枚密钥最多花 $5.0000'}
                </span>
              </div>
            )}
          </div>

          <div className="h-px bg-ink-700/60" />

          <Field label="分组" hint="改完立即生效，下一笔请求按新分组倍率计费">
            <GroupPicker
              value={form.group}
              onChange={(name) => set('group', name)}
              groups={groups}
              categories={categories}
              loading={groupLoading}
              allowEmpty
              emptyLabel="跟随账户（默认）"
              placeholder="跟随账户（默认）"
              ariaLabel="密钥分组"
              disabled={saving}
            />
          </Field>

          <Field label="模型限制" hint="逗号分隔，留空表示不限制">
            <Input
              value={form.modelLimits}
              onChange={(e) => set('modelLimits', e.target.value)}
              placeholder="deepseek-v4.1-flash,gpt-6.2-sol"
              disabled={saving}
            />
          </Field>

          <Field label="过期时间" hint="留空表示永不过期">
            <Input
              type="datetime-local"
              value={form.expires}
              onChange={(e) => set('expires', e.target.value)}
              disabled={saving}
            />
          </Field>

          {formError && <Notice tone="danger">{formError}</Notice>}
        </form>
      </Modal>

      {/* 创建成功：一次性展示完整密钥 */}
      <Modal
        open={!!created}
        onClose={() => setCreated(null)}
        title="密钥已创建"
        footer={<Button onClick={() => setCreated(null)}>我已妥善保存</Button>}
      >
        <Notice tone="warn">请妥善保存密钥，切勿分享给他人或提交到代码仓库。</Notice>

        <div className="mt-4">
          <div className="mb-1.5 text-[13px] font-medium text-fog-400">完整密钥</div>
          <div className="flex flex-col gap-2 rounded-xl border border-ink-600 bg-ink-900/60 p-3 sm:flex-row sm:items-center">
            <code className="min-w-0 flex-1 break-all font-mono text-[12px] leading-5 text-mint-400">
              {created?.key || '—'}
            </code>
            {created?.key && <CopyButton text={created.key} label="复制密钥" />}
          </div>
        </div>

        <dl className="mt-4 grid gap-2 text-[13px] sm:grid-cols-2">
          <div className="rounded-xl border border-ink-700/70 bg-ink-900/40 px-3 py-2">
            <dt className="text-[11px] text-fog-500">名称</dt>
            <dd className="mt-0.5 truncate text-strong">{created?.name}</dd>
          </div>
          <div className="rounded-xl border border-ink-700/70 bg-ink-900/40 px-3 py-2">
            <dt className="text-[11px] text-fog-500">额度</dt>
            <dd className="mt-0.5 text-strong">{created?.unlimited ? '无限' : fmtUSD(created?.quota ?? 0, 4)}</dd>
          </div>
          <div className="rounded-xl border border-ink-700/70 bg-ink-900/40 px-3 py-2">
            <dt className="text-[11px] text-fog-500">分组</dt>
            <dd className="mt-0.5 truncate text-strong">{groupName(created?.group ?? '')}</dd>
          </div>
          <div className="rounded-xl border border-ink-700/70 bg-ink-900/40 px-3 py-2">
            <dt className="text-[11px] text-fog-500">过期时间</dt>
            <dd className="mt-0.5 text-strong">{created?.expires_at ? fmtTime(created.expires_at) : '永不过期'}</dd>
          </div>
        </dl>

        <p className="mt-4 rounded-xl border border-ink-700/70 bg-ink-900/40 px-3 py-2 text-[11px] leading-5 text-fog-500">
          使用方法：把密钥填入客户端的 <code className="text-fog-400">Authorization: Bearer sk-...</code>，
          base_url 填 <code className="text-fog-400">https://api.jiuling.cloud/v1</code>。
        </p>
      </Modal>

      {/* 删除确认 */}
      <Modal
        open={!!deleting}
        onClose={() => {
          if (!deleteBusy) setDeleting(null)
        }}
        title="删除密钥"
        footer={
          <>
            <Button variant="outline" onClick={() => setDeleting(null)} disabled={deleteBusy}>
              取消
            </Button>
            <Button variant="danger" loading={deleteBusy} onClick={() => void confirmDelete()}>
              确认删除
            </Button>
          </>
        }
      >
        <p className="text-[13px] leading-6 text-fog-400">
          确定要删除密钥 <b className="text-strong">{deleting?.name || deleting?.masked}</b> 吗？
        </p>
        <Notice tone="danger" className="mt-2">
          删除后使用该密钥的请求会立即失败，且操作不可撤销。
        </Notice>
        <p className="mt-3 text-[11px] text-fog-500">
          密钥：<span className="font-mono">{deleting?.masked || '—'}</span> · 累计已用{' '}
          {fmtUSD(deleting?.used_quota ?? 0, 4)} · 历史调用记录不受影响
        </p>
      </Modal>
    </Workspace>
  )
}
