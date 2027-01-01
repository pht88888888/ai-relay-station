import { useCallback, useEffect, useMemo, useState } from 'react'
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
import { api, type Channel, type Group } from '../../lib/api'

// ---------- setting 高级字段 ----------

const ADVANCED_KEYS = [
  'proxy',
  'http2_connection_shards',
  'timeout_seconds',
  'system_role_alias',
  'reasoning_effort_default',
  'cache_key',
] as const

type AdvancedKey = (typeof ADVANCED_KEYS)[number]
type AdvancedState = Record<AdvancedKey, string>

const emptyAdvanced: AdvancedState = {
  proxy: '',
  http2_connection_shards: '',
  timeout_seconds: '',
  system_role_alias: '',
  reasoning_effort_default: '',
  cache_key: '',
}

const ADVANCED_LABELS: Record<AdvancedKey, { label: string; hint: string; placeholder: string }> = {
  cache_key: {
    label: '自动缓存 key',
    hint: '默认自动补 prompt_cache_key，让上游账号池把同一段对话钉在同一账号上，吃缓存折扣；个别严格上游若报未知字段，这里选「关闭」',
    placeholder: 'auto / off',
  },
  proxy: {
    label: '代理地址',
    hint: '支持 http / https / socks5，例如 socks5://127.0.0.1:1080',
    placeholder: 'socks5://127.0.0.1:1080',
  },
  http2_connection_shards: {
    label: 'HTTP/2 并发分片数',
    hint: '同一上游拆成多条连接，缓解单连接排队；留空使用默认值',
    placeholder: '8',
  },
  timeout_seconds: {
    label: '超时秒数',
    hint: '单次请求的最长等待时间，留空使用全局配置',
    placeholder: '120',
  },
  system_role_alias: {
    label: '系统提示词角色别名',
    hint: '把 role=system 改写成该值，规避部分上游删除 system 消息；留空不启用',
    placeholder: 'system_setting',
  },
  reasoning_effort_default: {
    label: '思考强度默认值',
    hint: '客户端未指定 reasoning_effort 时补上的值，例如 high / medium；留空不启用',
    placeholder: 'high',
  },
}

const NUMERIC_KEYS: AdvancedKey[] = ['http2_connection_shards', 'timeout_seconds']

interface ParsedSetting {
  advanced: AdvancedState
  rest: Record<string, unknown>
}

function parseSetting(raw: string): ParsedSetting {
  const advanced: AdvancedState = { ...emptyAdvanced }
  const rest: Record<string, unknown> = {}
  if (!raw) return { advanced, rest }
  let obj: Record<string, unknown>
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return { advanced, rest }
    obj = parsed as Record<string, unknown>
  } catch {
    return { advanced, rest }
  }
  for (const [k, v] of Object.entries(obj)) {
    if ((ADVANCED_KEYS as readonly string[]).includes(k)) {
      advanced[k as AdvancedKey] = v === null || v === undefined ? '' : String(v)
    } else {
      rest[k] = v
    }
  }
  return { advanced, rest }
}

function buildSetting(advanced: AdvancedState, rest: Record<string, unknown>): { json: string; error?: string } {
  const out: Record<string, unknown> = { ...rest }
  for (const k of ADVANCED_KEYS) {
    const v = advanced[k].trim()
    if (!v) continue
    if (NUMERIC_KEYS.includes(k)) {
      const n = Number(v)
      if (!Number.isFinite(n) || n < 0) {
        return { json: '', error: `${ADVANCED_LABELS[k].label}必须是不小于 0 的数字` }
      }
      out[k] = Math.round(n)
    } else {
      out[k] = v
    }
  }
  return { json: JSON.stringify(out) }
}

