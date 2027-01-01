import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { api, type Dashboard, type PaymentInfo, type TopupOrder, fmtNum, fmtUSD, fmtTime } from '../../lib/api'
import { useAuth } from '../../lib/auth'
import { Button, CopyButton, Field, Input, useToast } from '../../components/ui'
import { Notice } from '../../components/ConsoleHeading'
import { Workspace, WorkspaceHeader } from '../../components/WorkspaceList'

const FOCUS = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/60'

const errMsg = (e: unknown) => (e instanceof Error && e.message ? e.message : '兑换失败，请稍后重试')

const FLOAT_KEYFRAMES = `@keyframes topup-float {
  0% { opacity: 0; transform: translateY(10px) scale(0.92); }
  18% { opacity: 1; transform: translateY(0) scale(1); }
  70% { opacity: 1; }
  100% { opacity: 0; transform: translateY(-54px) scale(1.04); }
}`

/** 数字滚动：target 变化时从当前显示值缓动到新值 */
function useAnimatedNumber(target: number, duration = 950) {
  const [value, setValue] = useState(target)
  const fromRef = useRef(target)
  const shownRef = useRef(target)
  const rafRef = useRef<number | null>(null)

  useEffect(() => {
    const from = fromRef.current
    if (from === target) return
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      fromRef.current = shownRef.current = target
      setValue(target)
      return
    }
    const startAt = performance.now()

    const tick = (now: number) => {
      const p = Math.min(1, (now - startAt) / duration)
      const eased = 1 - Math.pow(1 - p, 3)
      const v = from + (target - from) * eased
      shownRef.current = v
      setValue(v)
      if (p < 1) {
        rafRef.current = requestAnimationFrame(tick)
      } else {
        fromRef.current = target
        shownRef.current = target
        setValue(target)
      }
    }
    rafRef.current = requestAnimationFrame(tick)

    return () => {
      if (rafRef.current !== null) cancelAnimationFrame(rafRef.current)
      // 动画被打断时，从当前显示值继续，避免数字跳变
      fromRef.current = shownRef.current
    }
  }, [target, duration])

  return value
}

interface FloatItem {
  id: number
  text: string
}

const STEPS = [
  '管理员兑换码或旧站余额转站码，本站不公开售卖。',
  '输入兑换码提交，余额即时到账。',
  '按实际 tokens 与分组倍率实时扣费。',
]

interface QrOrder {
  id: string
  code: string
  cents: number
}

interface QrModalProps {
  order: QrOrder
  qrUrl: string
  checking: boolean
  error: string
  onClose: () => void
  onCheck: () => void
  onCopy: () => void
}

