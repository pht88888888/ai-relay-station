import { useEffect, useRef, useState } from 'react'
import { Badge, Button, EmptyState, Skeleton, useToast } from '../../components/ui'
import { ListPanel, Workspace, WorkspaceHeader } from '../../components/WorkspaceList'
import {
  api,
  fmtNum,
  fmtUSD,
  type FinanceOverview,
  type FinanceSite,
  type FinanceUpstream,
} from '../../lib/api'

/** 卡片和明细里金额统一为 USD 文本；大额两位，小额沿用全局四位/自动展开。 */
function money(v: number): string {
  if (Math.abs(v) >= 1) {
    const sign = v < 0 ? '-' : ''
    return sign + '$' + Math.abs(v).toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  }
  return money4(v)
}

function money4(v: number): string {
  const sign = v < 0 ? '-' : ''
  return sign + fmtUSD(Math.abs(v) * 1e6)
}

function fmtTime(ts: number): string {
  if (!ts) return '—'
  return new Date(ts * 1000).toLocaleString('zh-CN', {
    timeZone: 'Asia/Shanghai',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  })
}

function KpiCard({
  label,
  value,
  sub,
  tone = 'default',
  loading,
}: {
  label: string
  value: string
  sub?: string
  tone?: 'default' | 'brand' | 'mint' | 'amber'
  loading?: boolean
}) {
  const toneCls =
    tone === 'brand' ? 'text-brand-400' : tone === 'mint' ? 'text-mint-400' : tone === 'amber' ? 'text-amber-400' : 'text-fog-100'
  return (
    <div className="surface-card flex min-w-0 flex-col gap-1 rounded-xl px-3 py-2.5">
      <span className="text-[11px] uppercase tracking-wide text-fog-500">{label}</span>
      {loading ? (
        <Skeleton className="h-6 w-24" />
      ) : (
        <b className={`tnum text-[18px] font-semibold leading-6 md:text-[22px] md:leading-7 ${toneCls}`}>{value}</b>
      )}
      <span className="line-clamp-2 text-[11px] leading-4 text-fog-500">{sub || '\u00a0'}</span>
    </div>
  )
}

function FinRow({
  label,
  hint,
  value,
  strong,
}: {
  label: string
  hint?: string
  value: string
  strong?: boolean
}) {
  return (
    <div className="flex min-w-0 items-baseline justify-between gap-3">
      <div className="min-w-0 text-[12px] leading-5">
        <span className={strong ? 'font-medium text-fog-200' : 'text-fog-400'}>{label}</span>
        {hint ? <span className="ml-1 text-[11px] text-fog-500">{hint}</span> : null}
      </div>
      <span className={`tnum shrink-0 text-right text-[12px] ${strong ? 'font-semibold text-strong' : 'text-fog-200'}`}>
        {value}
      </span>
    </div>
  )
}

function SiteCard({ site }: { site: FinanceSite }) {
  if (site.error) {
    return (
      <div className="rounded-xl border border-rose-400/25 bg-rose-400/[0.05] px-3 py-3">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[13px] font-semibold text-strong">{site.name}</span>
          <Badge tone="danger">读取失败</Badge>
        </div>
        <div className="mt-2 text-[12px] text-rose-400">{site.error}，本站收入与余额未计入合计。</div>
      </div>
    )
  }
  return (
    <div className="surface-card rounded-xl px-3 py-3">
      <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
        <span className="text-[13px] font-semibold text-strong">{site.name}</span>
        <span className="tnum text-[11px] text-fog-500">
          {fmtNum(site.requests)} 次请求 · {fmtNum(site.user_count)} 个普通用户
        </span>
      </div>
      <div className="mt-2.5 grid grid-cols-2 gap-x-4 gap-y-2 sm:grid-cols-5">
        <div>
          <div className="text-[11px] text-fog-500">今日毛收入</div>
          <div className="tnum text-[13px] font-medium text-fog-100">{money(site.gross_revenue)}</div>
        </div>
        <div>
          <div className="text-[11px] text-fog-500">其中站长自用</div>
          <div className="tnum text-[13px] font-medium text-amber-400">{money(site.boss_revenue)}</div>
        </div>
        <div>
          <div className="text-[11px] text-fog-500">净收入</div>
          <div className="tnum text-[13px] font-medium text-mint-400">{money(site.net_revenue)}</div>
        </div>
        <div>
          <div className="text-[11px] text-fog-500">普通用户余额</div>
          <div className="tnum text-[13px] font-medium text-fog-100">{money4(site.user_balance)}</div>
        </div>
        <div>
          <div className="text-[11px] text-fog-500">管理员余额（不参与卡余额）</div>
          <div className="tnum text-[13px] font-medium text-fog-400">{money4(site.admin_balance)}</div>
        </div>
      </div>
    </div>
  )
}

