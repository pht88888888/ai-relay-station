import { Navigate, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom'
import { PageBoundary, PageLoading } from '../components/PageBoundary'
import { Suspense, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { useAuth } from '../lib/auth'
import { useWallpaper } from '../lib/appearance'
import { fmtUSD } from '../lib/api'
import { Button, Modal, Spinner, useToast } from '../components/ui'
import { AnnouncementBell, AnnouncementSheet } from '../components/Announcements'
import { AnnouncementProvider, onOpenAnnouncements } from '../lib/announcements'

import { Icon, NAV } from './navigation'
import QuickJump from './QuickJump'
import './shell.css'

function AppearanceDialog({ open, close, mobile }: { open: boolean; close: () => void; mobile: boolean }) {
  const { mode, setMode, custom, url, save } = useWallpaper()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const picker = useRef<HTMLInputElement>(null)
  const toast = useToast()
  useEffect(() => { if (open) setError('') }, [open])

  async function setWallpaper(file?: File) {
    setBusy(true)
    setError('')
    try {
      await save(file)
      toast('success', file ? '背景图片已更换' : '已恢复默认壁纸')
    } catch (err) {
      setError(err instanceof Error ? err.message : '设置背景失败，请重试')
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title="外观设置" sheet={mobile} open={open} onClose={() => { if (!busy) close() }}>
      <div className="mb-4 grid grid-cols-2 gap-2" role="group" aria-label="控制台背景">
        {(['plain', 'wallpaper'] as const).map(value => (
          <Button key={value} variant={mode === value ? 'primary' : 'outline'} aria-pressed={mode === value}
            onClick={() => setMode(value)}>{value === 'plain' ? '简洁模式' : '壁纸模式'}</Button>
        ))}
      </div>
      <div
        className="relative flex min-h-28 items-end overflow-hidden rounded-xl border border-white/90 bg-[linear-gradient(130deg,#c0d1ff,#e9ddfb_60%,#cceae5)] bg-cover bg-center p-3"
        style={{ backgroundImage: url ? `url("${url}")` : 'var(--site-wallpaper)' }}
      >
        <span className="inline-flex items-center gap-2 rounded-lg bg-white/85 px-2.5 py-1.5 text-xs font-semibold text-strong"><Icon name="image" className="size-4" />{custom ? '自定义壁纸' : '默认壁纸'}</span>
      </div>
      <p className="mt-4 text-sm leading-relaxed text-fog-400">简洁模式使用浅色背景。壁纸模式会保留图片，并为文字和图表加上浅色衬底。</p>
      <div className="mt-4 flex flex-wrap gap-2">
        <input ref={picker} type="file" className="hidden" accept="image/jpeg,image/png,image/webp,image/avif" onChange={(e) => {
          const file = e.currentTarget.files?.[0]
          e.currentTarget.value = ''
          if (file) void setWallpaper(file)
        }} />
        <Button type="button" loading={busy} onClick={() => picker.current?.click()}>选择图片</Button>
        {custom && <Button type="button" variant="outline" disabled={busy} onClick={() => void setWallpaper()}>恢复默认</Button>}
      </div>
      <p className="mt-3 text-xs text-fog-500">支持 JPG、PNG、WebP、AVIF（最大 10 MB）。图片仅保存在当前浏览器，不会上传。</p>
      {error && <p role="alert" className="mt-3 text-sm text-rose-400">{error}</p>}
    </Modal>
  )
}

const mobileQuery = window.matchMedia('(max-width: 767.98px)')
function subscribeMobile(notify: () => void) {
  mobileQuery.addEventListener('change', notify)
  return () => mobileQuery.removeEventListener('change', notify)
}

const mobileTabPaths: Partial<Record<Parameters<typeof Icon>[0]['name'], string>> = {
  dashboard: 'M3 10 12 3l9 7v10a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1ZM9 21v-9h6v9',
  key: 'M21.5 8a6 6 0 0 1-7.9 5.7L11 16.3H8.6v2.4H6.2V21H2.5v-3.8L10 9.7A6 6 0 1 1 21.5 8ZM17 7h.1',
  chart: 'M3 21v-8h6v8H3Zm6 0V8h6v13H9Zm6 0V3h6v18h-6Z',
  wallet: 'M4 5h16a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2ZM2 10h20m-6 6h2',
}

const mobileTabs = [
  { ...NAV[0].items[0], label: '总览' },
  { ...NAV[1].items[0], label: '密钥' },
  { ...NAV[1].items[1], label: '用量' },
  { ...NAV[1].items[2], label: '钱包' },
]

export default function AppLayout() {
  const { user, loading, logout } = useAuth()
  const mobile = useSyncExternalStore(subscribeMobile, () => mobileQuery.matches)
  const [jump, setJump] = useState(false)
  const [compact, setCompact] = useState(() => {
    try { return localStorage.getItem('jiuling-nav') === 'compact' } catch { return false }
  })
  const [more, setMore] = useState(false)
  const [appearance, setAppearance] = useState(false)
  const [inbox, setInbox] = useState(false)
  const toast = useToast()
  const [leaving, setLeaving] = useState(false)
  const moreButton = useRef<HTMLButtonElement>(null)
  const nav = useNavigate()
  const loc = useLocation()

  useEffect(() => { setMore(false) }, [loc.pathname, mobile])
  useEffect(() => onOpenAnnouncements(() => { setMore(false); setInbox(true) }), [])

  useEffect(() => {
    if (!user) return
    function shortcut(event: KeyboardEvent) {
      if (event.isComposing || !(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 'k') return
      if (document.querySelector('[role="dialog"]')) return
      event.preventDefault()
      setJump(true)
    }
    window.addEventListener('keydown', shortcut)
    return () => window.removeEventListener('keydown', shortcut)
  }, [user])
  useEffect(() => {
    const page = NAV.flatMap(section => section.items).find(item => item.to === loc.pathname)
    document.title = page ? page.label + (loc.pathname.startsWith('/admin/') ? ' · 站点管理' : '') + ' · 啾灵' : '啾灵 · 控制台'
    return () => { document.title = '啾灵 · 控制台' }
  }, [loc.pathname])
  if (loading) {
    return <div className="grid min-h-full place-items-center"><div role="status" className="glass-panel flex items-center gap-3 rounded-2xl px-5 py-3 text-sm text-brand-400"><Spinner /> 正在载入控制台</div></div>
  }
  if (!user) return <Navigate to="/login" state={{ from: loc.pathname + loc.search + loc.hash }} replace />

  const name = user.display_name || user.username
  const admin = user.is_admin
  const current = NAV.flatMap((section) => section.items).find((item) => item.to === loc.pathname)
  const isAdminRoute = loc.pathname.startsWith('/admin/')
  const initials = Array.from(name)[0]?.toUpperCase()

  async function signOut() {
    setLeaving(true)
    try { await logout(); nav('/login', { replace: true }) }
    catch { toast('error', '退出失败，请检查网络后重试。') }
    finally { setLeaving(false) }
  }

  const openAppearance = () => { setMore(false); setAppearance(true) }
  const appearanceButton = <button type="button" className="press flex h-10 shrink-0 items-center gap-2 rounded-xl px-2.5 text-sm font-medium text-fog-400 hover:bg-white/85 hover:text-brand-400" onClick={openAppearance} aria-label="外观设置" title="外观设置"><Icon name="image" /><span className="hidden lg:inline">外观</span></button>
  const bellButton = <AnnouncementBell onOpen={() => { setMore(false); setInbox(true) }} />
  const avatar = <span aria-hidden="true" className="grid size-9 shrink-0 place-items-center rounded-xl bg-linear-to-br from-[#e0eaff] to-[#ece2fa] text-[13px] font-bold text-brand-400">{initials}</span>
  const searchButton = <button className="jump-trigger press" aria-haspopup="dialog" aria-label="快速跳转" onClick={() => setJump(true)}>
    <svg aria-hidden="true" viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="1.8">
      <circle cx="11" cy="11" r="6.5" /><path d="M16 16l4 4" strokeLinecap="round" />
    </svg>
    <span>快速跳转</span><kbd>{/Mac/.test(navigator.platform) ? '⌘ K' : 'Ctrl K'}</kbd>
  </button>
  const workspace = <div key={loc.pathname} className="relay-route anim-fade-up" data-view={loc.pathname}><PageBoundary><Suspense fallback={<PageLoading />}><Outlet /></Suspense></PageBoundary></div>

  return <AnnouncementProvider enabled>
    {mobile ? (
      <div className="relay-mobile-shell" inert={more}>
        <main className="relay-workspace" id="console-content" tabIndex={-1}>{workspace}</main>
        <nav aria-label="移动端主导航" className="relay-mobile-tabs">
          {mobileTabs.map((item) => (
            <NavLink end={item.to === '/'} key={item.to} to={item.to} className="relay-mobile-tab press">
              <span className="relay-tab-icon">
                {mobileTabPaths[item.icon] ? (
                  <svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeLinecap="round" strokeLinejoin="round">
                    <path d={mobileTabPaths[item.icon]} />
                  </svg>
                ) : <Icon name={item.icon} className="size-5" />}
              </span>
              <span>{item.label}</span>
            </NavLink>
          ))}
          <button ref={moreButton} type="button" className="relay-mobile-tab press" data-current={!mobileTabs.some(item => item.to === loc.pathname) || undefined} aria-haspopup="dialog" aria-expanded={more} onClick={() => setMore(true)}>
            <span className="relay-tab-icon"><Icon name="more" className="size-5" /></span><span>更多</span>
          </button>
        </nav>
      </div>
    ) : (
      <div className="relay-desktop-shell" data-compact={compact}>
        <a href="#console-content" className="skip-content">跳到内容</a>
        <aside className="relay-sidebar glass-panel">
          <div className="shell-brand">
            <img src="/logo.webp" alt="" className="size-9 shrink-0 rounded-full object-cover" />
            <div className="nav-label leading-tight"><div className="text-[14px] font-bold text-strong">啾灵</div><div className="mt-0.5 text-[9px] font-semibold tracking-[.15em] text-fog-500">API CONSOLE</div></div>
          </div>
          <nav aria-label="控制台导航" className="min-h-0 flex-1 overflow-y-auto px-2 pb-2">
            {NAV.filter((section) => !section.adminOnly || admin).map((section) => (
              <div
                key={section.group}
                className={`mb-2.5 last:mb-0${section.adminOnly ? ' mt-3 border-t border-ink-600/70 pt-2.5' : ''}`}
              >
                <div className={`nav-label flex items-center gap-1.5 px-2.5 pb-1 text-[10.5px] font-semibold tracking-wide ${section.adminOnly ? 'text-fog-400' : 'text-fog-500'}`}>
                  {section.group}
                  {section.adminOnly && (
                    <span className="rounded bg-brand-500/12 px-1 py-px text-[9px] font-semibold text-brand-400">管理</span>
                  )}
                </div>
                <div className="nav-links">
                  {section.items.map((item) => (
                    <NavLink key={item.to} to={item.to} end={item.to === '/'} title={section.group + ' · ' + item.label} aria-label={item.label} className="relay-sidebar-link press">
                      <Icon name={item.icon} className="size-[18px] shrink-0" /><span className="nav-label">{item.label}</span>
                    </NavLink>
                  ))}
                </div>
              </div>
            ))}
          </nav>
          <div className="nav-profile flex shrink-0 items-center gap-2 border-t border-ink-700 bg-white/40 p-2.5">
            {avatar}<div className="min-w-0 flex-1"><div className="truncate text-xs font-semibold text-strong" title={name}>{name}</div><div className={`mt-0.5 text-[10.5px] font-medium ${admin ? 'text-brand-400' : 'text-fog-400'}`}>{admin ? '管理员' : '普通用户'}</div></div>
            <button type="button" onClick={() => void signOut()} disabled={leaving} aria-busy={leaving} className="press grid size-8 shrink-0 place-items-center rounded-lg text-fog-400 hover:bg-rose-400/10 hover:text-rose-400 disabled:opacity-50" title="退出登录" aria-label="退出登录">{leaving ? <Spinner /> : <Icon name="logout" />}</button>
          </div>
        </aside>
        <div className="shell-body">
          <header className="shell-header">
            <button className="nav-collapse press" aria-label={compact ? '展开侧栏' : '收起侧栏'} aria-expanded={!compact}
              onClick={() => {
                setCompact(!compact)
                try { localStorage.setItem('jiuling-nav', compact ? 'full' : 'compact') } catch { /* 仅本次生效 */ }
              }}><Icon name="chevron" className="size-4" /></button>
            <div className="flex min-w-0 items-center gap-2 text-xs"><span className="text-fog-500">{isAdminRoute ? '站点管理' : '控制台'}</span><Icon name="chevron" className="size-3 text-fog-500" /><span className="truncate font-semibold text-strong">{current?.label ?? '啾灵'}</span></div>
            <div className="ml-auto flex shrink-0 items-center gap-1.5">{searchButton}{bellButton}{appearanceButton}<NavLink to="/topup" className="press flex h-7 items-center gap-1.5 rounded-lg border border-mint-400/12 bg-[#e9f6f1]/90 px-2 text-xs font-semibold text-mint-400 hover:bg-[#dff2ea]" aria-label={`账户余额 ${fmtUSD(user.balance)}，充值与兑换`}><Icon name="wallet" className="size-3.5" /><span className="tnum">{fmtUSD(user.balance)}</span></NavLink></div>
          </header>
          <main className="relay-workspace" id="console-content" tabIndex={-1}>{workspace}</main>
        </div>
      </div>
    )}
    {mobile && <Modal title="更多" sheet open={more} onClose={() => { setMore(false); requestAnimationFrame(() => moreButton.current?.focus()) }}>
      <div className="mb-3 flex items-center gap-2.5 rounded-xl border border-ink-700 bg-white/75 p-2.5">
        {avatar}<div className="min-w-0 flex-1"><div className="truncate text-sm font-semibold">{name}</div><div className="mt-0.5 text-xs text-fog-500">{admin ? '管理员' : '普通用户'} · {user.group || '默认分组'}</div></div>
      </div>
      <div className="jl-shortcuts">
          <button type="button" className="relay-sheet-row press flex-1" onClick={() => { setMore(false); setJump(true) }}>
            <Icon name="route" />快速跳转
          </button>
          {bellButton}
      </div>
      <nav aria-label="我的账户" className="relay-sheet-list mb-3">
        {[NAV[0].items[1], NAV[1].items[3]].map(item => (
          <NavLink key={item.to} to={item.to} onClick={() => setMore(false)} className="relay-sheet-row press">
            <Icon name={item.icon} /><span>{item.label}</span><Icon name="chevron" className="ml-auto size-4 text-fog-500" />
          </NavLink>
        ))}
      </nav>
      {admin && <>
        <p className="mb-1.5 px-1 text-xs font-semibold text-fog-500">站点管理</p>
        <nav aria-label="站点管理" className="relay-sheet-list jl-admin-links mb-3">
          {NAV[2].items.map((item) => <NavLink key={item.to} to={item.to} onClick={() => setMore(false)} className="relay-sheet-row press"><Icon name={item.icon} /><span>{item.label}</span><Icon name="chevron" className="ml-auto size-4 text-fog-500" /></NavLink>)}
        </nav>
      </>}
      <div className="relay-sheet-list">
        <button type="button" onClick={openAppearance} className="relay-sheet-row press"><Icon name="image" /><span>外观设置</span><Icon name="chevron" className="ml-auto size-4 text-fog-500" /></button>
        <button type="button" disabled={leaving} aria-busy={leaving} onClick={() => void signOut()} className="relay-sheet-row press text-rose-400">{leaving ? <Spinner /> : <Icon name="logout" />}<span>退出登录</span></button>
      </div>
    </Modal>}
    {jump && <QuickJump admin={!!admin} mobile={mobile} close={() => setJump(false)} />}
    <AppearanceDialog open={appearance} close={() => setAppearance(false)} mobile={mobile} />
    <AnnouncementSheet open={inbox} onClose={() => setInbox(false)} sheet={mobile} />
  </AnnouncementProvider>
}