/** 模型列表统一成逗号分隔：支持逗号、中文逗号、分号、换行混写。 */
function normalizeModels(raw: string): string {
  const list = raw
    .split(/[,，;；\n\r\t]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  return Array.from(new Set(list)).join(',')
}

const errMsg = (e: unknown) => (e instanceof Error ? e.message : '操作失败，请稍后重试')

interface ChannelFormState {
  id: number
  name: string
  type: string
  base_url: string
  api_key: string
  models: string
  group: string
  priority: string
  weight: string
  status: number
  advanced: AdvancedState
  rest: Record<string, unknown>
}

const newForm = (): ChannelFormState => ({
  id: 0,
  name: '',
  type: 'openai',
  base_url: '',
  api_key: '',
  models: '',
  group: '',
  priority: '100',
  weight: '1',
  status: 1,
  advanced: { ...emptyAdvanced },
  rest: {},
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

// ---------- 页面 ----------

export default function Channels() {
  const toast = useToast()
  const desktop = useIsDesktop()
  const [rows, setRows] = useState<Channel[]>([])
  const [groups, setGroups] = useState<Group[]>([])
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [busyId, setBusyId] = useState<number | null>(null)

  const [form, setForm] = useState<ChannelFormState | null>(null)
  const [formError, setFormError] = useState('')
  const [saving, setSaving] = useState(false)
  const [showAdvanced, setShowAdvanced] = useState(false)

  const [delTarget, setDelTarget] = useState<Channel | null>(null)
  const [expanded, setExpanded] = useState<number[]>([])

  const load = useCallback(
    async (soft = false) => {
      if (soft) setRefreshing(true)
      else setLoading(true)
      try {
        const r = await api.adminChannels()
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
    api
      .allGroups()
      .then((r) => setGroups(r.data))
      .catch(() => {
        /* 分组拉取失败不影响渠道管理，忽略 */
      })
  }, [])

  const stats = useMemo(() => {
    const enabled = rows.filter((c) => c.status === 1).length
    const models = new Set<string>()
    rows.forEach((c) =>
      c.models
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean)
        .forEach((m) => models.add(m)),
    )
    return { total: rows.length, enabled, models: models.size }
  }, [rows])

  const [q, setQ] = useState('')
  const [statusFilter, setStatusFilter] = useState<'all' | 'on' | 'off'>('all')
  const [groupFilter, setGroupFilter] = useState('all')
  const [detail, setDetail] = useState<Channel | null>(null)

  const groupOptions = useMemo(() => {
    const names = new Set<string>()
    groups.forEach((g) => names.add(g.name))
    rows.forEach((r) => {
      if (r.group) names.add(r.group)
    })
    return Array.from(names)
  }, [groups, rows])

  const groupLabel = useCallback(
    (name: string) => {
      if (!name) return '默认'
      const hit = groups.find((g) => g.name === name)
      return hit ? hit.display_name || hit.name : name
    },
    [groups],
  )

  const visible = useMemo(() => {
    const key = q.trim().toLowerCase()
    return rows.filter((c) => {
      if (statusFilter === 'on' && c.status !== 1) return false
      if (statusFilter === 'off' && c.status === 1) return false
      if (groupFilter !== 'all' && (c.group || '') !== groupFilter) return false
      if (!key) return true
      return (
        c.name.toLowerCase().includes(key) ||
        c.base_url.toLowerCase().includes(key) ||
        (c.models || '').toLowerCase().includes(key) ||
        (c.group || '').toLowerCase().includes(key)
      )
    })
  }, [groupFilter, q, rows, statusFilter])

  const pager = usePagedList(visible, 10)
  const resetPager = pager.resetPage
  const filtering = q.trim() !== '' || statusFilter !== 'all' || groupFilter !== 'all'

  const openCreate = () => {
    setForm(newForm())
    setFormError('')
    setShowAdvanced(false)
  }

  const openEdit = (c: Channel) => {
    setDetail(null)
    const parsed = parseSetting(c.setting)
    setForm({
      id: c.id,
      name: c.name,
      type: c.type || 'openai',
      base_url: c.base_url,
      api_key: '',
      models: c.models,
      group: c.group,
      priority: String(c.priority),
      weight: String(c.weight),
      status: c.status,
      advanced: parsed.advanced,
      rest: parsed.rest,
    })
    setFormError('')
    setShowAdvanced(false)
  }

  const submit = async () => {
    if (!form || saving) return
    const name = form.name.trim()
    const baseURL = form.base_url.trim()
    const models = normalizeModels(form.models)
    if (!name) return setFormError('请填写渠道名称')
    if (!baseURL) return setFormError('请填写 BaseURL')
    if (!models) return setFormError('请至少填写一个模型')
    if (!form.id && !form.api_key.trim()) return setFormError('新建渠道必须填写 API Key')

    const priority = Number(form.priority)
    const weight = Number(form.weight)
    if (!Number.isFinite(priority)) return setFormError('优先级必须是数字')
    if (!Number.isFinite(weight) || weight <= 0) return setFormError('权重必须是不小于 1 的数字')

    const built = buildSetting(form.advanced, form.rest)
    if (built.error) return setFormError(built.error)

    setFormError('')
    setSaving(true)
    try {
      await api.saveChannel({
        id: form.id,
        name,
        type: form.type,
        base_url: baseURL,
        api_key: form.api_key.trim(),
        models,
        group: form.group.trim(),
        priority: Math.round(priority),
        weight: Math.round(weight),
        status: form.status,
        setting: built.json,
      })
      toast('success', form.id ? '渠道已更新' : '渠道已创建')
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

  const toggleStatus = async (c: Channel) => {
    const next = c.status === 1 ? 2 : 1
    setBusyId(c.id)
    try {
      await api.saveChannel({ ...c, status: next })
      setRows((prev) => prev.map((x) => (x.id === c.id ? { ...x, status: next } : x)))
      setDetail((d) => (d && d.id === c.id ? { ...d, status: next } : d))
      toast('success', next === 1 ? `已启用「${c.name}」` : `已禁用「${c.name}」`)
    } catch (e) {
      toast('error', errMsg(e))
    } finally {
      setBusyId(null)
    }
  }

  const doDelete = async () => {
    if (!delTarget) return
    setBusyId(delTarget.id)
    try {
      await api.deleteChannel(delTarget.id)
      toast('success', `已删除渠道「${delTarget.name}」`)
      setDelTarget(null)
      await load(true)
    } catch (e) {
      toast('error', errMsg(e))
    } finally {
      setBusyId(null)
    }
  }

  const toggleExpand = (id: number) =>
    setExpanded((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))

  const modelList = (c: Channel) =>
    c.models
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean)

  const ModelChips = ({ channel, limit }: { channel: Channel; limit: number }) => {
    const list = modelList(channel)
    const isOpen = expanded.includes(channel.id)
    const shown = isOpen ? list : list.slice(0, limit)
    const rest = list.length - shown.length
    if (list.length === 0) return <span className="text-xs text-fog-500">未配置</span>
    return (
      <div className="flex max-w-[220px] flex-wrap items-center gap-1" title={list.join('\n')}>
        {shown.map((m) => (
          <span
            key={m}
            className="max-w-full truncate rounded-md border border-ink-700/70 bg-ink-900/50 px-1.5 py-0.5 text-[11px] text-fog-400"
          >
            {m}
          </span>
        ))}
        {rest > 0 || (isOpen && list.length > limit) ? (
          <button
            type="button"
            onClick={() => toggleExpand(channel.id)}
            className="press rounded-md border border-brand-500/30 bg-brand-500/10 px-1.5 py-0.5 text-[11px] text-brand-400 hover:bg-brand-500/20 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60"
          >
            {isOpen ? '收起' : `+${rest}`}
          </button>
        ) : null}
      </div>
    )
  }

  const header = (
    <WorkspaceHeader
      index="05"
      title="渠道管理"
      desc="请求按优先级降序路由，同优先级内按权重分流；停用或删除前请确认模型仍有其他可用上游。"
      stats={[
        { label: '渠道', value: loading ? '—' : stats.total, accent: 'brand' },
        { label: '启用', value: loading ? '—' : stats.enabled, accent: 'mint' },
        { label: '模型', value: loading ? '—' : stats.models, hideOnMobile: true },
      ]}
      actions={
        <>
          <Button size="sm" variant="outline" loading={refreshing} onClick={() => void load(true)}>
            刷新
          </Button>
          <Button size="sm" onClick={openCreate}>
            新建渠道
          </Button>
        </>
      }
    />
  )

  return (
    <Workspace>
      {header}

      <FilterBar>
        <div className="relative w-full min-w-0 sm:max-w-xs sm:flex-1">
          <Input
            value={q}
            onChange={(e) => {
              setQ(e.target.value)
              resetPager()
            }}
            placeholder="搜索名称 / BaseURL / 模型 / 分组"
            className="h-9 pl-8 pr-8 text-[13px]"
            aria-label="搜索渠道"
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

        <Select
          value={groupFilter}
          onChange={(e) => {
            setGroupFilter(e.target.value)
            resetPager()
          }}
          className="h-9 w-full min-w-0 flex-1 text-[12px] sm:w-40 sm:flex-none"
          aria-label="按分组筛选"
        >
          <option value="all">全部分组</option>
          {groupOptions.map((g) => (
            <option key={g} value={g}>
              {groupLabel(g)}
            </option>
          ))}
        </Select>

        <Segmented
          ariaLabel="渠道状态"
          className="min-w-0 flex-1 sm:flex-none"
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
              setGroupFilter('all')
              resetPager()
            }}
          >
            清除筛选
          </Button>
        ) : null}
      </FilterBar>

      <ListPanel
        title="渠道列表"
        count={loading ? undefined : `${pager.total} 条`}
        desc="点击行查看详情；模型标签可展开。"
      >
        {desktop ? (
          <TableScroller minWidth={960} fixed>
            <colgroup>
              <col style={{ width: '24%' }} />
              <col style={{ width: '16%' }} />
              <col style={{ width: '24%' }} />
              <col style={{ width: '14%' }} />
              <col style={{ width: '7%' }} />
              <col style={{ width: '15%' }} />
            </colgroup>
            <TableHead>
              <H>名称</H>
              <H>BaseURL</H>
              <H className="min-w-[150px]">模型</H>
              <H>分组</H>
              <H>状态</H>
              <H className="text-right">操作</H>
            </TableHead>
            <tbody>
              {loading ? (
                <SkeletonRows rows={8} cols={6} />
              ) : pager.rows.length === 0 ? (
                <tr>
                  <td colSpan={6}>
                    <EmptyState
                      title={filtering ? '没有匹配的渠道' : '还没有任何渠道'}
                      desc={
                        filtering
                          ? '换个关键词或放宽筛选条件试试。'
                          : '添加第一个上游渠道后，模型请求才能被路由出去。'
                      }
                      action={
                        filtering ? (
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={() => {
                              setQ('')
                              setStatusFilter('all')
                              setGroupFilter('all')
                              resetPager()
                            }}
                          >
                            清除筛选
                          </Button>
                        ) : (
                          <Button size="sm" onClick={openCreate}>
                            新建渠道
                          </Button>
                        )
                      }
                    />
                  </td>
                </tr>
              ) : (
                pager.rows.map((c) => (
                  <tr key={c.id} className="transition-colors duration-150 hover:bg-white/40">
                    <C>
                      <div className="flex min-w-0 items-center gap-2">
                        <span
                          aria-hidden
                          className={`h-1.5 w-1.5 shrink-0 rounded-full ${c.status === 1 ? 'bg-mint-400' : 'bg-fog-500'}`}
                        />
                        <span className="min-w-0 flex-1 truncate font-medium text-strong" title={c.name}>
                          {c.name}
                        </span>
                        <Badge tone="brand">{c.type === 'anthropic' ? 'Anthropic' : 'OpenAI'}</Badge>
                      </div>
                      <div className="mt-0.5 pl-3.5 text-[11px] text-fog-500">
                        #{c.id} · 优先级 {c.priority} · 权重 {c.weight}
                      </div>
                    </C>
                    <C>
                      <div className="truncate font-mono text-[12px] text-fog-400" title={c.base_url}>
                        {c.base_url}
                      </div>
                    </C>
                    <C>
                      <ModelChips channel={c} limit={2} />
                    </C>
                    <C>
                      <div className="truncate text-[11.5px] leading-[15px] text-fog-400" title={groupLabel(c.group)}>
                        {groupLabel(c.group)}
                      </div>
                    </C>
                    <C>
                      <Badge tone={c.status === 1 ? 'success' : 'neutral'}>{c.status === 1 ? '启用' : '已禁用'}</Badge>
                    </C>
                    <C className="text-right">
                      <div className="flex flex-nowrap items-center justify-end gap-1">
                        <Button size="sm" variant="outline" className="h-7 whitespace-nowrap px-2 text-[12px]" onClick={() => openEdit(c)}>
                          编辑
                        </Button>
                        <Button
                          size="sm"
                          variant="subtle"
                          loading={busyId === c.id}
                          disabled={busyId !== null && busyId !== c.id}
                          onClick={() => void toggleStatus(c)}
                          className="h-7 whitespace-nowrap px-2 text-[12px]"
                        >
                          {c.status === 1 ? '禁用' : '启用'}
                        </Button>
                        <button
                          type="button"
                          disabled={busyId !== null}
                          onClick={() => setDelTarget(c)}
                          className="press inline-flex h-7 items-center whitespace-nowrap rounded-lg px-1.5 text-[12px] text-rose-400 transition-colors hover:bg-rose-500/10 disabled:cursor-not-allowed disabled:opacity-45"
                        >
                          删除
                        </button>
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
                  <Skeleton className="h-4 w-40" />
                  <Skeleton className="mt-1.5 h-3 w-52" />
                  <Skeleton className="mt-1.5 h-3 w-32" />
                </div>
              ))
            ) : pager.rows.length === 0 ? (
              <EmptyState
                title={filtering ? '没有匹配的渠道' : '还没有任何渠道'}
                desc={filtering ? '换个关键词或放宽筛选条件试试。' : '添加第一个上游渠道后，模型请求才能被路由出去。'}
                action={
                  filtering ? (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        setQ('')
                        setStatusFilter('all')
                        setGroupFilter('all')
                        resetPager()
                      }}
                    >
                      清除筛选
                    </Button>
                  ) : (
                    <Button size="sm" onClick={openCreate}>
                      新建渠道
                    </Button>
                  )
                }
              />
            ) : (
              pager.rows.map((c) => (
                <MobileRow
                  key={c.id}
                  title={c.name}
                  badge={
                    <>
                      <Badge tone="brand">{c.type === 'anthropic' ? 'Anthropic' : 'OpenAI'}</Badge>
                      <Badge tone={c.status === 1 ? 'success' : 'neutral'}>
                        {c.status === 1 ? '启用' : '已禁用'}
                      </Badge>
                    </>
                  }
                  subtitle={<span className="font-mono">{c.base_url}</span>}
                  meta={
                    <>
                      <MiniStat label="优先级">{c.priority}</MiniStat>
                      <MiniStat label="权重">{c.weight}</MiniStat>
                      <MiniStat label="模型">{modelList(c).length}</MiniStat>
                      <span className="truncate">{groupLabel(c.group)}</span>
                    </>
                  }
                  onOpen={() => setDetail(c)}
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

      {/* 移动端详情 */}
      <Modal
        open={!!detail}
        onClose={() => setDetail(null)}
        title={detail ? `渠道详情 · ${detail.name}` : '渠道详情'}
        width="max-w-lg"
        footer={
          detail ? (
            <>
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  const c = detail
                  openEdit(c)
                }}
              >
                编辑
              </Button>
              <Button
                size="sm"
                variant="subtle"
                loading={busyId === detail.id}
                onClick={() => void toggleStatus(detail)}
              >
                {detail.status === 1 ? '禁用' : '启用'}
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
              <DetailItem label="渠道 ID">
                <span className="tnum">#{detail.id}</span>
              </DetailItem>
              <DetailItem label="状态">
                <Badge tone={detail.status === 1 ? 'success' : 'neutral'}>
                  {detail.status === 1 ? '启用' : '已禁用'}
                </Badge>
              </DetailItem>
              <DetailItem label="类型">
                <Badge tone="brand">{detail.type === 'anthropic' ? 'Anthropic' : 'OpenAI'}</Badge>
              </DetailItem>
              <DetailItem label="分组">{groupLabel(detail.group)}</DetailItem>
              <DetailItem label="优先级">
                <span className="tnum">{detail.priority}</span>
              </DetailItem>
              <DetailItem label="权重">
                <span className="tnum">{detail.weight}</span>
              </DetailItem>
              <DetailItem label="BaseURL" wide>
                <span className="break-all font-mono text-[12px]">{detail.base_url}</span>
              </DetailItem>
              <DetailItem label={`模型（${modelList(detail).length}）`} wide>
                <ModelChips channel={detail} limit={8} />
              </DetailItem>
            </DetailGrid>
            <p className="text-[11px] leading-5 text-fog-500">
              改动 BaseURL、密钥或模型列表后立即生效；编辑弹窗里的高级设置可配置代理与 HTTP/2 分片。
            </p>
          </div>
        ) : null}
      </Modal>

      {/* 新建 / 编辑渠道 */}
      <Modal
        open={form !== null}
        onClose={() => {
          if (!saving) setForm(null)
        }}
        title={form && form.id ? `编辑渠道 #${form.id}` : '新建渠道'}
        width="max-w-2xl"
        footer={
          form ? (
            <>
              <Button variant="ghost" disabled={saving} onClick={() => setForm(null)}>
                取消
              </Button>
              <Button loading={saving} onClick={() => void submit()}>
                {form.id ? '保存修改' : '创建渠道'}
              </Button>
            </>
          ) : null
        }
      >
        {form ? (
          <div className="space-y-4">
            <FormDivider label="基础信息" />
            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="渠道名称">
                <Input
                  value={form.name}
                  autoFocus
                  placeholder="例如：BS·DeepSeek 组22"
                  onChange={(e) => setForm({ ...form, name: e.target.value })}
                />
              </Field>
              <Field label="类型">
                <Select value={form.type} onChange={(e) => setForm({ ...form, type: e.target.value })}>
                  <option value="openai">OpenAI 兼容</option>
                  <option value="anthropic">Anthropic 兼容</option>
                </Select>
              </Field>
            </div>

            <Field label="BaseURL">
              <Input
                value={form.base_url}
                placeholder="https://api.example.com"
                spellCheck={false}
                onChange={(e) => setForm({ ...form, base_url: e.target.value })}
              />
            </Field>

            <Field label="API Key" hint={form.id ? '留空则不修改，服务端会沿用原有密钥' : '新建渠道必填'}>
              <Input
                value={form.api_key}
                type="password"
                autoComplete="new-password"
                spellCheck={false}
                placeholder={form.id ? '留空则不修改' : 'sk-...'}
                onChange={(e) => setForm({ ...form, api_key: e.target.value })}
              />
            </Field>

            <FormDivider label="路由与模型" />

            <Field label="模型列表" hint="用逗号或换行分隔，保存时会自动统一为逗号分隔">
              <textarea
                value={form.models}
                rows={4}
                spellCheck={false}
                placeholder={'deepseek-v4.1-flash\ndeepseek-v4-pro'}
                onChange={(e) => setForm({ ...form, models: e.target.value })}
                className="field w-full resize-y rounded-xl border border-ink-600 bg-ink-900/60 px-3 py-2 font-mono text-[13px] text-strong placeholder:text-fog-500"
              />
            </Field>

            <div className="grid gap-3 sm:grid-cols-3">
              <Field label="分组" hint="留空表示默认分组；多个分组用逗号分隔，可下拉选择已有分组">
                <Input
                  list="channel-group-options"
                  value={form.group}
                  placeholder="default"
                  onChange={(e) => setForm({ ...form, group: e.target.value })}
                />
              </Field>
              <Field label="优先级" hint="数值越大越优先">
                <Input
                  value={form.priority}
                  inputMode="numeric"
                  onChange={(e) => setForm({ ...form, priority: e.target.value })}
                />
              </Field>
              <Field label="权重" hint="同优先级内按权重分流">
                <Input
                  value={form.weight}
                  inputMode="numeric"
                  onChange={(e) => setForm({ ...form, weight: e.target.value })}
                />
              </Field>
            </div>

            <div className="grid gap-3 sm:grid-cols-2">
              <Field label="状态">
                <Select
                  value={String(form.status)}
                  onChange={(e) => setForm({ ...form, status: Number(e.target.value) })}
                >
                  <option value="1">启用</option>
                  <option value="2">禁用</option>
                </Select>
              </Field>
            </div>

            {/* 高级设置 */}
            <button
              type="button"
              onClick={() => setShowAdvanced((v) => !v)}
              className="press flex w-full items-center justify-between rounded-xl border border-ink-700 bg-ink-900/40 px-3 py-2.5 text-[13px] text-fog-400 hover:border-ink-600 hover:text-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60"
            >
              <span className="flex flex-wrap items-center gap-2">
                高级设置
                <span className="text-xs text-fog-500">
                  {Object.keys(form.rest).length > 0
                    ? `已保留 ${Object.keys(form.rest).length} 个未展示的 setting 键`
                    : 'setting JSON 常用项'}
                </span>
              </span>
              <svg
                viewBox="0 0 24 24"
                className={`size-4 transition-transform duration-200 ${showAdvanced ? 'rotate-180' : ''}`}
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
              >
                <path d="M6 9l6 6 6-6" strokeLinecap="round" strokeLinejoin="round" />
              </svg>
            </button>

            {showAdvanced ? (
              <div className="anim-fade-up space-y-3 rounded-xl border border-ink-700 bg-ink-900/30 p-3">
                <div className="grid gap-3 sm:grid-cols-2">
                  {ADVANCED_KEYS.map((k) => (
                    <Field key={k} label={ADVANCED_LABELS[k].label} hint={ADVANCED_LABELS[k].hint}>
                      {k === 'cache_key' ? (
                        <Select
                          value={form.advanced[k] === 'off' ? 'off' : 'auto'}
                          onChange={(e) =>
                            setForm({
                              ...form,
                              advanced: { ...form.advanced, [k]: e.target.value === 'off' ? 'off' : '' },
                            })
                          }
                        >
                          <option value="auto">自动（默认）</option>
                          <option value="off">关闭</option>
                        </Select>
                      ) : (
                      <Input
                        value={form.advanced[k]}
                        inputMode={NUMERIC_KEYS.includes(k) ? 'numeric' : 'text'}
                        placeholder={ADVANCED_LABELS[k].placeholder}
                        spellCheck={false}
                        onChange={(e) =>
                          setForm({
                            ...form,
                            advanced: { ...form.advanced, [k]: e.target.value },
                          })
                        }
                      />
                      )}
                    </Field>
                  ))}
                </div>
                <p className="text-xs text-fog-500">
                  留空表示不写入该键；这里未列出的 setting 键会原样保留，不会被覆盖。
                </p>
              </div>
            ) : null}

            <datalist id="channel-group-options">
              {groups.map((g) => (
                <option key={g.name} value={g.name}>
                  {g.display_name || g.name}
                </option>
              ))}
            </datalist>

            {formError ? <Notice tone="danger">{formError}</Notice> : null}
          </div>
        ) : null}
      </Modal>

      {/* 删除确认 */}
      <Modal
        open={delTarget !== null}
        onClose={() => {
          if (busyId === null) setDelTarget(null)
        }}
        title="删除渠道"
        width="max-w-md"
        footer={
          <>
            <Button variant="ghost" disabled={busyId !== null} onClick={() => setDelTarget(null)}>
              取消
            </Button>
            <Button variant="danger" loading={busyId !== null} onClick={() => void doDelete()}>
              确认删除
            </Button>
          </>
        }
      >
        {delTarget ? (
          <div className="space-y-3 text-[13px] leading-6 text-fog-400">
            <p>
              即将删除渠道 <b className="text-strong">{delTarget.name}</b>（#{delTarget.id}）。
            </p>
            <Notice tone="danger">
              删除后该渠道承载的模型可能立刻无可用上游，正在进行的请求会中断，此操作不可撤销。
            </Notice>
          </div>
        ) : null}
      </Modal>
    </Workspace>
  )
}
