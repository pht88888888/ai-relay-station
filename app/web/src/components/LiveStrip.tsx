import { useEffect, useState } from 'react'
import { api, fmtNum, type LiveStats } from '../lib/api'

/**
 * 实时负载条：在途请求、RPM、活跃用户、每分钟峰值 + 60 分钟迷你曲线。
 * 每 5 秒自动刷新；页签不可见时暂停，回来立刻补一次。
 */
/** 实时负载轮询：5 秒一次，页签隐藏时暂停。 */
export function useLive(scope: 'all' | 'me') {
  const [live, setLive] = useState<LiveStats | null>(null)
  const [err, setErr] = useState(false)
  useEffect(() => {
    let alive = true
    const load = async () => {
      if (document.visibilityState === 'hidden') return
      try {
        const d = scope === 'all' ? await api.adminLive() : await api.live({ scope: 'me' })
        if (alive) {
          setLive(d)
          setErr(false)
        }
      } catch {
        if (alive) setErr(true)
      }
    }
    void load()
    const id = window.setInterval(() => void load(), 5000)
    return () => {
      alive = false
      window.clearInterval(id)
    }
  }, [scope])
  return { live, err }
}

/** 内联版：塞进页头一行，不额外占一条横栏。 */
export function LiveInline({ scope }: { scope: 'all' | 'me' }) {
  const { live } = useLive(scope)
  if (!live) {
    return <span className="text-[11px] text-fog-500">实时数据加载中…</span>
  }
  const chip = [
    { label: '在办', value: fmtNum(live.inflight), tone: live.inflight > 0 ? 'bg-[#e4f8ef] text-[#0f8f66]' : 'bg-[#eef1f8] text-[#5b6b8c]' },
    { label: 'RPM', value: fmtNum(live.rpm), tone: 'bg-[#f0eaff] text-[#6a46d6]' },
    { label: '在线用户', value: fmtNum(live.users_5m), tone: 'bg-[#e9eeff] text-[#3d55b8]' },
  ]
  return (
    <span className="flex flex-wrap items-center gap-2">
      {chip.map((c) => (
        <span key={c.label} className="flex items-center gap-1">
          <span className={`rounded-full px-1.5 py-[2px] text-[10px] font-medium ${c.tone}`}>{c.label}</span>
          <b className="tnum text-[12.5px] font-semibold text-strong">{c.value}</b>
        </span>
      ))}
    </span>
  )
}

export function LiveStrip({ scope }: { scope: 'all' | 'me' }) {
  const { live, err } = useLive(scope)
  const series = live?.series ?? []
  const max = Math.max(1, ...series.map((s) => s.requests))
  // 只画最近 30 分钟，够看趋势又不占地方
  const shown = series.slice(-30)

  return (
    <section className="glass-panel flex flex-wrap items-center gap-x-5 gap-y-2 rounded-2xl px-3 py-2">
      <span className="flex items-center gap-1.5 text-[11px] text-fog-500">
        <i className={`relative flex size-2 rounded-full ${live && live.inflight > 0 ? 'bg-mint-400' : 'bg-fog-600'}`}>
          {live && live.inflight > 0 && (
            <i className="absolute inset-0 animate-ping rounded-full bg-mint-400/70" aria-hidden />
          )}
        </i>
        实时
      </span>

      <Metric label="正在处理" value={live ? fmtNum(live.inflight) : '—'} unit="个请求" tone="mint" />
      <Metric
        label="RPM"
        value={live ? fmtNum(live.rpm) : '—'}
        unit="次/分"
        hint={live ? `近 5 分钟均 ${fmtNum(live.rpm_avg5m)} · 峰值 ${fmtNum(live.rpm_peak)}` : undefined}
      />
      {scope === 'all' ? (
        <>
          <Metric label="在线用户" value={live ? fmtNum(live.users_5m) : '—'} unit="近 5 分钟" hint={live ? `此刻在跑 ${live.active_users} 人` : undefined} />
          <Metric label="活跃密钥" value={live ? fmtNum(live.tokens_5m) : '—'} unit="个" />
        </>
      ) : (
        <Metric label="活跃密钥" value={live ? fmtNum(live.tokens_5m) : '—'} unit="个" />
      )}

      <div className="ml-auto flex min-w-0 items-end gap-[2px]" title="最近 30 分钟每分钟完成请求数">
        {shown.map((p, i) => (
          <i
            key={p.t}
            className={`w-[3px] rounded-sm transition-all duration-300 ${
              i === shown.length - 1 ? 'bg-brand-400' : 'bg-brand-500/45'
            }`}
            style={{ height: `${Math.max(2, (p.requests / max) * 22)}px` }}
          />
        ))}
      </div>
      {err && <span className="text-[10.5px] text-rose-400/80">实时数据暂时取不到</span>}
      <span className="hidden text-[10px] text-fog-600 xl:inline">每 5s 自动刷新</span>
    </section>
  )
}

function Metric({
  label,
  value,
  unit,
  hint,
  tone = 'default',
}: {
  label: string
  value: string
  unit?: string
  hint?: string
  tone?: 'default' | 'mint'
}) {
  return (
    <div className="flex min-w-0 items-baseline gap-1.5" title={hint}>
      <span className="text-[11px] text-fog-500">{label}</span>
      <b className={`tnum text-[14px] font-semibold leading-5 ${tone === 'mint' ? 'text-mint-400' : 'text-fog-100'}`}>
        {value}
      </b>
      {unit && <span className="text-[10.5px] text-fog-600">{unit}</span>}
      {hint && <span className="hidden text-[10.5px] text-fog-600 lg:inline">· {hint}</span>}
    </div>
  )
}
