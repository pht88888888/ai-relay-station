import { useEffect, useRef, useState } from 'react'
import { fmtUSD, type Group, type Token } from '../../lib/api'
import { useAuth } from '../../lib/auth'
import { Button, EmptyState, Skeleton, useToast } from '../../components/ui'
import { Pager, type usePagedList } from '../../components/WorkspaceList'
import './mobile-tokens.css'

type Status = 'all' | 'on' | 'off'
type Props = {
  pager: ReturnType<typeof usePagedList<Token>>
  groups: Group[]
  total: number
  enabled: number
  loading: boolean
  refreshing: boolean
  failed: boolean
  query: string
  status: Status
  onFilter: (query: string, status: Status) => void
  onCreate: () => void
  onRefresh: () => void
  onDetails: (token: Token) => void
}

const paths = {
  plus: 'M12 4v16M4 12h16',
  refresh: 'M21 4v6h-6M3 20v-6h6M20.5 10A8.8 8.8 0 0 0 4 8m-.5 6A8.8 8.8 0 0 0 20 16',
  search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0ZM16 16l5 5',
  eye: 'M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Zm13 0a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z',
  hide: 'M3 3l18 18M9 5.5A10 10 0 0 1 12 5c6.5 0 10 7 10 7a19 19 0 0 1-3 4M6 7a18 18 0 0 0-4 5s3.5 7 10 7a10 10 0 0 0 4-1M10 10a3 3 0 0 0 4 4',
  copy: 'M6 15H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v1M11 9h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-8a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2Z',
  clock: 'M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 0 1 19 0ZM12 6.5V12h4',
  more: 'M4 12h.01M12 12h.01M20 12h.01',
}

function Glyph({ name }: { name: keyof typeof paths }) {
  return (
    <svg aria-hidden="true" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth={name === 'more' ? 4 : 1.9} strokeLinecap="round" strokeLinejoin="round">
      <path d={paths[name]} />
    </svg>
  )
}

function TokenCard({ token: t, group, onDetails }: {
  token: Token
  group?: Group
  onDetails: Props['onDetails']
}) {
  const toast = useToast()
  const [revealed, setRevealed] = useState(false)
  useEffect(() => {
    if (!revealed) return
    const hide = () => setRevealed(false)
    const timer = window.setTimeout(hide, 15000)
    document.addEventListener('visibilitychange', hide)
    return () => {
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', hide)
    }
  }, [revealed])

  async function copy() {
    try {
      await navigator.clipboard.writeText(t.key)
      toast('success', '密钥已复制到剪贴板')
    } catch {
      toast('error', '复制失败，请展开密钥后长按复制')
    }
  }

  const name = t.name || '未命名密钥'
  const groupLabel = t.group ? group?.display_name || t.group : '跟随账户'
  const tags = groupLabel.split('·').map(x => x.trim()).filter(Boolean)
  const models = (t.model_limits || '').split(',').map(x => x.trim()).filter(Boolean)
  if (models.length) tags.push(models.length + ' 个模型')
  if (group && Number.isFinite(group.ratio) && group.ratio > 0 && !/\d\s*[x×倍]/i.test(groupLabel)) {
    tags.push(group.ratio + 'x 倍率')
  }

  return (
    <article className="tk-card">
      <div className="tk-title">
        <h3>{name}</h3>
        <span className="tk-pill" data-enabled={t.status === 1}>{t.status === 1 ? '启用中' : '已禁用'}</span>
        <button type="button" aria-label={name + ' 更多操作'} onClick={() => onDetails(t)}><Glyph name="more" /></button>
      </div>
      <div className="tk-key">
        <code>{revealed && t.key ? t.key : t.masked?.replace(/\*+/g, '••••') || '—'}</code>
        {t.key && <>
          <button type="button" aria-label={revealed ? '隐藏密钥' : '查看密钥'} aria-pressed={revealed}
            onClick={() => setRevealed(!revealed)}><Glyph name={revealed ? 'hide' : 'eye'} /></button>
          <button type="button" aria-label="复制密钥" onClick={copy}><Glyph name="copy" /></button>
        </>}
      </div>
      <div className="tk-quota tnum">
        <span><Glyph name="clock" />{t.unlimited ? '额度: 无限' : '剩余: ' + fmtUSD(Math.max(0, t.remain), 4)}</span>
        <span>已用: {fmtUSD(t.used_quota, 4)}</span>
      </div>
      <div className="tk-tags">{tags.map((tag, i) => <span key={i}>{tag}</span>)}</div>
    </article>
  )
}

export function MobileTokens({
  pager, groups, total, enabled, loading, refreshing, failed,
  query, status, onFilter, onCreate, onRefresh, onDetails,
}: Props) {
  const { user } = useAuth()
  const list = useRef<HTMLDivElement>(null)
  const filtering = !!query.trim() || status !== 'all'
  const filters = [['all', '全部 ' + total], ['on', '启用'], ['off', '已禁用']] as const
  useEffect(() => {
    if (list.current) list.current.scrollTop = 0
  }, [query, status, pager.page, pager.size])

  return (
    <>
      <header className="tk-head">
        <div className="tk-logo"><img src="/logo.webp" alt="啾灵" /></div>
        <div className="tk-summary">
          <h1>API 密钥</h1>
          <span>{loading ? '加载中' : total + ' 个 (启用 ' + enabled + ')'}</span>
        </div>
        <button type="button" className="tk-new" onClick={onCreate}><Glyph name="plus" />新建</button>
        <button type="button" aria-label="刷新密钥" aria-busy={refreshing} disabled={loading || refreshing}
          onClick={onRefresh}><Glyph name="refresh" /></button>
      </header>
      <div className="tk-filters">
        <label className="tk-search">
          <Glyph name="search" />
          <input type="search" aria-label="搜索密钥" placeholder="搜索密钥/分组/模型"
            value={query} onChange={e => onFilter(e.target.value, status)} />
        </label>
        <div className="tk-switch" role="group" aria-label="密钥状态">
          {filters.map(([id, label]) => (
            <button type="button" key={id} aria-pressed={status === id} onClick={() => onFilter(query, id)}>{label}</button>
          ))}
        </div>
      </div>
      <div className="tk-list" ref={list} aria-busy={loading}>
        <h2>密钥列表 <span aria-live="polite">({loading ? '—' : pager.total})</span></h2>
        {failed && <div className="mb-2 text-sm text-rose-400" role="alert">
          密钥列表加载失败 <Button variant="outline" loading={refreshing} onClick={onRefresh}>重新加载</Button>
        </div>}
        {loading ? Array.from({ length: 4 }, (_, i) => (
          <div key={i} className="tk-card">
            <Skeleton className="mb-2 h-5 w-32" /><Skeleton className="mb-2 h-4 w-44" /><Skeleton className="h-5 w-52" />
          </div>
        )) : pager.total === 0 && !failed ? (
          <EmptyState title={filtering ? '没有匹配的密钥' : '还没有任何密钥'}
            desc={filtering ? '试试其他关键词或状态。' : '创建第一枚密钥后即可开始调用 API。'}
            action={filtering ? <Button onClick={() => onFilter('', 'all')}>清除筛选</Button>
              : <Button onClick={onCreate}>创建第一个密钥</Button>} />
        ) : pager.rows.map(token => (
          <TokenCard key={token.id} token={token} onDetails={onDetails}
            group={groups.find(g => g.name === (token.group || user?.group))} />
        ))}
      </div>
      <Pager page={pager.page} size={pager.size} total={pager.total} onChange={pager.setPage} onSize={pager.setSize} busy={loading} />
    </>
  )
}
