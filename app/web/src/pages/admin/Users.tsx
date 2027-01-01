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
} from '../../components/WorkspaceList'
import { api, fmtNum, fmtTime, fmtUSD, type AdminUser, type Group, type GroupCategory } from '../../lib/api'
import { GroupPicker } from '../../components/GroupPicker'

const errMsg = (e: unknown) => (e instanceof Error ? e.message : '操作失败，请稍后重试')

/** 美元字符串 → µ$ 整数。 */
const toMicro = (usd: string): number | null => {
  const v = Number(usd.trim())
  if (!Number.isFinite(v)) return null
  return Math.round(v * 1e6)
}

interface EditState {
  user: AdminUser
  group: string
  role: number
  status: number
  blockedModels: string
  password: string
}

interface CreateState {
  username: string
  password: string
  group: string
  role: number
  balance: string
}

const newCreate = (): CreateState => ({ username: '', password: '', group: '', role: 1, balance: '' })

const SORTS = [
  { key: 'created_at', label: '注册时间', asc: '最早注册', desc: '最新注册' },
  { key: 'balance', label: '余额', asc: '余额升序', desc: '余额降序' },
  { key: 'used_balance', label: '已用', asc: '已用升序', desc: '已用降序' },
  { key: 'request_count', label: '请求数', asc: '请求数升序', desc: '请求数降序' },
  { key: 'last_login_at', label: '最近登录', asc: '最早登录', desc: '最近登录' },
] as const
type SortKey = typeof SORTS[number]['key']
type SortDirection = 'asc' | 'desc'
type UserStats = Awaited<ReturnType<typeof api.adminUsers>>['stats']

