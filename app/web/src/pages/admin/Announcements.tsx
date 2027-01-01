import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  Button,
  EmptyState,
  Field,
  Input,
  Modal,
  Skeleton,
  Spinner,
  useToast,
} from '../../components/ui'
import { Segmented } from '../../components/ConsoleHeading'
import {
  ListPanel,
  Workspace,
  WorkspaceHeader,
  useIsDesktop,
} from '../../components/WorkspaceList'
import { api, fmtTime, type Announcement, type AnnouncementLevel } from '../../lib/api'
import { LEVELS, levelLabel } from '../../components/Announcements'
import { refreshAnnouncements } from '../../lib/announcements'
import './announcements-admin.css'

/**
 * 管理端「通知公告」。
 *
 * 发布一条公告 = 所有已登录用户在铃铛里看到未读；
 * 勾选「置顶」还会在首页顶部出一条横幅，用户点「知道了」后不再出现。
 */

type Filter = 'all' | 'published' | 'draft'

const FILTERS: { key: Filter; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'published', label: '已发布' },
  { key: 'draft', label: '草稿' },
]

const errMsg = (e: unknown) => (e instanceof Error ? e.message : '操作失败，请稍后重试')

/** 空表单模板：默认建草稿，避免手滑直接推给全站用户。 */
const blank = (): Announcement => ({
  id: 0,
  title: '',
  body: '',
  level: 'info',
  status: 0,
  pinned: false,
  expires_at: 0,
  created_by: 0,
  created_at: 0,
  updated_at: 0,
})

