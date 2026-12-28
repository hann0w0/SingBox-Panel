import { useEffect, useRef, useState } from 'react'
import { Check, ChevronDown, Download, Eye, EyeOff, KeyRound, LogOut, Monitor, Moon, Sun } from 'lucide-react'
import { Link, NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom'
import { Button } from './ui/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from './ui/dialog'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from './ui/dropdown-menu'
import { Input } from './ui/input'
import { Label } from './ui/label'
import { message } from './ui/toast'
import { changeMyPassword, errMsg, listServers, listUsers, logoutSession } from '../lib/api'
import { useAuth } from '../lib/store'
import { useInstallPrompt } from '../lib/pwa'
import { getConsolePalette, parseConsoleTheme } from '../lib/theme'
import { useThemePreference } from '../lib/themePreference'
import type { Server, User } from '../lib/types'
import logoLight from '../assets/logo.svg'
import logoDark from '../assets/logo-dark.svg'

function BrandMark({ className }: { className: string }) {
  return (
    <span className={className} aria-hidden="true">
      <img className="brand-mark-light" src={logoLight} alt="" />
      <img className="brand-mark-dark" src={logoDark} alt="" />
    </span>
  )
}

const ADMIN_NAV = [
  { to: '/admin/servers', label: '服务器' },
  { to: '/admin/rules', label: '规则' },
  { to: '/admin/domains', label: '域名' },
  { to: '/admin/users', label: '用户' },
  { to: '/admin/external-nodes', label: '节点' },
  { to: '/admin/settings', label: '设置' },
]

/** Breadcrumb server switcher shown while viewing one server. */
function ServerSwitcher({ id, onPick }: { id: number | null; onPick: (id: number) => void }) {
  const [servers, setServers] = useState<Server[]>([])
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    setFailed(false)
    listServers(controller.signal).then(setServers).catch(() => { if (!controller.signal.aborted) setFailed(true) })
    return () => controller.abort()
  }, [attempt])
  const current = servers.find((s) => s.id === id)
  return (
    <>
      <span className="app-crumb-sep" aria-hidden="true">/</span>
      <DropdownMenu onOpenChange={(open) => { if (open) setAttempt((n) => n + 1) }}>
        <DropdownMenuTrigger asChild>
          <button type="button" className="app-switch" aria-label="切换服务器">
            <i className={`app-dot${current && !current.online ? ' is-off' : ''}`} />
            <span className="app-switch-name">{current?.name ?? (failed ? '服务器' : '…')}</span>
            <ChevronDown className="app-switch-chev" />
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          {servers.length === 0 ? (
            <DropdownMenuItem disabled>{failed ? '加载失败，请重试' : '加载中…'}</DropdownMenuItem>
          ) : (
            servers.map((s) => (
              <DropdownMenuItem key={s.id} onSelect={() => onPick(s.id)}>
                <span className="app-switch-item">
                  <i className={`app-dot${s.online ? '' : ' is-off'}`} />
                  {s.name}
                  {s.id === id && <Check className="app-switch-check" />}
                </span>
              </DropdownMenuItem>
            ))
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  )
}

/** Breadcrumb user switcher shown while viewing one user detail page. */
function UserSwitcher({ id, onPick, onAll }: { id: number; onPick: (id: number) => void; onAll: () => void }) {
  const [users, setUsers] = useState<User[]>([])
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    setFailed(false)
    listUsers(controller.signal).then(setUsers).catch(() => { if (!controller.signal.aborted) setFailed(true) })
    return () => controller.abort()
  }, [attempt, id])
  const current = users.find((u) => u.id === id)
  return (
    <>
      <span className="app-crumb-sep" aria-hidden="true">/</span>
      <DropdownMenu onOpenChange={(open) => { if (open) setAttempt((n) => n + 1) }}>
        <DropdownMenuTrigger asChild>
          <button type="button" className="app-switch" aria-label="切换用户">
            <i className={`app-dot${current && !current.enabled ? ' is-off' : ''}`} />
            <span className="app-switch-name">{current?.email ?? (failed ? '用户' : '…')}</span>
            <ChevronDown className="app-switch-chev" />
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          {users.length === 0 ? (
            <DropdownMenuItem disabled>{failed ? '加载失败，请重试' : '加载中…'}</DropdownMenuItem>
          ) : (
            <>
              {users.map((u) => (
                <DropdownMenuItem key={u.id} onSelect={() => onPick(u.id)}>
                  <span className="app-switch-item">
                    <i className={`app-dot${u.enabled ? '' : ' is-off'}`} />
                    {u.email}
                    {u.id === id && <Check className="app-switch-check" />}
                  </span>
                </DropdownMenuItem>
              ))}
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={onAll}>全部用户</DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  )
}

function ThemeButton({ scope }: { scope: 'admin' | 'user' }) {
  const { themeId, resolvedThemeId, setTheme } = useThemePreference(scope)
  const icon = themeId === 'auto' ? <Monitor /> : resolvedThemeId === 'dark' ? <Moon /> : <Sun />
  const options = [
    { key: 'auto', icon: <Monitor className="size-3.5" />, label: '跟随系统' },
    { key: 'blue', icon: <Sun className="size-3.5" />, label: '浅色' },
    { key: 'dark', icon: <Moon className="size-3.5" />, label: '深色' },
  ]
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          className="app-icon-btn"
          aria-label={`主题：${themeId === 'auto' ? '跟随系统' : getConsolePalette(resolvedThemeId).name}`}
        >
          {icon}
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {options.map((opt) => (
          <DropdownMenuItem key={opt.key} onSelect={() => setTheme(parseConsoleTheme(opt.key))}>
            {opt.icon}
            <span className="flex-1">{opt.label}</span>
            {themeId === opt.key && <Check className="size-3.5 opacity-70" />}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function PasswordInput({
  id,
  value,
  onChange,
  autoComplete,
  invalid,
}: {
  id: string
  value: string
  onChange: (v: string) => void
  autoComplete: string
  invalid?: boolean
}) {
  const [show, setShow] = useState(false)
  return (
    <div className="relative">
      <Input
        id={id}
        type={show ? 'text' : 'password'}
        className="h-[34px] pr-9"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        autoComplete={autoComplete}
        aria-invalid={invalid}
      />
      <button
        type="button"
        tabIndex={-1}
        aria-label={show ? '隐藏密码' : '显示密码'}
        onClick={() => setShow((v) => !v)}
        className="absolute inset-y-0 right-0 flex items-center px-2.5 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
      >
        {show ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
      </button>
    </div>
  )
}

/** Theme, account name and sign-out share one bordered toolbar. */
function AccountBar({ scope }: { scope: 'admin' | 'user' }) {
  const { user, logout } = useAuth()
  const navigate = useNavigate()
  const { canInstall, install } = useInstallPrompt()
  const [leaving, setLeaving] = useState(false)
  const [pwOpen, setPwOpen] = useState(false)
  const [pwSaving, setPwSaving] = useState(false)
  const [oldPwd, setOldPwd] = useState('')
  const [newPwd, setNewPwd] = useState('')
  const [confirmPwd, setConfirmPwd] = useState('')
  const [pwErrors, setPwErrors] = useState<{ old?: string; next?: string; confirm?: string }>({})
  const submitLock = useRef(false)
  const name = user?.email || '用户'
  const role = user?.role === 'admin' ? '管理员' : '用户'

  const signOut = () => {
    setLeaving(true)
    void logoutSession().catch(() => undefined).finally(() => { logout(); navigate('/login') })
  }

  const openPasswordModal = () => {
    setOldPwd('')
    setNewPwd('')
    setConfirmPwd('')
    setPwErrors({})
    setPwOpen(true)
  }

  const submitPassword = async (e?: React.FormEvent) => {
    e?.preventDefault()
    if (submitLock.current) return
    const errs: { old?: string; next?: string; confirm?: string } = {}
    if (!oldPwd) errs.old = '请输入当前密码'
    if (!newPwd) errs.next = '请输入新密码'
    else if (new TextEncoder().encode(newPwd).length > 72) errs.next = '新密码长度不能超过 72 字节'
    if (!confirmPwd) errs.confirm = '请再次输入新密码'
    else if (newPwd && newPwd !== confirmPwd) errs.confirm = '两次输入的新密码不一致'
    setPwErrors(errs)
    if (errs.old || errs.next || errs.confirm) return

    submitLock.current = true
    setPwSaving(true)
    try {
      await changeMyPassword(oldPwd, newPwd)
      message.success('密码已更新，当前会话已自动续期')
      setPwOpen(false)
    } catch (cause) {
      message.error(errMsg(cause))
    } finally {
      setPwSaving(false)
      submitLock.current = false
    }
  }

  return (
    <>
      <div className="app-account" role="group" aria-label={`当前账号：${name}，${role}`}>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button type="button" className="app-account-name" title={`${name} · ${role}`} aria-label={`账号：${name}`}>
              {name}
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem onSelect={openPasswordModal}>
              <KeyRound className="size-3.5" />
              修改密码
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <span className="app-account-sep" aria-hidden="true" />
        <ThemeButton scope={scope} />
        {canInstall && (
          <button
            type="button"
            className="app-icon-btn"
            aria-label="安装到桌面"
            title="安装到桌面"
            onClick={() => void install().catch(() => undefined)}
          >
            <Download />
          </button>
        )}
        <span className="app-account-sep" aria-hidden="true" />
        <button
          type="button"
          className="app-icon-btn"
          aria-label="退出登录"
          title="退出登录"
          onClick={signOut}
          disabled={leaving}
        >
          <LogOut />
        </button>
      </div>

      <Dialog
        open={pwOpen}
        onOpenChange={(open) => {
          if (!open && !pwSaving && !submitLock.current) setPwOpen(false)
        }}
      >
        <DialogContent
          className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[440px]"
          onInteractOutside={(e) => { if (pwSaving) e.preventDefault() }}
          onEscapeKeyDown={(e) => { if (pwSaving) e.preventDefault() }}
        >
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">修改密码</DialogTitle>
          </DialogHeader>
          <form onSubmit={(e) => void submitPassword(e)} noValidate className="flex flex-col gap-3.5">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="pw-old" className="text-[13px] font-medium text-[var(--console-muted)]">当前密码</Label>
              <PasswordInput id="pw-old" value={oldPwd} onChange={setOldPwd} autoComplete="current-password" invalid={!!pwErrors.old} />
              {pwErrors.old && <span role="alert" className="text-xs text-[var(--console-error)]">{pwErrors.old}</span>}
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="pw-new" className="text-[13px] font-medium text-[var(--console-muted)]">新密码</Label>
              <PasswordInput id="pw-new" value={newPwd} onChange={setNewPwd} autoComplete="new-password" invalid={!!pwErrors.next} />
              {pwErrors.next && <span role="alert" className="text-xs text-[var(--console-error)]">{pwErrors.next}</span>}
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="pw-confirm" className="text-[13px] font-medium text-[var(--console-muted)]">确认新密码</Label>
              <PasswordInput id="pw-confirm" value={confirmPwd} onChange={setConfirmPwd} autoComplete="new-password" invalid={!!pwErrors.confirm} />
              {pwErrors.confirm && <span role="alert" className="text-xs text-[var(--console-error)]">{pwErrors.confirm}</span>}
            </div>
            <DialogFooter className="mt-1 gap-2">
              <Button
                type="button"
                variant="outline"
                className="h-[34px] px-3.5 text-[13px]"
                disabled={pwSaving}
                onClick={() => setPwOpen(false)}
              >
                取消
              </Button>
              <Button type="submit" className="h-[34px] px-3.5 text-[13px]" loading={pwSaving}>
                保存密码
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  )
}

export default function AppLayout() {
  const { user } = useAuth()
  const { pathname } = useLocation()
  const admin = user?.role === 'admin'
  const navigate = useNavigate()
  const serverMatch = admin ? pathname.match(/^\/admin\/servers\/(\d+)(?:\/|$)/) : null
  const userMatch = admin ? pathname.match(/^\/admin\/users\/(\d+)(?:\/|$)/) : null
  const hasCrumb = Boolean(serverMatch || userMatch)
  const home = admin ? '/admin/servers' : '/dashboard'
  const pageKey = pathname.split('/').slice(0, 4).join('/')
  useEffect(() => { window.scrollTo(0, 0) }, [pageKey])

  return (
    <div className="app-shell">
      <header className="app-header">
        <div className={`app-bar${hasCrumb ? ' has-crumb' : ''}`}>
          <Link to={home} className="app-brand">
            <BrandMark className="app-logo" />
            <span className="app-brand-name">SingBox Panel</span>
          </Link>
          {serverMatch && (
            <ServerSwitcher
              id={Number(serverMatch[1])}
              onPick={(next) => {
                const section = pathname.split('/')[4]
                navigate(`/admin/servers/${next}${section ? `/${section}` : ''}`)
              }}
            />
          )}
          {userMatch && (
            <UserSwitcher
              id={Number(userMatch[1])}
              onPick={(next) => navigate(`/admin/users/${next}`)}
              onAll={() => navigate('/admin/users')}
            />
          )}
          <div className="app-bar-right">
            <AccountBar scope={admin ? 'admin' : 'user'} />
          </div>
        </div>
        {admin && (
          <nav className="app-nav" aria-label="主导航">
            {ADMIN_NAV.map((item) => (
              <NavLink
                key={item.to}
                to={item.to}
                className={({ isActive }) => `app-nav-link${isActive ? ' is-active' : ''}`}
              >
                {item.label}
              </NavLink>
            ))}
          </nav>
        )}
      </header>
      <main className="app-main">
        <div className="app-route">
          <Outlet />
        </div>
      </main>
    </div>
  )
}
