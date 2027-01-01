import { useEffect, useRef, useState } from 'react'
import { Modal } from './ui'
import { fmtTime } from '../lib/api'
import type { Announcement, AnnouncementLevel } from '../lib/api'
import { useAnnouncements } from '../lib/announcements'
import './announcements.css'

/** 四个级别对应四种语义色，管理端发布时选。 */
export const LEVELS: { key: AnnouncementLevel; label: string; hint: string }[] = [
  { key: 'info', label: '通知', hint: '普通公告、版本更新' },
  { key: 'success', label: '好消息', hint: '上新、降价、赠送' },
  { key: 'warn', label: '提醒', hint: '维护窗口、限流' },
  { key: 'danger', label: '故障', hint: '中断、回滚、事故通报' },
]

export const levelLabel = (lv: AnnouncementLevel) => LEVELS.find((l) => l.key === lv)?.label ?? '通知'

export function BellIcon({ className = 'size-[18px]' }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" className={className} fill="none" stroke="currentColor" strokeWidth="1.65" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
      <path d="M18 15.5V10a6 6 0 1 0-12 0v5.5L4.5 18h15L18 15.5Z" />
      <path d="M9.6 20.2a2.6 2.6 0 0 0 4.8 0" />
    </svg>
  )
}

function LevelDot({ level }: { level: AnnouncementLevel }) {
  return <i className="an-dot" data-level={level} aria-hidden />
}

/** 顶栏铃铛：未读数红点 + 打开面板。 */
export function AnnouncementBell({ onOpen, className = '' }: { onOpen: () => void; className?: string }) {
  const { unread, loading } = useAnnouncements()
  return (
    <button
      type="button"
      onClick={onOpen}
      className={`an-bell press ${className}`}
      aria-label={unread > 0 ? `通知，${unread} 条未读` : '通知'}
      title="通知"
    >
      <BellIcon />
      {unread > 0 ? <span className="an-badge tnum" aria-hidden>{unread > 9 ? '9+' : unread}</span> : null}
      {loading && unread === 0 ? <span className="an-bell-pulse" aria-hidden /> : null}
    </button>
  )
}

/** 通知面板：列表 + 全部已读。打开时自动把「当前可见」的标记为已读。 */
export function AnnouncementSheet({ open, onClose, sheet }: { open: boolean; onClose: () => void; sheet: boolean }) {
  const { list, unread, loading, failed, reload, markRead, markAllRead } = useAnnouncements()
  const autoMarked = useRef(false)

  useEffect(() => {
    if (!open) {
      autoMarked.current = false
      return
    }
    // 打开面板即视为看过：延迟 1.2s 再写已读，让用户能看清未读高亮
    if (!loading && !autoMarked.current && list.length > 0) {
      autoMarked.current = true
      const ids = list.filter((a) => !a.read).map((a) => a.id)
      if (ids.length) {
        const t = window.setTimeout(() => markRead(ids), 1200)
        return () => window.clearTimeout(t)
      }
    }
  }, [open, loading, list, markRead])

  return (
    <Modal title="通知" open={open} onClose={onClose} sheet={sheet} width="max-w-xl"
      footer={list.length > 0 ? (
        <button type="button" className="an-allread press" onClick={markAllRead} disabled={unread === 0}>
          {unread === 0 ? '全部已读' : `全部标为已读（${unread}）`}
        </button>
      ) : undefined}
    >
      {loading && list.length === 0 ? (
        <ul className="an-list" aria-busy="true">
          {[0, 1, 2].map((i) => (
            <li key={i} className="an-skeleton" style={{ animationDelay: `${i * 90}ms` }}>
              <span className="an-sk-line w-1/3" />
              <span className="an-sk-line w-4/5" />
            </li>
          ))}
        </ul>
      ) : failed && list.length === 0 ? (
        <div className="an-empty">
          <p>通知加载失败</p>
          <button type="button" className="an-allread press" onClick={reload}>重试</button>
        </div>
      ) : list.length === 0 ? (
        <div className="an-empty">
          <BellIcon className="size-8 opacity-40" />
          <p>暂时没有通知</p>
          <span>有新公告会在这里提醒你</span>
        </div>
      ) : (
        <ul className="an-list">
          {list.map((a) => (
            <li key={a.id} className={`an-item ${a.read ? '' : 'is-unread'}`} data-level={a.level}>
              <div className="an-item-head">
                <LevelDot level={a.level} />
                {a.pinned ? <span className="an-tag">置顶</span> : null}
                <h4 className="an-title">{a.title}</h4>
                {!a.read ? <span className="an-new">未读</span> : null}
              </div>
              {a.body ? <p className="an-body">{a.body}</p> : null}
              <time className="an-time">{fmtTime(a.created_at)}</time>
            </li>
          ))}
        </ul>
      )}
    </Modal>
  )
}

/** 首页横幅：置顶且未读的最新一条。点「查看」打开通知面板，点「知道了」标记已读。 */
export function AnnouncementBanner({ onOpen }: { onOpen: () => void }) {
  const { list, markRead } = useAnnouncements()
  const [hidden, setHidden] = useState<number[]>([])
  const pinned = list.find((a) => a.pinned && !a.read && !hidden.includes(a.id))
  if (!pinned) return null
  return (
    <div className="an-banner" data-level={pinned.level}>
      <LevelDot level={pinned.level} />
      <div className="an-banner-copy">
        <strong>{pinned.title}</strong>
        {pinned.body ? <span>{pinned.body.split('\n')[0]}</span> : null}
      </div>
      <div className="an-banner-actions">
        <button type="button" className="an-banner-link press" onClick={onOpen}>查看</button>
        <button type="button" className="an-banner-dismiss press" aria-label="知道了，不再显示"
          onClick={() => { setHidden((p) => [...p, pinned.id]); markRead([pinned.id]) }}>
          ✕
        </button>
      </div>
    </div>
  )
}

export type { Announcement }
