import { useState } from 'react'
import { Eye, EyeOff } from 'lucide-react'
import { useLocation, useNavigate } from 'react-router-dom'
import { Button } from '../../components/ui/button'
import { Input } from '../../components/ui/input'
import { Label } from '../../components/ui/label'
import { message } from '../../components/ui/toast'
import { errMsg, login } from '../../lib/api'
import { useAuth } from '../../lib/store'
import './Login.css'
import logo from '../../assets/logo.svg'

function resolvePostLoginPath(rawFrom: unknown, role: string): string {
  const fallback = role === 'admin' ? '/admin/servers' : '/dashboard'
  if (typeof rawFrom !== 'string') return fallback
  const trimmed = rawFrom.trim()
  if (!trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.startsWith('/login')) return fallback
  if (role !== 'admin' && trimmed.startsWith('/admin')) return fallback
  return trimmed
}

export default function Login() {
  const setAuth = useAuth((s) => s.setAuth)
  const nav = useNavigate()
  const location = useLocation()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [showPwd, setShowPwd] = useState(false)
  const [fieldErrors, setFieldErrors] = useState<{ username?: string; password?: string }>({})
  const [loading, setLoading] = useState(false)

  const doLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    const errs: { username?: string; password?: string } = {}
    if (!username.trim()) errs.username = '请输入用户名'
    if (!password) errs.password = '请输入密码'
    setFieldErrors(errs)
    if (errs.username || errs.password) return

    setLoading(true)
    try {
      const { token, user } = await login(username, password)
      setAuth(token, user)
      const from = (location.state as { from?: unknown } | null)?.from
      nav(resolvePostLoginPath(from, user.role), { replace: true })
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setLoading(false)
    }
  }

  return (
    <main className="login-page" aria-labelledby="login-title">
      <div className="login-card">
        <header className="login-head">
          <img className="login-logo" src={logo} alt="" aria-hidden="true" />
          <h1 id="login-title">SingBox Panel</h1>
        </header>

        <form onSubmit={(e) => void doLogin(e)} noValidate className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="login_username" className="text-[13px] font-medium text-[var(--console-muted)]">用户名</Label>
            <Input
              id="login_username"
              className="h-10"
              value={username}
              onChange={(e) => { setUsername(e.target.value); if (fieldErrors.username) setFieldErrors((f) => ({ ...f, username: undefined })) }}
              autoComplete="username"
              autoCapitalize="none"
              spellCheck={false}
              aria-invalid={!!fieldErrors.username}
            />
            {fieldErrors.username && <span role="alert" className="text-xs text-[var(--console-error)]">{fieldErrors.username}</span>}
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="login_password" className="text-[13px] font-medium text-[var(--console-muted)]">密码</Label>
            <div className="relative">
              <Input
                id="login_password"
                type={showPwd ? 'text' : 'password'}
                className="h-10 pr-9"
                value={password}
                onChange={(e) => { setPassword(e.target.value); if (fieldErrors.password) setFieldErrors((f) => ({ ...f, password: undefined })) }}
                autoComplete="current-password"
                aria-invalid={!!fieldErrors.password}
              />
              <button
                type="button"
                tabIndex={-1}
                aria-label={showPwd ? '隐藏密码' : '显示密码'}
                onClick={() => setShowPwd((v) => !v)}
                className="absolute inset-y-0 right-0 flex items-center px-2.5 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
              >
                {showPwd ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
              </button>
            </div>
            {fieldErrors.password && <span role="alert" className="text-xs text-[var(--console-error)]">{fieldErrors.password}</span>}
          </div>

          <Button className="login-submit h-10 w-full" type="submit" loading={loading}>
            {loading ? '正在登录' : '登录'}
          </Button>
        </form>
      </div>
    </main>
  )
}
