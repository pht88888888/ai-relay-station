import { useEffect, useState, type FormEvent } from 'react'
import { Navigate, useNavigate, useLocation } from 'react-router-dom'
import { api, RequestError } from '../../lib/api'
import { useAuth } from '../../lib/auth'
import { useToast } from '../../components/ui'
import './console-glass.css'

type Tab = 'login' | 'register' | 'reset'

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/

const icon = (d: string, extra?: string) => (
  <svg
    viewBox="0 0 24 24"
    className={`gv-icon ${extra ?? ''}`}
    fill="none"
    stroke="currentColor"
    strokeWidth="1.7"
    strokeLinecap="round"
    strokeLinejoin="round"
    aria-hidden
  >
    <path d={d} />
  </svg>
)

const IconUser = () => (
  <svg viewBox="0 0 24 24" className="gv-input-icon" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" aria-hidden>
    <circle cx="12" cy="8" r="3.4" />
    <path d="M5 19.5c.7-3.3 3.6-5.2 7-5.2s6.3 1.9 7 5.2" />
  </svg>
)

const IconLock = () => (
  <svg viewBox="0 0 24 24" className="gv-input-icon" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" aria-hidden>
    <rect x="5" y="10.5" width="14" height="9.5" rx="2.4" />
    <path d="M8.4 10.5V8a3.6 3.6 0 0 1 7.2 0v2.5M12 14.6v2.2" />
  </svg>
)

const IconMail = () => (
  <svg viewBox="0 0 24 24" className="gv-input-icon" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
    <rect x="3.5" y="5.5" width="17" height="13" rx="2.4" />
    <path d="m4.6 7 6.3 5.2a1.8 1.8 0 0 0 2.2 0L19.4 7" />
  </svg>
)

function Logo() {
  return <img className="gv-logo" src="/logo.webp" alt="" />
}

