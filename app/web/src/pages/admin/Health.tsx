import { useEffect, useMemo, useRef, useState } from 'react'
import { Badge, Button, CopyButton, EmptyState, Field, Input, Modal, Skeleton, SkeletonRows, useToast } from '../../components/ui'
import {
  C,
  H,
  ListPanel,
  MiniStat,
  MobileList,
  MobileRow,
  TableHead,
  TableScroller,
  Workspace,
  WorkspaceHeader,
  useIsDesktop,
} from '../../components/WorkspaceList'
import { api, type Channel, type NetProbeSeries, type RelayStatus, type UpstreamBalance, type BingshanSession, type UpstreamRechargeOptions, type UpstreamRechargeOrder } from '../../lib/api'

type Probe = {
  id: number
  name: string
  base_url: string
  ok: boolean
  status?: number
  latency_ms: number
  models?: number
  sample?: string
  target?: string
  error?: string
  testing?: boolean
}

function fmtMs(ms: number): string {
  if (!ms && ms !== 0) return '—'
  if (ms < 1000) return `${Math.round(ms)}ms`
  return `${(ms / 1000).toFixed(2)}s`
}

function relTime(ts: number): string {
  if (!ts) return '—'
  const diff = Math.max(0, Math.floor(Date.now() / 1000) - ts)
  if (diff < 60) return '刚刚'
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`
  return `${Math.floor(diff / 3600)} 小时前`
}


/** 请求链路信息行：左标签右值 */
function LinkRow({ label, value, tone }: { label: string; value: string; tone?: 'ok' | 'warn' }) {
  return (
    <div className="flex items-start gap-3 px-3 py-2">
      <span className="w-[4.5rem] shrink-0 text-fog-500">{label}</span>
      <span className={`min-w-0 flex-1 ${tone === 'warn' ? 'text-amber-300' : 'text-fog-200'}`}>{value}</span>
    </div>
  )
}

/** 丢包率走势小图：纵轴 0~100%，越平越稳 */
function LossSpark({ points }: { points: NetProbeSeries['points'] }) {
  if (!points.length) return <div className="mt-1 h-6 text-[11px] text-fog-600">暂无数据</div>
  const w = 160
  const h = 24
  const max = 100
  const step = points.length > 1 ? w / (points.length - 1) : w
  const line = points
    .map((p, i) => `${(i * step).toFixed(1)},${(h - Math.min(p.loss, max) / max * h).toFixed(1)}`)
    .join(' ')
  const last = points[points.length - 1].loss
  const color = last < 2 ? '#34d399' : last < 10 ? '#fbbf24' : '#fb7185'
  return (
    <svg viewBox={`0 0 ${w} ${h}`} className="mt-1 hidden h-6 w-40 max-w-full md:block" preserveAspectRatio="none">
      <polyline points={line} fill="none" stroke={color} strokeWidth="1.2" vectorEffect="non-scaling-stroke" />
    </svg>
  )
}

function tone(p: Probe): 'success' | 'danger' | 'warn' | 'neutral' {
  if (p.testing) return 'neutral'
  if (p.ok && p.latency_ms < 800) return 'success'
  if (p.ok) return 'warn'
  return 'danger'
}

/** 浏览器 → 本站：用 fetch 打 /healthz 测三次取中位数，含 DNS/TLS/服务端全链路 */
async function browserProbe(): Promise<{
  ok: boolean
  ms: number[]
  error?: string
  cooldown: number
}> {
  const samples: number[] = []
  let error: string | undefined
  let cooldown = 0
  for (let i = 0; i < 3; i++) {
    const start = performance.now()
    try {
      const res = await fetch(`/healthz?probe=${Date.now()}-${i}`, { cache: 'no-store' })
      if (!res.ok) throw new Error(`HTTP ${res.status}`)
      const body = await res.json().catch(() => null)
      if (body && typeof body.cooldown === 'number') cooldown = body.cooldown
      samples.push(performance.now() - start)
    } catch (e) {
      error = e instanceof Error ? e.message : '请求失败'
      break
    }
  }
  return { ok: samples.length === 3, ms: samples, error, cooldown }
}

const BINGSHAN_SHOP_URL = 'https://wzyp.cn/shop/3TFXLEXV/9tzbm7'
const BINGSHAN_REDEEM_URL = 'https://bingshan.xyz/redeem'

export default function Health() {
  const toast = useToast()
  const desktop = useIsDesktop()
  const [channels, setChannels] = useState<Channel[]>([])
  const [probes, setProbes] = useState<Record<number, Probe>>({})
  const [loading, setLoading] = useState(true)
  const [batching, setBatching] = useState(false)
  const [net, setNet] = useState<NetProbeSeries[]>([])
  const [link, setLink] = useState<RelayStatus | null>(null)
  const [site, setSite] = useState<{ ok: boolean; latency_ms: number; channels: number; version: number; error?: string } | null>(null)
  const [siteTesting, setSiteTesting] = useState(false)
  const [browser, setBrowser] = useState<{ ok: boolean; ms: number[]; error?: string; cooldown?: number } | null>(null)
  const [browserTesting, setBrowserTesting] = useState(false)
  const [balances, setBalances] = useState<UpstreamBalance[]>([])
  const [balLoading, setBalLoading] = useState(true)
  const [balRefreshing, setBalRefreshing] = useState(false)
  const [rechargeOpen, setRechargeOpen] = useState(false)
  const [bingshanRechargeOpen, setBingshanRechargeOpen] = useState(false)
  const [bsSession, setBsSession] = useState<BingshanSession | null>(null)
  const [bsSessionLoading, setBsSessionLoading] = useState(false)
  const [bsSessionError, setBsSessionError] = useState('')
  const [bsAuthToken, setBsAuthToken] = useState('')
  const [bsRefreshToken, setBsRefreshToken] = useState('')
  const [bsSaving, setBsSaving] = useState(false)
  const [bsRefreshing, setBsRefreshing] = useState(false)
  const [bsCode, setBsCode] = useState('')
  const [bsRedeeming, setBsRedeeming] = useState(false)
  const [bsRedeemError, setBsRedeemError] = useState('')
  const [bsRedeemMessage, setBsRedeemMessage] = useState('')
  const [rcProvider, setRcProvider] = useState('zhenghui')
  const [rcOptions, setRcOptions] = useState<UpstreamRechargeOptions | null>(null)
  const [rcOptsLoading, setRcOptsLoading] = useState(false)
  const [rcAmount, setRcAmount] = useState('10')
  const [rcMethod, setRcMethod] = useState('alipay')
  const [rcOrder, setRcOrder] = useState<UpstreamRechargeOrder | null>(null)
  const [rcLoading, setRcLoading] = useState(false)
  const [rcError, setRcError] = useState('')
  const cancelRef = useRef(false)

  useEffect(() => {
    void (async () => {
      try {
        const res = await api.adminChannels()
        setChannels(res.data)
      } catch (e) {
        toast('error', e instanceof Error ? e.message : '渠道加载失败')
      } finally {
        setLoading(false)
      }
    })()
    void runSite()
    void runBrowser()
    void loadBalances()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // 线路丢包：挂载后每分钟刷新一次
  useEffect(() => {
    let alive = true
    const load = async () => {
      try {
        const res = await api.netProbe(6)
        if (alive) setNet(res.series ?? [])
      } catch {
        /* 忽略，页面其余部分照常 */
      }
    }
    void load()
    const timer = window.setInterval(() => void load(), 60_000)
    const loadLink = async () => {
      try {
        const res = await api.relayStatus()
        if (alive) setLink(res)
      } catch {
        /* 忽略 */
      }
    }
    void loadLink()
    const linkTimer = window.setInterval(() => void loadLink(), 30_000)
    return () => {
      alive = false
      window.clearInterval(timer)
      window.clearInterval(linkTimer)
    }
  }, [])

  const loadBalances = async (refresh = false) => {
    if (refresh) setBalRefreshing(true)
    try {
      const res = await api.upstreamBalance(refresh)
      setBalances(res.data ?? [])
    } catch (e) {
      toast('error', e instanceof Error ? e.message : '上游余额加载失败')
    } finally {
      setBalLoading(false)
      setBalRefreshing(false)
    }
  }

  const openRecharge = async (provider: string) => {
    setRechargeOpen(true)
    setRcProvider(provider)
    setRcOrder(null)
    setRcError('')
    setRcOptions(null)
    setRcOptsLoading(true)
    try {
      const res = await api.upstreamRechargeOptions(provider)
      setRcOptions(res.data)
      const list = res.data.methods ?? []
      if (list.length && !list.some((m) => m.type === rcMethod)) setRcMethod(list[0].type)
    } catch (e) {
      setRcError(e instanceof Error ? e.message : '充值方式加载失败')
    } finally {
      setRcOptsLoading(false)
    }
  }

  const createRechargeOrder = async () => {
    const amount = Number(rcAmount)
    const minAmount = rcOptions?.min_amount || 1
    if (!Number.isFinite(amount) || amount < minAmount) {
      setRcError(`充值金额至少 ${minAmount} 美元`)
      return
    }
    setRcLoading(true)
    setRcError('')
    try {
      const res = await api.upstreamRechargeOrder(amount, rcMethod, rcProvider)
      setRcOrder(res.data)
    } catch (e) {
      setRcError(e instanceof Error ? e.message : '下单失败')
    } finally {
      setRcLoading(false)
    }
  }

  const loadBingshanSession = async () => {
    setBsSessionLoading(true)
    setBsSessionError('')
    try {
      const res = await api.bingshanSession()
      setBsSession(res.data)
    } catch (e) {
      setBsSessionError(e instanceof Error ? e.message : '登录态读取失败')
    } finally {
      setBsSessionLoading(false)
    }
  }

  const openBingshanRecharge = () => {
    setBingshanRechargeOpen(true)
    setBsCode('')
    setBsAuthToken('')
    setBsRefreshToken('')
    setBsRedeemError('')
    setBsRedeemMessage('')
    setBsSessionError('')
    void loadBingshanSession()
  }

  const saveBingshanSession = async () => {
    if (!bsAuthToken.trim()) {
      setBsSessionError('请粘贴 auth_token')
      return
    }
    setBsSaving(true)
    setBsSessionError('')
    try {
      const res = await api.saveBingshanSession(bsAuthToken.trim(), bsRefreshToken.trim())
      setBsSession(res.data)
      setBsAuthToken('')
      setBsRefreshToken('')
      toast('success', 'Bingshan 登录态已保存')
    } catch (e) {
      setBsSessionError(e instanceof Error ? e.message : '登录态保存失败')
    } finally {
      setBsSaving(false)
    }
  }

  const refreshBingshanSession = async () => {
    setBsRefreshing(true)
    setBsSessionError('')
    try {
      const res = await api.refreshBingshanSession()
      setBsSession(res.data)
      toast('success', 'Bingshan 登录态已刷新')
    } catch (e) {
      setBsSessionError(e instanceof Error ? e.message : '登录态刷新失败')
    } finally {
      setBsRefreshing(false)
    }
  }

  const redeemBingshanCode = async () => {
    if (!bsCode.trim()) {
      setBsRedeemError('请输入兑换码')
      return
    }
    setBsRedeeming(true)
    setBsRedeemError('')
    setBsRedeemMessage('')
    try {
      const res = await api.redeemBingshan(bsCode.trim())
      setBsRedeemMessage(`兑换成功，当前余额 $${res.data.balance.toFixed(2)}`)
      setBsCode('')
      toast('success', 'Bingshan 兑换成功')
      void loadBalances(true)
    } catch (e) {
      setBsRedeemError(e instanceof Error ? e.message : '兑换失败')
    } finally {
      setBsRedeeming(false)
    }
  }

  const runSite = async () => {
    setSiteTesting(true)
    try {
      setSite(await api.testSite())
    } catch (e) {
      toast('error', e instanceof Error ? e.message : '站点检测失败')
    } finally {
      setSiteTesting(false)
    }
  }

  const runBrowser = async () => {
    setBrowserTesting(true)
    try {
      setBrowser(await browserProbe())
    } finally {
      setBrowserTesting(false)
    }
  }

  const runOne = async (id: number) => {
    setProbes((p) => ({ ...p, [id]: { ...(p[id] ?? ({} as Probe)), id, name: p[id]?.name ?? '', base_url: '', ok: false, latency_ms: 0, testing: true } }))
    try {
      const r = await api.testChannel(id)
      setProbes((p) => ({ ...p, [id]: { ...r, testing: false } }))
    } catch (e) {
      setProbes((p) => ({
        ...p,
        [id]: { ...(p[id] ?? ({} as Probe)), id, name: p[id]?.name ?? '', base_url: '', ok: false, latency_ms: 0, testing: false, error: e instanceof Error ? e.message : '测试失败' },
      }))
    }
  }

  const runAll = async () => {
    setBatching(true)
    cancelRef.current = false
    const list = [...channels]
    let i = 0
    // 并发 3 个，避免把上游打出 429
    const workers = Array.from({ length: Math.min(3, list.length) }, async () => {
      while (!cancelRef.current && i < list.length) {
        const ch = list[i++]
        await runOne(ch.id)
      }
    })
    await Promise.all(workers)
    setBatching(false)
    toast('success', '全部渠道测试完成')
  }

  const rows = useMemo(() => {
    const out: (Probe & { type?: string; modelCount?: number })[] = []
    for (const ch of channels) {
      const p = probes[ch.id]
      out.push({
        id: ch.id,
        name: ch.name,
        base_url: p?.base_url || ch.base_url,
        ok: p?.ok ?? false,
        status: p?.status,
        latency_ms: p?.latency_ms ?? 0,
        models: p?.models,
        sample: p?.sample,
        error: p?.error,
        testing: p?.testing,
        type: ch.type,
        modelCount: ch.models?.length ?? 0,
      })
    }
    return out.sort((a, b) => {
      if (a.testing !== b.testing) return a.testing ? -1 : 1
      return a.id - b.id
    })
  }, [channels, probes])

  const okCount = rows.filter((r) => probes[r.id] && !probes[r.id].testing && probes[r.id].ok).length
  const badCount = rows.filter((r) => probes[r.id] && !probes[r.id].testing && !probes[r.id].ok).length
  const browserMedian = browser?.ms.length ? [...browser.ms].sort((a, b) => a - b)[Math.floor(browser.ms.length / 2)] : 0

  return (
    <Workspace>
      <WorkspaceHeader
        index="11"
        title="连通性"
        desc="浏览器、本站、上游三段探测，一眼看出卡在哪一段。"
        stats={[
          { label: '本机→本站', value: browser ? fmtMs(browserMedian) : '—', accent: browser && !browser.ok ? 'rose' : 'strong' },
          { label: '本站→DB', value: site ? fmtMs(site.latency_ms) : '—', accent: site && !site.ok ? 'rose' : 'mint' },
          { label: '上游', value: `${okCount} 正常 / ${badCount} 失败`, accent: badCount ? 'rose' : 'mint' },
        ]}
        actions={
          <>
            <Button size="sm" variant="outline" loading={siteTesting} onClick={() => void runSite()}>
              测本站
            </Button>
            <Button size="sm" variant="outline" loading={browserTesting} onClick={() => void runBrowser()}>
              测本机到本站
            </Button>
            <Button size="sm" loading={batching} onClick={() => void runAll()} disabled={loading || channels.length === 0}>
              {batching ? '测试中…' : '全部上游'}
            </Button>
          </>
        }
      />

      <ListPanel
        className="flex-none"
        title="上游余额"
        count={balances.length ? `${balances.length} 家` : undefined}
        desc="上游账号余额，60 秒缓存；点刷新会重新登录查询。仅管理员可见。"
        actions={
          <Button size="sm" variant="outline" loading={balRefreshing} onClick={() => void loadBalances(true)}>
            刷新
          </Button>
        }
      >
        {balLoading ? (
          <div className="px-3 py-4 text-center text-[12px] text-fog-500">读取中…</div>
        ) : balances.length === 0 ? (
          <div className="px-3 py-4 text-center text-[12px] text-fog-500">暂无数据</div>
        ) : (
          <div className="divide-y divide-ink-700/45">
            {balances.map((b) => {
              const low = !b.error && b.balance < 10
              const warn = !b.error && !low && b.balance < 20
              return (
                <div key={b.name} className="flex items-center gap-2.5 px-3 py-2">
                  <span className={`size-1.5 shrink-0 rounded-full ${b.error ? 'bg-rose-400' : low ? 'bg-rose-400' : warn ? 'bg-amber-400' : 'bg-mint-400'}`} />
                  <div className="min-w-0 flex-1">
                    <div className="flex min-w-0 items-baseline gap-1.5">
                      <span className="whitespace-nowrap text-[13px] font-medium capitalize text-fog-100">{b.name}</span>
                      <span className="truncate font-mono text-[10px] text-fog-600">{b.base.replace(/^https?:\/\//, '')}</span>
                    </div>
                    {b.error ? (
                      <div className="truncate text-[11px] text-rose-300">{b.error}</div>
                    ) : (
                      <div className="text-[10px] text-fog-600">更新于 {relTime(b.updated_at)}</div>
                    )}
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <div className="text-right">
                      {b.error ? (
                        <Badge tone="danger">读取失败</Badge>
                      ) : (
                        <span className={`tnum text-[14px] font-semibold ${low ? 'text-rose-400' : warn ? 'text-amber-300' : 'text-mint-400'}`}>
                          ${b.balance.toFixed(2)}
                        </span>
                      )}
                    </div>
                    {b.provider === 'bingshan' ? (
                      <Button size="sm" variant="outline" onClick={openBingshanRecharge}>
                        充值
                      </Button>
                    ) : (b.provider === 'zhenghui' || b.provider === 'claudex') && (
                      <Button size="sm" variant="outline" onClick={() => void openRecharge(b.provider)}>
                        充值
                      </Button>
                    )}
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </ListPanel>

      <ListPanel
        className="flex-none"
        title="线路丢包"
        count={net.length ? `${net.length} 条` : undefined}
        desc="每 60 秒 20 个 ICMP 包；当前值按最近 10 分钟聚合，单包偶发不计。"
      >
        {net.length === 0 ? (
          <div className="px-3 py-5 text-center text-[12px] text-fog-500">采集启动中，约 1 分钟后出数据</div>
        ) : (
          <div className="divide-y divide-ink-700/45">
            {net.map((s) => {
              const loss = s.recent_loss ?? s.loss
              const tone = loss < 2 ? 'success' : loss < 10 ? 'warn' : 'danger'
              const dot = loss < 2 ? 'bg-mint-400' : loss < 10 ? 'bg-amber-400' : 'bg-rose-400'
              return (
                <div key={s.name} className="flex items-center gap-2.5 px-3 py-2">
                  <span className={`size-1.5 shrink-0 rounded-full ${dot}`} />
                  <div className="min-w-0 flex-1">
                    <div className="flex min-w-0 items-baseline gap-1.5">
                      <span className="whitespace-nowrap text-[13px] font-medium text-fog-100">{s.name}</span>
                      <span className="truncate font-mono text-[10px] text-fog-600">{s.addr}</span>
                    </div>
                    <LossSpark points={s.points} />
                  </div>
                  <div className="shrink-0 text-right">
                    <div className="flex items-center justify-end gap-1.5">
                      <span className="tnum text-[11px] text-fog-500">{Math.round(s.rtt)}ms</span>
                      <Badge tone={tone}>{loss.toFixed(1)}%</Badge>
                    </div>
                    <div className="mt-0.5 text-[10px] text-fog-600">6h 均 {s.avg_loss.toFixed(1)}%</div>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </ListPanel>

      <ListPanel
        className="flex-none"
        title="请求链路"
        count={link ? (link.cooldowns.length ? `${link.cooldowns.length} 条冷却` : '全部正常') : undefined}
        desc="传输与重试策略的实时状态：h2 探活、首包空闲超时、会话粘性、熔断冷却。"
      >
        {!link ? (
          <div className="px-3 py-4 text-center text-[12px] text-fog-500">读取中…</div>
        ) : (
          <div className="divide-y divide-ink-700/45 text-[12px]">
            <LinkRow
              label="会话粘性"
              value={
                link.sticky.hits + link.sticky.misses > 0
                  ? `命中 ${link.sticky.hit_rate}% · ${link.sticky.entries} 条 · TTL ${Math.round(link.sticky.ttl_seconds / 60)} 分`
                  : `暂无请求 · TTL ${Math.round(link.sticky.ttl_seconds / 60)} 分`
              }
            />
            <LinkRow
              label="连接与超时"
              value={`分片渠道 ${link.channels.filter((c) => c.shards > 1).length} 条 · h2 探活 ${link.params.h2_ping_seconds}s · 首包 ${link.params.stream_idle_seconds}s · 排空 ${link.params.drain_seconds}s`}
            />
            <LinkRow
              label="重试策略"
              value={`最多 ${link.params.max_retry} 次重试 · 退避 ${link.params.retry_backoff_ms}ms · 429 按上游 reset 冷却`}
            />
            <LinkRow
              label="熔断状态"
              tone={link.cooldowns.length ? 'warn' : 'ok'}
              value={
                link.cooldowns.length
                  ? link.cooldowns
                      .slice(0, 3)
                      .map((c) => {
                        const ch = link.channels.find((x) => x.channel_id === c.channel_id)
                        return `${ch?.name ?? `#${c.channel_id}`} 剩 ${c.remaining_seconds}s`
                      })
                      .join(' · ')
                  : '全部渠道可用'
              }
            />
          </div>
        )}
      </ListPanel>

      <ListPanel
        className="max-lg:flex-none"
        title="上游渠道探测"
        count={loading ? undefined : `${channels.length} 条`}
        desc="探测请求：GET {base_url}/v1/models，12 秒超时；返回 2xx 视为通，并显示模型数与耗时。"
        actions={
          batching ? (
            <Button size="sm" variant="ghost" onClick={() => (cancelRef.current = true)}>
              停止
            </Button>
          ) : undefined
        }
      >
        {loading ? (
          desktop ? (
            <TableScroller minWidth={820}>
              <TableHead>
                <H>渠道</H>
                <H>Base URL</H>
                <H className="text-right">延迟</H>
                <H className="text-right">模型</H>
                <H>结果</H>
                <H className="text-right">操作</H>
              </TableHead>
              <tbody><SkeletonRows rows={6} cols={6} /></tbody>
            </TableScroller>
          ) : (
            <div className="space-y-2 p-3">
              {Array.from({ length: 4 }).map((_, i) => (
                <Skeleton key={i} className="h-16 w-full" />
              ))}
            </div>
          )
        ) : rows.length === 0 ? (
          <EmptyState title="还没有渠道" desc="先去「渠道」页添加一个上游。" />
        ) : desktop ? (
          <TableScroller minWidth={820}>
            <TableHead>
              <H>渠道</H>
              <H>Base URL</H>
              <H className="text-right">延迟</H>
              <H className="text-right">模型</H>
              <H>结果</H>
              <H className="text-right">操作</H>
            </TableHead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.id} className="border-b border-white/[0.04] transition-colors last:border-0 hover:bg-white/[0.03]">
                  <C>
                    <span className="font-medium text-fog-100">{r.name}</span>
                    <span className="ml-1.5 text-[11px] text-fog-600">#{r.id} {r.type}</span>
                  </C>
                  <C>
                    <span className="font-mono text-[11px] text-fog-500">{r.base_url}</span>
                  </C>
                  <C className="text-right">
                    <span className={`tnum ${r.testing ? 'text-fog-500' : r.ok && r.latency_ms < 800 ? 'text-mint-400' : r.ok ? 'text-amber-400' : 'text-fog-500'}`}>
                      {r.testing ? '测试中…' : probes[r.id] ? fmtMs(r.latency_ms) : '—'}
                    </span>
                  </C>
                  <C className="text-right text-[12px] text-fog-400">
                    {r.models !== undefined ? `${r.models} 个` : r.modelCount ? `${r.modelCount} 个` : '—'}
                  </C>
                  <C>
                    {!probes[r.id] ? (
                      <span className="text-[11px] text-fog-600">未测试</span>
                    ) : (
                      <div className="flex items-center gap-1.5">
                        <Badge tone={tone(r)}>{r.testing ? '测试中' : r.ok ? (r.latency_ms < 800 ? '流畅' : '偏慢') : '失败'}</Badge>
                        {r.status ? <span className="text-[11px] text-fog-500">HTTP {r.status}</span> : null}
                        {r.ok && r.sample ? <span className="truncate font-mono text-[11px] text-fog-600">{r.sample}</span> : null}
                        {r.error && !r.testing ? (
                          <span className="max-w-[280px] truncate text-[11px] text-rose-400/80" title={r.error}>
                            {r.error}
                          </span>
                        ) : null}
                      </div>
                    )}
                  </C>
                  <C className="text-right">
                    <Button size="sm" variant="ghost" loading={r.testing} onClick={() => void runOne(r.id)}>
                      测试
                    </Button>
                  </C>
                </tr>
              ))}
            </tbody>
          </TableScroller>
        ) : (
          <MobileList className="max-lg:max-h-none max-lg:flex-none max-lg:overflow-visible">
            {rows.map((r) => (
              <MobileRow
                key={r.id}
                title={r.name}
                onOpen={() => void runOne(r.id)}
                badge={
                  <Badge tone={tone(r)}>
                    {r.testing ? '测试中' : !probes[r.id] ? '未测' : r.ok ? fmtMs(r.latency_ms) : '失败'}
                  </Badge>
                }
                subtitle={
                  r.error && !r.testing
                    ? r.error
                    : `${r.base_url.replace(/^https?:\/\//, '')} · ${r.models !== undefined ? r.models : r.modelCount || '—'} 模型 · ${r.type}`
                }
              />
            ))}
          </MobileList>
        )}
      </ListPanel>

      <Modal
        open={rechargeOpen}
        onClose={() => setRechargeOpen(false)}
        title={`给 ${rcProvider === 'claudex' ? 'Claudex' : 'zhenghui'} 充值`}
        width="max-w-md"
      >
        {rcOrder ? (
          <div className="space-y-3 p-5 text-center">
            <div className="text-[12px] text-fog-500">
              {rcOrder.payment_type === 'alipay' ? '支付宝' : '微信支付'}扫码支付
            </div>
            <div className="text-3xl font-semibold tabular-nums text-strong">
              ¥{rcOrder.pay_amount.toFixed(2)}
            </div>
            <div className="text-[12px] text-fog-500">
              到账 ${rcOrder.amount.toFixed(2)} · 手续费 {rcOrder.fee_rate}% · 订单号 {rcOrder.out_trade_no}
            </div>
            <div className="text-[11px] text-fog-600">{rcProvider === 'claudex' ? 'Claudex' : 'zhenghui'} 余额充值</div>
            {rcOrder.qr_image ? (
              <img
                src={rcOrder.qr_image}
                alt="充值二维码"
                className="mx-auto size-56 rounded-xl border border-ink-700 bg-white p-2"
              />
            ) : null}
            <div className="text-[12px] text-fog-500">
              有效期至 {rcOrder.expires_at ? new Date(rcOrder.expires_at).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' }) : '—'}
            </div>
            <div className="flex flex-wrap items-center justify-center gap-2 pt-1">
              {(rcOrder.pay_url || rcOrder.qr_text) ? (
                <a
                  href={rcOrder.pay_url || rcOrder.qr_text}
                  target="_blank"
                  rel="noreferrer"
                  className="press inline-flex h-9 items-center rounded-lg border border-ink-600 px-3 text-[13px] text-fog-200 hover:bg-ink-800"
                >
                  打开支付页
                </a>
              ) : null}
              {rcOrder.pay_url || rcOrder.qr_text ? (
                <CopyButton text={rcOrder.pay_url || rcOrder.qr_text} label="复制链接" />
              ) : null}
              <Button size="sm" variant="outline" onClick={() => setRcOrder(null)}>
                重新下单
              </Button>
            </div>
            <div className="pt-1 text-[11px] text-fog-600">扫描/打开支付页完成付款；付款后点余额面板的「刷新」查看新余额。</div>
          </div>
        ) : (
          <div className="space-y-4 p-5">
            {rcOptsLoading ? (
              <div className="py-6 text-center text-[12px] text-fog-500">读取支付方式…</div>
            ) : (
              <>
                <Field
                  label="充值金额（USD）"
                  hint={
                    rcOptions
                      ? `最低 $${rcOptions.min_amount || 1}，按 ${rcProvider === 'claudex' ? 'Claudex' : 'zhenghui'} 结算，手续费 ${rcOptions.fee_rate}%`
                      : undefined
                  }
                >
                  <Input
                    type="number"
                    inputMode="decimal"
                    min={rcOptions?.min_amount || 1}
                    step="1"
                    value={rcAmount}
                    onChange={(e) => setRcAmount(e.target.value)}
                  />
                </Field>
                <Field label="支付方式">
                  <div className="flex gap-2">
                    {(rcOptions?.methods ?? []).map((m) => (
                      <button
                        key={m.type}
                        type="button"
                        onClick={() => setRcMethod(m.type)}
                        className={`press h-10 flex-1 rounded-xl border text-[13px] ${
                          rcMethod === m.type
                            ? 'border-mint-400/70 bg-mint-400/10 text-strong'
                            : 'border-ink-600 bg-white/65 text-fog-300'
                        }`}
                      >
                        {m.label}
                      </button>
                    ))}
                  </div>
                </Field>
                {rcError ? <div className="text-xs text-rose-400">{rcError}</div> : null}
                <Button loading={rcLoading} onClick={() => void createRechargeOrder()} disabled={!rcOptions}>
                  生成充值二维码
                </Button>
                <div className="text-[11px] text-fog-600">
                  生成二维码不会扣款；扫码完成支付后 {rcProvider === 'claudex' ? 'Claudex' : 'zhenghui'} 余额才会增加，订单 30 分钟内有效。
                </div>
              </>
            )}
          </div>
        )}
      </Modal>

      <Modal
        open={bingshanRechargeOpen}
        onClose={() => setBingshanRechargeOpen(false)}
        title="给 Bingshan 主站充值"
        width="max-w-lg"
      >
        <div className="space-y-4 p-5">
          <div className="rounded-xl border border-ink-700/50 bg-ink-900/30 p-3">
            <div className="flex items-center justify-between gap-2">
              <div className="text-[12px] font-medium text-fog-200">Bingshan 网页登录态</div>
              <Button size="sm" variant="outline" loading={bsSessionLoading} onClick={() => void loadBingshanSession()}>
                刷新状态
              </Button>
            </div>
            {bsSessionLoading ? (
              <div className="mt-2 text-[11px] text-fog-500">读取中…</div>
            ) : bsSession?.configured ? (
              <div className="mt-2 space-y-1.5">
                <div className="text-[12px] text-fog-200">
                  {bsSession.email || '已保存'} · 有效期至{' '}
                  {bsSession.expires_at
                    ? new Date(bsSession.expires_at * 1000).toLocaleString('zh-CN', { hour12: false })
                    : '—'}
                </div>
                <div className="text-[11px] text-fog-600">
                  {bsSession.can_refresh ? '已保存 refresh_token，过期后可自动续期' : '缺少 refresh_token，过期后需要重新粘贴'}
                  {bsSession.needs_refresh ? '；当前登录态已过期或即将过期' : ''}
                </div>
                {bsSession.can_refresh ? (
                  <Button size="sm" variant="outline" loading={bsRefreshing} onClick={() => void refreshBingshanSession()}>
                    立即刷新登录态
                  </Button>
                ) : null}
                <div className="text-[11px] text-fog-600">登录态已保存，不需要重复粘贴；只有失效或换账号时才展开下面的更新框。</div>
              </div>
            ) : (
              <div className="mt-2 text-[12px] text-amber-300">还没有保存登录态，请从 Bingshan 网页复制 auth_token 和 refresh_token。</div>
            )}
            {bsSessionError ? <div className="mt-2 text-[11px] text-rose-400">{bsSessionError}</div> : null}
          </div>

          <div className="space-y-2 border-t border-ink-700/45 pt-4">
            <div className="text-[12px] font-medium text-fog-200">兑换充值码</div>
            <Field label="兑换码" hint="从外部充值店铺购买后，直接在这里粘贴兑换">
              <Input value={bsCode} onChange={(e) => setBsCode(e.target.value)} placeholder="粘贴兑换码" />
            </Field>
            {bsRedeemError ? <div className="text-[11px] text-rose-400">{bsRedeemError}</div> : null}
            {bsRedeemMessage ? <div className="text-[11px] text-mint-400">{bsRedeemMessage}</div> : null}
            <Button loading={bsRedeeming} onClick={() => void redeemBingshanCode()} disabled={!bsSession?.configured || bsSessionLoading}>
              兑换到账
            </Button>
          </div>

          <div className="flex flex-wrap items-center gap-2 border-t border-ink-700/45 pt-4">
            <a
              href={BINGSHAN_SHOP_URL}
              target="_blank"
              rel="noreferrer"
              className="press inline-flex h-9 items-center rounded-lg border border-ink-600 px-3 text-[13px] text-fog-200 hover:bg-ink-800"
            >
              打开充值店铺
            </a>
            <a
              href={BINGSHAN_REDEEM_URL}
              target="_blank"
              rel="noreferrer"
              className="press inline-flex h-9 items-center rounded-lg border border-ink-600 px-3 text-[13px] text-fog-200 hover:bg-ink-800"
            >
              打开兑换页
            </a>
            <CopyButton text={BINGSHAN_SHOP_URL} label="复制店铺链接" />
          </div>
          <div className="text-[11px] text-fog-600">
            充值店铺有滑块验证，建议用手机打开。购买后把兑换码贴到上面的输入框即可，不需要打开 Bingshan 站内兑换页。
          </div>
          <details className="border-t border-ink-700/45 pt-4">
            <summary className="cursor-pointer select-none text-[12px] font-medium text-fog-200">更新登录态（登录失效或换账号时展开）</summary>
          <div className="space-y-2">
            <div className="text-[11px] text-fog-600">
              从已登录的 Bingshan 网页 localStorage 复制 auth_token 和 refresh_token，保存后后台会自动续期。
            </div>
            <Field label="auth_token">
              <textarea
                value={bsAuthToken}
                onChange={(e) => setBsAuthToken(e.target.value)}
                rows={3}
                spellCheck={false}
                placeholder="粘贴 auth_token"
                className="field w-full resize-y rounded-xl border border-ink-600 bg-white/65 px-3 py-2 font-mono text-[11px] text-strong placeholder:text-fog-500"
              />
            </Field>
            <Field label="refresh_token">
              <textarea
                value={bsRefreshToken}
                onChange={(e) => setBsRefreshToken(e.target.value)}
                rows={2}
                spellCheck={false}
                placeholder="粘贴 refresh_token"
                className="field w-full resize-y rounded-xl border border-ink-600 bg-white/65 px-3 py-2 font-mono text-[11px] text-strong placeholder:text-fog-500"
              />
            </Field>
            <Button loading={bsSaving} onClick={() => void saveBingshanSession()}>
              保存登录态
            </Button>
          </div>

          </details>
        </div>
      </Modal>
    </Workspace>
  )
}
