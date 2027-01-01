import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { api, type Announcement } from './api'

/**
 * 公告的全局状态：控制台的铃铛、首页横幅、管理端保存后刷新都共用这一份数据。
 * 只在登录后拉取（未登录时 enabled=false，不发请求）。
 */

const REFRESH_EVENT = 'relay:announcements:refresh'
const OPEN_EVENT = 'relay:announcements:open'

/** 打开通知面板（首页横幅等任意位置都能触发，面板挂在布局里只有一份）。 */
export function openAnnouncements() {
  window.dispatchEvent(new Event(OPEN_EVENT))
}

export function onOpenAnnouncements(fn: () => void) {
  window.addEventListener(OPEN_EVENT, fn)
  return () => window.removeEventListener(OPEN_EVENT, fn)
}

/** 管理端保存/删除公告后调用，通知所有监听者重新拉取。 */
export function refreshAnnouncements() {
  window.dispatchEvent(new Event(REFRESH_EVENT))
}

interface Ctx {
  list: Announcement[]
  unread: number
  loading: boolean
  failed: boolean
  reload: () => void
  markRead: (ids: number[]) => void
  markAllRead: () => void
}

const AnnouncementCtx = createContext<Ctx>({
  list: [],
  unread: 0,
  loading: false,
  failed: false,
  reload: () => {},
  markRead: () => {},
  markAllRead: () => {},
})

export function AnnouncementProvider({ enabled, children }: { enabled: boolean; children: ReactNode }) {
  const [list, setList] = useState<Announcement[]>([])
  const [unread, setUnread] = useState(0)
  const [loading, setLoading] = useState(false)
  const [failed, setFailed] = useState(false)
  const alive = useRef(true)

  const load = useCallback(async () => {
    if (!enabled) {
      setList([])
      setUnread(0)
      return
    }
    setLoading(true)
    try {
      const r = await api.announcements()
      if (!alive.current) return
      setList(r.data ?? [])
      setUnread(r.unread ?? 0)
      setFailed(false)
    } catch {
      if (!alive.current) return
      setFailed(true)
    } finally {
      if (alive.current) setLoading(false)
    }
  }, [enabled])

  useEffect(() => {
    alive.current = true
    void load()
    return () => {
      alive.current = false
    }
  }, [load])

  // 管理端保存后广播刷新；另外切回标签页时补一次，避免多端不同步
  useEffect(() => {
    if (!enabled) return
    const onRefresh = () => void load()
    const onVisible = () => {
      if (document.visibilityState === 'visible') void load()
    }
    window.addEventListener(REFRESH_EVENT, onRefresh)
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      window.removeEventListener(REFRESH_EVENT, onRefresh)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [enabled, load])

  const markRead = useCallback((ids: number[]) => {
    if (!ids.length) return
    const set = new Set(ids)
    // 乐观更新：先变灰，失败也不回滚（下次刷新自会纠正）
    setList((prev) => prev.map((a) => (set.has(a.id) ? { ...a, read: true } : a)))
    setUnread((n) => Math.max(0, n - ids.length))
    void api.readAnnouncements({ ids }).catch(() => {})
  }, [])

  const markAllRead = useCallback(() => {
    setList((prev) => prev.map((a) => ({ ...a, read: true })))
    setUnread(0)
    void api.readAnnouncements({ all: true }).catch(() => {})
  }, [])

  const value = useMemo<Ctx>(
    () => ({ list, unread, loading, failed, reload: () => void load(), markRead, markAllRead }),
    [list, unread, loading, failed, load, markRead, markAllRead],
  )

  return <AnnouncementCtx.Provider value={value}>{children}</AnnouncementCtx.Provider>
}

export const useAnnouncements = () => useContext(AnnouncementCtx)

/** 首页顶部横幅取「置顶且未读」的最新一条。 */
export function usePinnedAnnouncement(): Announcement | null {
  const { list } = useAnnouncements()
  return useMemo(() => list.find((a) => a.pinned && !a.read) ?? null, [list])
}