export default function AdminAnnouncements() {
  const toast = useToast()
  const wide = useIsDesktop()
  const [list, setList] = useState<Announcement[]>([])
  const [loading, setLoading] = useState(true)
  const [failed, setFailed] = useState(false)
  const [filter, setFilter] = useState<Filter>('all')
  const [editing, setEditing] = useState<Announcement | null>(null)
  const [busy, setBusy] = useState(false)
  const [confirmDel, setConfirmDel] = useState<Announcement | null>(null)
  const [error, setError] = useState('')

  const load = useCallback(async (quiet = false) => {
    if (!quiet) setLoading(true)
    try {
      const r = await api.adminAnnouncements()
      setList(r.data ?? [])
      setFailed(false)
    } catch {
      setFailed(true)
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => { void load() }, [load])

  const stats = useMemo(() => {
    const published = list.filter((a) => a.status === 1).length
    const drafts = list.filter((a) => a.status === 0).length
    const readers = list.reduce((n, a) => n + (a.read_count ?? 0), 0)
    return { published, drafts, readers }
  }, [list])

  const shown = useMemo(
    () => (filter === 'all' ? list : list.filter((a) => (filter === 'published' ? a.status === 1 : a.status === 0))),
    [list, filter],
  )

  const openNew = () => { setError(''); setEditing(blank()) }
  const openEdit = (a: Announcement) => { setError(''); setEditing({ ...a }) }
  const patch = (p: Partial<Announcement>) => setEditing((cur) => (cur ? { ...cur, ...p } : cur))

  async function save(nextStatus?: number) {
    if (!editing || busy) return
    const title = editing.title.trim()
    if (!title) { setError('请填写标题'); return }
    setBusy(true)
    setError('')
    try {
      await api.saveAnnouncement({
        id: editing.id || undefined,
        title,
        body: editing.body,
        level: editing.level,
        status: nextStatus ?? editing.status,
        pinned: editing.pinned,
        expires_at: editing.expires_at,
      })
      toast('success', (nextStatus ?? editing.status) === 1 ? '已发布，用户铃铛里会看到未读' : '已保存')
      setEditing(null)
      refreshAnnouncements()
      await load(true)
    } catch (e) {
      setError(errMsg(e))
    } finally {
      setBusy(false)
    }
  }

  async function togglePublish(a: Announcement) {
    const next = a.status === 1 ? 0 : 1
    try {
      await api.saveAnnouncement({
        id: a.id,
        title: a.title,
        body: a.body,
        level: a.level,
        status: next,
        pinned: a.pinned,
        expires_at: a.expires_at,
      })
      toast('success', next === 1 ? '已发布' : '已转为草稿，用户端不再显示')
      refreshAnnouncements()
      await load(true)
    } catch (e) {
      toast('error', errMsg(e))
    }
  }

  async function remove() {
    if (!confirmDel || busy) return
    setBusy(true)
    try {
      await api.deleteAnnouncement(confirmDel.id)
      toast('success', '已删除')
      setConfirmDel(null)
      refreshAnnouncements()
      await load(true)
    } catch (e) {
      toast('error', errMsg(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Workspace>
      <WorkspaceHeader
        title="通知公告"
        index="ADMIN"
        desc="发布后所有用户在控制台铃铛里看到；置顶的还会在首页出现一条横幅。"
        stats={[
          { label: '已发布', value: stats.published, accent: 'mint' },
          { label: '草稿', value: stats.drafts, accent: 'amber' },
          { label: '累计已读', value: stats.readers, accent: 'brand', hideOnMobile: true },
        ]}
        actions={<Button size="sm" onClick={openNew}>发布通知</Button>}
      />

      <ListPanel
        title="公告"
        count={loading ? undefined : `${shown.length} 条`}
        actions={
          <Segmented value={filter} options={FILTERS} onChange={setFilter} ariaLabel="按状态筛选" className="!w-auto" />
        }
      >
        {loading ? (
          <div className="an-adm-list" aria-busy="true">
            {[0, 1, 2].map((i) => (
              <div key={i} className="an-adm-row">
                <Skeleton className="h-4 w-40" />
                <Skeleton className="h-3 w-64" />
              </div>
            ))}
          </div>
        ) : failed ? (
          <EmptyState
            title="加载失败"
            desc="公告列表暂时取不到，请稍后重试。"
            action={<Button size="sm" variant="outline" onClick={() => void load()}>重试</Button>}
          />
        ) : shown.length === 0 ? (
          <EmptyState
            title={filter === 'all' ? '还没有发过公告' : filter === 'published' ? '没有已发布的公告' : '没有草稿'}
            desc="写一条通知，用户下次打开控制台就会在铃铛里看到。"
            action={<Button size="sm" onClick={openNew}>写第一条</Button>}
          />
        ) : (
          <div className="an-adm-list">
            {shown.map((a) => (
              <article key={a.id} className="an-adm-row" data-level={a.level} data-draft={a.status === 1 ? undefined : true}>
                <div className="an-adm-main">
                  <div className="an-adm-titleline">
                    <i className="an-adm-dot" aria-hidden />
                    <h3 className="an-adm-title">{a.title || '（无标题）'}</h3>
                    <span className="an-adm-chip">{levelLabel(a.level)}</span>
                    {a.pinned ? <span className="an-adm-chip is-pin">置顶</span> : null}
                    {a.status === 1 ? (
                      <span className="an-adm-chip is-live">已发布</span>
                    ) : a.status === 2 ? (
                      <span className="an-adm-chip">已下线</span>
                    ) : (
                      <span className="an-adm-chip is-draft">草稿</span>
                    )}
                  </div>
                  {a.body ? <p className="an-adm-body">{a.body}</p> : null}
                  <div className="an-adm-meta">
                    <span>{fmtTime(a.created_at)}</span>
                    <span className="tnum">已读 {a.read_count ?? 0}</span>
                    {a.expires_at ? <span>到期 {fmtTime(a.expires_at)}</span> : <span>长期有效</span>}
                  </div>
                </div>
                <div className="an-adm-actions">
                  <button type="button" className="an-adm-btn press" onClick={() => openEdit(a)}>编辑</button>
                  <button type="button" className="an-adm-btn press" onClick={() => void togglePublish(a)}>
                    {a.status === 1 ? '转草稿' : '发布'}
                  </button>
                  <button type="button" className="an-adm-btn is-danger press" onClick={() => setConfirmDel(a)}>删除</button>
                </div>
              </article>
            ))}
          </div>
        )}
      </ListPanel>

      <Modal
        title={editing?.id ? '编辑公告' : '发布新公告'}
        open={Boolean(editing)}
        onClose={() => { if (!busy) setEditing(null) }}
        sheet={!wide}
        width="max-w-2xl"
        footer={
          <>
            <Button variant="ghost" size="sm" onClick={() => setEditing(null)} disabled={busy}>取消</Button>
            <Button variant="outline" size="sm" onClick={() => void save(0)} loading={busy}>
              存为草稿
            </Button>
            <Button size="sm" onClick={() => void save(1)} loading={busy}>
              {editing?.status === 1 ? '保存并保持发布' : '立即发布'}
            </Button>
          </>
        }
      >
        {editing ? (
          <div className="an-form">
            <Field label="标题" hint="最多 60 字，铃铛列表里只显示一行">
              <Input
                value={editing.title}
                maxLength={60}
                placeholder="例如：DeepSeek 通道完成扩容"
                onChange={(e) => patch({ title: e.target.value })}
                autoFocus
              />
            </Field>

            <Field label="正文" hint="换行会保留，支持长文本">
              <textarea
                className="an-textarea"
                rows={7}
                maxLength={4000}
                placeholder="说明影响范围、时间、需要用户做什么。"
                value={editing.body}
                onChange={(e) => patch({ body: e.target.value })}
              />
            </Field>

            <div className="an-form-row">
              <Field label="类型" hint="只影响颜色与图标">
                <div className="an-levels" role="radiogroup" aria-label="公告类型">
                  {LEVELS.map((l) => (
                    <button
                      key={l.key}
                      type="button"
                      role="radio"
                      aria-checked={editing.level === l.key}
                      data-level={l.key}
                      className={`an-level press${editing.level === l.key ? ' is-on' : ''}`}
                      onClick={() => patch({ level: l.key as AnnouncementLevel })}
                      title={l.hint}
                    >
                      <i aria-hidden />{l.label}
                    </button>
                  ))}
                </div>
              </Field>

              <Field label="有效期" hint="留空表示长期有效">
                <Input
                  type="date"
                  value={editing.expires_at ? new Date(editing.expires_at * 1000).toISOString().slice(0, 10) : ''}
                  onChange={(e) => {
                    const v = e.target.value
                    patch({ expires_at: v ? Math.floor(new Date(`${v}T23:59:59`).getTime() / 1000) : 0 })
                  }}
                />
              </Field>
            </div>

            <label className="an-switch">
              <input
                type="checkbox"
                checked={editing.pinned}
                onChange={(e) => patch({ pinned: e.target.checked })}
              />
              <span className="an-switch-track" aria-hidden><i /></span>
              <span className="an-switch-copy">
                <b>在首页置顶横幅</b>
                <em>用户打开控制台时，顶部会先看到这条；点「知道了」后消失。</em>
              </span>
            </label>

            {error ? <p className="an-form-error" role="alert">{error}</p> : null}
          </div>
        ) : null}
      </Modal>

      <Modal
        title="删除公告"
        open={Boolean(confirmDel)}
        onClose={() => { if (!busy) setConfirmDel(null) }}
        sheet={!wide}
        width="max-w-md"
        footer={
          <>
            <Button variant="ghost" size="sm" onClick={() => setConfirmDel(null)} disabled={busy}>取消</Button>
            <Button variant="danger" size="sm" onClick={() => void remove()} loading={busy}>确认删除</Button>
          </>
        }
      >
        <p className="an-confirm">
          确定删除「{confirmDel?.title}」吗？用户端的未读记录也会一起清除，不可恢复。
        </p>
        {busy ? <p className="an-confirm-busy"><Spinner /> 正在删除…</p> : null}
      </Modal>
    </Workspace>
  )
}
