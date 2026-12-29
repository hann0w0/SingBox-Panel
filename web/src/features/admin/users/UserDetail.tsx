import { useCallback, useEffect, useState } from 'react'
import { Link, useBeforeUnload, useBlocker, useParams } from 'react-router-dom'
import { ArrowLeft } from 'lucide-react'
import {
  deleteAdminUserForward, deleteAdminUserOutbound, errMsg,
  getAdminUserForwards, getAdminUserOutbounds, getUser, isCanceledRequest, resetSub, resetUserTraffic,
} from '../../../lib/api'
import type { AdminPrivateOutbound, SubscriptionSyncResult, UserForward } from '../../../lib/api'
import { Alert } from '../../../components/ui/alert'
import { RequestState } from '../../../components/RequestState'
import { useAuth } from '../../../lib/store'
import type { User } from '../../../lib/types'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '../../../components/ui/alert-dialog'
import { Button } from '../../../components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import { message } from '../../../components/ui/toast'
import { Section } from '../../../components/PageShell'
import { UserAccessEditor } from '../access/Access'
import { SubscriptionLinks } from '../../user/SubscriptionLinks'
import { SubscriptionSyncStatus } from '../../user/SubscriptionSyncStatus'
import { SubscriptionHistory } from './UserDialogs'
import { TrafficQuotaBar } from '../../../components/TrafficQuotaBar'
import { showConfigApplyResult } from '../../../lib/configApply'
import '../../../styles/users.css'

