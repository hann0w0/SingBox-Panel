import { lazy, Suspense, useEffect, useState } from 'react'
import { Navigate, Route, Routes, useLocation } from 'react-router-dom'
import { useAuth } from './lib/store'
import { errMsg, getMe } from './lib/api'
import { DialogHost } from './components/kit/dialogs'
import { ToastHost } from './components/kit/feedback'
import { RouteErrorBoundary } from './components/RouteErrorBoundary'
import { parseServerId } from './lib/serverNavigation'

// Each screen is loaded only when its route is visited. This keeps the login
// and user pages from downloading the much larger admin forms up front.
const AppLayout = lazy(() => import('./components/Layout'))
const Login = lazy(() => import('./features/auth/Login'))
const Servers = lazy(() => import('./features/admin/servers/Servers'))
const ServerDetail = lazy(() => import('./features/admin/servers/ServerDetail'))
const ExternalNodes = lazy(() => import('./features/admin/nodes/ExternalNodes'))
const RuleSetsPage = lazy(() => import('./features/admin/rules/RuleSetsPage'))
const DomainsPage = lazy(() => import('./features/admin/domains/DomainsPage'))
const Users = lazy(() => import('./features/admin/users/UsersPage'))
const UserDetail = lazy(() => import('./features/admin/users/UserDetail'))
const Settings = lazy(() => import('./features/admin/settings/Settings'))
const Dashboard = lazy(() => import('./features/user/Dashboard'))

/** Old top-level traffic/log links now open the matching tab on one server. */
function LegacyServerTab({ tab }: { tab: 'traffic' | 'logs' }) {
  const location = useLocation()
  const serverId = parseServerId(new URLSearchParams(location.search).get('server'))
  return <Navigate to={serverId ? `/admin/servers/${serverId}/${tab}` : '/admin/servers'} replace />
}

function Protected({ children }: { children: JSX.Element }) {
  const token = useAuth((s) => s.token)
  const user = useAuth((s) => s.user)
  const needsRevalidation = useAuth((s) => s.needsRevalidation)
  const setUser = useAuth((s) => s.setUser)
  const clearRevalidation = useAuth((s) => s.clearRevalidation)
  const logout = useAuth((s) => s.logout)
  const location = useLocation()
  const [hydrateError, setHydrateError] = useState<string | null>(null)
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    if (!token) return
    if (user) {
      if (!needsRevalidation) return
      const controller = new AbortController()
      getMe(controller.signal)
        .then((res) => {
          if (!controller.signal.aborted) setUser(res.user)
        })
        .catch(() => {
          if (!controller.signal.aborted) clearRevalidation()
        })
      return () => controller.abort()
    }
    const controller = new AbortController()
    setHydrateError(null)
    getMe(controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) setUser(res.user)
      })
      .catch((err) => {
        if (!controller.signal.aborted) setHydrateError(errMsg(err))
      })
    return () => controller.abort()
  }, [token, user, needsRevalidation, setUser, clearRevalidation, attempt])

  if (!token) {
    const from = `${location.pathname}${location.search}${location.hash}`
    return <Navigate to="/login" state={{ from }} replace />
  }
  if (!user) {
    if (hydrateError) {
      return (
        <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', gap: 12, minHeight: '50vh', padding: 24, textAlign: 'center' }}>
          <div style={{ fontSize: 14, color: 'var(--console-muted)' }}>加载用户信息失败：{hydrateError}</div>
          <div style={{ display: 'flex', gap: 8 }}>
            <button type="button" className="ui-btn ui-btn-default" onClick={() => setAttempt((n) => n + 1)}>重试</button>
            <button type="button" className="ui-btn ui-btn-default" onClick={() => logout()}>退出登录</button>
          </div>
        </div>
      )
    }
    return <PageFallback />
  }
  return children
}

function GuestOnly({ children }: { children: JSX.Element }) {
  const token = useAuth((s) => s.token)
  const user = useAuth((s) => s.user)
  if (token) {
    if (!user) return <Navigate to="/" replace />
    return <Navigate to={user.role === 'admin' ? '/admin/servers' : '/dashboard'} replace />
  }
  return children
}

function AdminGuard({ children }: { children: JSX.Element }) {
  const user = useAuth((s) => s.user)
  if (user?.role !== 'admin') return <Navigate to="/dashboard" replace />
  return children
}

function Home() {
  const user = useAuth((s) => s.user)
  return <Navigate to={user?.role === 'admin' ? '/admin/servers' : '/dashboard'} replace />
}

function DashboardRoute() {
  const user = useAuth((s) => s.user)
  return user?.role === 'admin' ? <Navigate to={`/admin/users/${user.id}`} replace /> : <Dashboard />
}

// Spinner renders an Apple-style 12-spoke throbber (pure CSS, no icon font).
function Spinner({ size }: { size?: 'lg' }) {
  return (
    <div className={`app-spinner${size === 'lg' ? ' lg' : ''}`} role="status" aria-label="加载中">
      {Array.from({ length: 12 }).map((_, i) => (
        <span
          key={i}
          style={{
            transform: `rotate(${i * 30}deg)`,
            animationDelay: `${(i - 12) / 12}s`,
          }}
        />
      ))}
    </div>
  )
}

function PageFallback() {
  return (
    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', minHeight: '50vh', color: 'var(--console-faint)' }}>
      <Spinner size="lg" />
    </div>
  )
}

export default function App() {
  const location = useLocation()
  return (
    <>
      <DialogHost />
      <ToastHost />
      <RouteErrorBoundary resetKey={location.pathname}>
        <Suspense fallback={<PageFallback />}>
        <Routes>
        <Route path="/login" element={<GuestOnly><Login /></GuestOnly>} />
        <Route
          element={
            <Protected>
              <AppLayout />
            </Protected>
          }
        >
          <Route path="/" element={<Home />} />
          <Route path="/dashboard" element={<DashboardRoute />} />
          <Route path="/admin/overview" element={<Navigate to="/admin/servers" replace />} />
          <Route path="/admin/servers" element={<AdminGuard><Servers /></AdminGuard>} />
          <Route path="/admin/servers/:id/:section?" element={<AdminGuard><ServerDetail /></AdminGuard>} />
          <Route path="/admin/traffic" element={<AdminGuard><LegacyServerTab tab="traffic" /></AdminGuard>} />
          <Route path="/admin/logs" element={<AdminGuard><LegacyServerTab tab="logs" /></AdminGuard>} />
          <Route path="/admin/users" element={<AdminGuard><Users /></AdminGuard>} />
          <Route path="/admin/users/:id" element={<AdminGuard><UserDetail /></AdminGuard>} />
          <Route path="/admin/external-nodes" element={<AdminGuard><ExternalNodes /></AdminGuard>} />
          <Route path="/admin/domains" element={<AdminGuard><DomainsPage /></AdminGuard>} />
          <Route path="/admin/rules" element={<AdminGuard><RuleSetsPage /></AdminGuard>} />
          <Route path="/admin/settings" element={<AdminGuard><Settings /></AdminGuard>} />
        </Route>
        <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
        </Suspense>
      </RouteErrorBoundary>
    </>
  )
}