function upstreamState(u: FinanceUpstream): { tone: 'success' | 'warn' | 'danger'; label: string } {
  if (!u.balance_ok) return { tone: 'danger', label: '余额查询失败' }
  if (!u.cost_ok) return { tone: 'warn', label: '成本查询失败' }
  if (u.balance < 10) return { tone: 'danger', label: '余额偏低' }
  if (u.balance < 20) return { tone: 'warn', label: '余额关注' }
  return { tone: 'success', label: '正常' }
}

function UpstreamCard({ u }: { u: FinanceUpstream }) {
  const state = upstreamState(u)
  return (
    <div className="surface-card rounded-xl px-3 py-3">
      <div className="flex items-center justify-between gap-2">
        <span className="text-[13px] font-semibold text-strong">{u.name}</span>
        <Badge tone={state.tone}>{state.label}</Badge>
      </div>
      <div className="mt-2 grid grid-cols-2 gap-x-4 gap-y-1">
        <div>
          <div className="text-[11px] text-fog-500">账号余额</div>
          <div className="tnum text-[17px] font-semibold leading-6 text-fog-100">
            {u.balance_ok ? money4(u.balance) : '—'}
          </div>
        </div>
        <div>
          <div className="text-[11px] text-fog-500">今日上游成本</div>
          <div className="tnum text-[17px] font-semibold leading-6 text-fog-100">
            {u.cost_ok ? money(u.today_cost) : '—'}
          </div>
        </div>
      </div>
      {u.error ? <div className="mt-2 text-[11px] leading-4 text-rose-400">{u.error}</div> : null}
    </div>
  )
}

function Warnings({ data }: { data: FinanceOverview }) {
  if (data.complete && data.warnings.length === 0) return null
  return (
    <div className="flex shrink-0 items-start gap-2 rounded-2xl border border-amber-400/25 bg-amber-400/[0.07] px-3.5 py-2.5 text-[12px] leading-5 text-amber-300">
      <span className="mt-0.5 grid size-4 shrink-0 place-items-center rounded-full border border-amber-400/50 text-[10px] font-bold">
        !
      </span>
      <div className="min-w-0">
        <div className="font-medium">{data.complete ? '口径提示' : '部分数据未完整，以下结果仅供参考'}</div>
        {data.warnings.length > 0 ? (
          <ul className="mt-1 list-disc space-y-0.5 pl-4 text-[11px] leading-4 text-amber-200/90">
            {data.warnings.map((w, i) => (
              <li key={i}>{w}</li>
            ))}
          </ul>
        ) : null}
        {!data.complete && data.warnings.length === 0 ? (
          <div className="mt-0.5 text-[11px] text-amber-200/90">请稍后刷新；仍不完整时查看上游余额与连通性页面。</div>
        ) : null}
      </div>
    </div>
  )
}

