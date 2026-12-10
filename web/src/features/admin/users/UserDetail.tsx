import { useCallback, useEffect, useState } from 'react'
import { Link, useBeforeUnload, useBlocker, useNavigate, useParams } from 'react-router-dom'
import { ArrowLeft, History, Pencil, Trash2 } from 'lucide-react'
import {
  deleteAdminUserForward, deleteAdminUserOutbound, deleteUser, errMsg,
  getAdminUserForwards, getAdminUserOutbounds, getUser, resetSub, resetUserTraffic,
} from '../../../lib/api'
import type { SubscriptionSyncResult, UserForward, UserPrivateOutbound } from '../../../lib/api'
import { RequestState } from '../../../components/RequestState'
import { useAuth } from '../../../lib/store'
import type { User } from '../../../lib/types'
import { Button, Modal, Table, message } from '../../../components/kit'
import { PageHeader, Section } from '../../../components/kit/Page'
import { MODAL_SM } from '../../../components/kit/modal'
import { ProtocolTag } from '../servers/ServerTraffic'
import { UserAccessEditor } from '../access/Access'
import { SubscriptionLinks } from '../../user/SubscriptionLinks'
import { SubscriptionSyncStatus } from '../../user/SubscriptionSyncStatus'
import { SubscriptionHistory, UserAccountDialog } from './UserDialogs'
import { TrafficQuotaBar } from '../../../components/TrafficQuotaBar'
import { showConfigApplyResult } from '../../../lib/configApply'
import '../../../styles/users.css'

function UserForwardingPanel({ userId, forwardingEnabled, reloadKey, onChanged }: {
  userId: number
  forwardingEnabled: boolean
  reloadKey: number
  onChanged: () => void
}) {
  const [outbounds, setOutbounds] = useState<UserPrivateOutbound[]>([])
  const [forwards, setForwards] = useState<UserForward[]>([])
  const [loaded, setLoaded] = useState(false)
  const [seq, setSeq] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    Promise.all([
      getAdminUserOutbounds(userId, controller.signal),
      getAdminUserForwards(userId, controller.signal),
    ])
      .then(([obs, fwds]) => {
        if (controller.signal.aborted) return
        setOutbounds(obs)
        setForwards(fwds)
        setLoaded(true)
      })
      .catch(() => {
        if (!controller.signal.aborted) setLoaded(true)
      })
    return () => controller.abort()
  }, [userId, reloadKey, seq])

  if (!loaded || (!forwardingEnabled && outbounds.length === 0 && forwards.length === 0)) {
    return null
  }

  const removeForward = (f: UserForward) => Modal.confirm({
    title: '删除转发',
    content: `确认删除「${f.node_name || `${f.server_name} → ${f.outbound_tag}`}」？`,
    okText: '删除',
    okType: 'danger',
    onOk: async () => {
      const res = await deleteAdminUserForward(userId, f.id)
      showConfigApplyResult(res, '已删除转发')
      setSeq((n) => n + 1)
      onChanged()
    },
  })

  const removeOutbound = (ob: UserPrivateOutbound) => Modal.confirm({
    title: '删除私有出站',
    content: `确认删除私有出站「${ob.tag}」？`,
    okText: '删除',
    okType: 'danger',
    onOk: async () => {
      await deleteAdminUserOutbound(userId, ob.id)
      message.success('已删除私有出站')
      setSeq((n) => n + 1)
    },
  })

  return (
    <Section title="私有出站与转发">
      <div className="um-forwarding-stack">
        {forwards.length > 0 && (
          <Table<UserForward>
            size="small"
            rowKey="id"
            dataSource={forwards}
            columns={[
              {
                title: '入口节点',
                key: 'entry',
                render: (_, f) => (
                  <Link className="entity-link" to={`/admin/servers/${f.server_id}/inbounds`}>
                    {f.server_name} / <span className="mono">{f.inbound_tag}</span>
                  </Link>
                ),
              },
              {
                title: '落地出站',
                dataIndex: 'outbound_tag',
                render: (v: string) => <span className="mono">{v}</span>,
              },
              {
                title: '状态',
                dataIndex: 'enabled',
                width: 84,
                render: (v: boolean) => v ? <span className="ui-tag">生效</span> : <span className="faint">未生效</span>,
              },
              {
                title: '',
                key: 'actions',
                width: 48,
                align: 'right',
                render: (_, f) => (
                  <Button size="small" type="text" icon={<Trash2 />} aria-label={`删除转发 ${f.node_name || f.id}`} onClick={() => removeForward(f)} />
                ),
              },
            ]}
          />
        )}
        {outbounds.length > 0 && (
          <Table<UserPrivateOutbound>
            size="small"
            rowKey="id"
            dataSource={outbounds}
            columns={[
              { title: '私有出站', dataIndex: 'tag', render: (v: string) => <span className="mono">{v}</span> },
              { title: '协议', dataIndex: 'type', width: 110, render: (v: string) => <ProtocolTag type={v} /> },
              { title: '备注', dataIndex: 'remark', render: (v: string) => v || <span className="faint">—</span> },
              {
                title: '',
                key: 'actions',
                width: 48,
                align: 'right',
                render: (_, ob) => (
                  <Button size="small" type="text" icon={<Trash2 />} aria-label={`删除私有出站 ${ob.tag}`} onClick={() => removeOutbound(ob)} />
                ),
              },
            ]}
          />
        )}
        {forwards.length === 0 && outbounds.length === 0 && (
          <div className="ui-card" style={{ padding: '14px 16px', fontSize: 13, color: 'var(--console-muted)' }}>
            暂无私有出站或转发
          </div>
        )}
      </div>
    </Section>
  )
}