export default function Users() {
  const toast = useToast()
  const desktop = useIsDesktop()
  const [rows, setRows] = useState<AdminUser[]>([])
  const [groups, setGroups] = useState<Group[]>([])
  const [categories, setCategories] = useState<GroupCategory[]>([])
  const [groupLoading, setGroupLoading] = useState(true)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [q, setQ] = useState('')
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<{ key: SortKey; dir: SortDirection }>({ key: 'created_at', dir: 'desc' })
  const [page, setPage] = useState(1)
  const [size, setSize] = useState(10)
  const [total, setTotal] = useState(0)
  const [stats, setStats] = useState<UserStats | null>(null)
  const reqSeq = useRef(0)
  const resetPager = () => setPage(1)

  const [detail, setDetail] = useState<AdminUser | null>(null)

  // 调余额
  const [balTarget, setBalTarget] = useState<AdminUser | null>(null)
  const [balMode, setBalMode] = useState<'set' | 'add'>('set')
  const [balInput, setBalInput] = useState('')
  const [balError, setBalError] = useState('')
  const [balSaving, setBalSaving] = useState(false)

  // 编辑
  const [edit, setEdit] = useState<EditState | null>(null)
  const [editError, setEditError] = useState('')
  const [editSaving, setEditSaving] = useState(false)
  const [riskAck, setRiskAck] = useState<string | null>(null)

  // 新建
  const [create, setCreate] = useState<CreateState | null>(null)
  const [createError, setCreateError] = useState('')
  const [createSaving, setCreateSaving] = useState(false)

  // 300ms 防抖
  useEffect(() => {
    const t = window.setTimeout(() => setQuery(q.trim()), 300)
    return () => window.clearTimeout(t)
  }, [q])

  const load = useCallback(
    async (silent = false) => {
      const seq = ++reqSeq.current
      if (silent) setRefreshing(true)
      else setLoading(true)
      try {
        const r = await api.adminUsers({ q: query, page, size, sort: sort.key, dir: sort.dir })
        if (seq !== reqSeq.current) return
        setRows(r.data)
        setStats(r.stats)
        setTotal(r.total)
        if (page !== r.page) setPage(r.page)
      } catch (e) {
        if (seq === reqSeq.current) toast('error', errMsg(e))
      } finally {
        if (seq === reqSeq.current) {
          setLoading(false)
          setRefreshing(false)
        }
      }
    },
    [query, page, size, sort, toast],
  )

  useEffect(() => {
    void load()
  }, [load])

  // 分组选项：分类负责分节，全量分组（含隐藏分组）兜底，保证分类没覆盖到的也能选到。
  useEffect(() => {
    let alive = true
    Promise.allSettled([api.groupCategories(), api.allGroups()]).then(([cats, all]) => {
      if (!alive) return
      if (cats.status === 'fulfilled') setCategories(cats.value.data ?? [])
      if (all.status === 'fulfilled') setGroups(all.value.data ?? [])
      setGroupLoading(false)
    })
    return () => {
      alive = false
    }
  }, [])

  const changeSort = (key: SortKey, dir: SortDirection) => {
    setSort({ key, dir })
    resetPager()
  }
  const sortHeader = (key: SortKey, className = '') => {
    const label = SORTS.find((option) => option.key === key)?.label
    const active = key === sort.key
    const next = active && sort.dir === 'desc' ? 'asc' : 'desc'
    return (
      <H className={className} ariaSort={active ? (sort.dir === 'asc' ? 'ascending' : 'descending') : undefined}>
        <button
          type="button"
          onClick={() => changeSort(key, next)}
          title={`按${label}${next === 'asc' ? '升序' : '降序'}排列`}
          className={`press -my-1 inline-flex items-center gap-1 rounded-md px-1 py-1 transition-colors hover:bg-brand-500/10 focus-visible:outline-2 focus-visible:outline-brand-500 ${active ? 'text-brand-600' : ''}`}
        >
          {label}
          <span aria-hidden="true" className={active ? '' : 'text-fog-500'}>{active ? (sort.dir === 'asc' ? '↑' : '↓') : '↕'}</span>
        </button>
      </H>
    )
  }

  // ---------- 调余额 ----------

  const openBalance = (u: AdminUser) => {
    setBalTarget(u)
    setBalMode('set')
    setBalInput((u.balance / 1e6).toFixed(2))
    setBalError('')
  }

  const submitBalance = async () => {
    if (!balTarget || balSaving) return
    const micro = toMicro(balInput)
    if (micro === null) return setBalError('请输入有效的美元金额')
    if (balMode === 'set' && micro < 0) return setBalError('余额不能为负数')
    if (micro === 0) return setBalError('金额不能为 0')
    setBalError('')
    setBalSaving(true)
    try {
      if (balMode === 'set') {
        await api.saveUser({ id: balTarget.id, balance: micro })
      } else {
        await api.saveUser({ id: balTarget.id, add_balance: micro })
      }
      toast(
        'success',
        balMode === 'set'
          ? `已将 ${balTarget.username} 的余额设为 $${(micro / 1e6).toFixed(4)}`
          : `已为 ${balTarget.username} ${micro > 0 ? '增加' : '扣减'} $${(Math.abs(micro) / 1e6).toFixed(4)}`,
      )
      setBalTarget(null)
      setDetail(null)
      await load(true)
    } catch (e) {
      const m = errMsg(e)
      setBalError(m)
      toast('error', m)
    } finally {
      setBalSaving(false)
    }
  }

  // ---------- 编辑 ----------

  const openEdit = (u: AdminUser) => {
    setEdit({ user: u, group: u.group, role: u.role, status: u.status, blockedModels: u.blocked_models || '', password: '' })
    setEditError('')
    setRiskAck(null)
  }

  const editRisks = useMemo(() => {
    if (!edit) return [] as string[]
    const list: string[] = []
    if (edit.status === 2 && edit.user.status !== 2) {
      list.push('封禁后该用户的所有 API 请求会立即失败，且无法登录控制台')
    }
    if (edit.role >= 10 && edit.user.role < 10) {
      list.push('提升为管理员后，该用户将拥有全部后台权限（渠道密钥、定价、其他用户）')
    }
    if (edit.user.role >= 10 && edit.role < 10) {
      list.push('降级为普通用户后，该用户会失去所有后台权限')
    }
    return list
  }, [edit])

  const submitEdit = async () => {
    if (!edit || editSaving) return
    if (edit.password && edit.password.length < 8) return setEditError('新密码至少 8 个字符')
    // 首次点击先展示风险提示，第二次点击才真正提交
    if (editRisks.length > 0 && riskAck !== 'pending') {
      setRiskAck('pending')
      return
    }
    setEditError('')
    setEditSaving(true)
    try {
      await api.saveUser({
        id: edit.user.id,
        group: edit.group.trim(),
        role: edit.role,
        status: edit.status,
        blocked_models: edit.blockedModels.trim(),
        ...(edit.password ? { password: edit.password } : {}),
      })
      toast('success', `已更新用户 ${edit.user.username} 的配置`)
      setEdit(null)
      setDetail(null)
      setRiskAck(null)
      await load(true)
    } catch (e) {
      const m = errMsg(e)
      setEditError(m)
      toast('error', m)
    } finally {
      setEditSaving(false)
    }
  }

  // ---------- 新建 ----------

  const openCreate = () => {
    setCreate(newCreate())
    setCreateError('')
  }

  const submitCreate = async () => {
    if (!create || createSaving) return
    const username = create.username.trim()
    if (username.length < 3) return setCreateError('用户名至少 3 个字符')
    if (create.password.length < 8) return setCreateError('密码至少 8 个字符')
    const balanceMicro = create.balance.trim() ? toMicro(create.balance) : 0
    if (balanceMicro === null || balanceMicro < 0) return setCreateError('初始余额必须是不小于 0 的美元金额')

    setCreateError('')
    setCreateSaving(true)
    try {
      await api.saveUser({
        id: 0,
        username,
        password: create.password,
        group: create.group.trim(),
        role: create.role,
        status: 1,
        balance: balanceMicro,
      })
      toast('success', `用户 ${username} 已创建`)
      setCreate(null)
      await load(true)
    } catch (e) {
      const m = errMsg(e)
      setCreateError(m)
      toast('error', m)
    } finally {
      setCreateSaving(false)
    }
  }

  const searching = q.trim() !== query
  const summary = [
    { label: '全站用户', value: stats ? fmtNum(stats.users) : '—', accent: 'brand', color: 'text-brand-600' },
    { label: '余额合计', value: stats ? fmtUSD(stats.balance, 2) : '—', accent: 'mint', color: 'text-mint-400' },
    { label: '累计消费', value: stats ? fmtUSD(stats.used_balance, 2) : '—', accent: 'amber', color: 'text-amber-400' },
    { label: '累计请求', value: stats ? fmtNum(stats.request_count) : '—', accent: 'strong', color: 'text-strong' },
    { label: '管理员', value: stats ? fmtNum(stats.admins) : '—', accent: 'strong', color: 'text-strong' },
    { label: '已封禁', value: stats ? fmtNum(stats.banned) : '—', accent: 'rose', color: 'text-rose-400' },
  ] as const
  const actions = (
    <>
      <Button size="sm" variant="outline" loading={refreshing} onClick={() => void load(true)}>刷新</Button>
      <Button size="sm" onClick={openCreate}>新建用户</Button>
    </>
  )

  return (
    <Workspace>
      {desktop ? (
        <WorkspaceHeader title="用户管理" stats={summary.map(({ label, value, accent }) => ({ label, value, accent }))} actions={actions} />
      ) : (
        <section className="jl-intro glass-panel shrink-0 rounded-2xl px-3 py-2">
          <div className="flex items-center justify-between gap-2">
            <h1 className="jl-caption text-[16px] font-semibold tracking-tight text-strong">用户管理</h1>
            <div className="flex shrink-0 items-center gap-1.5">{actions}</div>
          </div>
          <dl className="mt-1.5 grid grid-cols-[auto_1fr_auto] items-baseline gap-x-2 gap-y-0.5 border-t border-ink-700/55 pt-1.5 text-[11px] leading-4 text-fog-500">
            {summary.map(({ label, value, color }) => (
              <div key={label} className="flex min-w-0 flex-wrap items-baseline gap-x-1">
                <dt className="whitespace-nowrap">{label}</dt>
                <dd className={`tnum min-w-0 font-semibold ${color}`}>
                  {value}
                </dd>
              </div>
            ))}
          </dl>
        </section>
      )}

      <ListPanel
        title="用户列表"
        count={loading ? '加载中…' : `${query ? '匹配 ' : ''}${fmtNum(total)} 位`}
        actionsClassName="max-md:basis-full max-md:flex-nowrap"
        actions={
          <>
            <div className="relative min-w-0 flex-1 md:w-[220px] md:flex-none">
              <Input
                value={q}
                onChange={(e) => {
                  setQ(e.target.value)
                  resetPager()
                }}
                placeholder="搜索用户名"
                className="pl-8 pr-8 text-[13px] md:h-8!"
                aria-label="搜索用户名"
                aria-busy={searching || loading}
              />
              <svg aria-hidden="true" viewBox="0 0 24 24" className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-fog-500" fill="none" stroke="currentColor" strokeWidth="1.8">
                <circle cx="11" cy="11" r="6.5" />
                <path d="M16 16l4 4" strokeLinecap="round" />
              </svg>
              {searching || loading ? (
                <Spinner className="absolute right-2.5 top-1/2 size-3.5 -translate-y-1/2 text-fog-500" />
              ) : q ? (
                <button
                  type="button"
                  onClick={() => {
                    setQ('')
                    resetPager()
                  }}
                  className="press absolute right-1 top-1/2 grid h-8 w-7 -translate-y-1/2 place-items-center rounded-md text-fog-500 hover:bg-ink-800"
                  aria-label="清空搜索"
                >
                  <span aria-hidden="true">×</span>
                </button>
              ) : null}
            </div>
            <select
              aria-label="排序方式"
              value={`${sort.key}:${sort.dir}`}
              onChange={(e) => {
                const [key, dir] = e.target.value.split(':') as [SortKey, SortDirection]
                changeSort(key, dir)
              }}
              className="field h-10 w-[8.25rem] shrink-0 rounded-xl border border-ink-600 bg-white/70 pl-2.5 text-strong md:hidden"
            >
              {SORTS.flatMap(({ key, asc, desc }) => [
                <option key={`${key}:desc`} value={`${key}:desc`}>{desc}</option>,
                <option key={`${key}:asc`} value={`${key}:asc`}>{asc}</option>,
              ])}
            </select>
          </>
        }
      >
        {desktop ? (
          <TableScroller minWidth={1080}>
            <TableHead>
              <H className="w-14">ID</H>
              <H>用户名</H>
              <H>角色</H>
              <H>状态</H>
              {sortHeader('balance', 'text-right')}
              {sortHeader('used_balance', 'text-right')}
              <H>分组</H>
              {sortHeader('request_count', 'text-right')}
              {sortHeader(sort.key === 'last_login_at' ? 'last_login_at' : 'created_at')}
              <H className="text-right">操作</H>
            </TableHead>
            <tbody>
              {loading ? (
                <SkeletonRows rows={8} cols={10} />
              ) : rows.length === 0 ? (
                <tr>
                  <td colSpan={10}>
                    <EmptyState
                      title={query ? '没有匹配的用户' : '还没有用户'}
                      desc={
                        query
                          ? `没有用户名包含「${query}」的账号，换个关键词试试。`
                          : '新建第一个用户即可开始分配额度。'
                      }
                      action={
                        query ? (
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={() => {
                              setQ('')
                              resetPager()
                            }}
                          >
                            清空搜索
                          </Button>
                        ) : (
                          <Button size="sm" onClick={openCreate}>
                            新建用户
                          </Button>
                        )
                      }
                    />
                  </td>
                </tr>
              ) : (
                rows.map((u) => (
                  <tr
                    key={u.id}
                    className={`transition-colors duration-150 hover:bg-white/40 ${u.status === 2 ? 'opacity-70' : ''}`}
                  >
                    <C className="tnum text-[12px] text-fog-500">#{u.id}</C>
                    <C>
                      <div className="max-w-[140px] truncate font-medium text-strong" title={u.username}>
                        {u.username}
                      </div>
                      {u.display_name && u.display_name !== u.username ? (
                        <div className="max-w-[140px] truncate text-[11px] text-fog-500">{u.display_name}</div>
                      ) : null}
                    </C>
                    <C>{u.role >= 10 ? <Badge tone="brand">管理员</Badge> : <Badge>普通用户</Badge>}</C>
                    <C>
                      <Badge tone={u.status === 1 ? 'success' : 'danger'}>{u.status === 1 ? '正常' : '已封禁'}</Badge>
                    </C>
                    <C className="text-right">
                      <span className="tnum whitespace-nowrap text-[13px] text-mint-400">{fmtUSD(u.balance, 4)}</span>
                    </C>
                    <C className="text-right">
                      <span className="tnum whitespace-nowrap text-[12px] text-fog-400">{fmtUSD(u.used_balance, 4)}</span>
                    </C>
                    <C>
                      <span className="whitespace-nowrap text-[12px] text-fog-400">{u.group || '默认'}</span>
                    </C>
                    <C className="text-right">
                      <span className="tnum text-[12px] text-fog-400">{fmtNum(u.request_count)}</span>
                    </C>
                    <C>
                      <div className="whitespace-nowrap text-[11px] leading-5 text-fog-500">
                        <div title="注册时间">{fmtTime(u.created_at)}</div>
                        <div className="text-[10px] text-fog-500/80">
                          {u.last_login_at ? `最近 ${fmtTime(u.last_login_at)}` : '从未登录'}
                        </div>
                      </div>
                    </C>
                    <C className="text-right">
                      <div className="flex items-center justify-end gap-1">
                        <Button size="sm" variant="outline" onClick={() => openBalance(u)}>
                          调余额
                        </Button>
                        <Button size="sm" variant="subtle" onClick={() => openEdit(u)}>
                          编辑
                        </Button>
                      </div>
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
                  <Skeleton className="h-4 w-32" />
                  <Skeleton className="mt-1.5 h-3 w-40" />
                  <Skeleton className="mt-1.5 h-3 w-28" />
                </div>
              ))
            ) : rows.length === 0 ? (
              <EmptyState
                title={query ? '没有匹配的用户' : '还没有用户'}
                desc={
                  query
                    ? `没有用户名包含「${query}」的账号，换个关键词试试。`
                    : '新建第一个用户即可开始分配额度。'
                }
                action={
                  query ? (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        setQ('')
                        resetPager()
                      }}
                    >
                      清空搜索
                    </Button>
                  ) : (
                    <Button size="sm" onClick={openCreate}>
                      新建用户
                    </Button>
                  )
                }
              />
            ) : (
              rows.map((u) => (
                <MobileRow
                  key={u.id}
                  title={u.username}
                  badge={
                    <>
                      {u.role >= 10 ? <Badge tone="brand">管理员</Badge> : <Badge>普通</Badge>}
                      <Badge tone={u.status === 1 ? 'success' : 'danger'}>{u.status === 1 ? '正常' : '已封禁'}</Badge>
                    </>
                  }
                  subtitle={`#${u.id} · ${u.group || '默认'}${u.last_login_at ? ` · 最近登录 ${fmtTime(u.last_login_at)}` : ' · 从未登录'}`}
                  meta={
                    <>
                      <MiniStat label="余额">{fmtUSD(u.balance, 4)}</MiniStat>
                      <MiniStat label="已用">{fmtUSD(u.used_balance, 4)}</MiniStat>
                      <MiniStat label="请求">{fmtNum(u.request_count)}</MiniStat>
                    </>
                  }
                  onOpen={() => setDetail(u)}
                />
              ))
            )}
          </MobileList>
        )}
        <Pager
          page={page}
          size={size}
          total={total}
          onChange={setPage}
          onSize={(next) => { setSize(next); resetPager() }}
          label="位"
          busy={loading || searching}
          touch={!desktop}
        />
      </ListPanel>

      {/* 移动端用户详情 */}
      <Modal
        open={!!detail}
        onClose={() => setDetail(null)}
        title={detail ? `用户详情 · ${detail.username}` : '用户详情'}
        width="max-w-md"
        footer={
          detail ? (
            <>
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  const u = detail
                  setDetail(null)
                  openBalance(u)
                }}
              >
                调余额
              </Button>
              <Button
                size="sm"
                variant="subtle"
                onClick={() => {
                  const u = detail
                  setDetail(null)
                  openEdit(u)
                }}
              >
                编辑
              </Button>
            </>
          ) : null
        }
      >
        {detail ? (
          <DetailGrid>
            <DetailItem label="用户 ID">
              <span className="tnum">#{detail.id}</span>
            </DetailItem>
            <DetailItem label="状态">
              <Badge tone={detail.status === 1 ? 'success' : 'danger'}>
                {detail.status === 1 ? '正常' : '已封禁'}
              </Badge>
            </DetailItem>
            <DetailItem label="角色">{detail.role >= 10 ? '管理员' : '普通用户'}</DetailItem>
            <DetailItem label="分组">{detail.group || '默认'}</DetailItem>
            <DetailItem label="禁止模型">{detail.blocked_models || '无'}</DetailItem>
            <DetailItem label="余额">
              <span className="tnum text-mint-400">{fmtUSD(detail.balance)}</span>
            </DetailItem>
            <DetailItem label="已用">
              <span className="tnum">{fmtUSD(detail.used_balance, 4)}</span>
            </DetailItem>
            <DetailItem label="请求数">
              <span className="tnum">{fmtNum(detail.request_count)}</span>
            </DetailItem>
            <DetailItem label="注册时间">{fmtTime(detail.created_at)}</DetailItem>
            <DetailItem label="最近登录">{detail.last_login_at ? fmtTime(detail.last_login_at) : '从未登录'}</DetailItem>
            <DetailItem label="显示名">{detail.display_name || '—'}</DetailItem>
          </DetailGrid>
        ) : null}
      </Modal>

      {/* 调余额 */}
      <Modal
        open={balTarget !== null}
        onClose={() => {
          if (!balSaving) setBalTarget(null)
        }}
        title={balTarget ? `调整余额 · ${balTarget.username}` : '调整余额'}
        width="max-w-md"
        footer={
          balTarget ? (
            <>
              <Button variant="ghost" disabled={balSaving} onClick={() => setBalTarget(null)}>
                取消
              </Button>
              <Button loading={balSaving} onClick={() => void submitBalance()}>
                {balMode === 'set' ? '设为该余额' : '确认调整'}
              </Button>
            </>
          ) : null
        }
      >
        {balTarget ? (
          <div className="space-y-4">
            <div className="rounded-xl border border-ink-700 bg-ink-900/40 px-4 py-3">
              <div className="text-xs text-fog-500">当前余额</div>
              <div className="tnum mt-0.5 text-2xl font-semibold text-mint-400">{fmtUSD(balTarget.balance)}</div>
            </div>

            <Segmented
              ariaLabel="余额调整方式"
              value={balMode}
              options={[
                { key: 'set', label: '设为' },
                { key: 'add', label: '增减' },
              ]}
              onChange={(m) => {
                setBalMode(m)
                setBalError('')
                setBalInput(m === 'set' ? (balTarget.balance / 1e6).toFixed(2) : '')
              }}
            />

            <Field
              label="金额（美元）"
              hint={
                balMode === 'set'
                  ? '直接把余额改成该数值'
                  : '正数增加、负数扣减；按 1 USD = 1,000,000 µ$ 换算后提交'
              }
            >
              <div className="relative">
                <span className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-sm text-fog-500">$</span>
                <Input
                  autoFocus
                  value={balInput}
                  inputMode="decimal"
                  placeholder={balMode === 'set' ? '10.00' : '5.00 或 -5.00'}
                  className="pl-7 tnum"
                  onChange={(e) => {
                    setBalInput(e.target.value)
                    setBalError('')
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') void submitBalance()
                  }}
                />
              </div>
            </Field>

            {balInput.trim() && toMicro(balInput) !== null ? (
              <div className="text-xs text-fog-500">
                将提交 <span className="tnum text-fog-400">{fmtNum(toMicro(balInput) ?? 0)}</span> µ$
                {balMode === 'add' ? (
                  <>
                    ，调整后余额约{' '}
                    <span className="tnum text-mint-400">
                      {fmtUSD(balTarget.balance + (toMicro(balInput) ?? 0), 4)}
                    </span>
                  </>
                ) : null}
              </div>
            ) : null}

            {balError ? <Notice tone="danger">{balError}</Notice> : null}
          </div>
        ) : null}
      </Modal>

      {/* 编辑用户 */}
      <Modal
        open={edit !== null}
        onClose={() => {
          if (!editSaving) setEdit(null)
        }}
        title={edit ? `编辑用户 · ${edit.user.username}` : '编辑用户'}
        width="max-w-lg"
        footer={
          edit ? (
            <>
              <Button variant="ghost" disabled={editSaving} onClick={() => setEdit(null)}>
                取消
              </Button>
              <Button
                loading={editSaving}
                variant={riskAck === 'pending' ? 'danger' : 'primary'}
                onClick={() => void submitEdit()}
              >
                {riskAck === 'pending' ? '确认执行' : '保存修改'}
              </Button>
            </>
          ) : null
        }
      >
        {edit ? (
          <div className="space-y-4">
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="分组" hint="留空表示不修改当前分组">
                <GroupPicker
                  value={edit.group}
                  onChange={(name) => {
                    setEdit({ ...edit, group: name })
                    setRiskAck(null)
                  }}
                  groups={groups}
                  categories={categories}
                  loading={groupLoading}
                  allowEmpty
                  emptyLabel="留空（不修改当前分组）"
                  placeholder="留空（不修改当前分组）"
                  ariaLabel="用户分组"
                />
              </Field>
              <Field label="角色">
                <Select
                  value={String(edit.role)}
                  onChange={(e) => {
                    setEdit({ ...edit, role: Number(e.target.value) })
                    setRiskAck(null)
                  }}
                >
                  <option value="1">普通用户</option>
                  <option value="10">管理员</option>
                </Select>
              </Field>
            </div>

            <Field label="账号状态">
              <Select
                value={String(edit.status)}
                onChange={(e) => {
                  setEdit({ ...edit, status: Number(e.target.value) })
                  setRiskAck(null)
                }}
              >
                <option value="1">正常</option>
                <option value="2">封禁</option>
              </Select>
            </Field>

            <Field
              label="禁止模型"
              hint="账号级生效，比令牌绑定更强；逗号分隔，支持 gpt-* 前缀通配。留空表示不限制。"
            >
              <Input
                value={edit.blockedModels}
                placeholder="例如 gpt-*"
                onChange={(e) => setEdit({ ...edit, blockedModels: e.target.value })}
              />
            </Field>

            <Field label="重置密码" hint="留空则不修改；填写后立即生效，至少 8 个字符">
              <Input
                value={edit.password}
                type="password"
                autoComplete="new-password"
                placeholder="留空则不修改"
                onChange={(e) => setEdit({ ...edit, password: e.target.value })}
              />
            </Field>

            {riskAck === 'pending' && editRisks.length > 0 ? (
              <div className="anim-fade-up space-y-2 rounded-xl border border-rose-400/30 bg-rose-400/10 px-3 py-2.5 text-[13px] text-rose-400">
                <div className="font-medium">这是一项风险操作，请确认：</div>
                <ul className="list-disc space-y-1 pl-5 text-rose-400/85">
                  {editRisks.map((r) => (
                    <li key={r}>{r}</li>
                  ))}
                </ul>
                <div className="text-xs text-rose-400/70">再次点击右下角「确认执行」才会真正保存。</div>
              </div>
            ) : null}

            {editError ? <Notice tone="danger">{editError}</Notice> : null}
          </div>
        ) : null}
      </Modal>

      {/* 新建用户 */}
      <Modal
        open={create !== null}
        onClose={() => {
          if (!createSaving) setCreate(null)
        }}
        title="新建用户"
        width="max-w-lg"
        footer={
          create ? (
            <>
              <Button variant="ghost" disabled={createSaving} onClick={() => setCreate(null)}>
                取消
              </Button>
              <Button loading={createSaving} onClick={() => void submitCreate()}>
                创建用户
              </Button>
            </>
          ) : null
        }
      >
        {create ? (
          <div className="space-y-4">
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="用户名" hint="3–32 个字符，创建后不可修改">
                <Input
                  autoFocus
                  value={create.username}
                  spellCheck={false}
                  placeholder="demo01"
                  onChange={(e) => {
                    setCreate({ ...create, username: e.target.value })
                    setCreateError('')
                  }}
                />
              </Field>
              <Field label="初始密码" hint="至少 8 个字符">
                <Input
                  value={create.password}
                  type="password"
                  autoComplete="new-password"
                  placeholder="至少 8 位"
                  onChange={(e) => {
                    setCreate({ ...create, password: e.target.value })
                    setCreateError('')
                  }}
                />
              </Field>
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="分组">
                <GroupPicker
                  value={create.group}
                  onChange={(name) => setCreate({ ...create, group: name })}
                  groups={groups}
                  categories={categories}
                  loading={groupLoading}
                  allowEmpty
                  emptyLabel="留空（使用默认分组）"
                  placeholder="留空（使用默认分组）"
                  ariaLabel="用户分组"
                />
              </Field>
              <Field label="角色">
                <Select value={String(create.role)} onChange={(e) => setCreate({ ...create, role: Number(e.target.value) })}>
                  <option value="1">普通用户</option>
                  <option value="10">管理员</option>
                </Select>
              </Field>
            </div>

            <Field label="初始余额（美元）" hint="留空为 0；创建成功后自动写入">
              <div className="relative">
                <span className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-sm text-fog-500">$</span>
                <Input
                  value={create.balance}
                  inputMode="decimal"
                  placeholder="0.00"
                  className="pl-7 tnum"
                  onChange={(e) => {
                    setCreate({ ...create, balance: e.target.value })
                    setCreateError('')
                  }}
                />
              </div>
            </Field>

            {createError ? <Notice tone="danger">{createError}</Notice> : null}
          </div>
        ) : null}
      </Modal>
    </Workspace>
  )
}