export default function Finance() {
  const toast = useToast()
  const seq = useRef(0)
  const [data, setData] = useState<FinanceOverview | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [loadError, setLoadError] = useState('')

  const load = async (soft = false) => {
    const request = ++seq.current
    if (soft) setRefreshing(true)
    else setLoading(true)
    try {
      const d = await api.financeOverview(undefined, soft)
      if (seq.current !== request) return
      setData(d)
      setLoadError('')
    } catch (e) {
      if (seq.current !== request) return
      const msg = e instanceof Error ? e.message : '财务总览加载失败'
      setLoadError(msg)
      if (!soft) setData(null)
      toast('error', msg)
    } finally {
      if (seq.current === request) {
        setLoading(false)
        setRefreshing(false)
      }
    }
  }

  useEffect(() => {
    void load()
    return () => {
      seq.current++
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const header = (
    <WorkspaceHeader
      index="12"
      title="财务总览"
      desc="新旧两站合并：今日收入、上游成本、站长自用、净利润与用户卡余额。"
      stats={[
        { label: '日期', value: data?.date ?? '加载中' },
        { label: '数据时间', value: data ? fmtTime(data.as_of) : '—', hideOnMobile: true },
        { label: '状态', value: data ? (data.complete ? '完整' : '部分') : '—', accent: data && !data.complete ? 'amber' : 'mint' },
      ]}
      actions={
        <Button size="sm" variant="outline" loading={refreshing} onClick={() => void load(true)}>
          刷新
        </Button>
      }
    />
  )

  const kpis = data ? (
    <>
      <KpiCard
        label="今日净利润"
        value={money(data.net_profit)}
        sub={`净收入 ${money(data.net_revenue)} − 净上游成本 ${money(data.net_cost)}`}
        tone={data.net_profit < 0 ? 'amber' : 'mint'}
      />
      <KpiCard
        label="今日毛利润"
        value={money(data.gross_profit)}
        sub={`毛收入 ${money(data.gross_revenue)} − 上游消耗 ${money(data.gross_cost)}`}
        tone={data.gross_profit < 0 ? 'amber' : 'default'}
      />
      <KpiCard
        label="今日上游消耗"
        value={money(data.gross_cost)}
        sub={`其中站长自用成本 ${money(data.self_cost)}，已从净成本剔除`}
        tone="brand"
      />
      <KpiCard
        label="用户卡余额"
        value={money(data.card_balance)}
        sub={`普通用户余额 ${money(data.user_balance_total)} − 上游余额 ${money(data.upstream_balance_total)}`}
        tone="mint"
      />
    </>
  ) : (
    <>
      <KpiCard label="今日净利润" value="" loading />
      <KpiCard label="今日毛利润" value="" loading />
      <KpiCard label="今日上游消耗" value="" loading />
      <KpiCard label="用户卡余额" value="" loading />
    </>
  )

  return (
    <Workspace className="overflow-y-auto">
      {header}
      {data ? <Warnings data={data} /> : null}

      <div className="grid shrink-0 grid-cols-2 gap-2.5 lg:grid-cols-4">{kpis}</div>

      {data ? (
        <>
          <div className="grid shrink-0 gap-2.5 xl:grid-cols-[1.08fr_0.92fr]">
            <section className="surface-card rounded-2xl px-3.5 py-3">
              <div className="flex items-center justify-between gap-2">
                <h2 className="text-[13px] font-semibold tracking-tight text-strong">今日利润构成</h2>
                <span className="text-[11px] text-fog-500">Asia/Shanghai · USD</span>
              </div>
              <div className="mt-2.5 space-y-1">
                <FinRow label="收入（两站，毛）" hint="含站长自用" value={money(data.gross_revenue)} />
                <FinRow label="减：站长自用收入" hint="user_id=1" value={money(data.boss_revenue)} />
                <FinRow label="净收入" value={money(data.net_revenue)} strong />
                <div className="my-2 border-t border-ink-700/55" />
                <FinRow label="减：三家上游消耗" hint="整账号账单" value={money(data.gross_cost)} />
                <FinRow label="加：站长自用成本" hint="按 key 分摊后剔除" value={money(data.self_cost)} />
                <FinRow label="净上游成本" value={money(data.net_cost)} strong />
              </div>
              <div className="mt-3 rounded-xl border border-mint-400/15 bg-mint-400/[0.05] px-3 py-2.5">
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <span className="text-[12px] font-medium text-fog-300">今日净利润</span>
                  <span className={`tnum text-[22px] font-semibold leading-7 ${data.net_profit < 0 ? 'text-amber-400' : 'text-mint-400'}`}>
                    {money(data.net_profit)}
                  </span>
                </div>
                <div className="mt-1 text-[11px] leading-4 text-fog-500">
                  含自用口径毛利润 {money(data.gross_profit)}；以上金额不含未归入三家的渠道成本。
                </div>
              </div>
            </section>

            <section className="surface-card rounded-2xl px-3.5 py-3">
              <div className="flex items-center justify-between gap-2">
                <h2 className="text-[13px] font-semibold tracking-tight text-strong">用户卡余额</h2>
                <span className="text-[11px] text-fog-500">两站 + 上游</span>
              </div>
              <div className="mt-2 space-y-1">
                <FinRow
                  label="两站账户余额合计"
                  hint="普通用户 + 管理员"
                  value={money4(data.user_balance_total + data.admin_balance_total)}
                />
                <FinRow label="减：管理员余额" hint="role=10，不参与" value={money4(data.admin_balance_total)} />
                <FinRow label="普通用户余额" value={money4(data.user_balance_total)} strong />
                <FinRow label="减：三家上游余额" value={money4(data.upstream_balance_total)} />
              </div>
              <div className="mt-2 flex items-baseline justify-between gap-2 border-t border-ink-700/55 pt-2">
                <span className="text-[12px] font-medium text-fog-300">用户卡余额</span>
                <span className="tnum text-[18px] font-semibold text-mint-400">{money4(data.card_balance)}</span>
              </div>
              <div className="mt-2 text-[11px] leading-4 text-fog-500">
                只计普通用户余额；管理员余额已单列并剔除。负余额用户按实际负数计入。
              </div>
            </section>
          </div>

          <div className="shrink-0">
            <ListPanel title="站点明细" count="2 个站点" desc="管理员余额单独展示，不计入用户卡余额。">
              <div className="grid gap-2.5 p-3 md:grid-cols-2">
                {data.sites.map((site) => (
                  <SiteCard key={site.key} site={site} />
                ))}
              </div>
            </ListPanel>
          </div>

          <div className="shrink-0">
            <ListPanel
              title="三家上游账号"
              count={`${data.upstreams.length} 家`}
              desc="余额与当日账单；与利润报表使用同一整账号口径。"
            >
              <div className="grid gap-2.5 p-3 md:grid-cols-3">
                {data.upstreams.map((u) => (
                  <UpstreamCard key={u.provider} u={u} />
                ))}
              </div>
              <div className="border-t border-ink-700/45 bg-white/[0.02] px-3 py-2 text-[11px] leading-5 text-fog-500">
                三家余额合计 <b className="tnum font-semibold text-fog-300">{money4(data.upstream_balance_total)}</b>
                <span className="mx-1.5 text-fog-600">·</span>
                今日上游成本合计 <b className="tnum font-semibold text-fog-300">{money(data.gross_cost)}</b>
              </div>
            </ListPanel>
          </div>

          <div className="shrink-0 space-y-1 rounded-2xl border border-ink-700/40 px-3.5 py-2.5 text-[11px] leading-5 text-fog-500">
            <div>
              口径：收入为两站 <code className="text-fog-400">logs.cost</code> 合计；净收入和净成本剔除
              <code className="mx-1 text-fog-400">user_id=1</code> 站长自用；上游用量为三家账号整日账单，自用成本按渠道 key 的
              base 用量分摊。
            </div>
            <div>
              用户卡余额 = 两站账户余额（普通用户 + 管理员）− 管理员余额（role=10）− Bingshan 主站、Zhenghui、Claudex
              三家上游余额。上游账单为整账号口径，可能包含共用 key 的其他站点用量，与既有利润报表一致。
            </div>
            <div>
              数据默认读取服务端 15 秒缓存；点击「刷新」会实时查询三家上游。时区 Asia/Shanghai。
            </div>
          </div>
        </>
      ) : loading ? (
        <div className="grid shrink-0 gap-2.5 xl:grid-cols-[1.08fr_0.92fr]">
          <Skeleton className="h-72 w-full rounded-2xl" />
          <Skeleton className="h-72 w-full rounded-2xl" />
        </div>
      ) : (
        <div className="glass-panel flex shrink-0 flex-1 items-center justify-center rounded-2xl">
          <EmptyState
            title="财务总览加载失败"
            desc={loadError ? `${loadError}；请稍后重试。` : '请稍后重试。'}
            action={
              <Button size="sm" variant="outline" onClick={() => void load(true)}>
                重新加载
              </Button>
            }
          />
        </div>
      )}
    </Workspace>
  )
}