function Detail({ id }: { id: number }) {
  const navigate = useNavigate()
  const currentUser = useAuth((state) => state.user)
  const [data, setData] = useState<{ user: User; subscription_url: string } | null>(null)
  const [resetSync, setResetSync] = useState<SubscriptionSyncResult>()
  const [syncSeq, setSyncSeq] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [retry, setRetry] = useState(0)
  const [editing, setEditing] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)
  const [draft, setDraft] = useState({ dirty: false, saving: false })
  const blocker = useBlocker(draft.dirty || draft.saving)
  useBeforeUnload(useCallback((event) => {
    if (!draft.dirty && !draft.saving) return
    event.preventDefault()
    event.returnValue = ''
  }, [draft.dirty, draft.saving]))

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError(null)
    getUser(id, controller.signal)
      .then((next) => { if (!controller.signal.aborted) setData(next) })
      .catch((cause) => { if (!controller.signal.aborted) setError(errMsg(cause)) })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [id, retry])

  const remove = () => {
    if (!data || draft.dirty || draft.saving) return
    Modal.confirm({
      title: '删除用户',
      content: `确认删除「${data.user.email}」？订阅和节点访问权限将失效，删除后无法恢复。`,
      okText: '删除', okType: 'danger',
      onOk: async () => {
        await deleteUser(id)
        message.success('已删除用户')
        navigate('/admin/users', { replace: true })
      },
    })
  }
  const resetOwnSubscription = () => Modal.confirm({
    title: '重置订阅链接？', content: '旧链接将立即失效，并更换你在多用户节点上的连接凭证。旧节点配置在同步后失效；离线节点将在重连后同步，请更新客户端订阅。', okText: '重置', okType: 'danger',
    onOk: async () => {
      const result = await resetSub()
      setData((current) => current ? { ...current, subscription_url: result.subscription_url } : current)
      setResetSync(result.sync)
      setSyncSeq((n) => n + 1)
      message.success('订阅链接已重置，请更新客户端订阅')
    },
  })
  const savedAccount = (user: User) => {
    setData((current) => current ? { ...current, user: { ...current.user, ...user, traffic_quota: user.traffic_quota ?? null } } : current)
    setSyncSeq((n) => n + 1)
    // Editing another user must never replace the administrator's session.
    if (currentUser?.id === user.id) useAuth.getState().setUser(user)
  }
  const resetQuotaUsage = () => Modal.confirm({
    title: '重置当期流量？',
    content: '将把此用户当前周期的已用流量清零，若此前因超额停用节点凭证，将立即恢复。',
    okText: '重置',
    onOk: async () => {
      const updated = await resetUserTraffic(id)
      savedAccount(updated)
      message.success('已重置当期流量')
    },
  })

  return <div className="um-page sub-page um-user-detail">
    <Link to="/admin/users" className="um-back"><ArrowLeft /> 返回用户</Link>
    <RequestState loading={loading} error={error} hasData={!!data} onRetry={() => setRetry((value) => value + 1)}>
      {data && <>
        <PageHeader title={data.user.email} meta={<>
          <span className="ui-tag">{data.user.role === 'admin' ? '管理员' : '用户'}</span>
          {currentUser?.id === id && <span>当前账号</span>}
          {!data.user.enabled ? <span>已停用</span> : data.user.expire_at && new Date(data.user.expire_at).getTime() <= Date.now() ? <span>已到期</span> : null}
          {data.user.traffic_quota?.exceeded && <span className="um-quota-exceeded">已超额</span>}
        </>} actions={<>
          <Button icon={<History />} onClick={() => setHistoryOpen(true)}>使用记录</Button>
          <Button icon={<Pencil />} disabled={draft.saving} onClick={() => setEditing(true)}>编辑用户</Button>
          {data.user.role !== 'admin' && <Button type="text" icon={<Trash2 />} disabled={draft.dirty || draft.saving} title={draft.dirty ? '请先保存或撤销节点更改' : '删除用户'} aria-label="删除用户" onClick={remove} />}
        </>} />
        {data.user.traffic_quota && (
          <Section title="流量限额" actions={<Button size="small" type="text" onClick={resetQuotaUsage}>重置用量</Button>}>
            <div className="ui-card quota-card">
              <TrafficQuotaBar quota={data.user.traffic_quota} />
            </div>
          </Section>
        )}
        <Section title="订阅链接" actions={currentUser?.id === id ? <Button size="small" type="text" onClick={resetOwnSubscription}>重置链接</Button> : undefined}>
          <SubscriptionLinks url={data.subscription_url} pending={draft.dirty} />
          <SubscriptionSyncStatus
            key={`${id}-${data.subscription_url}-${syncSeq}`}
            userId={currentUser?.id === id ? undefined : id}
            initial={currentUser?.id === id ? resetSync : undefined}
          />
        </Section>
        <Section title="节点分配"><UserAccessEditor userId={id} onStateChange={setDraft} /></Section>
        <UserForwardingPanel
          userId={id}
          forwardingEnabled={Boolean(data.user.forwarding_enabled)}
          reloadKey={syncSeq}
          onChanged={() => setSyncSeq((n) => n + 1)}
        />
        {editing && <UserAccountDialog user={data.user} onClose={() => setEditing(false)} onSaved={savedAccount} />}
        <SubscriptionHistory user={data.user} open={historyOpen} onClose={() => setHistoryOpen(false)} />
      </>}
    </RequestState>
    <Modal open={blocker.state === 'blocked'} title={draft.saving ? '正在保存更改' : '放弃未保存的更改？'} width={MODAL_SM}
      onCancel={() => blocker.state === 'blocked' && blocker.reset()} footer={<>
        <Button onClick={() => blocker.state === 'blocked' && blocker.reset()}>继续编辑</Button>
        <Button danger disabled={draft.saving} onClick={() => blocker.state === 'blocked' && blocker.proceed()}>放弃并离开</Button>
      </>}>
      {draft.saving ? '请等待保存完成后再离开，避免丢失操作结果。' : '离开会丢弃本次节点分配、排序和名称更改。'}
    </Modal>
  </div>
}

export default function UserDetail() {
  const { id } = useParams()
  const userId = Number(id)
  if (!/^\d+$/.test(id ?? '') || !Number.isSafeInteger(userId) || userId <= 0) {
    return <div className="um-page"><Link to="/admin/users" className="um-back"><ArrowLeft /> 返回用户</Link><p role="alert">用户不存在</p></div>
  }
  return <Detail key={userId} id={userId} />
}
