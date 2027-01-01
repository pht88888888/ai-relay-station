import { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import { RequestError, api, type User } from './api'

interface AuthState {
  user: User | null
  loading: boolean
  setUser: (u: User | null) => void
  refresh: () => Promise<void>
  logout: () => Promise<void>
}

const AuthCtx = createContext<AuthState>({
  user: null,
  loading: true,
  setUser: () => {},
  refresh: async () => {},
  logout: async () => {},
})

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null)
  const [unavailable, setUnavailable] = useState(false)
  const [loading, setLoading] = useState(true)

  const refresh = useCallback(async () => {
    try {
      const r = await api.self()
      setUser(r.user)
      setUnavailable(false)
    } catch (e) {
      if (e instanceof RequestError && (e.status === 401 || e.status === 403)) {
        setUnavailable(false)
        setUser(null)
      } else setUnavailable(true)
    }
  }, [])

  useEffect(() => {
    refresh().finally(() => setLoading(false))
  }, [refresh])

  const logout = useCallback(async () => {
    try {
      await api.logout()
    } catch (e) {
      if (!(e instanceof RequestError && e.status === 401)) throw e
    }
    setUnavailable(false)
    setUser(null)
  }, [])

  const value = useMemo(
    () => ({ user, loading, setUser, refresh, logout }),
    [user, loading, refresh, logout],
  )

  if (unavailable && !user) return (
    <main className="grid min-h-full place-items-center bg-ink-950 px-6">
      <div role="alert" className="glass-solid rounded-2xl p-6 text-center">
        <h1 className="font-semibold">暂时无法连接控制台</h1>
        <p className="my-3 text-sm text-fog-400">请检查网络连接后重试。</p>
        <button className="button-primary rounded-lg px-5 py-2 text-white" disabled={loading}
          onClick={() => { setLoading(true); void refresh().finally(() => setLoading(false)) }}>
          {loading ? '正在重试…' : '重新连接'}
        </button>
      </div>
    </main>
  )
  return <AuthCtx.Provider value={value}>{children}</AuthCtx.Provider>
}

export const useAuth = () => useContext(AuthCtx)