type ConfirmAction =
  | { kind: 'reset-sub' }
  | { kind: 'reset-quota' }
  | { kind: 'delete-forward'; forward: UserForward }
  | { kind: 'delete-outbound'; outbound: AdminPrivateOutbound }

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
  const [fwdError, setFwdError] = useState<string | null>(null)
  const [fwdSeq, setFwdSeq] = useState(0)
  const [confirmAction, setConfirmAction] = useState<ConfirmAction | null>(null)
  const [confirmBusy, setConfirmBusy] = useState(false)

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
    setFwdError(null)
    Promise.all([
      getAdminUserOutbounds(id, controller.signal),
      getAdminUserForwards(id, controller.signal),
    ])
      .then(([obs, fwds]) => {
        if (controller.signal.aborted) return
        setOutbounds(obs)
        setForwards(fwds)
        setFwdError(null)
      })
      .catch((cause) => {
        if (!controller.signal.aborted && !isCanceledRequest(cause)) {
          setFwdError(errMsg(cause))
        }
      })
    return () => controller.abort()
  }, [id, data, syncSeq, fwdSeq])

  const savedAccount = (user: User) => {
    setData((current) => current ? { ...current, user: { ...current.user, ...user, traffic_quota: user.traffic_quota ?? null } } : current)
    setSyncSeq((n) => n + 1)
    if (currentUser?.id === user.id) useAuth.getState().setUser(user)
  }

  const resetOwnSubscription = () => setConfirmAction({ kind: 'reset-sub' })
  const resetQuotaUsage = () => setConfirmAction({ kind: 'reset-quota' })
  const removeForward = (forward: UserForward) => setConfirmAction({ kind: 'delete-forward', forward })
  const removeOutbound = (outbound: AdminPrivateOutbound) => setConfirmAction({ kind: 'delete-outbound', outbound })

  const confirmMeta = confirmAction
    ? confirmAction.kind === 'reset-sub'
      ? {
          title: '重置订阅链接？',
          description: '旧链接将立即失效，并更换你在多用户节点上的连接凭证。旧节点配置在同步后失效；离线节点将在重连后同步，请更新客户端订阅。',
          okText: '重置',
          danger: true,
        }
      : confirmAction.kind === 'reset-quota'
        ? {
            title: '重置当期流量？',
            description: '将把此用户当前周期的已用流量清零，若此前因超额停用节点凭证，将立即恢复。',
            okText: '重置',
            danger: false,
          }
        : confirmAction.kind === 'delete-forward'
          ? {
              title: '删除转发',
              description: `确认删除「${confirmAction.forward.node_name || `${confirmAction.forward.server_name} → ${confirmAction.forward.outbound_tag}`}」？`,
              okText: '删除',
              danger: true,
            }
          : {
              title: '删除落地节点',
              description: `确认删除私有落地 #${confirmAction.outbound.id}？`,
              okText: '删除',
              danger: true,
            }
    : null

  const runConfirm = async () => {
    if (!confirmAction) return
    setConfirmBusy(true)
    try {
      if (confirmAction.kind === 'reset-sub') {
        const result = await resetSub()
        setData((current) => current ? { ...current, subscription_url: result.subscription_url } : current)
        setResetSync(result.sync)
        setSyncSeq((n) => n + 1)
        message.success('订阅链接已重置，请更新客户端订阅')
      } else if (confirmAction.kind === 'reset-quota') {
        const updated = await resetUserTraffic(id)
        savedAccount(updated)
        message.success('已重置当期流量')
      } else if (confirmAction.kind === 'delete-forward') {
        const res = await deleteAdminUserForward(id, confirmAction.forward.id)
        showConfigApplyResult(res)
        setFwdSeq((n) => n + 1)
        setSyncSeq((n) => n + 1)
      } else {
        await deleteAdminUserOutbound(id, confirmAction.outbound.id)
        message.success('已删除落地节点')
        setFwdSeq((n) => n + 1)
      }
      setConfirmAction(null)
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setConfirmBusy(false)
    }
  }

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
          <Section title="流量限额" actions={<Button variant="outline" size="sm" className="h-7 px-2.5 text-xs" onClick={resetQuotaUsage}>重置用量</Button>}>
            <div className="ui-card quota-card">
              <TrafficQuotaBar quota={data.user.traffic_quota} />
            </div>
          </Section>
        )}
        <Section
          title="订阅链接"
          actions={currentUser?.id === id ? <Button variant="outline" size="sm" className="h-7 px-2.5 text-xs" onClick={resetOwnSubscription}>重置链接</Button> : undefined}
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
              <Button variant="outline" size="sm" className="h-7 px-2.5 text-xs" onClick={() => setHistoryOpen(true)}>使用记录</Button>
              <Button variant="outline" size="sm" className="h-7 px-2.5 text-xs" disabled={draft.saving} onClick={() => setAssignOpen(true)}>分配节点</Button>
            </>
          }
        >
          {fwdError && (
            <Alert
              className="mb-3"
              variant="destructive"
              showIcon
              action={
                <Button type="button" size="sm" variant="ghost" onClick={() => setFwdSeq((n) => n + 1)}>
                  重试
                </Button>
              }
            >
              {`转发与私有落地加载失败：${fwdError}`}
            </Alert>
          )}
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
    <AlertDialog open={!!confirmAction} onOpenChange={(open) => { if (!open && !confirmBusy) setConfirmAction(null) }}>
      <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[420px]">
        <AlertDialogHeader>
          <AlertDialogTitle className="text-[15px] font-semibold">{confirmMeta?.title}</AlertDialogTitle>
          <AlertDialogDescription>{confirmMeta?.description}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel className="h-[34px] px-3.5 text-[13px]" disabled={confirmBusy}>取消</AlertDialogCancel>
          <AlertDialogAction
            variant={confirmMeta?.danger ? 'destructive' : 'default'}
            className="h-[34px] px-3.5 text-[13px]"
            disabled={confirmBusy}
            onClick={(e) => {
              e.preventDefault()
              void runConfirm()
            }}
          >
            {confirmMeta?.okText}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
    <Dialog open={blocker.state === 'blocked'} onOpenChange={(open) => { if (!open && blocker.state === 'blocked') blocker.reset() }}>
      <DialogContent className="gap-4 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[480px]">
        <DialogHeader>
          <DialogTitle className="text-[15px] font-semibold">
            {draft.saving ? '正在保存更改' : '放弃未保存的更改？'}
          </DialogTitle>
        </DialogHeader>
        <p className="text-[13px] text-[var(--console-muted)]">
          {draft.saving ? '请等待保存完成后再离开，避免丢失操作结果。' : '离开会丢弃本次节点分配、排序和名称更改。'}
        </p>
        <DialogFooter className="gap-2">
          <Button variant="outline" className="h-[34px] px-3.5 text-[13px]" onClick={() => blocker.state === 'blocked' && blocker.reset()}>
            继续编辑
          </Button>
          <Button variant="destructive" className="h-[34px] px-3.5 text-[13px]" disabled={draft.saving} onClick={() => blocker.state === 'blocked' && blocker.proceed()}>
            放弃并离开
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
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
