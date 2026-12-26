import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { Alert, Form, Grid, Input, InputNumber, Modal, Segmented, message } from '../../../components/kit'
import { createUser, errMsg, getUserTraffic, updateUser } from '../../../lib/api'
import type { User, UserTrafficInbound, UserTrafficRange, UserTrafficSeries } from '../../../lib/types'
import { formatBytes } from '../../../lib/util'
import { formatProtocolShortLabel } from '../../../lib/protocols'
import { TrafficTrend } from '../servers/ServerTraffic'
import { RequestState } from '../../../components/RequestState'
import { MODAL_SM, MODAL_XL } from '../../../components/kit/modal'
import { SubscriptionFetchHistory } from './SubscriptionFetchHistory'
import '../../../styles/server-host.css'
import '../../../styles/traffic-logs.css'
import '../../../styles/users.css'

const GIB = 1024 ** 3

export function UserAccountDialog({ user, onClose, onSaved }: {
  user?: User
  onClose: () => void
  onSaved: (user: User) => void
}) {
  const [form] = Form.useForm()
  const [saving, setSaving] = useState(false)
  const [pending, setPending] = useState<Parameters<typeof updateUser>[1] | null>(null)
  const lock = useRef(false)
  const watchedResetMode = Form.useWatch('traffic_reset_mode', form)
  const quota = user?.traffic_quota
  const limitBytes = quota?.limit ?? user?.traffic_limit ?? 0
  const limitGB = limitBytes > 0 ? Number((limitBytes / GIB).toFixed(2)) : undefined
  useEffect(() => {
    form.resetFields()
    setPending(null)
    if (user) {
      const resetDay = quota?.reset_day ?? user.traffic_reset_day ?? 0
      form.setFieldsValue({
        email: user.email,
        forwarding_enabled: user.forwarding_enabled ? 'on' : 'off',
        traffic_limit_gb: limitGB,
        traffic_reset_mode: limitBytes > 0 && resetDay === 0 ? 'never' : 'monthly',
        traffic_reset_day: resetDay > 0 ? resetDay : 1,
      })
    } else {
      form.setFieldsValue({
        forwarding_enabled: 'off',
        traffic_reset_mode: 'monthly',
        traffic_reset_day: 1,
      })
    }
  }, [user?.id])
  const submit = async () => {
    if (lock.current) return
    lock.current = true
    setSaving(true)
    try {
      const values = pending || await form.validateFields()
      const enteredGB = Number(values.traffic_limit_gb || 0)
      const traffic_limit = enteredGB === limitGB ? limitBytes : Math.round(enteredGB * GIB)
      const traffic_reset_day = traffic_limit > 0 && values.traffic_reset_mode === 'monthly'
        ? Math.min(31, Math.max(1, Math.round(Number(values.traffic_reset_day || 1))))
        : 0
      const body = pending || {
        email: values.email,
        password: values.password || undefined,
        forwarding_enabled: values.forwarding_enabled === 'on' || values.forwarding_enabled === true,
        traffic_limit,
        traffic_reset_day,
        traffic_calc_mode: quota?.calc_mode ?? user?.traffic_calc_mode ?? 'both' as const,
      }
      if (user?.forwarding_enabled && !body.forwarding_enabled && !pending) {
        setPending(body)
        return
      }
      const saved = user ? await updateUser(user.id, body) : await createUser(body)
      message.success('已保存用户')
      onSaved(saved)
      onClose()
    } finally {
      lock.current = false
      setSaving(false)
    }
  }
  return <Modal title={pending ? '关闭转发权限？' : user ? '编辑用户' : '新增用户'} width={MODAL_SM} open onCancel={() => pending ? setPending(null) : onClose()} onOk={submit} confirmLoading={saving} okText={pending ? '确认关闭并保存' : '确定'} cancelText={pending ? '继续编辑' : '取消'} okButtonProps={{ danger: !!pending }}>
    {pending && <Alert type="warning" showIcon message="将删除此用户的全部转发" description="保存后将删除此用户的所有转发配置、由转发生成的订阅节点及其排序记录，以及各服务器上关联的转发路由规则。重新开启权限不会恢复这些配置，需要重新创建。" />}
    <Form form={form} layout="vertical" hidden={!!pending} onFinish={submit}>
      <Form.Item name="email" label="用户名" rules={[{ required: true }]}>
        <Input maxLength={191} autoComplete="off" />
      </Form.Item>
      <Form.Item name="password" label={user ? '新密码' : '密码'} rules={user ? [{ min: 6, message: '密码至少 6 位' }, { max: 72 }] : [{ required: true, message: '请输入密码' }, { min: 6, message: '密码至少 6 位' }, { max: 72 }]}>
        <Input.Password placeholder={user ? '不修改' : undefined} autoComplete="new-password" />
      </Form.Item>
      <div className="um-quota-row">
        <Form.Item name="traffic_reset_mode" label="重置周期" className="um-quota-cycle">
          <Segmented<'monthly' | 'never'>
            block
            options={[
              { value: 'monthly', label: '每月重置' },
              { value: 'never', label: '不重置' },
            ]}
          />
        </Form.Item>
        <Form.Item name="traffic_reset_day" label="重置日 (1–31)" className="um-quota-day">
          <InputNumber min={1} max={31} precision={0} disabled={watchedResetMode === 'never'} style={{ width: '100%' }} />
        </Form.Item>
      </div>
      <div className="um-quota-row">
        <Form.Item name="forwarding_enabled" label="允许创建转发" className="um-quota-cycle">
          <Segmented<'off' | 'on'>
            block
            aria-label="允许创建转发"
            options={[
              { value: 'off', label: '关闭' },
              { value: 'on', label: '允许' },
            ]}
          />
        </Form.Item>
        <Form.Item name="traffic_limit_gb" label="流量限额 (GB)" className="um-quota-day">
          <InputNumber min={0} step={10} placeholder="不限" style={{ width: '100%' }} />
        </Form.Item>
      </div>
    </Form>
  </Modal>
}

const NODE_TRAFFIC_RANGE_OPTIONS: { value: UserTrafficRange; label: string }[] = [
  { value: '24h', label: '1天' },
  { value: '7d', label: '7天' },
  { value: '30d', label: '30天' },
]

// UserTraffic shows 30-day traffic attributed to one user in overview-style cards:
// a 30-day usage bar chart alongside per-node traffic breakdown with 1d/7d/30d switching.
function UserTraffic({ user }: { user: User }) {
  const screens = Grid.useBreakpoint()
  const isMobile = !screens.md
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
    <Modal title={user ? `${user.email} · 使用记录` : ''} open={open} onCancel={onClose} footer={null} width={MODAL_XL} className="um-modal um-history-modal">
      {open && user && (
        <div className="um-history-stack">
          <UserTraffic key={`traffic:${user.id}`} user={user} />
          <SubscriptionFetchHistory key={user.id} userID={user.id} />
        </div>
      )}
    </Modal>
  )
}
