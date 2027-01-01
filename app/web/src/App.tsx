import { lazy, Suspense } from 'react'
import { PageBoundary, PageLoading } from './components/PageBoundary'
import { Navigate, Route, Routes } from 'react-router-dom'
import AppLayout from './layout/AppLayout'
import { useAuth } from './lib/auth'

const Login = lazy(() => import('./pages/user/Login'))
const Dashboard = lazy(() => import('./pages/user/Dashboard'))
const Tokens = lazy(() => import('./pages/user/Tokens'))
const Connectivity = lazy(() => import('./pages/user/Connectivity'))
const Usage = lazy(() => import('./pages/user/Usage'))
const Topup = lazy(() => import('./pages/user/Topup'))
const ModelPlaza = lazy(() => import('./pages/user/ModelPlaza'))
const Channels = lazy(() => import('./pages/admin/Channels'))
const Models = lazy(() => import('./pages/admin/Models'))
const AdminUsers = lazy(() => import('./pages/admin/Users'))
const Redemptions = lazy(() => import('./pages/admin/Redemptions'))
const AdminTopups = lazy(() => import('./pages/admin/Topups'))
const AdminLogs = lazy(() => import('./pages/admin/Logs'))
const AdminGroups = lazy(() => import('./pages/admin/Groups'))
const AdminAnnouncements = lazy(() => import('./pages/admin/Announcements'))
const AdminInsights = lazy(() => import('./pages/admin/Insights'))
const AdminFinance = lazy(() => import('./pages/admin/Finance'))
const AdminHealth = lazy(() => import('./pages/admin/Health'))

function AdminGuard({ children }: { children: React.ReactNode }) {
  const { user, loading } = useAuth()
  if (loading) return null
  if (!user?.is_admin) return <Navigate to="/" replace />
  return <>{children}</>
}

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<PageBoundary><Suspense fallback={<PageLoading />}><Login /></Suspense></PageBoundary>} />
      <Route element={<AppLayout />}>
        <Route path="dashboard" element={<Navigate to="/" replace />} />
        <Route path="admin" element={<AdminGuard><Navigate to="/admin/insights" replace /></AdminGuard>} />
        <Route index element={<Dashboard />} />
        <Route path="tokens" element={<Tokens />} />
        <Route path="usage" element={<Usage />} />
        <Route path="topup" element={<Topup />} />
        <Route path="connectivity" element={<Connectivity />} />
        <Route path="models" element={<ModelPlaza />} />
        <Route
          path="admin/channels"
          element={
            <AdminGuard>
              <Channels />
            </AdminGuard>
          }
        />
        <Route
          path="admin/models"
          element={
            <AdminGuard>
              <Models />
            </AdminGuard>
          }
        />
        <Route
          path="admin/users"
          element={
            <AdminGuard>
              <AdminUsers />
            </AdminGuard>
          }
        />
        <Route
          path="admin/announcements"
          element={
            <AdminGuard>
              <AdminAnnouncements />
            </AdminGuard>
          }
        />
        <Route
          path="admin/groups"
          element={
            <AdminGuard>
              <AdminGroups />
            </AdminGuard>
          }
        />
        <Route
          path="admin/redemptions"
          element={
            <AdminGuard>
              <Redemptions />
            </AdminGuard>
          }
        />
        <Route
          path="admin/topups"
          element={
            <AdminGuard>
              <AdminTopups />
            </AdminGuard>
          }
        />
        <Route
          path="admin/insights"
          element={
            <AdminGuard>
              <AdminInsights />
            </AdminGuard>
          }
        />
        <Route
          path="admin/finance"
          element={
            <AdminGuard>
              <AdminFinance />
            </AdminGuard>
          }
        />
        <Route
          path="admin/health"
          element={
            <AdminGuard>
              <AdminHealth />
            </AdminGuard>
          }
        />
        <Route
          path="admin/logs"
          element={
            <AdminGuard>
              <AdminLogs />
            </AdminGuard>
          }
        />
      </Route>
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  )
}