export default function Login() {
  const { user, setUser, loading } = useAuth()
  const navigate = useNavigate()
  const location = useLocation()
  const from = location.state?.from
  const destination = typeof from === 'string' && /^\/(?![\/\\])/.test(from) ? from : '/'
  const toast = useToast()

  // 旧站弹窗/转站入口会直接带 ?tab=register。
  const initialTab: Tab = new URLSearchParams(location.search).get('tab') === 'register' ? 'register' : 'login'
  const [tab, setTab] = useState<Tab>(initialTab)
  // 站点是否开放注册：关闭时整个注册入口都藏起来，别让人填完表单才吃 403
  const [registerOpen, setRegisterOpen] = useState<boolean | null>(null)
  const [giftQuota, setGiftQuota] = useState(0)
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [confirmPassword, setConfirmPassword] = useState('')
  const [email, setEmail] = useState('')
  const [code, setCode] = useState('')
  const [sendBusy, setSendBusy] = useState(false)
  const [countdown, setCountdown] = useState(0)
  const [showPwd, setShowPwd] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let alive = true
    api
      .site()
      .then((r) => {
        if (!alive) return
        setRegisterOpen(r.site.register_enabled)
        setGiftQuota(r.site.gift_quota ?? 0)
        if (!r.site.register_enabled) setTab((current) => (current === 'register' ? 'login' : current))
      })
      .catch(() => {
        // 读不到配置时按「可注册」处理：真关了后端也会拦，不至于让人无从下手
        if (alive) setRegisterOpen(true)
      })
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    if (countdown <= 0) return
    const timer = window.setTimeout(() => setCountdown((v) => Math.max(0, v - 1)), 1000)
    return () => window.clearTimeout(timer)
  }, [countdown])

  // 已登录直接进控制台
  if (loading) return <div role="status" className="grid min-h-full place-items-center bg-white">正在检查登录状态…</div>
  if (user) return <Navigate to={destination} replace />

  const canRegister = registerOpen === true
  const fieldInvalid = (field: string) => Boolean(error) && error.includes(field)

  const switchTab = (next: Tab) => {
    if (next === tab || busy || sendBusy) return
    setTab(next)
    setShowPwd(false)
    setPassword('')
    setConfirmPassword('')
    setCode('')
    setCountdown(0)
    setError('')
  }

  const sendCode = async () => {
    if (sendBusy || countdown > 0) return
    const mail = email.trim()
    if (!mail) {
      setError('请输入邮箱')
      document.getElementById('gv-email')?.focus()
      return
    }
    if (!EMAIL_RE.test(mail)) {
      setError('邮箱格式不正确')
      document.getElementById('gv-email')?.focus()
      return
    }
    setSendBusy(true)
    setError('')
    try {
      await (tab === 'reset' ? api.sendPasswordResetCode(mail) : api.sendEmailCode(mail))
      setCountdown(60)
      toast('success', tab === 'reset' ? '如果该邮箱已注册，验证码已发送，请查收邮箱' : '验证码已发送，请查收邮箱')
    } catch (err) {
      const msg = err instanceof RequestError ? err.message : '发送失败，请稍后重试'
      setError(msg)
    } finally {
      setSendBusy(false)
    }
  }

  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    if (busy) return

    const name = username.trim()
    const mail = email.trim()

    let invalid = ''
    let focusId = 'gv-password'
    if (tab === 'reset') {
      if (!mail) {
        invalid = '请输入邮箱'
        focusId = 'gv-email'
      } else if (!EMAIL_RE.test(mail)) {
        invalid = '邮箱格式不正确'
        focusId = 'gv-email'
      } else if (!/^\d{6}$/.test(code.trim())) {
        invalid = '请输入 6 位邮箱验证码'
        focusId = 'gv-code'
      } else if (!password) {
        invalid = '请输入新密码'
        focusId = 'gv-password'
      } else if (password.length < 8) {
        invalid = '密码至少 8 位字符'
        focusId = 'gv-password'
      } else if (!confirmPassword) {
        invalid = '请再次输入新密码'
        focusId = 'gv-confirm-password'
      } else if (password !== confirmPassword) {
        invalid = '两次输入的密码不一致'
        focusId = 'gv-confirm-password'
      }
    } else if (!name) {
      invalid = '请输入用户名'
      focusId = 'gv-username'
    } else if (tab === 'register' && (name.length < 3 || name.length > 32)) {
      invalid = '用户名需为 3–32 个字符'
      focusId = 'gv-username'
    } else if (!password) {
      invalid = '请输入密码'
      focusId = 'gv-password'
    } else if (tab === 'register' && password.length < 8) {
      invalid = '密码至少 8 位字符'
      focusId = 'gv-password'
    } else if (tab === 'register' && !mail) {
      invalid = '请输入邮箱'
      focusId = 'gv-email'
    } else if (tab === 'register' && !EMAIL_RE.test(mail)) {
      invalid = '邮箱格式不正确'
      focusId = 'gv-email'
    } else if (tab === 'register' && !/^\d{6}$/.test(code.trim())) {
      invalid = '请输入 6 位邮箱验证码'
      focusId = 'gv-code'
    }

    if (invalid) {
      setError(invalid)
      document.getElementById(focusId)?.focus()
      return
    }

    setBusy(true)
    setError('')
    try {
      if (tab === 'reset') {
        const r = await api.resetPassword(mail, code.trim(), password)
        setTab('login')
        setShowPwd(false)
        setPassword('')
        setConfirmPassword('')
        setCode('')
        setCountdown(0)
        setError('')
        if (r.username) setUsername(r.username)
        toast('success', '密码已修改，请使用新密码登录')
        return
      }
      const r = tab === 'login' ? await api.login(name, password) : await api.register(name, password, mail, code.trim())
      setUser(r.user)
      toast('success', tab === 'login' ? '登录成功' : '注册成功，欢迎加入啾灵')
      navigate(destination, { replace: true })
    } catch (err) {
      const msg = err instanceof RequestError ? err.message : '操作失败，请稍后重试'
      setError(msg)
    } finally {
      setBusy(false)
    }
  }

  return (
    <main className="gv-page">
      <section className="gv-art" aria-label="啾灵 API">
        <div>
          <h1>一个密钥，<br />接入主流大模型</h1>
          <p>兼容 OpenAI 与 Anthropic 接口，按量计费。<br />在控制台查看每次调用的用量、耗时和费用。</p>
        </div>
      </section>
      <div className="gv-form-side">
        <div className="gv-form-card anim-fade-up">
          <div className="gv-brand"><Logo /><strong>啾灵</strong><span>API 控制台</span></div>
            <div className="gv-form-head" id="gv-auth-panel">
              <h2 className="gv-form-title">
                {tab === 'login' ? '欢迎回来' : tab === 'register' ? '创建账号' : '重置密码'}
              </h2>
              <p className="gv-form-sub">
                {tab === 'login'
                  ? '登录后可管理 API 密钥、查看用量与费用。'
                  : tab === 'register'
                    ? giftQuota > 0
                      ? `注册即送 $${(giftQuota / 1e6).toFixed(2)} 额度，可直接创建密钥调用。`
                      : '注册后即可创建密钥开始调用。'
                    : '通过注册邮箱验证后设置新密码。'}
              </p>
            </div>

            <form className="gv-form-body" onInput={() => setError('')} onSubmit={submit} noValidate>
              {tab !== 'reset' && (
                <label className="gv-field" htmlFor="gv-username">
                  <span className="gv-label-row">
                    <span className="gv-label">用户名</span>
                  </span>
                  <span className="gv-input-wrap">
                    <IconUser />
                    <input
                      id="gv-username"
                      className={`gv-input${fieldInvalid('用户名') ? ' gv-input--error' : ''}`}
                      aria-invalid={fieldInvalid('用户名') || undefined}
                      aria-describedby={error ? 'gv-form-error' : undefined}
                      value={username}
                      onChange={(e) => setUsername(e.target.value)}
                      placeholder={tab === 'login' ? '请输入用户名' : '3–32 个字符'}
                      autoComplete="username"
                      autoCapitalize="none"
                      spellCheck={false}
                      maxLength={32}
                      disabled={busy}
                    />
                  </span>
                </label>
              )}

              {tab !== 'login' && (
                <>
                  <label className="gv-field" htmlFor="gv-email">
                    <span className="gv-label-row">
                      <span className="gv-label">邮箱</span>
                      <span className="gv-hint">{tab === 'reset' ? '用于接收重置验证码' : '仅注册时验证，登录不需要邮箱验证码'}</span>
                    </span>
                    <span className="gv-input-wrap">
                      <IconMail />
                      <input
                        id="gv-email"
                        className={`gv-input${fieldInvalid('邮箱') ? ' gv-input--error' : ''}`}
                        aria-invalid={fieldInvalid('邮箱') || undefined}
                        aria-describedby={error ? 'gv-form-error' : undefined}
                        type="email"
                        value={email}
                        onChange={(e) => setEmail(e.target.value)}
                        placeholder="you@example.com"
                        autoComplete="email"
                        autoCapitalize="none"
                        spellCheck={false}
                        disabled={busy}
                      />
                    </span>
                  </label>

                  <label className="gv-field" htmlFor="gv-code">
                    <span className="gv-label-row">
                      <span className="gv-label">邮箱验证码</span>
                      <span className="gv-hint">10 分钟内有效</span>
                    </span>
                    <span className="gv-input-wrap">
                      <IconMail />
                      <input
                        id="gv-code"
                        className={`gv-input gv-input--code${fieldInvalid('验证码') ? ' gv-input--error' : ''}`}
                        aria-invalid={fieldInvalid('验证码') || undefined}
                        aria-describedby={error ? 'gv-form-error' : undefined}
                        inputMode="numeric"
                        value={code}
                        onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
                        placeholder="6 位数字"
                        autoComplete="one-time-code"
                        maxLength={6}
                        disabled={busy}
                      />
                      <button
                        type="button"
                        className="gv-code-btn"
                        onClick={sendCode}
                        disabled={busy || sendBusy || countdown > 0}
                      >
                        {countdown > 0 ? `${countdown}s` : sendBusy ? '发送中…' : '获取验证码'}
                      </button>
                    </span>
                  </label>
                </>
              )}

              <label className="gv-field" htmlFor="gv-password">
                <span className="gv-label-row">
                  <span className="gv-label">{tab === 'reset' ? '新密码' : '密码'}</span>
                  {tab !== 'login' && <span className="gv-hint">至少 8 位字符</span>}
                  {tab === 'login' && (
                    <button type="button" className="gv-forgot" onClick={() => switchTab('reset')}>
                      忘记密码？
                    </button>
                  )}
                </span>
                <span className="gv-input-wrap">
                  <IconLock />
                  <input
                    id="gv-password"
                    className={`gv-input gv-input--trail${fieldInvalid('密码') ? ' gv-input--error' : ''}`}
                    aria-invalid={fieldInvalid('密码') || undefined}
                    aria-describedby={error ? 'gv-form-error' : undefined}
                    type={showPwd ? 'text' : 'password'}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder={tab === 'login' ? '请输入密码' : tab === 'register' ? '设置登录密码' : '设置新密码'}
                    autoComplete={tab === 'login' ? 'current-password' : 'new-password'}
                    disabled={busy}
                  />
                  <button
                    type="button"
                    className="gv-trail-btn"
                    onClick={() => setShowPwd((v) => !v)}
                    aria-label={showPwd ? '隐藏密码' : '显示密码'}
                    title={showPwd ? '隐藏密码' : '显示密码'}
                  >
                    <svg viewBox="0 0 24 24" className="gv-icon" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
                      {showPwd ? (
                        <>
                          <path d="M3 3l18 18" />
                          <path d="M10.6 5.1A10.9 10.9 0 0 1 12 5c5.2 0 9 4.3 9 7 0 1-1 2.4-2.6 3.7M6.4 6.4C4.5 7.7 3 9.5 3 12c0 2.7 3.8 7 9 7 1.9 0 3.5-.6 4.8-1.5" />
                          <path d="M9.9 9.9a3 3 0 0 0 4.2 4.2" />
                        </>
                      ) : (
                        <>
                          <path d="M3 12s3.8-7 9-7 9 7 9 7-3.8 7-9 7-9-7-9-7Z" />
                          <circle cx="12" cy="12" r="3" />
                        </>
                      )}
                    </svg>
                  </button>
                </span>
              </label>

              {tab === 'reset' && (
                <label className="gv-field" htmlFor="gv-confirm-password">
                  <span className="gv-label-row">
                    <span className="gv-label">确认新密码</span>
                  </span>
                  <span className="gv-input-wrap">
                    <IconLock />
                    <input
                      id="gv-confirm-password"
                      className={`gv-input${fieldInvalid('确认新密码') ? ' gv-input--error' : ''}`}
                      aria-invalid={fieldInvalid('确认新密码') || undefined}
                      aria-describedby={error ? 'gv-form-error' : undefined}
                      type={showPwd ? 'text' : 'password'}
                      value={confirmPassword}
                      onChange={(e) => setConfirmPassword(e.target.value)}
                      placeholder="再次输入新密码"
                      autoComplete="new-password"
                      disabled={busy}
                    />
                  </span>
                </label>
              )}

              {error && (
                <div className="gv-error" id="gv-form-error" role="alert" aria-live="assertive">
                  <span className="mt-px shrink-0 font-semibold">!</span>
                  <span>{error}</span>
                </div>
              )}

              <button
                type="submit"
                className="gv-btn"
                disabled={busy}
                aria-busy={busy}
              >
                {busy ? (
                  <>
                    <svg viewBox="0 0 24 24" className="gv-spin" fill="none" aria-hidden>
                      <circle cx="12" cy="12" r="9" stroke="currentColor" strokeOpacity="0.25" strokeWidth="3" />
                      <path d="M21 12a9 9 0 0 0-9-9" stroke="currentColor" strokeWidth="3" strokeLinecap="round" />
                    </svg>
                    {tab === 'login' ? '登录中…' : tab === 'register' ? '注册中…' : '提交中…'}
                  </>
                ) : (
                  <>
                    {tab === 'login' ? '登录' : tab === 'register' ? '注册并登录' : '修改密码'}
                    {icon('M4 12h15m0 0-5-5m5 5-5 5')}
                  </>
                )}
              </button>
            </form>

            <p className="gv-form-note">
              {tab === 'reset' ? (
                <>
                  想起密码了？
                  <button
                    type="button"
                    className="gv-link ml-1" disabled={busy}
                    onClick={() => switchTab('login')}
                  >
                    去登录
                  </button>
                </>
              ) : registerOpen === null ? null : canRegister ? (
                <>
                  {tab === 'login' ? '还没有账号？' : '已经有账号了？'}
                  <button
                    type="button"
                    className="gv-link ml-1" disabled={busy}
                    onClick={() => switchTab(tab === 'login' ? 'register' : 'login')}
                  >
                    {tab === 'login' ? '立即注册' : '去登录'}
                  </button>
                </>
              ) : (
                <span className="gv-closed-note">本站暂未开放自助注册，需要账号请联系管理员开通。</span>
              )}
            </p>
          </div>

          <p className="gv-help">登录遇到问题请联系管理员</p>
        </div>
    </main>
  )
}