function WxpayQrModal({ order, qrUrl, checking, error, onClose, onCheck, onCopy }: QrModalProps) {
  const yuan = (order.cents / 100).toFixed(2)
  return (
    <div
      className="fixed inset-0 z-50 flex items-end justify-center bg-black/45 p-3 backdrop-blur-sm sm:items-center"
      role="dialog"
      aria-modal="true"
      aria-labelledby="wxpay-qr-title"
    >
      <div className="max-h-[92vh] w-full max-w-sm overflow-y-auto rounded-2xl border border-white/70 bg-[#f7f9ff] p-5 shadow-2xl">
        <div className="flex items-start justify-between gap-3">
          <div>
            <div className="text-[10.5px] font-medium uppercase tracking-[0.18em] text-[#5d6f96]">WeChat Pay</div>
            <h2 id="wxpay-qr-title" className="mt-0.5 text-[17px] font-semibold text-[#1a2b55]">
              微信赞赏码支付
            </h2>
          </div>
          <button
            type="button"
            onClick={onClose}
            className={`${FOCUS} press rounded-lg border border-[#cbd7ee] px-2.5 py-1 text-[11px] text-[#5d6f96] hover:bg-white`}
            aria-label="关闭赞赏码支付"
          >
            关闭
          </button>
        </div>

        <div className="mt-4 flex flex-col items-center">
          <img
            src={qrUrl}
            alt="微信赞赏码"
            className="w-52 max-w-full rounded-xl border border-[#dfe7f5] bg-white p-2 shadow-sm"
          />
          <div className="mt-3 text-[12px] text-[#5d6f96]">需支付</div>
          <div className="tnum mt-0.5 text-[28px] font-semibold leading-none text-[#0b7a58]">¥{yuan}</div>
        </div>

        <div className="mt-4 rounded-xl border border-[#3d55b8]/20 bg-[#eaf1ff] px-3 py-3">
          <div className="text-center text-[11px] text-[#51648e]">请在付款页面的「留言」中填写</div>
          <div className="mt-1.5 flex items-center justify-center gap-2">
            <span className="font-mono text-[22px] font-bold tracking-[0.12em] text-[#2c44a4]" data-testid="wxpay-code">
              {order.code}
            </span>
            <button
              type="button"
              onClick={onCopy}
              className={`${FOCUS} press rounded-lg border border-[#3d55b8]/25 bg-white/70 px-2 py-1 text-[11px] font-medium text-[#2c44a4] hover:bg-white`}
            >
              复制编码
            </button>
          </div>
        </div>

        <ol className="mt-3 space-y-1 text-[11px] leading-5 text-[#5d6f96]">
          <li>1. 用微信扫上方赞赏码，手动输入金额 ¥{yuan}。</li>
          <li>
            2. 在「付款留言」中填写编码 <span className="font-mono font-semibold text-[#2c44a4]">{order.code}</span>，不要漏填。
          </li>
          <li>3. 付款后保持此页面打开，系统会自动匹配到账。</li>
        </ol>

        {error ? (
          <Notice tone="danger" className="mt-2">
            {error}
          </Notice>
        ) : null}

        <div className="mt-4 flex gap-2">
          <Button type="button" loading={checking} onClick={onCheck} className="h-11 flex-1">
            {checking ? '查询中…' : '我已支付，刷新'}
          </Button>
          <Button type="button" variant="ghost" onClick={onClose} className="h-11">
            稍后再付
          </Button>
        </div>

        <p className="mt-2 text-center text-[10.5px] leading-4 text-[#7b89a8]">
          手机可长按识别图中二维码，或截图后到微信「扫一扫 → 相册」识别。未填写编码或金额不一致不会自动到账。
        </p>
      </div>
    </div>
  )
}

