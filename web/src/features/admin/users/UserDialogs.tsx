import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { Eye, EyeOff } from 'lucide-react'
import { Alert } from '../../../components/ui/alert'
import { Button } from '../../../components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import { Input } from '../../../components/ui/input'
import { Label } from '../../../components/ui/label'
import { Segmented } from '../../../components/ui/segmented'
import { message } from '../../../components/ui/toast'
import { createUser, errMsg, getUserTraffic, updateUser } from '../../../lib/api'
import type { User, UserTrafficInbound, UserTrafficRange, UserTrafficSeries } from '../../../lib/types'
import { formatBytes } from '../../../lib/util'
import { formatProtocolShortLabel } from '../../../lib/protocols'
import { TrafficTrend } from '../servers/ServerTraffic'
import { RequestState } from '../../../components/RequestState'
import { SubscriptionFetchHistory } from './SubscriptionFetchHistory'
import '../../../styles/server-host.css'
import '../../../styles/traffic-logs.css'
import '../../../styles/users.css'

const GIB = 1024 ** 3

function useIsMobile() {
  const [mobile, setMobile] = useState(() =>
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(max-width: 767px)').matches
      : false,
  )
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const mq = window.matchMedia('(max-width: 767px)')
    const onChange = () => setMobile(mq.matches)
    setMobile(mq.matches)
    mq.addEventListener?.('change', onChange)
    return () => mq.removeEventListener?.('change', onChange)
  }, [])
  return mobile
}

