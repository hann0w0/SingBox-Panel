import { useCallback, useEffect, useState } from 'react'
import { Link, useBeforeUnload, useBlocker, useParams } from 'react-router-dom'
import { ArrowLeft } from 'lucide-react'
import {
  deleteAdminUserForward, deleteAdminUserOutbound, errMsg,
  getAdminUserForwards, getAdminUserOutbounds, getUser, resetSub, resetUserTraffic,
} from '../../../lib/api'
import type { AdminPrivateOutbound, SubscriptionSyncResult, UserForward } from '../../../lib/api'
import { RequestState } from '../../../components/RequestState'
import { useAuth } from '../../../lib/store'
import type { User } from '../../../lib/types'
import { Button, Modal, message } from '../../../components/kit'
import { Section } from '../../../components/kit/Page'
import { MODAL_SM } from '../../../components/kit/modal'
import { UserAccessEditor } from '../access/Access'
import { SubscriptionLinks } from '../../user/SubscriptionLinks'
import { SubscriptionSyncStatus } from '../../user/SubscriptionSyncStatus'
import { SubscriptionHistory } from './UserDialogs'
import { TrafficQuotaBar } from '../../../components/TrafficQuotaBar'
import { showConfigApplyResult } from '../../../lib/configApply'
import '../../../styles/users.css'

function Detail({ id }: { id: number }) {
  const currentUser = useAuth((state) => state.user)
  const [data, setData] = useState<{ user: User; subscription_url: string } | null>(null)
  const [resetSync, setResetSync] = useState<SubscriptionSyncResult>()
  const [syncSeq, setSyncSeq] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [retry, setRetry] = useState(0)
  const [historyOpen, setHistoryOpen] = useState(false)
  const [assignOpen, setAssignOpen] = useState(false)
  const [draft, setDraft] = useState({ dirty: false, saving: false })

  const [outbounds, setOutbounds] = useState<AdminPrivateOutbound[]>([])
  const [forwards, setForwards] = useState<UserForward[]>([])
  const [fwdSeq, setFwdSeq] = useState(0)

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

  useEffect(() => {
    if (!data) return
    const controller = new AbortController()
    Promise.all([
      getAdminUserOutbounds(id, controller.signal),
      getAdminUserForwards(id, controller.signal),
    ])
      .then(([obs, fwds]) => {
        if (controller.signal.aborted) return
        setOutbounds(obs)
        setForwards(fwds)
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setOutbounds([])
          setForwards([])
        }
      })
    return () => controller.abort()
  }, [id, data, syncSeq, fwdSeq])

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

  const removeForward = (f: UserForward) => Modal.confirm({
    title: '删除转发',
    content: `确认删除「${f.node_name || `${f.server_name} → ${f.outbound_tag}`}」？`,
    okText: '删除',
    okType: 'danger',
    onOk: async () => {
      const res = await deleteAdminUserForward(id, f.id)
      showConfigApplyResult(res)
      setFwdSeq((n) => n + 1)
      setSyncSeq((n) => n + 1)
    },
  })

  const removeOutbound = (ob: AdminPrivateOutbound) => Modal.confirm({
    title: '删除落地节点',
    content: `确认删除私有落地 #${ob.id}？`,
    okText: '删除',
    okType: 'danger',
    onOk: async () => {
      await deleteAdminUserOutbound(id, ob.id)
      message.success('已删除落地节点')
      setFwdSeq((n) => n + 1)
    },
  })

  const statusAlerts = data ? [
    !data.user.enabled ? { text: '该账号已停用', tone: 'warn' } : null,
    data.user.enabled && data.user.expire_at && new Date(data.user.expire_at).getTime() <= Date.now() ? { text: '该账号已到期', tone: 'warn' } : null,
    data.user.traffic_quota?.exceeded ? { text: '当期流量已超额', tone: 'error' } : null,
  ].filter(Boolean) as { text: string; tone: 'warn' | 'error' }[] : []

  return <div className="um-page sub-page um-user-detail">
    <RequestState loading={loading} error={error} hasData={!!data} onRetry={() => setRetry((value) => value + 1)}>
      {data && <>
        {statusAlerts.length > 0 && (
          <div className="um-detail-status-strip">
            {statusAlerts.map((item) => (
              <span key={item.text} className={`um-detail-flag is-${item.tone}`}>{item.text}</span>
            ))}
          </div>
        )}
        {data.user.traffic_quota && (
          <Section title="流量限额" actions={<Button size="small" onClick={resetQuotaUsage}>重置用量</Button>}>
            <div className="ui-card quota-card">
              <TrafficQuotaBar quota={data.user.traffic_quota} />
            </div>
          </Section>
        )}
        <Section
          title="订阅链接"
          actions={currentUser?.id === id ? <Button size="small" onClick={resetOwnSubscription}>重置链接</Button> : undefined}
        >
          <SubscriptionLinks url={data.subscription_url} pending={draft.dirty} />
          <SubscriptionSyncStatus
            key={`${id}-${data.subscription_url}-${syncSeq}`}
            userId={currentUser?.id === id ? undefined : id}
            initial={currentUser?.id === id ? resetSync : undefined}
          />
        </Section>
        <Section
          title="节点列表"
          actions={
            <>
              <Button size="small" onClick={() => setHistoryOpen(true)}>使用记录</Button>
              <Button size="small" disabled={draft.saving} onClick={() => setAssignOpen(true)}>分配节点</Button>
            </>
          }
        >
          <UserAccessEditor
            userId={id}
            onStateChange={setDraft}
            assignOpen={assignOpen}
            onAssignClose={() => setAssignOpen(false)}
            forwards={forwards}
            outbounds={outbounds}
            onDeleteForward={removeForward}
            onDeleteOutbound={removeOutbound}
          />
        </Section>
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