export default function Topup() {
  const { user, setUser } = useAuth()
  const toast = useToast()

  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [floats, setFloats] = useState<FloatItem[]>([])
  const seq = useRef(0)

  const balance = user?.balance ?? 0
  const shown = useAnimatedNumber(balance)
  const [dash, setDash] = useState<Dashboard | null>(null)
  const [payInfo, setPayInfo] = useState<PaymentInfo | null>(null)
  const [orders, setOrders] = useState<TopupOrder[]>([])
  const [payAmount, setPayAmount] = useState('10')
  const [payMethod, setPayMethod] = useState<'alipay' | 'wxpay'>('alipay')
  const [payBusy, setPayBusy] = useState(false)
  const [payError, setPayError] = useState('')
  const [checkingId, setCheckingId] = useState('')
  const [qrOrder, setQrOrder] = useState<QrOrder | null>(null)
  const [qrChecking, setQrChecking] = useState(false)
  const [qrError, setQrError] = useState('')

  useEffect(() => {
    let alive = true
    api
      .dashboard()
      .then((d) => alive && setDash(d))
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    let alive = true
    api
      .paymentInfo()
      .then((r) => alive && setPayInfo(r))
      .catch(() => {})
    const refresh = () =>
      api
        .listTopups()
        .then((r) => alive && setOrders(r.data))
        .catch(() => {})
    refresh()
    const order = new URLSearchParams(window.location.search).get('order')
    if (order) {
      api
        .checkTopup(order)
        .then((r) => {
          if (r.status !== 'paid') return
          return api.self().then((me) => {
            if (alive) setUser(me.user)
          })
        })
        .catch(() => {})
        .finally(refresh)
    }
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    if (!payInfo?.methods?.length) return
    if (payInfo.methods.includes(payMethod)) return
    const first = payInfo.methods[0]
    if (first === 'alipay' || first === 'wxpay') setPayMethod(first)
  }, [payInfo, payMethod])

  useEffect(() => {
    if (!qrOrder) return
    let alive = true
    const tick = async () => {
      try {
        const r = await api.checkTopup(qrOrder.id)
        if (!alive || r.status !== 'paid') return
        const me = await api.self()
        if (!alive) return
        setUser(me.user)
        setQrOrder(null)
        toast('success', '充值已到账')
        await refreshOrders()
      } catch {
        // 网络抖动时继续轮询；回调入账后会自动刷新。
      }
    }
    const first = window.setTimeout(tick, 1000)
    const timer = window.setInterval(tick, 3000)
    return () => {
      alive = false
      window.clearTimeout(first)
      window.clearInterval(timer)
    }
  }, [qrOrder?.id])

  useEffect(() => {
    if (!qrOrder) return
    const previous = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = previous
    }
  }, [qrOrder])

  const refreshOrders = async () => {
    try {
      const r = await api.listTopups()
      setOrders(r.data)
    } catch {
      /* ignore */
    }
  }

  const pay = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    if (payBusy) return
    const yuan = Number(payAmount)
    if (!Number.isFinite(yuan) || yuan <= 0) {
      setPayError('请输入正确的充值金额')
      return
    }
    const cents = Math.round(yuan * 100)
    if (!payInfo || cents < payInfo.minCents || cents > payInfo.maxCents) {
      setPayError(
        `单笔金额需在 ${(payInfo?.minCents ?? 100) / 100}–${(payInfo?.maxCents ?? 20000) / 100} 元之间`,
      )
      return
    }
    setPayBusy(true)
    setPayError('')
    try {
      if (payMethod === 'wxpay') {
        const r = await api.createWxpayTopup(cents)
        setQrError('')
        setQrOrder({ id: r.id, code: r.code, cents: r.cents })
        setPayBusy(false)
        await refreshOrders()
        return
      }
      const r = await api.createMapayTopup(cents, 'alipay')
      const form = document.createElement('form')
      form.method = 'POST'
      form.action = r.action
      form.style.display = 'none'
      Object.entries(r.fields).forEach(([k, v]) => {
        const input = document.createElement('input')
        input.type = 'hidden'
        input.name = k
        input.value = v
        form.appendChild(input)
      })
      document.body.appendChild(form)
      form.submit()
    } catch (err) {
      setPayError(err instanceof Error ? err.message : '创建订单失败，请稍后重试')
      setPayBusy(false)
    }
  }

  const checkOrder = async (id: string) => {
    if (checkingId) return
    setCheckingId(id)
    try {
      const r = await api.checkTopup(id)
      if (r.status === 'paid') {
        const me = await api.self()
        setUser(me.user)
        toast('success', '充值已到账')
      } else {
        toast('info', r.message ?? '暂未查询到支付结果，请稍后再试')
      }
      await refreshOrders()
    } catch (err) {
      toast('error', err instanceof Error ? err.message : '查单失败，请稍后再试')
    } finally {
      setCheckingId('')
    }
  }

  const openQrOrder = (o: TopupOrder) => {
    if (!o.pay_code) return
    setQrError('')
    setQrOrder({ id: o.id, code: o.pay_code, cents: o.cents })
  }

  const checkQrNow = async () => {
    if (!qrOrder || qrChecking) return
    setQrChecking(true)
    setQrError('')
    try {
      const r = await api.checkTopup(qrOrder.id)
      if (r.status === 'paid') {
        const me = await api.self()
        setUser(me.user)
        setQrOrder(null)
        toast('success', '充值已到账')
        await refreshOrders()
      } else {
        setQrError('暂未匹配到付款，请确认付款留言中的编码和金额')
      }
    } catch (err) {
      setQrError(err instanceof Error ? err.message : '查询失败，请稍后再试')
    } finally {
      setQrChecking(false)
    }
  }

  const copyQrCode = async () => {
    if (!qrOrder) return
    try {
      await navigator.clipboard.writeText(qrOrder.code)
      toast('success', '编码已复制')
    } catch {
      toast('error', '复制失败，请手动选择编码')
    }
  }

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    if (busy) return

    const key = code.trim()
    if (!key) {
      setError('请输入兑换码')
      return
    }

    setBusy(true)
    setError('')
    try {
      const r = await api.redeem(key)
      if (user) setUser({ ...user, balance: r.balance, balance_usd: r.balance_usd })

      const id = ++seq.current
      setFloats((prev) => [...prev, { id, text: '+' + fmtUSD(r.amount) }])
      window.setTimeout(() => setFloats((prev) => prev.filter((f) => f.id !== id)), 1200)

      setCode('')
      toast('success', r.source === 'old_site' ? `旧站余额已转入 ${fmtUSD(r.amount)}，旧站余额已清零` : `兑换成功，已到账 ${fmtUSD(r.amount)}`)
    } catch (err) {
      const msg = errMsg(err)
      setError(msg)
      toast('error', msg)
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <Workspace>
      <style>{FLOAT_KEYFRAMES}</style>

      <h1 className="workspace-heading jl-caption text-xl font-semibold md:text-2xl">充值与兑换</h1>

      <div className="jl-wallet min-h-0 flex-1 overflow-y-auto overscroll-contain pb-1">
        <section className="jl-balance relative overflow-hidden rounded-2xl border border-ink-700 bg-[#edf3ff] px-5 py-5">
          <div className="relative flex flex-wrap items-end justify-between gap-4">
            <div className="min-w-0">
              <div className="text-[10.5px] font-medium uppercase tracking-[0.2em] text-[#5d6f96]">当前余额 · USD</div>
              <div className="mt-1 flex items-baseline gap-1.5">
                <span className="text-[20px] font-medium text-[#0f8f66]">$</span>
                <span aria-live="polite" className="tnum text-[38px] font-semibold leading-none tracking-tight text-[#0b7a58]">
                  {(Math.max(0, shown) / 1e6).toLocaleString('zh-CN', {
                    minimumFractionDigits: 4,
                    maximumFractionDigits: 4,
                  })}
                </span>
              </div>
              <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-[11.5px] text-[#5d6f96]">
                <span>
                  累计消费 <b className="tnum font-semibold text-[#3d55b8]">{fmtUSD(user?.used_balance ?? 0)}</b>
                </span>
                <span>
                  当前分组 <b className="font-semibold text-[#3d55b8]">{user?.group || '默认'}</b>
                </span>
              </div>
            </div>
            <div className="hidden flex-wrap gap-2 md:flex">
              {[
                ['余额不过期', '可用于全部模型'],
                ['按量扣费', '按模型规则结算'],
                ['单独限额', '可为密钥设置额度'],
              ].map(([t, d]) => (
                <div key={t} className="rounded-xl bg-white/70 px-3 py-1.5">
                  <div className="text-[11.5px] font-semibold text-[#2c44a4]">{t}</div>
                  <div className="text-[10.5px] text-[#6b7c9e]">{d}</div>
                </div>
              ))}
            </div>
          </div>

          {floats.map((f) => (
            <div
              key={f.id}
              className="tnum pointer-events-none absolute right-6 top-10 text-lg font-semibold text-[#0b7a58]"
              style={{ animation: 'topup-float 1.2s cubic-bezier(0.16,1,0.3,1) forwards' }}
            >
              {f.text}
            </div>
          ))}
        </section>

        <section className="jl-payment glass-panel mt-3 overflow-hidden rounded-2xl">
          <div className="flex flex-wrap items-start justify-between gap-2 border-b border-ink-700/55 px-4 py-3">
            <div>
              <h2 className="text-[14px] font-semibold text-strong">在线充值</h2>
              <p className="mt-0.5 text-[11px] text-fog-500">支持支付宝 / 微信赞赏码；1 元 = 1 美元额度。微信赞赏码请在付款留言中填写订单短码，系统会自动匹配到账。</p>
            </div>
            <span className="rounded-lg border border-ink-700/70 bg-ink-900/40 px-2 py-0.5 text-[11px] text-fog-400">
              单笔 {payInfo ? `${payInfo.minCents / 100}–${payInfo.maxCents / 100} 元` : '1–200 元'}
            </span>
          </div>
          <div className="px-4 py-4">
            {payInfo && payInfo.enabled ? (
              <form onSubmit={pay} noValidate className="grid gap-3 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] md:items-end">
                <Field label="充值金额（元）" hint="到账额度按 1 元 = 1 美元数字口径">
                  <div className="flex flex-wrap items-center gap-2">
                    <Input
                      value={payAmount}
                      onChange={(e) => {
                        setPayAmount(e.target.value.replace(/[^\d.]/g, ''))
                        if (payError) setPayError('')
                      }}
                      inputMode="decimal"
                      placeholder="10"
                      disabled={payBusy}
                      className="min-h-11 w-28"
                    />
                    {[10, 30, 50, 100].map((v) => (
                      <button
                        key={v}
                        aria-pressed={Number(payAmount) === v}
                        type="button"
                        onClick={() => {
                          setPayAmount(String(v))
                          if (payError) setPayError('')
                        }}
                        disabled={payBusy}
                        className="h-9 rounded-lg border border-ink-700 bg-white/60 px-2.5 text-[11.5px] text-fog-300 hover:bg-white"
                      >
                        {v} 元
                      </button>
                    ))}
                  </div>
                </Field>
                <Field label="支付方式">
                  <div className="flex gap-2">
                    {(payInfo?.methods ?? [])
                      .filter((m): m is 'alipay' | 'wxpay' => m === 'alipay' || m === 'wxpay')
                      .map((m) => (
                        <button
                          key={m}
                          aria-pressed={payMethod === m}
                          type="button"
                          onClick={() => setPayMethod(m)}
                          disabled={payBusy}
                          className={`h-11 flex-1 rounded-lg border px-3 text-[12.5px] font-medium ${
                            payMethod === m
                              ? 'border-[#3d55b8] bg-[#edf3ff] text-[#2c44a4]'
                              : 'border-ink-700 bg-white/60 text-fog-300'
                          }`}
                        >
                          {m === 'alipay' ? '支付宝' : '微信赞赏码'}
                        </button>
                      ))}
                  </div>
                </Field>
                <Button type="submit" loading={payBusy} disabled={payBusy} className="h-11 px-6">
                  {payBusy ? '正在处理…' : payMethod === 'wxpay' ? '生成赞赏码' : '去支付'}
                </Button>
              </form>
            ) : (
              <div className="rounded-xl border border-ink-700/60 bg-white/45 px-3 py-2.5 text-[11.5px] text-fog-500">
                在线充值暂未开放，请使用下方兑换码。
              </div>
            )}
            {payError ? (
              <Notice tone="danger" className="mt-2">
                {payError}
              </Notice>
            ) : null}
          </div>
        </section>

        <div className="jl-exchange mt-3 grid gap-3 lg:grid-cols-[minmax(0,1fr)_minmax(0,340px)]">
          {/* 兑换 */}
          <section className="glass-panel flex flex-col overflow-hidden rounded-2xl">
            <div className="flex flex-wrap items-start justify-between gap-2 border-b border-ink-700/55 px-4 py-3">
              <div>
                <h2 className="text-[14px] font-semibold text-strong">兑换码充值</h2>
                <p className="mt-0.5 text-[11px] text-fog-500">输入管理员发放的兑换码，或旧站余额转站码，确认后立即到账。</p>
              </div>
              <span className="rounded-lg border border-ink-700/70 bg-ink-900/40 px-2 py-0.5 text-[11px] text-fog-400">
                每码仅可使用一次
              </span>
            </div>

            <div className="flex flex-1 flex-col px-4 py-4">
              <form onSubmit={submit} noValidate>
                <Field label="兑换码" hint="管理员兑换码通常为 32 位；旧站转站码以 JLTR 开头，均可直接粘贴">
                  <div className="flex flex-col gap-2 sm:flex-row">
                    <Input
                      value={code}
                      onChange={(e) => {
                        setCode(e.target.value)
                        if (error) setError('')
                      }}
                      placeholder="请输入兑换码"
                      spellCheck={false}
                      autoCapitalize="none"
                      autoComplete="off"
                      disabled={busy}
                      className="min-h-11 sm:flex-1 font-mono text-[13.5px] tracking-wide"
                    />
                    <div className="flex gap-2">
                      <Button
                        type="submit"
                        loading={busy}
                        disabled={busy || !code.trim()}
                        className="h-11 flex-1 px-5 sm:flex-none"
                      >
                        {busy ? '兑换中…' : '立即兑换'}
                      </Button>
                      {code && !busy ? (
                        <Button type="button" variant="ghost" className="h-11" onClick={() => setCode('')}>
                          清空
                        </Button>
                      ) : null}
                    </div>
                  </div>
                </Field>

                {error ? (
                  <Notice tone="danger" className="mt-2">
                    {error}
                  </Notice>
                ) : null}
              </form>

              <div className="mt-4 grid gap-2 border-t border-ink-700/55 pt-3 sm:grid-cols-3">
                {STEPS.map((text, i) => (
                  <div key={i} className="flex items-start gap-2 text-[11px] leading-5 text-fog-400">
                    <span className="mt-0.5 grid size-[17px] shrink-0 place-items-center rounded-full border border-ink-600 bg-white/70 text-[10px] font-semibold text-[#3d55b8]">
                      {i + 1}
                    </span>
                    <span>{text}</span>
                  </div>
                ))}
              </div>

              <div className="mt-4 grid grid-cols-3 gap-2 border-t border-ink-700/55 pt-3">
                {[
                  ['今日请求', dash ? fmtNum(dash.today_requests) : '—'],
                  ['今日消费', dash ? fmtUSD(dash.today_cost, 4) : '—'],
                  ['密钥数量', dash ? fmtNum(dash.token_count) : '—'],
                ].map(([label, value]) => (
                  <div key={label} className="rounded-lg bg-white/55 px-2.5 py-2">
                    <div className="text-[10px] font-medium uppercase tracking-[0.1em] text-fog-500">{label}</div>
                    <div className="tnum mt-0.5 text-[14px] font-semibold text-strong">{value}</div>
                  </div>
                ))}
              </div>

              <div className="mt-3 rounded-xl border border-ink-700/60 bg-white/45 px-3 py-2.5">
                <div className="text-[11px] font-medium text-fog-200">没有兑换码？</div>
                <div className="mt-0.5 text-[11px] leading-5 text-fog-500">
                  可以在上方直接使用支付宝 / 微信赞赏码在线充值，也可以用管理员发放的兑换码。旧站用户可先在旧站生成转站码，再粘贴到这里；到账金额按兑换时旧站剩余余额计算，旧站余额会清零。
                </div>
              </div>

              {user?.is_admin ? (
                <div className="mt-auto flex flex-wrap items-center justify-between gap-2 rounded-xl border border-brand-500/25 bg-brand-500/10 px-3 py-2">
                  <div className="text-[11px] leading-5 text-brand-400">你是管理员，可在「兑换码」页面批量生成。</div>
                  <Link
                    to="/admin/redemptions"
                    className={`${FOCUS} press shrink-0 rounded-lg border border-brand-500/40 px-2.5 py-1 text-[11px] font-medium text-brand-400 transition-colors hover:bg-brand-500/15 hover:text-strong`}
                  >
                    去生成 →
                  </Link>
                </div>
              ) : null}
            </div>
          </section>

          {/* 说明与常见问题：填满右侧，避免大片空白 */}
          <aside className="glass-panel overflow-hidden rounded-2xl">
            <div className="border-b border-ink-700/55 px-4 py-3">
              <h2 className="text-[14px] font-semibold text-strong">充值与计费说明</h2>
              <p className="mt-0.5 text-[11px] text-fog-500">关于余额、扣费与兑换码的常见问题。</p>
            </div>
            <dl className="divide-y divide-ink-700/40">
              {[
                ['余额怎么用？', '余额用于 API 调用，按实际 tokens × 分组倍率实时扣减，用多少扣多少。'],
                ['多久到账？', '支付宝支付成功后自动到账；微信赞赏码付款后系统按留言短码自动匹配（通常几秒内），也可在订单里重新打开赞赏码。兑换码提交后立即到账，右上角余额同步刷新。'],
                ['提示「已被使用」？', '每个兑换码只能使用一次，请向管理员确认是否已发放或已被兑换。'],
                ['可以退款吗？', '暂不支持退款，建议按需小额充值，避免长期沉淀余额。'],
                ['怎么控制不超支？', '在「API 密钥」里给单枚密钥设置额度上限，用满即停，不影响其他密钥。'],
              ].map(([q, a]) => (
                <div key={q} className="px-4 py-2.5">
                  <dt className="text-[12px] font-medium text-fog-200">{q}</dt>
                  <dd className="mt-0.5 text-[11px] leading-5 text-fog-500">{a}</dd>
                </div>
              ))}
            </dl>
            <div className="flex items-center justify-between gap-2 border-t border-ink-700/55 px-4 py-2.5">
              <span className="text-[11px] text-fog-500">需要大额充值或发票？</span>
              <Link
                to="/models"
                className={`${FOCUS} press rounded-lg border border-ink-700/70 px-2.5 py-1 text-[11px] font-medium text-fog-300 transition-colors hover:bg-white/60 hover:text-strong`}
              >
                先看模型价格 →
              </Link>
            </div>
          </aside>
        </div>
            {orders.length > 0 ? (
              <div className="jl-orders glass-panel">
                <h2>最近充值订单</h2>
                <div className="divide-y divide-ink-700/40">
                  {orders.slice(0, 8).map((o) => (
                    <div key={o.id} className="jl-order">
                      <span className="inline-flex min-w-0 items-center gap-1.5">
                        <span className="font-mono text-[10.5px] text-fog-500">{o.id}</span>
                        <CopyButton text={o.id} label="复制" />
                      </span>
                      <span className="font-semibold text-strong">¥{(o.cents / 100).toFixed(2)}</span>
                      <span className="text-fog-500">{o.method === 'wxpay' ? (o.pay_code ? '微信赞赏码' : '微信') : '支付宝'}</span>
                      <span className="text-fog-500">{fmtTime(o.created_at)}</span>
                      {o.status === 'paid' ? (
                        <span className="rounded-md bg-[#0b7a58]/10 px-1.5 py-0.5 text-[10.5px] font-medium text-[#0b7a58]">已到账</span>
                      ) : (
                        <>
                          <span className="rounded-md bg-amber-500/10 px-1.5 py-0.5 text-[10.5px] font-medium text-amber-600">待支付</span>
                          {o.method === 'wxpay' && o.pay_code ? (
                            <button
                              type="button"
                              onClick={() => openQrOrder(o)}
                              className="ml-auto rounded-md border border-ink-700 px-2 py-0.5 text-[10.5px] text-fog-300 hover:bg-white/60"
                            >
                              查看赞赏码
                            </button>
                          ) : (
                            <button
                              type="button"
                              onClick={() => checkOrder(o.id)}
                              disabled={checkingId === o.id}
                              className="ml-auto rounded-md border border-ink-700 px-2 py-0.5 text-[10.5px] text-fog-300 hover:bg-white/60"
                            >
                              {checkingId === o.id ? '查询中…' : '我已支付，查单'}
                            </button>
                          )}
                        </>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            ) : null}

      </div>
    </Workspace>
      {qrOrder ? (
        <WxpayQrModal
          order={qrOrder}
          qrUrl={payInfo?.wxpayQr || '/pay/wechat-appreciation.png'}
          checking={qrChecking}
          error={qrError}
          onClose={() => {
            setQrOrder(null)
            setQrError('')
          }}
          onCheck={checkQrNow}
          onCopy={copyQrCode}
        />
      ) : null}
    </>
  )
}