export function UserAccountDialog({ user, onClose, onSaved }: {
  user?: User
  onClose: () => void
  onSaved: (user: User) => void
}) {
  const quota = user?.traffic_quota
  const limitBytes = quota?.limit ?? user?.traffic_limit ?? 0
  const limitGB = limitBytes > 0 ? Number((limitBytes / GIB).toFixed(2)) : undefined
  const initialResetDay = quota?.reset_day ?? user?.traffic_reset_day ?? 0

  const [email, setEmail] = useState(user?.email ?? '')
  const [password, setPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [forwardingEnabled, setForwardingEnabled] = useState<'off' | 'on'>(user?.forwarding_enabled ? 'on' : 'off')
  const [trafficLimitGB, setTrafficLimitGB] = useState(limitGB !== undefined ? String(limitGB) : '')
  const [trafficResetMode, setTrafficResetMode] = useState<'monthly' | 'never'>(
    user ? (limitBytes > 0 && initialResetDay === 0 ? 'never' : 'monthly') : 'monthly',
  )
  const [trafficResetDay, setTrafficResetDay] = useState(String(initialResetDay > 0 ? initialResetDay : 1))
  const [fieldErrors, setFieldErrors] = useState<{
    email?: string
    password?: string
    trafficLimitGB?: string
    trafficResetDay?: string
  }>({})
  const [saving, setSaving] = useState(false)
  const [pending, setPending] = useState<Parameters<typeof updateUser>[1] | null>(null)
  const lock = useRef(false)

  useEffect(() => {
    setPending(null)
    setFieldErrors({})
    setPassword('')
    setShowPassword(false)
    if (user) {
      const resetDay = quota?.reset_day ?? user.traffic_reset_day ?? 0
      setEmail(user.email)
      setForwardingEnabled(user.forwarding_enabled ? 'on' : 'off')
      setTrafficLimitGB(limitGB !== undefined ? String(limitGB) : '')
      setTrafficResetMode(limitBytes > 0 && resetDay === 0 ? 'never' : 'monthly')
      setTrafficResetDay(String(resetDay > 0 ? resetDay : 1))
    } else {
      setEmail('')
      setForwardingEnabled('off')
      setTrafficLimitGB('')
      setTrafficResetMode('monthly')
      setTrafficResetDay('1')
    }
  }, [user?.id])

  const submit = async (e?: React.FormEvent) => {
    e?.preventDefault()
    if (lock.current) return

    let body = pending
    if (!body) {
      const nextErrors: {
        email?: string
        password?: string
        trafficLimitGB?: string
        trafficResetDay?: string
      } = {}
      const trimmedEmail = email.trim()
      if (!trimmedEmail) nextErrors.email = '请输入用户名'
      if (!user && !password) {
        nextErrors.password = '请输入密码'
      } else if (password && password.length < 6) {
        nextErrors.password = '密码至少 6 位'
      } else if (password.length > 72) {
        nextErrors.password = '密码最多 72 位'
      }
      const trimmedGB = trafficLimitGB.trim()
      let traffic_limit = 0
      if (trimmedGB !== '') {
        const enteredGB = Number(trimmedGB)
        if (!Number.isFinite(enteredGB) || enteredGB < 0) {
          nextErrors.trafficLimitGB = '流量限额必须为非负数字'
        } else {
          const computed = enteredGB === limitGB ? limitBytes : Math.round(enteredGB * GIB)
          if (!Number.isSafeInteger(computed) || computed < 0) {
            nextErrors.trafficLimitGB = '流量限额超出有效范围'
          } else {
            traffic_limit = computed
          }
        }
      }
      let traffic_reset_day = 0
      if (traffic_limit > 0 && trafficResetMode === 'monthly') {
        const trimmedDay = trafficResetDay.trim()
        const parsedDay = Number(trimmedDay)
        if (!/^\d+$/.test(trimmedDay) || !Number.isInteger(parsedDay) || parsedDay < 1 || parsedDay > 31) {
          nextErrors.trafficResetDay = '重置日需为 1–31 的整数'
        } else {
          traffic_reset_day = parsedDay
        }
      }
      setFieldErrors(nextErrors)
      if (Object.keys(nextErrors).length > 0) return

      body = {
        email: trimmedEmail,
        password: password || undefined,
        forwarding_enabled: forwardingEnabled === 'on',
        traffic_limit,
        traffic_reset_day,
        traffic_calc_mode: quota?.calc_mode ?? user?.traffic_calc_mode ?? 'both' as const,
      }
      if (user?.forwarding_enabled && !body.forwarding_enabled) {
        setPending(body)
        return
      }
    }

    lock.current = true
    setSaving(true)
    try {
      const saved = user ? await updateUser(user.id, body) : await createUser(body)
      message.success('已保存用户')
      onSaved(saved)
      onClose()
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      lock.current = false
      setSaving(false)
    }
  }

  const handleClose = () => {
    if (pending) setPending(null)
    else onClose()
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open) handleClose() }}>
      <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[480px]">
        <DialogHeader>
          <DialogTitle className="text-[15px] font-semibold">
            {pending ? '关闭转发权限？' : user ? '编辑用户' : '新增用户'}
          </DialogTitle>
        </DialogHeader>

        {pending && (
          <Alert variant="warning" showIcon>
            <div className="font-medium">将删除此用户的全部转发</div>
            <div className="mt-1 text-xs text-[var(--console-muted)]">
              保存后将删除此用户的所有转发配置、由转发生成的订阅节点及其排序记录，以及各服务器上关联的转发路由规则。重新开启权限不会恢复这些配置，需要重新创建。
            </div>
          </Alert>
        )}

        <form noValidate className="flex flex-col gap-4" onSubmit={(e) => void submit(e)}>
          <div className="flex flex-col gap-4" hidden={!!pending}>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ua-email" className="text-[13px] font-medium text-[var(--console-muted)]">用户名</Label>
              <Input
                id="ua-email"
                className="h-[34px]"
                maxLength={191}
                autoComplete="off"
                aria-invalid={!!fieldErrors.email}
                value={email}
                onChange={(e) => {
                  setEmail(e.target.value)
                  if (fieldErrors.email) setFieldErrors((prev) => ({ ...prev, email: undefined }))
                }}
              />
              {fieldErrors.email && <span className="text-xs text-[var(--console-error)]">{fieldErrors.email}</span>}
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="ua-password" className="text-[13px] font-medium text-[var(--console-muted)]">
                {user ? '新密码' : '密码'}
              </Label>
              <div className="relative">
                <Input
                  id="ua-password"
                  type={showPassword ? 'text' : 'password'}
                  className="h-[34px] pr-9"
                  maxLength={72}
                  placeholder={user ? '不修改' : undefined}
                  autoComplete="new-password"
                  aria-invalid={!!fieldErrors.password}
                  value={password}
                  onChange={(e) => {
                    setPassword(e.target.value)
                    if (fieldErrors.password) setFieldErrors((prev) => ({ ...prev, password: undefined }))
                  }}
                />
                <button
                  type="button"
                  tabIndex={-1}
                  aria-label={showPassword ? '隐藏密码' : '显示密码'}
                  className="absolute top-1/2 right-2 -translate-y-1/2 rounded p-1 text-[var(--console-faint)] hover:text-[var(--console-ink)]"
                  onClick={() => setShowPassword((prev) => !prev)}
                >
                  {showPassword ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
                </button>
              </div>
              {fieldErrors.password && <span className="text-xs text-[var(--console-error)]">{fieldErrors.password}</span>}
            </div>

            <div className="um-quota-row">
              <div className="um-quota-cycle flex flex-col gap-1.5">
                <Label className="text-[13px] font-medium text-[var(--console-muted)]">重置周期</Label>
                <Segmented<'monthly' | 'never'>
                  block
                  value={trafficResetMode}
                  onChange={setTrafficResetMode}
                  options={[
                    { value: 'monthly', label: '每月重置' },
                    { value: 'never', label: '不重置' },
                  ]}
                />
              </div>
              <div className="um-quota-day flex flex-col gap-1.5">
                <Label htmlFor="ua-reset-day" className="text-[13px] font-medium text-[var(--console-muted)]">重置日 (1–31)</Label>
                <Input
                  id="ua-reset-day"
                  type="number"
                  min={1}
                  max={31}
                  step={1}
                  disabled={trafficResetMode === 'never'}
                  aria-invalid={!!fieldErrors.trafficResetDay}
                  className="h-[34px] w-full"
                  value={trafficResetDay}
                  onChange={(e) => {
                    setTrafficResetDay(e.target.value)
                    if (fieldErrors.trafficResetDay) setFieldErrors((prev) => ({ ...prev, trafficResetDay: undefined }))
                  }}
                />
                {fieldErrors.trafficResetDay && <span className="text-xs text-[var(--console-error)]">{fieldErrors.trafficResetDay}</span>}
              </div>
            </div>

            <div className="um-quota-row">
              <div className="um-quota-cycle flex flex-col gap-1.5">
                <Label className="text-[13px] font-medium text-[var(--console-muted)]">允许创建转发</Label>
                <Segmented<'off' | 'on'>
                  block
                  aria-label="允许创建转发"
                  value={forwardingEnabled}
                  onChange={setForwardingEnabled}
                  options={[
                    { value: 'off', label: '关闭' },
                    { value: 'on', label: '允许' },
                  ]}
                />
              </div>
              <div className="um-quota-day flex flex-col gap-1.5">
                <Label htmlFor="ua-limit-gb" className="text-[13px] font-medium text-[var(--console-muted)]">流量限额 (GB)</Label>
                <Input
                  id="ua-limit-gb"
                  type="number"
                  min={0}
                  step="any"
                  placeholder="不限"
                  aria-invalid={!!fieldErrors.trafficLimitGB}
                  className="h-[34px] w-full"
                  value={trafficLimitGB}
                  onChange={(e) => {
                    setTrafficLimitGB(e.target.value)
                    if (fieldErrors.trafficLimitGB) setFieldErrors((prev) => ({ ...prev, trafficLimitGB: undefined }))
                  }}
                />
                {fieldErrors.trafficLimitGB && <span className="text-xs text-[var(--console-error)]">{fieldErrors.trafficLimitGB}</span>}
              </div>
            </div>
          </div>

          <DialogFooter className="mt-1 gap-2">
            <Button type="button" variant="outline" className="h-[34px] px-3.5 text-[13px]" onClick={handleClose}>
              {pending ? '继续编辑' : '取消'}
            </Button>
            <Button
              type="submit"
              variant={pending ? 'destructive' : 'default'}
              className="h-[34px] px-3.5 text-[13px]"
              loading={saving}
            >
              {pending ? '确认关闭并保存' : '确定'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

const NODE_TRAFFIC_RANGE_OPTIONS: { value: UserTrafficRange; label: string }[] = [
  { value: '24h', label: '1天' },
  { value: '7d', label: '7天' },
  { value: '30d', label: '30天' },
]

// UserTraffic shows 30-day traffic attributed to one user in overview-style cards:
// a 30-day usage bar chart alongside per-node traffic breakdown with 1d/7d/30d switching.
function UserTraffic({ user }: { user: User }) {
  const isMobile = useIsMobile()
  const [data, setData] = useState<UserTrafficSeries | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [reloadKey, setReloadKey] = useState(0)
  const [nodeRange, setNodeRange] = useState<UserTrafficRange>('30d')
  const [nodeCache, setNodeCache] = useState<Partial<Record<UserTrafficRange, UserTrafficSeries>>>({})
  const [nodeLoading, setNodeLoading] = useState(false)
  const [nodeError, setNodeError] = useState<string | null>(null)
  const [nodeReloadKey, setNodeReloadKey] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError(null)
    setData(null)
    setNodeCache({})
    setNodeError(null)
    getUserTraffic(user.id, '30d', controller.signal)
      .then((d) => {
        if (!controller.signal.aborted) {
          setData(d)
          setNodeCache({ '30d': d })
        }
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(errMsg(e))
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })
    return () => controller.abort()
  }, [user.id, reloadKey])

  const activeNodeSeries = nodeRange === '30d' ? (nodeCache['30d'] ?? data) : nodeCache[nodeRange]

  useEffect(() => {
    if (nodeRange === '30d' || nodeCache[nodeRange]) {
      setNodeLoading(false)
      setNodeError(null)
      return
    }
    const controller = new AbortController()
    setNodeLoading(true)
    setNodeError(null)
    getUserTraffic(user.id, nodeRange, controller.signal)
      .then((d) => {
        if (!controller.signal.aborted) {
          setNodeCache((prev) => ({ ...prev, [nodeRange]: d }))
        }
      })
      .catch((e) => {
        if (!controller.signal.aborted) setNodeError(errMsg(e))
      })
      .finally(() => {
        if (!controller.signal.aborted) setNodeLoading(false)
      })
    return () => controller.abort()
  }, [user.id, nodeRange, nodeCache, nodeReloadKey])

  const inbounds: UserTrafficInbound[] = activeNodeSeries
    ? [...activeNodeSeries.inbounds].sort((a, b) => (b.upload + b.download) - (a.upload + a.download))
    : []

  return (
    <RequestState loading={loading && !data} error={error} hasData={!!data} onRetry={() => setReloadKey((k) => k + 1)}>
      <div className="sh-two-col um-history-cards">
        <section className="sh-card tr-panel" aria-label="近 30 天用量">
          <div className="sh-card-head">
            <h3>近 30 天用量</h3>
            {data && (
              <div className="um-history-totals mono">
                <span title="下载">↓ {formatBytes(data.download)}</span>
                <span title="上传">↑ {formatBytes(data.upload)}</span>
                <strong title="合计">{formatBytes(data.upload + data.download)}</strong>
              </div>
            )}
          </div>
          {data && data.points.length > 0 ? (
            <TrafficTrend
              points={data.points}
              range="30d"
              stepSeconds={data.step_seconds}
              mode="usage"
              timezone={data.timezone}
              height={isMobile ? 172 : 250}
            />
          ) : (
            <div className="tr-chart-empty">暂无流量数据</div>
          )}
        </section>

        <section className="sh-card" aria-label="节点流量">
          <div className="sh-card-head">
            <h3>节点流量</h3>
            <div className="sh-card-head-ops">
              <div className="sh-mini-range" role="tablist" aria-label="节点流量时间范围">
                {NODE_TRAFFIC_RANGE_OPTIONS.map((opt) => (
                  <button
                    key={opt.value}
                    type="button"
                    role="tab"
                    aria-selected={nodeRange === opt.value}
                    className={`sh-mini-range-btn${nodeRange === opt.value ? ' is-active' : ''}`}
                    onClick={() => setNodeRange(opt.value)}
                  >
                    {opt.label}
                  </button>
                ))}
              </div>
            </div>
          </div>
          {nodeError && !activeNodeSeries ? (
            <RequestState error={nodeError} loading={false} hasData={false} onRetry={() => setNodeReloadKey((k) => k + 1)}>{null}</RequestState>
          ) : nodeLoading && !activeNodeSeries ? (
            <div className="sh-port-empty">加载中…</div>
          ) : inbounds.length > 0 ? (
            <div className="sh-port-scroll">
              <table className="sh-port-table um-node-traffic-table">
                <thead>
                  <tr>
                    <th style={{ width: '26%' }}>主机</th>
                    <th style={{ width: '17%' }}>协议</th>
                    <th className="is-num col-sub-stat" style={{ width: '19%' }}>下载</th>
                    <th className="is-num col-sub-stat" style={{ width: '19%' }}>上传</th>
                    <th className="is-num" style={{ width: '19%' }}>合计</th>
                  </tr>
                </thead>
                <tbody>
                  {inbounds.map((r) => (
                    <tr key={`${r.server_id}-${r.inbound_id}`}>
                      <td className="sh-port-name" title={r.server_name || (r.deleted ? '已删除' : '')}>
                        {r.server_name
                          ? (!r.deleted && r.server_id ? <Link className="entity-link" to={`/admin/servers/${r.server_id}`}>{r.server_name}</Link> : r.server_name)
                          : (r.deleted ? <span className="faint">已删除</span> : '—')}
                      </td>
                      <td>{r.type ? <span className="ui-tag" title={r.type}>{formatProtocolShortLabel(r.type)}</span> : '—'}</td>
                      <td className="is-num col-sub-stat">{formatBytes(r.download)}</td>
                      <td className="is-num is-muted col-sub-stat">{formatBytes(r.upload)}</td>
                      <td className="is-num is-strong">{formatBytes(r.upload + r.download)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="sh-port-empty">暂无记录</div>
          )}
        </section>
      </div>
    </RequestState>
  )
}

export function SubscriptionHistory({ user, open, onClose }: { user: User | null; open: boolean; onClose: () => void }) {
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) onClose() }}>
      <DialogContent className="um-modal um-history-modal max-h-[90vh] overflow-y-auto rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 max-md:p-3.5 sm:max-w-[960px]">
        <DialogHeader>
          <DialogTitle className="text-[15px] font-semibold">
            {user ? `${user.email} · 使用记录` : ''}
          </DialogTitle>
        </DialogHeader>
        {open && user && (
          <div className="um-history-stack">
            <UserTraffic key={`traffic:${user.id}`} user={user} />
            <SubscriptionFetchHistory key={user.id} userID={user.id} />
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}
